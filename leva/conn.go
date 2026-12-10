package leva

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ErrBootloaderPort is returned by Dial for port 2323. That is the machine's
// bootloader port: the first byte sent to it resets the controller.
var ErrBootloaderPort = errors.New("refusing bootloader port 2323")

// ErrClosed is returned by operations on a Conn that has been closed.
var ErrClosed = errors.New("leva: connection closed")

const (
	bootloaderPort = 2323
	// defaultReportBuf is the default capacity of the reports channel.
	defaultReportBuf = 256
	defaultIdleGap   = 300 * time.Millisecond
	// defaultFirstLine is how long Command waits for the first output line.
	defaultFirstLine = 2 * time.Second
	// noticeBuf is the capacity of the notices channel; notices are rare.
	noticeBuf = 16
)

// Dump timings for CommandOpts on the MCu and MCm settings dumps. Their
// replies pause mid-stream for longer than the default idle gap (524 ms
// seen on 2026-11-21); a command sent into a running dump can restart the
// controller.
const (
	DumpFirstLine = 5 * time.Second
	DumpIdleGap   = 2 * time.Second
)

// maxLine bounds a single wire line. A longer line is discarded in full (up
// to and including its LF), counted in Oversized, and the reader carries on
// with the next line; it never fails the connection. A variable only so
// tests can shrink it before creating a Conn.
var maxLine = 1 << 20

type config struct {
	idleGap   time.Duration
	firstLine time.Duration
	reportBuf int
	newTimer  func(time.Duration) Timer
}

// Option configures a Conn.
type Option func(*config)

// WithIdleGap sets how long Command waits without new output before it
// considers the response complete (default 300 ms).
func WithIdleGap(d time.Duration) Option { return func(c *config) { c.idleGap = d } }

// WithReportBuffer sets the capacity of the reports channel (default 256).
func WithReportBuffer(n int) Option { return func(c *config) { c.reportBuf = n } }

// Timer is what a Conn needs of a time.Timer.
type Timer interface {
	C() <-chan time.Time
	Reset(d time.Duration)
	Stop()
}

// WithTimers makes the Conn start its timers with newTimer in place of
// time.NewTimer: the waits of Command for a reply's lines, the drain
// after an aborted command, WaitQuiet, and the settle time of WaitReady.
// It is for tests that run these waits on a fake clock; see package
// levatest. Context deadlines stay on the real clock.
func WithTimers[T Timer](newTimer func(time.Duration) T) Option {
	return func(c *config) {
		c.newTimer = func(d time.Duration) Timer { return newTimer(d) }
	}
}

// Conn owns one connection to a leva! controller. A single reader goroutine
// strips the trailing CR+LF from every line (project ruling R2) and
// classifies the stripped line: "{" prefix is a report, "<" a display frame,
// "[" a machine notice such as "[READY]", "$id:" prefix is a banner,
// anything else is command output. Report and
// frame lines glued together at a stream switch are split first (split).
// Lines are delivered byte-identically otherwise (NUL and Latin-1 bytes
// included).
type Conn struct {
	nc  net.Conn
	cfg config

	// cmdSem is the command lock (see lock): it serialises commands and
	// stream controls, one collector at a time.
	cmdSem chan struct{}
	// quiet: an aborted command's reply may still run; the next command
	// or stream control first drains until no output came for quietGap.
	// Both guarded by cmdSem.
	quiet    bool
	quietGap time.Duration
	wmu      sync.Mutex // serialises writes to nc

	mu        sync.Mutex // guards everything below
	id        string
	banner    chan struct{} // closed, and replaced, at each banner
	err       error
	closed    bool
	reporting bool
	display   bool // between StartDisplay and StartReports/StopReports
	collect   bool
	lines     []string
	notify    chan struct{}
	taps      map[int]func(string, []byte)
	nextTap   int

	// reports is created in NewConn and closed (by the reader only) when
	// the reader exits. It is fed only between StartReports and StopReports.
	reports chan []byte
	// displayFrames is fed only between StartDisplay and the next
	// StartReports/StopReports, notices always; the reader closes both.
	displayFrames chan []byte
	notices       chan []byte
	done          chan struct{} // closed when the reader goroutine has exited

	dropped   atomic.Uint64
	oversized atomic.Uint64
	banners   atomic.Uint64
	frames    atomic.Uint64
	fragments atomic.Uint64
	stream    atomic.Uint64
}

