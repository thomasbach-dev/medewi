# Bootloader client — design

Issue #86, slice 2. Builds on
[decision 0007](../../decisions/0007-settings-write-mechanisms.md)
(write path B), on the findings in
[machine-behaviour.md](../../machine-behaviour.md), "Bootloader port
(2323)", and on the simulator's bootloader
([2026-12-01-sim-bootloader-design.md](2026-12-01-sim-bootloader-design.md)).

## Intent

medewid shall one day restore an EEPROM image by itself (#87). This is
the part that speaks to the bootloader: it takes an image and an open
connection, runs one restore session, and says how far it got. It is
built and tested against the simulator only. The port-2323 rule does not
change: no command and no daemon code uses this package yet, and
`leva.Dial` keeps refusing the port.

## Goals

1. One call runs one session with one image and returns a typed outcome.
2. The client sends nothing but what the manual sessions sent: one
   CR LF, one `e`, and XMODEM frames. A test proves it.
3. A failed session tells the caller whether the image may be partly
   written.
4. Every wait is for something seen on the machine, with a time limit.

## Non-goals

- Dialling. The caller hands in the connection (the pattern of
  `leva.NewConn` and `xmodem.Port`). The guarded door to a real machine
  is #87's, with its decision record.
- A command line. Nothing in `cmd/` or `daemon/` imports the package.
- The second try. After a failed transfer the unedited image must be
  restored in a new session; the caller decides and opens it.
- Port 23: keeping it quiet during the session, waiting for the firmware
  to come back, and the read-back of `MCm` and `MCu`. All #87.
- Judging the image's content (settings checksum, firmware version).
  The caller runs the `backup` checks; the client checks the size only.

## Anti-goals

- A client that reports "nothing happened" after a block was sent.
- A client that sends a byte whose effect on the machine nobody has seen
  (`q` after a transfer, CAN CAN, a second RETURN).

## Approaches

How the package is fenced in:

1. The package dials by itself and refuses every address that is not
   loopback. A test can pin it, but #87 has to change the package, and
   it is not how the repo builds its other layers.
2. **The caller hands in an open connection (chosen).** It is the
   repo's pattern: `leva.NewConn` under `leva.Dial`, `xmodem.Port`, the
   daemon's injected `dial`. The fence for now is that no caller exists.
   An import test was offered and declined, because #87 follows at once.
3. As 2, in an `internal/` directory. No gain inside one repo.

What a failed transfer does: one session per call with a typed outcome
(chosen), against a call that takes the image and the original and falls
back by itself. The second needs its own dialler, which 2 rules out.

## The package

`bootloader/`, importing `xmodem` and `backup`. Pure Go.

```go
// Conn is the open connection to the bootloader port.
type Conn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
}

type Outcome int

const (
	NotStarted Outcome = iota // nothing was sent; the controller was not touched
	ResetOnly                 // the controller was reset; no block was sent
	Partial                   // at least one block was sent: the image may be partly written
	Sent                      // every block and the end of transfer were acknowledged
)

type Options struct {
	// Wire, if set, gets every chunk written (sent true) and read (sent
	// false). The data holds the image and so the license key.
	Wire func(sent bool, p []byte)
	// the time limits below; zero means the default
	BannerWait, MenuWait, PromptWait time.Duration
	Sender                           xmodem.Sender
}

// Restore runs one session and closes c before it returns.
// The error is nil only for Sent.
func Restore(ctx context.Context, c Conn, img []byte, o Options) (Outcome, error)
```

`img` is the raw image, exactly 4096 bytes. The client makes the text it
sends itself, in the one form the machine was seen to take: the records
of `backup.EncodeMCm` with the firmware's short end record and CR LF
line ends (11532 bytes, 91 blocks). So a caller cannot send a file
without an end record or with other line ends.

## The session

| Step | The client | Waits for | Limit (default) | If it fails |
|---|---|---|---|---|
| 0 | checks `len(img) == 4096` | | | `NotStarted` |
| 1 | reads only | one idle banner `$id: leva!` | 5 s | `NotStarted` |
| 2 | sends CR LF | `Connected to AVR`, then one whole menu line | 5 s | `ResetOnly` |
| 3 | sends `e` | `Waiting for XMODEM...` and its line end | 3 s | `ResetOnly` |
| 4 | `xmodem.Sender.Send` | `C`, then ACK per block and for EOT | sender's | see below |
| 5 | closes the connection | | | |

- **Step 1** is a guard, not part of the vendor procedure. Before the
  first byte the port shows the firmware's line. A banner means the
  firmware runs and no stream is on. A report line or a display frame
  means another client holds the machine: the client stops without
  having sent a byte. It takes a line for one when the line starts with
  `{` or `<`, or ends with `}` or `>`: that also covers the cut-off tail
  of a record and records glued together. A line that only holds such a
  byte in its middle is not one: the firmware's greeting has a help line
  like that (found with `levarestore`, 2026-12-03).
- **Step 2** sends CR LF because that is what the sessions sent. The
  client waits for the whole menu line before step 3, because keys sent
  before the menu shows are lost (and an `e` as first data only resets).
- **Step 3** reads up to the end of the prompt before the sender starts.
  `Connected to AVR` holds an upper-case `C`, and the sender takes a `C`
  for the receiver's request. The sender must never see text from before
  the prompt.
- **Step 4** outcome: `Sent` when `Send` returns nil. On a
  `*xmodem.TransferError` it is `ResetOnly` when the error came before
  the first block was written, and `Partial` in every other case, also
  when no block was acknowledged (a block whose ACK was lost is stored).
  `BAD FORMAT` cannot come from a file the client made, but the
  bootloader's CAN bytes are handled all the same: `Partial`.
- **Step 5:** the client closes the connection on every path, at once.
  Closing is the only way out that was seen after a transfer, and it
  works from the menu too, so the client never sends `q`. `Sent` means
  the transfer was acknowledged, nothing more: the caller still reads
  `MCm` back. One guess is in here: nobody has closed the connection
  right after the last acknowledgement on the machine. The manual
  sessions waited 30 s or more. Whether the client must wait is decided
  with #87; the code marks the place.
- **`ctx` done** ends the session at the next wait, with the outcome of
  the step it was in.

The time limits are generous against what was seen (menu after 0.21 to
0.27 s, prompt after 12 ms, first `C` after 0.5 s, 0.13 to 0.30 s per
block). The sender's defaults for the client: start 3 s × 5, reply 3 s,
5 retries.

## Change to `xmodem`

`Sender` gets `NoCancel bool`. With it `Send` never writes CAN CAN when
it gives up. The client sets it: what the bootloader does with a cancel
is not known, and closing the connection is.

## Tests

Against `sim.Server` with its bootloader listener:

- A restore of a synthetic image ends in `Sent`; `Server.Image()` equals
  the image; `BootloaderForbidden()` and `TripwireHits()` are 0.
- With `XmodemFault` NAK and with a lost ACK the restore still ends in
  `Sent` with the same image.
- With a stream left on by a port-23 client: `NotStarted`, and the
  simulator saw no reset.

Against a scripted connection (the peer is the test), with short limits
set through `Options`:

- No banner; no menu; no prompt; no `C`: the outcome of the table, and
  the bytes written are exactly none, CR LF, CR LF `e`, CR LF `e`.
- The peer stops acknowledging after some blocks, answers CAN CAN, or
  closes: `Partial`, and no CAN byte was written.
- The first block's ACK is lost and the peer then closes: `Partial`.
- A `C` in the text before the prompt does not start the transfer.
- Every path closes the connection. Every byte written on every path is
  CR LF, `e`, or part of an XMODEM frame after a `C` (one helper checks
  the recording).
- `Wire` gets both directions.
- An image of another size: `NotStarted`, nothing read or written.

## Documents

`docs/architecture.md` and `CLAUDE.md` name the package and say that
nothing uses it yet. The hard rule's wording stays. #86's text gets a
note that the sequence has no `q` and that the wait for port 23 moved to
#87.

## Left to the builder

The names of unexported things, how the reader is shared between the
steps and the sender's `Port`, the exact wording of errors, and the
shape of the scripted connection in the tests.
