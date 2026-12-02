# Bootloader Client Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A package `bootloader/` whose one function runs one EEPROM restore session on a connection the caller hands in, tested against the simulator only.

**Architecture:** `bootloader.Restore` reads the line until it sees an idle banner, sends CR LF, waits for the menu, sends `e`, waits for the prompt, hands the line to `xmodem.Sender` and closes the connection. It returns one of four outcomes. `xmodem.Sender` gets a switch so that it never sends a cancel.

**Tech Stack:** Go (pure, no cgo), packages `xmodem`, `backup`, `sim` of this repo. No new dependency.

**Spec:** [docs/superpowers/specs/2026-12-02-bootloader-client-design.md](../specs/2026-12-02-bootloader-client-design.md)

## Global Constraints

- No contact with the real machine. Every test talks to `sim.Server` on `127.0.0.1:0` or to a `net.Pipe`. No test reads `MEDEWI_MACHINE_ADDR`.
- The package never dials. Nothing in `cmd/` or `daemon/` imports `bootloader`. `leva.Dial` and the simulator's tripwire stay as they are.
- The only bytes the client writes: `"\r\n"` once, `"e"` once, and what `xmodem.Sender.Send` writes with `NoCancel` set. Never `q`, never CAN.
- `Restore` closes the connection on every path before it returns.
- The image is exactly 4096 bytes. The text sent is `backup.EncodeMCm(img, false)` with every `\n` replaced by `\r\n` (11532 bytes, 91 blocks).
- Default limits: `BannerWait` 5 s, `MenuWait` 5 s, `PromptWait` 3 s; sender `StartTimeout` 3 s, `StartTries` 5, `AckTimeout` 3 s, `Retries` 5.
- Tests use synthetic images only (no real dump, no license key). Timing tests assert outcomes and bytes, never durations.
- TDD: failing test first. Fast gate `nix develop --command gate` before every commit. Commit with `git -c commit.gpgsign=false commit -F FILE`; conventional commits; trailers `Co-Authored-By: <model> <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01BwcWPWM6KxPGsjkeT31SuG`; `Refs #86`.
- Comments and docs in simple, plain English. Personas are "barista" and "regular".

## Review Focus

1. A `C` in `Connected to AVR` (or in any text before the prompt) must not start the transfer: the sender sees only bytes that came after the prompt's line end.
2. Bytes that arrive in the same read as the prompt's line end (a fast first `C`) must reach the sender, not be lost in a buffer.
3. The first line after connecting can be a cut banner (`leva! (3.2)`): it is skipped, not taken as "busy" and not as a banner.
4. A first block whose ACK never comes, followed by a close: the outcome is `Partial`, not `ResetOnly`.
5. `ctx` cancelled in the middle of a transfer: the connection is closed and no CAN byte is written.

Each has its test in Task 2.

---

### Task 1: `xmodem.Sender.NoCancel`

**Files:**
- Modify: `xmodem/xmodem.go` (the `Sender` struct, `fail` in `Send`, the doc comment of `Send`)
- Test: `xmodem/xmodem_test.go`

**Interfaces:**
- Produces: field `NoCancel bool` on `xmodem.Sender`. With it, `Send` never writes the two CAN bytes when it gives up; everything else is unchanged.