// Dial connects to a leva! controller's command port. The port is resolved
// and checked BEFORE any connection attempt; port 2323 yields
// ErrBootloaderPort.
func Dial(ctx context.Context, addr string, opts ...Option) (*Conn, error) {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("leva: dial %q: %w", addr, err)
	}
	port, err := net.LookupPort("tcp", portStr)
	if err != nil {
		return nil, fmt.Errorf("leva: dial %q: %w", addr, err)
	}
	if port == bootloaderPort {
		return nil, ErrBootloaderPort
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return NewConn(nc, opts...), nil
}

// NewConn wraps an established net.Conn and starts the reader goroutine.
// The Conn takes ownership of nc; Close closes it. NewConn performs no port
// check; use Dial for real machines.
func NewConn(nc net.Conn, opts ...Option) *Conn {
	cfg := config{
		idleGap: defaultIdleGap, firstLine: defaultFirstLine, reportBuf: defaultReportBuf,
		newTimer: newRealTimer,
	}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.reportBuf < 1 {
		cfg.reportBuf = 1
	}
	c := &Conn{
		nc:            nc,
		cfg:           cfg,
		taps:          map[int]func(string, []byte){},
		reports:       make(chan []byte, cfg.reportBuf),
		displayFrames: make(chan []byte, cfg.reportBuf),
		notices:       make(chan []byte, noticeBuf),
		done:          make(chan struct{}),
		banner:        make(chan struct{}),
		cmdSem:        make(chan struct{}, 1),
	}
	go c.readLoop()
	return c
}

// ID returns the last "$id:" banner line seen (without CR+LF), or "".
func (c *Conn) ID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id
}

// Err returns nil while the connection is healthy and after a local Close.
// After the reader terminates abnormally (peer disconnect, read error) it
// returns the cause.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Dropped returns the number of reports, display frames and notices
// discarded because their channel was full.
func (c *Conn) Dropped() uint64 { return c.dropped.Load() }

// Oversized returns the number of lines discarded for exceeding the
// maximum line length (1 MiB).
func (c *Conn) Oversized() uint64 { return c.oversized.Load() }

// Banners returns the number of "$id:" banner lines seen so far.
func (c *Conn) Banners() uint64 { return c.banners.Load() }

// Frames returns the number of "<…>" display frames seen so far.
func (c *Conn) Frames() uint64 { return c.frames.Load() }

// StreamLines returns the number of report records ("{") and display
// frames ("<") seen so far, also those no stream of this Conn asked for:
// a stream left on by another client shows only so.
func (c *Conn) StreamLines() uint64 { return c.stream.Load() }

// Fragments returns the number of report or frame pieces dropped because a
// stream switch cut them off (see split).
func (c *Conn) Fragments() uint64 { return c.fragments.Load() }

// WaitReady blocks until the machine is ready to take commands: it has sent
// two banners, or it has sent one and settle has elapsed since WaitReady
// first observed it. The real machine swallows commands sent shortly after
// connect, and its idle banner heartbeat (about 1/s) makes the second banner
// a reliable readiness signal. It returns ctx.Err() when ctx is done first,
// or the connection error if the connection dies.
func WaitReady(ctx context.Context, c *Conn, settle time.Duration) error {
	var (
		settleTimer Timer
		settled     <-chan time.Time // nil until the first banner was observed
	)
	defer func() {
		if settleTimer != nil {
			settleTimer.Stop()
		}
	}()
	done := c.done
	for {
		// The channel before the count: a banner counted after this
		// closes it.
		c.mu.Lock()
		banner := c.banner
		c.mu.Unlock()
		n := c.Banners()
		if n >= 2 {
			return nil
		}
		if n >= 1 && settled == nil {
			if settle <= 0 {
				return nil
			}
			settleTimer = c.cfg.newTimer(settle)
			settled = settleTimer.C()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-settled:
			return nil
		case <-banner:
		case <-done:
			// The reader has finished: the count is final.
			if c.Banners() >= 2 {
				return nil
			}
			if err := c.Err(); err != nil {
				return err
			}
			done = nil // closed by Close: ctx or the settle time end the wait
		}
	}
}

