# levasim: the bootloader port — design

Issue #85. Builds on
[decision 0007](../../decisions/0007-settings-write-mechanisms.md)
(write path B, the EEPROM restore),
[decision 0008](../../decisions/0008-manual-restore-probe.md) and the
sections "Bootloader port (2323)" and "Web interface of the Wifi chip"
in [machine-behaviour.md](../../machine-behaviour.md).

## Intent

The restore client (#86) and later a restore by medewid (#87) must be
developed and tested without the machine. No code may connect to the
machine's port 2323, so the simulator is the only place where that code
ever meets a bootloader. It has to behave like the real one where we
have seen the real one, and take the worse case where we have not.

## Goals

1. `sim.Server` can serve a bootloader port that behaves as the two
   manual sessions of 2026-11-30 showed.
2. The serial line is shared between both ports, as the esp-link source
   says: what the controller sends goes to every connection, and what
   any connection sends reaches the controller.
3. A restore changes what `MCm` returns.
4. A client that does anything but the restore fails its test.
5. `xmodem` gets a receiver, tested against the existing sender.
6. `levasim --bootloader ADDR` serves it from the command line.

## Non-goals

- The restore client. It is #86.
- Flashing firmware, and any bootloader command other than `e` and `q`.
- Rendering an `MCu` dump from the image. `MCu` stays the fixture's
  reply after a restore.
- The firmware's reaction to a bad settings checksum (factory reset,
  firmware manual p. 234). The simulator stores the image as it is.
- Telnet mode of the Wifi chip, and entering programming mode from
  port 23 (a first packet of `0 `, `?\n` or `?\r\n` does that in
  esp-link). Not needed for a restore.

## Anti-goals

- The tripwire must not get weaker. A simulator started without the new
  option behaves exactly as today.
- No test may wait for real seconds. All bootloader timing runs on the
  simulator's clock.
- No real image in the repository. Tests build their image in code.

## Constraints

- Pure Go, no cgo. TDD. `leva.Dial` keeps refusing port 2323; the
  simulator's tests reach the bootloader port with `net.Dial`.
- `Config.Responses` is never mutated after `New`.

## Approaches

**Where the bootloader lives.** In `sim.Server` (picked): the shared
line needs the server's client list, its stream state and its clock. A
separate package would need hooks into all three.

**How a test reaches it.** A new opt-in listener, `Config.BootloaderAddr`
(picked), next to `TripwireAddr`. The tripwire stays the default of
`levasim` on 2323, so tooling that dials there by mistake still fails
loudly. Turning the tripwire itself into the bootloader was dropped: it
would remove the guard for every existing test.

**What an interrupted transfer leaves behind.** Not seen on the machine.
Three ways were on the table:

1. Records are written as they arrive (picked by the operator: it is
   what the manuals describe, and it is the worse case for the client).
2. Written only at the end of the transfer. Simpler, but hides the
   mixed image from the client's tests.
3. Configurable. An option for one test.

The operator checked this on the machine on 2026-12-01, in three manual
sessions with a setting whose bytes all lie in the first 8 blocks: a
file of 30 lines was refused with `BAD FORMAT` and still changed the
setting, and a transfer cut after 41 blocks did the same. Way 1 is what
the machine does.

## Design

### The line