- [ ] **Step 1: Write the failing test** `TestSendNoCancel`, table-driven over the three give-up paths that send CAN CAN today (retries used up as in `TestSendGivesUp`, `ctx` done as in `TestSendContext`, checksum mode as in `TestSendChecksumReceiver`). For each, with `NoCancel: true`: the error is the same as without it, and the bytes the test receiver got hold no `xmodem.CAN`.
- [ ] **Step 2: Run** `nix develop --command go test -race ./xmodem/ -run TestSendNoCancel -v`. Expected: does not compile (`unknown field NoCancel`).
- [ ] **Step 3: Implement.** Add the field with a comment that says why (the peer's reaction to a cancel is not known; the caller closes the connection). In `fail`, write CAN CAN only if `cancel && !s.NoCancel`. Update the doc comment of `Send`.
- [ ] **Step 4: Run** `nix develop --command go test -race ./xmodem/`. Expected: PASS.
- [ ] **Step 5: Gate and commit** `feat(xmodem): a sender that never sends a cancel`.

---

### Task 2: package `bootloader`, tested on a scripted connection

**Files:**
- Create: `bootloader/bootloader.go`, `bootloader/doc.go`
- Test: `bootloader/bootloader_test.go`

**Interfaces:**
- Consumes: `xmodem.Sender` with `NoCancel` (Task 1), `xmodem.Port`, `xmodem.TransferError`, `backup.EncodeMCm(img []byte, standardEOF bool) []byte`.
- Produces:

```go
package bootloader

const ImageSize = 4096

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

func (o Outcome) String() string // "not started", "reset only", "partly written", "sent"

var (
	ErrImageSize = errors.New("bootloader: the image is not 4096 bytes")
	ErrBusy      = errors.New("bootloader: a stream is on: another client holds the machine")
	ErrNoBanner  = errors.New("bootloader: no idle banner")
	ErrNoMenu    = errors.New("bootloader: the menu did not come")
	ErrNoPrompt  = errors.New("bootloader: no XMODEM prompt")
)

type Options struct {
	// Wire, if set, gets every chunk written (sent true) and read (sent false).
	// The data holds the image and so the license key.
	Wire func(sent bool, p []byte)
	// Zero means the default.
	BannerWait, MenuWait, PromptWait time.Duration
	// Sender's zero fields get the client's defaults; NoCancel is always set.
	Sender xmodem.Sender
}

// Text returns the bytes Restore sends for img.
func Text(img []byte) []byte

// Restore runs one session and closes c before it returns.
// The error is nil only for Sent.
func Restore(ctx context.Context, c Conn, img []byte, o Options) (Outcome, error)
```

The spec's `Wire io.Writer` becomes the callback above, because a log needs the direction. Update that line of the spec in this task's commit.

Rules the tests pin (the spec's table has the steps):

- **Banner wait:** lines are read up to `\n`. A line that starts with `$id: leva!` ends the wait. A line that contains `{` or `<BKL` → `NotStarted`, `ErrBusy`. Any other line is skipped. Limit reached, read error or `ctx` done → `NotStarted` (`ErrNoBanner` for the limit).
- **Menu wait:** after the one `"\r\n"`, a line that contains `Connected to AVR`, then a later line that contains `(e)eprom`. Otherwise → `ResetOnly`, `ErrNoMenu` (wrapping a read error if there was one).
- **Prompt wait:** after the one `"e"`, a line that contains `Waiting for XMODEM`. Otherwise → `ResetOnly`, `ErrNoPrompt`.
- **Transfer:** the sender's `Port` reads first what the line reader has buffered after the prompt's `\n`, then the connection. `Send` nil → `Sent`. A `*xmodem.TransferError` with `Block == 0 && Acked == 0` → `ResetOnly`; any other → `Partial`. The error is returned as it is (`errors.As` finds it).
- A write error at the CR LF → `NotStarted` if no byte went out, else `ResetOnly`; at the `e` → `ResetOnly`.

Test tools, in the test file: `pipe(t)` returns a recording client end over `net.Pipe()` (it records every written chunk and whether `Close` was called) and the peer end; `checkWritten(t, rec)` fails unless the written bytes are, in order, nothing, or `"\r\n"`, or `"\r\ne"`, or `"\r\ne"` followed only by whole XMODEM frames (SOH, n, ^n, 128 bytes, 2 CRC bytes) and EOT bytes; `image()` returns 4096 bytes of a fixed pattern; a `peer` helper plays the bootloader's side step by step (banner, menu, prompt, `C`, ACK per frame) and can be stopped at any step. Failure tests set the three waits to 50 ms and the sender to `StartTimeout` 20 ms, `StartTries` 2, `AckTimeout` 20 ms, `Retries` 1.

- [ ] **Step 1: Write the failing tests**

| Test | The peer | Asserts |
|---|---|---|
| `TestText` | | `len(Text(image())) == 11532`; ends in `":00000001F\r\n"`; no `\n` without `\r` before it; `backup.ParseMCm` of its lines gives the image back |
| `TestRestoreSent` | plays the whole session, stores the payload | `Sent`, nil; payload (padding cut) equals `Text(img)`; closed; `checkWritten` |
| `TestRestoreImageSize` | none | 4095 and 4097 bytes: `NotStarted`, `ErrImageSize`; nothing written, nothing read; closed |
| `TestRestoreNoBanner` | silent | `NotStarted`, `ErrNoBanner`; nothing written; closed |
| `TestRestoreBusy` | sends a report line `{…}\r\n`; second case `<BKL…>\r\n` | `NotStarted`, `ErrBusy`; nothing written |
| `TestRestoreCutBanner` | sends `leva! (3.2)\r\n`, then a banner, then plays on | `Sent` |
| `TestRestoreNoMenu` | banner, then silent; second case: banner, then closes | `ResetOnly`, `ErrNoMenu`; written exactly `"\r\n"` |
| `TestRestoreNoPrompt` | up to the menu, then silent | `ResetOnly`, `ErrNoPrompt`; written exactly `"\r\ne"` |
| `TestRestoreNoRequest` | up to the prompt, never `C` | `ResetOnly`, `xmodem.ErrNoStart`; written exactly `"\r\ne"` |
| `TestRestoreCBeforePrompt` | up to the menu; holds the prompt back until 200 ms after the `e` | no frame is written before the prompt went out; then `Sent` |
| `TestRestoreFastRequest` | writes the prompt and the first `C` in one `Write` | `Sent` |
| `TestRestorePartial` | acknowledges 3 blocks, then: silent / CAN CAN / closes | `Partial`; `TransferError.Acked == 3`; no CAN written; closed |
| `TestRestoreFirstAckLost` | takes block 1, never answers, closes | `Partial` |
| `TestRestoreContext` | cancels `ctx` after 3 acknowledged blocks | `Partial`, `context.Canceled`; no CAN written; closed |
| `TestRestoreContextEarly` | `ctx` cancelled before the call | `NotStarted`; nothing written; closed |
| `TestRestoreWire` | whole session | the `sent` chunks joined equal the recorded writes; the other chunks joined start with the banner |
| `TestOutcomeString` | | the four texts |

- [ ] **Step 2: Run** `nix develop --command go test -race ./bootloader/`. Expected: does not compile (package has no code).
- [ ] **Step 3: Implement** `bootloader.go` and `doc.go`. The package comment says: what the package does, that it never dials, that nothing may connect it to a real machine before #87's decision record, and the three kinds of bytes it writes. One unexported write helper is the only place that calls `c.Write` outside the sender's `Port`.
- [ ] **Step 4: Run** `nix develop --command go test -race -count=20 ./bootloader/`. Expected: PASS, 20 times.
- [ ] **Step 5: Gate and commit** `feat(bootloader): one restore session on a given connection`.

---

### Task 3: the client against the simulator, and the documents

**Files:**
- Test: `bootloader/sim_test.go` (package `bootloader_test`)
- Modify: `docs/architecture.md` (package list, after `xmodem/`), `CLAUDE.md` ("What this is" and "Architecture in one breath": one sentence each), `README.md` only if it lists packages

**Interfaces:**
- Consumes: `bootloader.Restore`, `Options`, `Outcome` (Task 2); `sim.New(sim.Config{BootloaderAddr: "127.0.0.1:0", TripwireAddr: "127.0.0.1:0", Speed: …, XmodemFault: …, Responses: …, Stream: …})`, `Server.Start`, `Stop`, `Addr`, `BootloaderAddr`, `Image`, `BootloaderForbidden`, `TripwireHits`.

The simulator runs on the real clock here (its fake clock is internal to `sim`), so use `Speed: 50` and the client's default limits. Assert outcomes and bytes only.

- [ ] **Step 1: Write the tests**

| Test | Setup | Asserts |
|---|---|---|
| `TestSimRestore` | bootloader listener on; dial `BootloaderAddr`; `Restore` with a synthetic image | `Sent`, nil; `bytes.Equal(srv.Image(), img)`; `BootloaderForbidden() == 0`; `TripwireHits() == 0` |
| `TestSimRestoreFaults` | `XmodemFault` returns `FaultNAK` for block 5 try 1 and `FaultDrop` for block 9 try 1; sender `AckTimeout` 200 ms | `Sent`; image equal; forbidden 0 |
| `TestSimRestoreBusy` | a `Stream` of two report lines that contain `{`; a port-23 client sends `MCr` and reads the first report; then `Restore` on a bootloader connection | `NotStarted`, `ErrBusy`; the port-23 client still gets reports afterwards and never sees `Connected to AVR` |
| `TestSimRestoreThenFirmware` | after `TestSimRestore`'s restore, a port-23 client connected before it | it sees the firmware's greeting `PID #1` after the client closed |

- [ ] **Step 2: Run** `nix develop --command go test -race -count=20 ./bootloader/`. Expected: PASS, 20 times. A test that fails here shows a difference between the client and the simulator: find out which side is wrong against `docs/machine-behaviour.md` before changing either.
- [ ] **Step 3: Documents.** `docs/architecture.md`: an entry `bootloader/` (one restore session on a connection the caller hands in; never dials; four outcomes; nothing uses it yet, the door to the machine comes with #87), and change the `xmodem/` entry's "nothing uses it yet" to name `bootloader/`. `CLAUDE.md`: name the package in "What this is" and say in one sentence that it is tested against `sim` only and that the hard rule is unchanged. Do not change the hard rules' wording.
- [ ] **Step 4: Full gate** `nix flake check -L` (new package: `git add` first). Expected: all checks pass.
- [ ] **Step 5: Commit** `test(bootloader): restore into the simulator` and `docs: name the bootloader client`.