// Tap registers fn to observe all raw traffic. dir is "tx" or "rx". fn is
// called synchronously from the writing caller (tx) or the reader goroutine
// (rx), so it must be quick and must not call back into the Conn. p is only
// valid during the call. The returned func unregisters fn.
func (c *Conn) Tap(fn func(dir string, p []byte)) (remove func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextTap
	c.nextTap++
	c.taps[id] = fn
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.taps, id)
	}
}

func (c *Conn) fireTaps(dir string, p []byte) {
	c.mu.Lock()
	if len(c.taps) == 0 {
		c.mu.Unlock()
		return
	}
	fns := make([]func(string, []byte), 0, len(c.taps))
	for _, fn := range c.taps {
		fns = append(fns, fn)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn(dir, p)
	}
}

// tapReader reports raw received bytes to the taps.
type tapReader struct{ c *Conn }

func (t tapReader) Read(p []byte) (int, error) {
	n, err := t.c.nc.Read(p)
	if n > 0 {
		t.c.fireTaps("rx", p[:n])
	}
	return n, err
}

// send writes line + CR+LF. It honours ctx by interrupting a blocked write
// via the write deadline.
func (c *Conn) send(ctx context.Context, line string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	closed, err := c.closed, c.err
	c.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	fired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(fired)
		_ = c.nc.SetWriteDeadline(time.Now())
	})
	buf := []byte(line + "\r\n")
	// Tap before writing so a tap sees the tx before the reply's first
	// byte; a failed write is still tapped.
	c.fireTaps("tx", buf)
	_, werr := c.nc.Write(buf)
	if !stop() {
		// The cancel hook has started; stop() does not wait for it. Wait
		// until it has finished before clearing, otherwise it could set
		// its past deadline after our clear and wedge every later write.
		<-fired
		_ = c.nc.SetWriteDeadline(time.Time{})
		// A ctx error beats the resulting timeout.
		if werr != nil && ctx.Err() != nil {
			werr = ctx.Err()
		}
	}
	if werr != nil {
		return fmt.Errorf("leva: write: %w", werr)
	}
	return nil
}

// Command sends cmd and returns the command-output lines (CR+LF stripped;
// no reports, no banners). Collection is two-phase: first Command waits up to
// the first-line timeout (2 s) for the first
// output line; once one has arrived it collects further lines until no new
// line has arrived for the idle gap. If no line arrives within the first-line
// timeout, Command returns an empty slice and a nil error, so a command that
// produces no output costs the full first-line timeout. Reports and banners that interleave are routed to their own
// consumers and do not extend the gap. Command calls are serialised. Lines
// arriving while no Command is in flight are discarded. If the connection
// dies mid-command, the lines collected so far are returned together with
// the error.
//
// If a Command is aborted by its context after the command was written, the
// machine's reply may still arrive. The next Command therefore first waits
// until no command output came for the aborted command's idle gap (at
// least the configured one), discarding whatever arrives, before sending.
// So a dump given up halfway, read with DumpIdleGap, is waited out with
// DumpIdleGap: a command sent into a running dump restarted the
// controller once. The stream controls (StartReports, StartDisplay,
// StopReports) wait for the same drain. Residual risk: a reply that pauses
// for longer than that gap can still leak into a later Command's result,
// or take the next command in; that is inherent to idle-gap collection.
// WaitQuiet waits for silence on purpose, for example after a dump that
// came back damaged.
func (c *Conn) Command(ctx context.Context, cmd string) ([]string, error) {
	return c.CommandOpts(ctx, cmd, c.cfg.firstLine, c.cfg.idleGap)
}