The server gets one more state: **firmware** (today's behaviour) or
**bootloader**. Clients of both listeners are in one list and get the
same output. Input from any client goes to whoever runs: the firmware's
command handling, or the bootloader.

A connection to the bootloader port:

- gets the banner like a port-23 client, also the idle heartbeat (seen
  on the machine);
- on its first data, whatever it is and however long: the data is
  dropped, and the controller is reset into the bootloader;
- on close, if it started the bootloader: the controller is reset into
  the firmware. Other connections stay open.

Reset into the bootloader: streams stop, the heartbeat stops, the
reporting flag clears. Reset into the firmware: the same clean state,
and the firmware greets as the machine did on 2026-12-01: `PID #1` and
then the lines of its help text, each with CR LF, as one item to every
connection. The help lines are `Config.Responses["MCh"]`; without that
entry only `PID #1` goes out. The heartbeat runs again; the next banner
follows within one banner interval (the simulator's heartbeat keeps its
own rhythm; on the machine it was 1 s after the greeting). How
long the firmware needs from a reset by closing to the greeting is not
known; the simulator uses the 400 ms seen after `q`.

The shared line was seen on the machine on 2026-12-01 in both
directions: a connection on port 23 got the same bytes as the
bootloader connection, at the same times, and a `q` sent from port 23
made the bootloader answer `Exit`. The second reset was seen too:
closing the bootloader connection after `q` brought the greeting again,
within 1.2 s.

A second bootloader connection while one is active is accepted and
shares the line; its first data is dropped and resets the bootloader to
its menu. Only the close of the last active one starts the firmware.
This follows the esp-link source and is a corner no test needs beyond
one case.

### The bootloader

Times are on the simulator's clock, divided by `Speed` like the replay.

Input that arrives after a reset into the bootloader, and before the
menu's first output has gone out, is dropped. This holds after every
reset into the bootloader, also after the reset by a second
programming connection. Nothing seen on the machine covers this time,
so the simulator takes the worse case: a client must wait for the menu.

| State | Output | Input |
| --- | --- | --- |
| menu | 250 ms after the reset (seen: 213 and 270 ms): the text `Connected to AVR`, then the menu text; after that the menu text every second, whatever input comes | `e`: to waiting. `q`: 5 ms later the text `Exit`, and 400 ms after that the firmware starts (seen 2026-12-01). `r`: a forbidden key, counted; the text `Reset AVR`, then the done state (seen). `c f p b s`: a forbidden key, counted, no effect. `E`: a forbidden key, counted, no effect (the ito manual says it clears the EEPROM). Anything else, the other upper-case keys included: ignored |
| waiting | 12 ms after `e`: the text `Waiting for XMODEM...`; the first `C` 0.5 s later, then one per second | the XMODEM receiver |
| receiving | ACK or NAK per block | the XMODEM receiver |
| done | nothing | everything ignored (seen: `q`, RETURN) |

Every text goes out as CR LF, the text, CR LF (checked against the
session's wire log). So the first output is
`\r\nConnected to AVR\r\n\r\n` + menu + `\r\n`, a repeat is
`\r\n` + menu + `\r\n`, and the prompt is
`\r\nWaiting for XMODEM...\r\n`. The menu is
`(q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal`.

Keys are single lower-case bytes with no RETURN, from either port. This
was seen on 2026-12-01: medewid, still connected on port 23, sent `MCr`
into the menu; the bootloader took the `r` (`Reset AVR`, then silence)
and did nothing on the upper-case `C`. What `c f p b s` print or do is
not known and never tested; the simulator only counts them. `E` was
not tried. The ito manual (p. 34) says it clears the EEPROM, so the
simulator counts it as a forbidden key too. medewid's power command
`MCE` holds that key.

The end of a transfer (seen in the cut sessions of 2026-12-01):

- EOT after an end record: ACK, then the done state.
- EOT without an end record: no ACK. 57 ms later the bootloader sends
  49 CAN bytes, CR LF and `BAD FORMAT` (no line end after it), then the
  done state. The records that arrived are stored all the same. What
  else makes a format bad is not known; the simulator judges the end
  record only.
- A sender that goes quiet between blocks: the bootloader waits in
  silence (seen for 30 s). No timeout is modelled.
- A connection closed in the middle of a transfer: what arrived stays
  stored, the firmware starts.
- CAN CAN from the sender (the `xmodem.Sender` sends it when it gives
  up): the done state, silent until the connection closes. Not seen on
  the machine: the terminal program died without sending it.
- A sender that stops inside a block leaves the receiver waiting for
  the rest; tests cut a transfer at a block border or by closing the
  connection.
- After `q` from the menu the firmware runs and the bootloader
  connection is still open: its input reaches the firmware as commands
  (esp-link source), and its close resets the firmware once more (seen).

Forbidden keys from port 23 count too: a client there that sends `MCr`
while the bootloader shows its menu has typed `r`, one key, and the
bootloader is silent from then on. `MCb` and `MCf` hold menu keys too.
`Server.BootloaderForbidden()` returns the count, and each one prints a
line to stderr like the tripwire does. The counter is all that goal 4
asks for. `Server.Received()` holds the command lines the firmware got,
as today; bytes that arrive while the bootloader runs are not recorded.

### The image

The server holds a 4096-byte image. It starts from
`Config.Responses["MCm"]` when that parses as a whole image
(`backup.ParseMCm`), otherwise filled with `0xFF`.

The received data is Intel HEX text. It is parsed as a stream across
block borders: each complete data record with a correct record checksum
and an address range inside the image is written at once. Other lines,
both end records (`:00000001F`, `:00000001FF`), CR, LF and the `0x1A`
padding are skipped. LF and CRLF line ends are both taken (only CRLF was
seen).

From the first record written, `MCm` is answered from the image:
`backup.EncodeMCm` with the firmware's short end record, one line per
record. Before that, `MCm` is the fixture's reply as today, so existing
fixtures replay unchanged. `Server.Image()` returns a copy for tests.

`sim` importing `backup` is new; `backup` has no machine I/O and
imports neither `sim` nor `leva`'s connection code.

### `xmodem.Receiver`

The receiving half of XMODEM-CRC, for the simulator's use.

- Byte-driven, no goroutine and no clock of its own: `Feed(b []byte)`
  returns the bytes to send back and the payloads of the blocks accepted
  in this call, and says when EOT was seen. The simulator owns the
  timing of the `C` requests.
- 128-byte blocks with SOH, block number, its complement and CRC-16. A
  good block: ACK, payload delivered. A repeat of the last block: ACK,
  not delivered again. A bad CRC or a wrong number: NAK. CAN CAN: the
  transfer is cancelled. EOT ends the transfer, and the receiver sends
  no reply; the caller answers (ACK, or the refusal).
- A fault hook for tests: a function that may turn the reply to block
  *n* into a NAK or into nothing, so the sender's retries are exercised
  from the receiving side too.

### `levasim`

`--bootloader ADDR` (default off) sets `Config.BootloaderAddr`. The
listening line gains the bootloader address. If it is the same address
as `--tripwire`, `levasim` refuses to start and says that the tripwire
must be moved or turned off.

### Tests

- `xmodem`: sender against receiver over a pipe, clean and with faults
  (corrupted block, lost ACK, repeated block, cancel).
- `sim`, on the fake clock:
  - the dialogue byte for byte with the times above;
  - the done-when of #85: restore an image, close, read it back with
    `MCm`;
  - a transfer cut after *n* blocks leaves the first records new and
    the rest old;
  - port-23 clients see the bootloader's output and stay connected;
  - `MCr` from port 23 during the menu counts forbidden keys;
  - reporting that was on before the reset is off afterwards;
  - without `BootloaderAddr` nothing changes (the existing tests).
- `levasim`: the flag, the listening line, the clash with the tripwire.

### Documents

- `docs/architecture.md`: the simulator's bootloader, next to the
  tripwire.
- `docs/machine-behaviour.md`, "Bootloader port": the session of
  2026-12-01 (shared output, `q` and `Exit`, the firmware's greeting),
  and what the esp-link source says about input from port 23, marked as
  read from the source and not seen.
  Also the cut sessions: records stored as they arrive, `BAD FORMAT`,
  the `r` that medewid typed, the double beep in the menu.
- `docs/runbooks/eeprom-restore.md`: the variable `HOST` gets another
  name (zsh sets `HOST` to the local hostname), step 7 says what `q`
  from the menu does, and a new safety rule: no connection to port 2323
  before medewid has released the machine, because what it sends on
  port 23 reaches the bootloader menu.
- `docs/decisions/0008-manual-restore-probe.md`: amended for the
  sessions of 2026-12-01 (a listener on port 23, a `q` from port 23,
  cut and truncated transfers), on the operator's word.
- `CLAUDE.md`, "Architecture in one breath": one sentence.
- `README.md`: the new flag.

## Guesses the simulator makes

Each is marked in the code where it is made.

| Guess | Source |
| --- | --- |
| `c f p b s` have no effect in the simulator | never tested; they are only counted |
| Only a missing end record makes the format bad | one case seen |
| A transfer the sender cancels ends in silence | none |
| After `q`, input on the bootloader connection reaches the firmware | esp-link source |
| LF line ends and the standard end record are taken | none |
| A bad record is skipped, the transfer goes on | none |
| `E` is a forbidden key, counted, with no effect in the simulator | ito manual p. 34; not seen, only the upper-case `C` was seen to do nothing |
| Input before the menu's first output is dropped, after every reset into the bootloader | none; a client must wait for the menu |
| A last line without a line end is never taken: an end record followed only by `0x1A` padding gives `BAD FORMAT` | none |
| The firmware starts 400 ms after a reset by closing | the 400 ms seen after `q`; after a close only "within 1.2 s" was seen |
| The first data of a second programming connection resets the controller again | esp-link source |
| Input is dropped while the firmware starts | none |
| The first data is the first TCP chunk | esp-link source: the first received packet |

## Left to the builder

Names, the split into files (`sim/bootloader.go` is suggested), the
exact form of the receiver's fault hook, and how the heartbeat moves to
the simulator's clock if the tests need that.