// CommandOpts is Command with per-call timings: firstLine bounds the wait for
// the first output line and idleGap ends collection after that. Use it for
// replies that pause mid-stream (long settings dumps). If it is aborted
// after sending, the next command's drain waits for idleGap of silence
// (or the configured idle gap, if that is longer).
func (c *Conn) CommandOpts(ctx context.Context, cmd string, firstLine, idleGap time.Duration) ([]string, error) {
	if err := c.lock(ctx); err != nil {
		return nil, err
	}
	defer c.unlock()

	notify, take := c.startCollect()
	// fail maps a waitIdle outcome to Command's result.
	fail := func(err error) ([]string, error) {
		lines := take()
		if err == errConnDone {
			return lines, c.connErr()
		}
		return nil, err
	}

	if err := c.drain(ctx, notify); err != nil {
		return fail(err)
	}
	if err := c.send(ctx, cmd); err != nil {
		take()
		c.owe(idleGap) // the write may have been partially delivered
		return nil, err
	}
	if err := c.waitIdle(ctx, notify, firstLine, idleGap); err != nil {
		if err != errConnDone {
			c.owe(idleGap) // command sent, reply still pending
		}
		return fail(err)
	}
	return take(), nil
}

// WaitQuiet waits until no command output has come for gap, and discards
// what came meanwhile; a drain still owed by an aborted command (see
// Command) is waited out with the longer of the two gaps. Reports, frames,
// banners and notices go on as usual and do not count. Use it before a
// command that must not go into a reply that may still run, such as the
// second try after a dump came back damaged. It returns ctx's error, or
// the connection's if it ends; the drain then stays owed.
func (c *Conn) WaitQuiet(ctx context.Context, gap time.Duration) error {
	if err := c.lock(ctx); err != nil {
		return err
	}
	defer c.unlock()
	notify, take := c.startCollect()
	defer take()
	if c.quiet {
		gap = max(gap, c.quietGap)
	}
	if err := c.waitIdle(ctx, notify, gap, gap); err != nil {
		if err == errConnDone {
			return c.connErr()
		}
		return err
	}
	c.quiet, c.quietGap = false, 0
	return nil
}

// lock takes the command lock, or gives up with ctx.
func (c *Conn) lock(ctx context.Context) error {
	select {
	case c.cmdSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Conn) unlock() { <-c.cmdSem }

// startCollect makes the caller the collector of command output. take
// ends that and returns the lines. Call with the command lock held.
func (c *Conn) startCollect() (notify chan struct{}, take func() []string) {
	notify = make(chan struct{}, 1)
	c.mu.Lock()
	c.collect, c.lines, c.notify = true, nil, notify
	c.mu.Unlock()
	return notify, func() []string {
		c.mu.Lock()
		defer c.mu.Unlock()
		l := c.lines
		c.collect, c.lines, c.notify = false, nil, nil
		return l
	}
}

// owe notes that a reply may still be running: the next command first
// drains for gap (at least the configured idle gap). Call with the command
// lock held.
func (c *Conn) owe(gap time.Duration) {
	c.quiet = true
	c.quietGap = max(c.quietGap, c.cfg.idleGap, gap)
}

// drain waits out an owed drain (see owe): until no command output came
// for its gap. It discards those lines. Call with the command lock held
// and the caller collecting (startCollect).
func (c *Conn) drain(ctx context.Context, notify chan struct{}) error {
	if !c.quiet {
		return nil
	}
	if err := c.waitIdle(ctx, notify, c.quietGap, c.quietGap); err != nil {
		return err
	}
	c.quiet, c.quietGap = false, 0
	c.mu.Lock()
	c.lines = nil
	// Drop tokens for the discarded lines so the caller's wait only reacts
	// to output of its own command. Under mu, so no new token is lost.
	select {
	case <-notify:
	default:
	}
	c.mu.Unlock()
	return nil
}

// control sends a stream control line: under the command lock, after an
// owed drain, so it never goes into a reply that may still run. It gives
// up with ctx, sending nothing.
func (c *Conn) control(ctx context.Context, line string, before, failed func()) error {
	if err := c.lock(ctx); err != nil {
		return err
	}
	defer c.unlock()
	if c.quiet {
		notify, take := c.startCollect()
		err := c.drain(ctx, notify)
		take()
		if err == errConnDone {
			return c.connErr()
		}
		if err != nil {
			return err
		}
	}
	before()
	if err := c.send(ctx, line); err != nil {
		failed()
		return err
	}
	return nil
}

// connErr is the error of an operation that found the reader finished.
func (c *Conn) connErr() error {
	if e := c.Err(); e != nil {
		return e
	}
	return ErrClosed
}

var errConnDone = errors.New("leva: reader finished")

type realTimer struct{ t *time.Timer }

func newRealTimer(d time.Duration) Timer { return realTimer{time.NewTimer(d)} }

func (r realTimer) C() <-chan time.Time { return r.t.C }

func (r realTimer) Reset(d time.Duration) { r.t.Reset(d) }

func (r realTimer) Stop() { r.t.Stop() }

// waitIdle blocks until no notification arrived for one idle gap (nil), ctx
// is done (ctx.Err()) or the reader exited (errConnDone). The wait for the
// first notification is bounded by first instead of gap.
func (c *Conn) waitIdle(ctx context.Context, notify <-chan struct{}, first, gap time.Duration) error {
	timer := c.cfg.newTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-notify:
			timer.Reset(gap)
		case <-timer.C():
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return errConnDone
		}
	}
}

// StartReports sends MCr and returns the reports channel. It carries raw
// report lines (starting "{", CR+LF stripped) and is closed when the
// connection ends; check Err for the cause. The channel is buffered
// (WithReportBuffer). If the consumer falls behind and the buffer is full,
// the newest report is dropped and counted (Dropped); the reader never
// blocks on the consumer. Calling StartReports again returns the same
// channel. Like every stream control it waits for a command in flight
// and for an owed drain (see Command) before it sends.
func (c *Conn) StartReports(ctx context.Context) (<-chan []byte, error) {
	err := c.control(ctx, "MCr", func() {
		c.mu.Lock()
		c.reporting, c.display = true, false
		c.mu.Unlock()
	}, func() {
		c.mu.Lock()
		c.reporting = false
		c.mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	return c.reports, nil
}

// StartDisplay sends "MC@": the machine then mirrors its LCD as one
// "<BKL…>" frame line every 100 ms until "MC " (StopReports) or "MCr"
// (StartReports). The two streams are mutually exclusive: MC@ replaces the
// report stream and MCr replaces the display. Frames go to DisplayFrames
// until then; they never count as command replies, so Command keeps working
// while the display streams. Never send the display protocol's button codes
// ("MC" + raw byte).
func (c *Conn) StartDisplay(ctx context.Context) error {
	return c.control(ctx, "MC@", func() {
		c.mu.Lock()
		c.display = true
		c.mu.Unlock()
	}, func() {
		c.mu.Lock()
		c.display = false
		c.mu.Unlock()
	})
}

// DisplayFrames returns the channel of raw display frames ("<…>", CR+LF
// stripped; see ParseFrame). It is fed between StartDisplay and the next
// StartReports or StopReports, buffered like the reports channel (a full
// buffer drops and counts in Dropped), and closed when the connection ends.
func (c *Conn) DisplayFrames() <-chan []byte { return c.displayFrames }

// Notices returns the channel of unsolicited bracketed lines such as
// "[READY]" (CR+LF stripped). It is fed in every mode, never counts as a
// command reply, and is closed when the connection ends.
func (c *Conn) Notices() <-chan []byte { return c.notices }

// StopReports sends "MC " (MC + space), which resets the machine's state and
// stops the report stream (and the display stream, see StartDisplay).
// Reports and frames still in flight afterwards are discarded. If it gives
// up while it waits for the command lock or a drain, it sends nothing and
// the streams stay as they were.
func (c *Conn) StopReports(ctx context.Context) error {
	return c.control(ctx, "MC ", func() {
		c.mu.Lock()
		c.reporting, c.display = false, false
		c.mu.Unlock()
	}, func() {})
}

// Close closes the connection, waits for the reader goroutine to exit and
// closes the reports channel. It is idempotent and safe after a peer
// disconnect. Err is nil after a local Close.
func (c *Conn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	err := c.nc.Close()
	<-c.done
	if err != nil && errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// readLoop is the only reader of nc and the only closer of c.reports,
// c.displayFrames and c.notices.
func (c *Conn) readLoop() {
	defer close(c.done)
	defer close(c.reports)
	defer close(c.displayFrames)
	defer close(c.notices)

	br := bufio.NewReaderSize(tapReader{c}, 4096)
	var acc []byte
	oversize := false
	for {
		frag, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull || err == nil {
			if !oversize {
				if len(acc)+len(frag) > maxLine {
					oversize, acc = true, nil
				} else {
					acc = append(acc, frag...)
				}
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if oversize {
				c.oversized.Add(1)
			} else {
				c.dispatch(acc)
			}
			acc, oversize = acc[:0], false
			continue
		}
		// Read error or EOF. A trailing partial line (no LF) is discarded.
		c.mu.Lock()
		if !c.closed {
			c.err = fmt.Errorf("leva: connection lost: %w", err)
		}
		c.mu.Unlock()
		return
	}
}

// dispatch strips the trailing LF and CR from raw and routes the line.
// raw is reused by the caller, so anything retained is copied.
func (c *Conn) dispatch(raw []byte) {
	line := bytes.TrimSuffix(raw, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	c.split(line)
}

// split routes the pieces of line (see SplitLine) and counts the fragments.
func (c *Conn) split(line []byte) {
	for _, p := range SplitLine(line) {
		if p.Fragment {
			c.fragments.Add(1)
			continue
		}
		c.route(p.Data)
	}
}

// nextRecord returns the index after 0 where a report ("{ " and a pump
// marker), a display frame ("<", backlight 0/1, two digits) or a banner
// starts, or -1.
func nextRecord(line []byte) int {
	for i := 1; i < len(line); i++ {
		r := line[i:]
		switch {
		case len(r) >= 3 && r[0] == '{' && r[1] == ' ' && (r[2] == '-' || r[2] == '*' || r[2] == '?'):
			return i
		case len(r) >= 4 && r[0] == '<' && (r[1] == '0' || r[1] == '1') && isDigit(r[2]) && isDigit(r[3]):
			return i
		case bytes.HasPrefix(r, []byte("$id:")):
			return i
		}
	}
	return -1
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// route delivers one complete line by its shape.
func (c *Conn) route(line []byte) {
	switch {
	case bytes.HasPrefix(line, []byte("{")):
		c.stream.Add(1)
		c.mu.Lock()
		deliver := c.reporting
		c.mu.Unlock()
		if !deliver {
			return
		}
		select {
		case c.reports <- bytes.Clone(line):
		default:
			c.dropped.Add(1)
		}
	case bytes.HasPrefix(line, []byte("$id:")):
		c.mu.Lock()
		c.id = string(line)
		c.banners.Add(1)
		close(c.banner) // wakes WaitReady
		c.banner = make(chan struct{})
		c.mu.Unlock()
	case bytes.HasPrefix(line, []byte("<")):
		c.frames.Add(1)
		c.stream.Add(1)
		c.mu.Lock()
		deliver := c.display
		c.mu.Unlock()
		if !deliver {
			return
		}
		select {
		case c.displayFrames <- bytes.Clone(line):
		default:
			c.dropped.Add(1)
		}
	case bytes.HasPrefix(line, []byte("[")):
		select {
		case c.notices <- bytes.Clone(line):
		default:
			c.dropped.Add(1)
		}
	default:
		c.mu.Lock()
		if c.collect {
			c.lines = append(c.lines, string(line))
			select {
			case c.notify <- struct{}{}:
			default:
			}
		}
		c.mu.Unlock()
	}
}
