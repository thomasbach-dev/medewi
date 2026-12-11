// Package sim implements a fake leva! controller speaking the same plain-text
// TCP protocol as the real firmware, so other components can be developed and
// tested without a machine.
//
// Like the real module, all output is shared "UART" traffic: canned responses
// to any client's command are fanned out to every connected client. The
// banner is a connect greeting and goes only to the new client, unless
// a stream (reports or the display mirror) is on: then, like the real
// machine, the new client gets only the stream. While the bootloader runs
// (or the firmware starts), a new client gets no banner either.
package sim

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/xmodem"
)

const (
	defaultAddr        = "127.0.0.1:0"
	defaultMaxClients  = 4
	defaultIdleTimeout = 5 * time.Minute
	defaultBanner      = "$id: leva!"
	maxLineBytes       = 4096
	outQueueLen        = 256
	writeTimeout       = 5 * time.Second
)

// Config configures a Server. Zero values select the documented defaults.
type Config struct {
	// Addr is the listen address (default 127.0.0.1:0).
	Addr string
	// TripwireAddr, if non-empty, is a second listener that only counts and
	// closes connections; it catches tooling dialling a bootloader-like port.
	TripwireAddr string
	// BootloaderAddr, if non-empty, is a listener that behaves like the
	// machine's bootloader port: the first data on a connection resets the
	// simulated controller into its bootloader. Off by default.
	// IdleTimeout applies to its connections too; when it closes a
	// programming connection, the firmware starts.
	BootloaderAddr string
	// MaxClients is the maximum number of simultaneous clients (default 4).
	MaxClients int
	// IdleTimeout closes a connection that sends nothing for this long
	// (default 5 minutes).
	IdleTimeout time.Duration
	// Speed is the stream replay speed factor (default 1.0): inter-event
	// delays from the recorded T values are divided by it.
	Speed float64
	// Banner is sent, CRLF-terminated, to each new client (default "$id: leva!").
	Banner string
	// Responses maps a received command line to the lines sent in reply to
	// all clients. The sim appends CRLF to each. Must not be mutated after New.
	// MCr, MC@, MC<space> and MCR are handled by the sim itself; entries
	// for them are never sent.
	Responses map[string][]string
	// Stream is the recorded traffic for replay, on one timeline (T deltas /
	// Speed). TX events are skipped. RX traffic is report-stream traffic
	// (reports, notices, banners) and LCD frames; a stream switch glues
	// records, also inside a TCP read. An RX event without frame bytes is
	// one report item, written verbatim (fixtures carry their own CRLF), so
	// frameless fixtures replay byte-for-byte. An event with frame bytes (a
	// frame record in it, or the rest of a frame cut by the event before)
	// is routed by record, CRLF lines split as leva.SplitLine does and
	// reassembled across events: its report-stream records become report
	// items, whole frames update the LCD, frame fragments are dropped; an
	// intact frame is never part of a report item.
	//
	// MCr queues the report items to all clients; frames are skipped but
	// keep their time slot. The sim holds the current LCD like the machine:
	// the latest whole recorded frame the timeline has passed, updated in
	// every mode; before the first, the stream's first whole frame. MC@
	// mirrors it, at once and then every 100 ms / Speed (at least 1 ms),
	// and skips the report items; recorded frames are never emitted
	// themselves, and cut frame pieces never become the LCD. The last of
	// MCr and MC@ sent wins, like on the machine; switching between them
	// keeps the timeline. MC<space> stops both. MCR resends the current LCD
	// in display mode and the last report item otherwise. With no RX events
	// (or no whole frames, or no reports), MCr/MC@ set the flag but emit
	// nothing, and MCR sends nothing.
	Stream []fixture.Event
	// BannerInterval, if positive, makes the sim repeat Banner to all clients
	// at this interval while no stream is on, like the real machine's idle
	// heartbeat. It pauses while MCr reporting or the MC@ display mirror is
	// on and resumes after MC<space>. Zero (default): the banner is sent
	// once, on connect.
	BannerInterval time.Duration
	// Switch maps a received command line to a replacement for Stream, so
	// tests can model commands that change what the machine reports (eco,
	// wake). If reporting is on, the current replay stops and the new stream
	// starts from its beginning; otherwise it is used at the next MCr. The
	// current LCD becomes the new stream's first whole frame. A key
	// that is also in Responses gets both. Must not be mutated after New.
	Switch map[string][]fixture.Event
	// Once replays the stream a single time instead of looping. After the
	// last event the replayer exits; reporting stays on (MCR still resends)
	// and the display mirror keeps showing the last frame. A later MCr or
	// MC@ starts the replay again from t=0, with the first frame on the LCD.
	Once bool
	// XmodemFault, if set, is the fault hook of the bootloader's XMODEM
	// receiver (see xmodem.Receiver.Fault), for tests of a sender's retries.
	// It runs with the server's lock held, so it must not call methods of
	// the Server. It may block to hold the transfer at a block: the whole
	// server stands still until it returns.
	XmodemFault func(block, try int) xmodem.Fault
	// MCmImage, if set, changes the image that MCm answers with after an
	// image was written: the reply is made from what it returns for a copy
	// of the stored image. For tests of a read-back that differs.
	// Server.Image is not affected. Like XmodemFault, it runs with the
	// server's lock held, so it must not call methods of the Server.
	MCmImage func(img []byte) []byte
	// MCuLines, if set, makes the MCu reply from the stored image: the
	// reply is what it returns for a copy of the image, whether or not an
	// image was written. Without it, MCu answers from Responses. For tests
	// of a settings read-back. Like XmodemFault, it runs with the server's
	// lock held, so it must not call methods of the Server.
	MCuLines func(img []byte) []string
	// CutReply, if set, is asked for every reply to a command (cmd as
	// received). A non-nil rest cuts the reply after its first at lines:
	// they go out at once, the others once rest is closed, like a dump
	// that pauses longer than a client's idle gap. A command that arrives
	// meanwhile is counted (IntoCut): on the machine, a command sent into
	// a running dump restarted the controller once. Like XmodemFault, it
	// runs with the server's lock held, so it must not call methods of
	// the Server.
	CutReply func(cmd string) (at int, rest <-chan struct{})
}

// Server is a fake leva! controller.
type Server struct {
	cfg Config

	mu               sync.Mutex
	ln, trip, bootLn net.Listener
	clients          map[*client]struct{}
	started          bool
	stopped          bool

	// The shared serial line: line says who runs (firmware or
	// bootloader), boot is the bootloader's state. bootShown says the
	// menu's first output has gone out since the last reset into the
	// bootloader. seqStop is non-nil exactly while a timed sequence (the
	// menu, the exit, the firmware start, the prompt and its C requests,
	// BAD FORMAT) runs; closing it (under mu) tells it to exit. forbidden
	// counts forbidden menu keys. recv and hex take the transfer that e
	// starts.
	line      lineState
	boot      bootState
	bootShown bool
	seqStop   chan struct{}
	forbidden int
	bootConns int // connections the bootloader port accepted
	recv      *xmodem.Receiver
	hex       *hexStream

	// Global reporting state, like the real machine's single UART toggle.
	// reporting means a stream is on; display says which one (MC@ frames,
	// not MCr reports). stopReplay is non-nil exactly while a replayer
	// goroutine owns the stream; closing it (under mu) tells that replayer
	// to exit. stopMirror is the same for the display mirror goroutine,
	// which runs exactly while display is on.
	reporting  bool
	display    bool
	stopReplay chan struct{}
	stopMirror chan struct{}
	lastItem   []byte          // last report item emitted, for MCR
	stream     []fixture.Event // current replay source; Switch replaces it
	lcd        []byte          // current LCD: a whole frame plus CRLF, or nil
	// clk paces the replayer and the display mirror (tests substitute it
	// before Start); clockUsers counts their running goroutines, so a test
	// can tell when all of them wait on clk.
	clk        clock
	clockUsers atomic.Int32
	// beforeInput, if set (tests, before Start), runs in a client's reader
	// after each read, before the bytes are handled.
	beforeInput func(c *client, p []byte)

	received []string // every command line from any client, in order

	// cutPending counts cut replies whose rest is not sent yet; intoCut
	// counts the commands that arrived while one was (Config.CutReply).
	cutPending, intoCut int

	// image is the EEPROM image; MCm answers from it once imageWritten.
	image        []byte
	imageWritten bool

	quit chan struct{} // closed by Stop; ends the heartbeat goroutine

	wg   sync.WaitGroup
	hits atomic.Int64
}

// New returns a Server for cfg with defaults applied.
func New(cfg Config) *Server {
	if cfg.Addr == "" {
		cfg.Addr = defaultAddr
	}
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = defaultMaxClients
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.Speed <= 0 {
		cfg.Speed = 1.0
	}
	if cfg.Banner == "" {
		cfg.Banner = defaultBanner
	}
	return &Server{
		cfg: cfg, clients: make(map[*client]struct{}), quit: make(chan struct{}),
		stream: cfg.Stream, lcd: firstFrame(cfg.Stream), clk: realClock{},
		image: initialImage(cfg.Responses["MCm"]),
	}
}

// Clients returns how many clients are connected. A client counts until
// the sim has handled everything it read from it.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// Received returns a copy of every command line received from any client so
// far, CR+LF stripped, in arrival order.
func (s *Server) Received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.received...)
}

// Start opens the listeners and begins serving. It may be called once.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return errors.New("sim: already started")
	}
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("sim: listen: %w", err)
	}
	var trip, bootLn net.Listener
	if s.cfg.TripwireAddr != "" {
		trip, err = net.Listen("tcp", s.cfg.TripwireAddr)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("sim: tripwire listen: %w", err)
		}
	}
	if s.cfg.BootloaderAddr != "" {
		bootLn, err = net.Listen("tcp", s.cfg.BootloaderAddr)
		if err != nil {
			_ = ln.Close()
			if trip != nil {
				_ = trip.Close()
			}
			return fmt.Errorf("sim: bootloader listen: %w", err)
		}
	}
	s.started, s.ln, s.trip, s.bootLn = true, ln, trip, bootLn
	s.wg.Add(1)
	go s.acceptLoop(ln, false)
	if trip != nil {
		s.wg.Add(1)
		go s.tripwireLoop(trip)
	}
	if bootLn != nil {
		s.wg.Add(1)
		go s.acceptLoop(bootLn, true)
	}
	if s.cfg.BannerInterval > 0 {
		s.wg.Add(1)
		go s.heartbeat()
	}
	return nil
}

// heartbeat re-sends the banner to every client each BannerInterval unless
// a stream (reports or display) is on or the firmware does not run. The
// banner is one whole queue item, like any other output.
func (s *Server) heartbeat() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.BannerInterval)
	defer t.Stop()
	msg := []byte(s.cfg.Banner + "\r\n")
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			s.mu.Lock()
			if !s.reporting && !s.stopped && s.line == lineFirmware {
				s.fanOutLocked(msg)
			}
			s.mu.Unlock()
		}
	}
}

// Addr returns the main listener address, or nil before Start.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// TripwireAddr returns the tripwire listener address, or nil if none.
func (s *Server) TripwireAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trip == nil {
		return nil
	}
	return s.trip.Addr()
}

// TripwireHits returns how many connections the tripwire has seen.
func (s *Server) TripwireHits() int { return int(s.hits.Load()) }

// Stop closes the listeners and all clients and waits for every goroutine to
// exit. It is safe to call more than once.
func (s *Server) Stop() error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	close(s.quit)
	s.stopReplayLocked()
	s.stopMirrorLocked()
	s.endSeqLocked()
	var errs []error
	for _, l := range []net.Listener{s.ln, s.trip, s.bootLn} {
		if l != nil {
			if err := l.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for c := range s.clients {
		c.close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return errors.Join(errs...)
}

// acceptLoop serves the main port, or the bootloader port (boot): clients
// of both share the line, the client limit and the banner rules.
func (s *Server) acceptLoop(ln net.Listener, boot bool) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return // listener closed
		}
		s.mu.Lock()
		if boot {
			s.bootConns++
		}
		if s.stopped || len(s.clients) >= s.cfg.MaxClients {
			s.mu.Unlock()
			_ = conn.Close()
			continue
		}
		c := &client{
			conn: conn, out: make(chan []byte, outQueueLen), done: make(chan struct{}),
			writerDone: make(chan struct{}), boot: boot,
		}
		// The banner is firmware output: none while a stream is on (like
		// the real machine) or while the firmware does not run.
		if !s.reporting && s.line == lineFirmware {
			c.out <- []byte(s.cfg.Banner + "\r\n") // empty queue: cannot block
		}
		s.clients[c] = struct{}{}
		s.wg.Add(2)
		s.mu.Unlock()
		go s.writeLoop(c)
		go s.readLoop(c)
	}
}

func (s *Server) tripwireLoop(ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		n := s.hits.Add(1)
		fmt.Fprintf(os.Stderr, "sim: TRIPWIRE: connection #%d from %s on %s -- something dialled a bootloader-like port!\n",
			n, conn.RemoteAddr(), ln.Addr())
		_ = conn.Close()
	}
}

// readLoop reads raw bytes and hands each chunk to inputLocked. It alone
// removes c, once its connection has ended.
func (s *Server) readLoop(c *client) {
	defer s.wg.Done()
	defer s.remove(c)
	buf := make([]byte, maxLineBytes)
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout))
		n, err := c.conn.Read(buf)
		if n > 0 && s.beforeInput != nil {
			s.beforeInput(c, buf[:n])
		}
		if n > 0 {
			s.mu.Lock()
			ok := s.inputLocked(c, buf[:n])
			s.mu.Unlock()
			if !ok {
				return // over-long line
			}
		}
		if err != nil {
			return // EOF, idle timeout or closed
		}
	}
}

// inputLocked takes a chunk from c and routes it by the line's state. It
// returns false when c sent a line over maxLineBytes and must be closed.
// s.mu held.
func (s *Server) inputLocked(c *client, p []byte) bool {
	if _, ok := s.clients[c]; !ok || s.stopped {
		return true // closing anyway
	}
	if c.boot && !c.sent {
		// The first data on the bootloader port, whatever it is, resets
		// the controller into its bootloader and is dropped.
		// Guess: the first data is the first TCP chunk read; source:
		// esp-link source (the first received packet).
		// Guess: a second programming connection's first data resets the
		// controller again; source: esp-link source.
		c.sent, c.programming = true, true
		s.resetToBootLocked()
		return true
	}
	c.sent = true
	switch s.line {
	case lineBoot:
		s.bootInputLocked(p, c.conn.RemoteAddr())
		return true
	case lineStarting:
		// Guess: input is dropped while the firmware starts; source: none.
		return true
	}
	// Guess: after q, input on the bootloader connection reaches the
	// firmware (esp-link source).
	c.pending = append(c.pending, p...)
	for {
		i := bytes.IndexByte(c.pending, '\n')
		if i < 0 {
			break
		}
		if i+1 > maxLineBytes {
			return false
		}
		cmd := strings.TrimRight(string(c.pending[:i+1]), "\r\n")
		c.pending = c.pending[i+1:]
		s.commandLocked(cmd)
	}
	return len(c.pending) < maxLineBytes
}

// commandLocked is the firmware's handling of one command line. s.mu held.
func (s *Server) commandLocked(cmd string) {
	s.received = append(s.received, cmd)
	if s.cutPending > 0 {
		s.intoCut++
	}
	if events, ok := s.cfg.Switch[cmd]; ok {
		s.switchStreamLocked(events)
	}
	switch cmd {
	case "MCr":
		s.startReplayLocked(false)
		return
	case "MC@":
		s.startReplayLocked(true)
		return
	case "MC ":
		s.stopReportingLocked()
		return
	case "MCR":
		s.resendLastLocked()
		return
	}
	if cmd == "MCm" && s.imageWritten {
		img := s.image
		if s.cfg.MCmImage != nil {
			img = s.cfg.MCmImage(append([]byte(nil), img...))
		}
		s.replyLocked(cmd, mcmLines(img))
		return
	}
	if cmd == "MCu" && s.cfg.MCuLines != nil {
		s.replyLocked(cmd, s.cfg.MCuLines(append([]byte(nil), s.image...)))
		return
	}
	if resp, ok := s.cfg.Responses[cmd]; ok {
		s.replyLocked(cmd, resp)
	}
}

// replyLocked sends the reply to cmd, cut as Config.CutReply says. s.mu
// held.
func (s *Server) replyLocked(cmd string, lines []string) {
	var (
		at   int
		rest <-chan struct{}
	)
	if s.cfg.CutReply != nil {
		at, rest = s.cfg.CutReply(cmd)
	}
	if rest == nil || at < 0 || at >= len(lines) {
		s.broadcastLocked(lines)
		return
	}
	s.broadcastLocked(lines[:at])
	tail := append([]string(nil), lines[at:]...)
	s.cutPending++
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-rest:
		case <-s.quit:
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cutPending--
		if !s.stopped {
			s.broadcastLocked(tail)
		}
	}()
}

// CutPending returns how many cut replies still wait for their rest
// (Config.CutReply).
func (s *Server) CutPending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cutPending
}

// IntoCut returns how many commands arrived while a cut reply waited for
// its rest (Config.CutReply).
func (s *Server) IntoCut() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intoCut
}

// broadcastLocked queues one response, CRLF-joined, as a single queue item
// for every client, so a response is never cut off mid-way. It never
// blocks: a client whose queue is full (outQueueLen whole responses behind)
// is too slow and gets disconnected, so one stalled reader cannot hold up
// the others. s.mu held.
func (s *Server) broadcastLocked(lines []string) {
	if len(lines) == 0 {
		return
	}
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l)
		sb.WriteString("\r\n")
	}
	s.fanOutLocked([]byte(sb.String()))
}

// fanOutLocked queues msg (shared read-only) to every client. s.mu must be held.
func (s *Server) fanOutLocked(msg []byte) {
	for c := range s.clients {
		select {
		case c.out <- msg:
		default:
			c.close()
		}
	}
}

// writeLoop sends c's queue. A failed write ends it but leaves c to its
// reader: bytes c sent before it hung up still reach the firmware, as on
// the machine. A client that stops reading fills its queue and is closed
// by fanOutLocked.
func (s *Server) writeLoop(c *client) {
	defer s.wg.Done()
	defer close(c.writerDone)
	for {
		select {
		case <-c.done:
			return
		case b := <-c.out:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := c.conn.Write(b); err != nil {
				return
			}
		}
	}
}

func (s *Server) remove(c *client) {
	c.close()
	s.mu.Lock()
	delete(s.clients, c)
	if c.programming {
		c.programming = false
		s.programmerGoneLocked()
	}
	s.mu.Unlock()
}

type client struct {
	conn net.Conn
	out  chan []byte
	done chan struct{}
	once sync.Once
	// writerDone is closed when the client's writer has ended.
	writerDone chan struct{}

	// Under Server.mu: boot says the client came in on the bootloader
	// port, sent that it has sent data, programming that its first data
	// started the bootloader. pending is its half-typed command line.
	boot, sent, programming bool
	pending                 []byte
}

// close is idempotent and safe from any goroutine; out is never closed, so
// late sends cannot panic.
func (c *client) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

// minLoopPause keeps a stream whose events all share one timestamp from
// spinning when it wraps around.
const minLoopPause = time.Millisecond

// lcdFramePeriod is the machine's LCD mirror cadence; minFramePeriod is the
// floor at high Speed (the sim's timers pace no finer, and a faster
// mirror would only flood the client queues).
const (
	lcdFramePeriod = 100 * time.Millisecond
	minFramePeriod = time.Millisecond
)

// displayPeriod is the display mirror's period: 100 ms / Speed, at least
// 1 ms.
func (s *Server) displayPeriod() time.Duration {
	return max(time.Duration(float64(lcdFramePeriod)/s.cfg.Speed), minFramePeriod)
}

// startReplayLocked handles MCr (display false) and MC@ (display true):
// set the global flags and, if no replayer runs yet and there is something
// to replay, start exactly one. A running replayer keeps its timeline and
// only switches which events it emits. MC@ (re)starts the display mirror,
// which sends the current LCD at once; MCr stops it. s.mu held.
func (s *Server) startReplayLocked(display bool) {
	if s.stopped {
		return
	}
	s.reporting, s.display = true, display
	if s.stopReplay == nil {
		s.startReplayerLocked()
	}
	s.stopMirrorLocked()
	if display {
		s.startMirrorLocked()
	}
}

// startReplayerLocked starts a replayer on the current stream if it has RX
// events; a new timeline starts with the stream's first whole frame on the
// LCD. s.mu held; no replayer may be running.
func (s *Server) startReplayerLocked() {
	var events []fixture.Event
	var routes []route
	var rt router
	for _, ev := range s.stream {
		if ev.Dir == fixture.RX {
			events = append(events, ev)
			routes = append(routes, rt.feed(ev.Data))
		}
	}
	s.lcd = firstFrame(s.stream)
	if len(events) == 0 {
		return
	}
	stop := make(chan struct{})
	s.stopReplay = stop
	s.wg.Add(1)
	s.clockUsers.Add(1)
	go s.replay(events, routes, stop)
}

// route is what one RX event yields: the report-stream items queued in
// report mode, in order, and the whole frames it completes (the last one
// becomes the current LCD), each frame with CRLF.
type route struct {
	reports [][]byte
	frames  [][]byte
}

// lcd returns the frame the event leaves on the LCD, or nil.
func (r route) lcd() []byte {
	if len(r.frames) == 0 {
		return nil
	}
	return r.frames[len(r.frames)-1]
}

// router splits RX traffic, which may begin or end anywhere (a levacap
// event is a TCP read, a raw-log event a line), into what the report
// stream and the LCD get. It tracks the current unterminated line across
// events, and how much of it is handled (queued or dropped).
//
// An event without frame bytes (no frame record in it, nothing of a frame
// pending) is one verbatim report item, so frameless fixtures replay
// byte-for-byte. An event with frame bytes is routed by record: each
// CRLF line is split with leva.SplitLine (as leva.Conn does, also across
// events); report-stream records (reports, their fragments and
// continuations, notices, banners) are queued with the CRLF that ends
// their line, whole frames go to the LCD, frame fragments are dropped.
// A record cut off at the end of such an event is queued at once if it
// is report traffic (its rest arrives as the next event's item) and kept
// back if it is a frame. An intact frame is never part of a report item.
type router struct {
	line    []byte // the current line so far, without CRLF
	handled int    // bytes of line already queued or dropped
}

func isFrameRecord(p []byte) bool { return len(p) > 0 && p[0] == '<' }

// feed routes one event.
func (rt *router) feed(data []byte) route {
	start := len(rt.line)
	buf := append(append([]byte(nil), rt.line...), data...)
	if rt.handled == len(rt.line) && !framesFrom(buf, start) {
		rt.keepTail(buf, true)
		return route{reports: [][]byte{data}}
	}
	var out route
	from := rt.handled
	for {
		i := bytes.Index(buf, []byte("\r\n"))
		if i < 0 {
			break
		}
		rt.routeLine(&out, buf[:i], from, true)
		buf, from = buf[i+2:], 0
	}
	rt.handled = rt.routeLine(&out, buf, from, false)
	rt.line = append([]byte(nil), buf...)
	if len(rt.line) > maxLineBytes { // no line end in sight: drop it
		rt.line, rt.handled = nil, 0
	}
	return out
}

// keepTail keeps buf's unterminated rest as the current line, handled
// entirely (all queued) or not.
func (rt *router) keepTail(buf []byte, handled bool) {
	if i := bytes.LastIndex(buf, []byte("\r\n")); i >= 0 {
		buf = buf[i+2:]
	}
	rt.line = append([]byte(nil), buf...)
	rt.handled = 0
	if handled {
		rt.handled = len(rt.line)
	}
	if len(rt.line) > maxLineBytes {
		rt.line, rt.handled = nil, 0
	}
}

// framesFrom reports whether a frame record in buf's lines ends after
// offset start (in the new event's bytes).
func framesFrom(buf []byte, start int) bool {
	off := 0
	for len(buf) > 0 {
		line, n := buf, len(buf)
		if i := bytes.Index(buf, []byte("\r\n")); i >= 0 {
			line, n = buf[:i], i+2
		}
		end := off
		for _, p := range leva.SplitLine(line) {
			end += len(p.Data)
			if isFrameRecord(p.Data) && end > start {
				return true
			}
		}
		buf, off = buf[n:], off+n
	}
	return false
}

// routeLine routes the records of line from offset from on (what is before
// it is handled already) and returns how much of line is handled after.
// terminated says the line ended in CRLF; otherwise its last record may
// continue in the next event.
func (rt *router) routeLine(out *route, line []byte, from int, terminated bool) int {
	pieces := leva.SplitLine(line)
	off := 0
	for i, p := range pieces {
		end := off + len(p.Data)
		last := i == len(pieces)-1
		// A report queued before without its line end still gets the CRLF.
		crlfDue := last && terminated && end == from && !isFrameRecord(p.Data)
		switch {
		case end <= from && !crlfDue:
			// handled before
		case isFrameRecord(p.Data):
			if last && !terminated {
				return off // a frame that may still complete
			}
			if _, err := leva.ParseFrame(p.Data); err == nil && !p.Fragment {
				out.frames = append(out.frames, append(append(make([]byte, 0, len(p.Data)+2), p.Data...), '\r', '\n'))
			}
		default:
			item := append([]byte(nil), line[max(off, from):end]...)
			if last && terminated {
				item = append(item, '\r', '\n')
			}
			if len(item) > 0 {
				out.reports = append(out.reports, item)
			}
		}
		off = end
	}
	return off
}

// firstFrame returns the first whole frame in events' RX traffic as an LCD
// item, or nil if there is none.
func firstFrame(events []fixture.Event) []byte {
	var rt router
	for _, ev := range events {
		if ev.Dir != fixture.RX {
			continue
		}
		if r := rt.feed(ev.Data); len(r.frames) > 0 {
			return r.frames[0]
		}
	}
	return nil
}

// startMirrorLocked sends the current LCD to all clients and starts the
// display mirror goroutine. s.mu held; no mirror may be running.
func (s *Server) startMirrorLocked() {
	if s.lcd != nil {
		s.fanOutLocked(s.lcd)
	}
	stop := make(chan struct{})
	s.stopMirror = stop
	s.wg.Add(1)
	s.clockUsers.Add(1)
	go s.mirror(s.clk.Now(), s.displayPeriod(), stop)
}

// stopMirrorLocked signals the display mirror, if any, to exit. s.mu held.
func (s *Server) stopMirrorLocked() {
	if s.stopMirror != nil {
		close(s.stopMirror)
		s.stopMirror = nil
	}
}

// mirror sends the current LCD to all clients at start + k periods
// (k = 1, 2, …) until stop closes. Like a ticker it keeps the cadence: a
// late tick sends once and the ticks it overran are dropped, never caught
// up with a burst. With no LCD (a stream without whole frames) it sends
// nothing.
func (s *Server) mirror(start time.Time, period time.Duration, stop chan struct{}) {
	defer s.wg.Done()
	defer s.clockUsers.Add(-1)
	for k := 1; ; {
		if !s.sleep(start.Add(time.Duration(k)*period).Sub(s.clk.Now()), stop) {
			return
		}
		s.mu.Lock()
		if s.stopMirror != stop {
			s.mu.Unlock()
			return
		}
		if s.lcd != nil {
			s.fanOutLocked(s.lcd)
		}
		s.mu.Unlock()
		k = int(s.clk.Now().Sub(start)/period) + 1
	}
}

// switchStreamLocked handles a Switch command: replace the stream, put its
// first whole frame on the LCD and, while reporting, restart replay on it.
// s.mu held.
func (s *Server) switchStreamLocked(events []fixture.Event) {
	s.stream = events
	s.lcd = firstFrame(events)
	if !s.reporting || s.stopped {
		return
	}
	s.stopReplayLocked()
	s.startReplayerLocked()
}

// stopReportingLocked handles MC<space>: clear the flags and stop the
// replayer and the display mirror, for every client regardless of who
// started them. s.mu held.
func (s *Server) stopReportingLocked() {
	s.reporting, s.display = false, false
	s.stopReplayLocked()
	s.stopMirrorLocked()
}

// stopReplayLocked signals the current replayer, if any, to exit. s.mu held.
func (s *Server) stopReplayLocked() {
	if s.stopReplay != nil {
		close(s.stopReplay)
		s.stopReplay = nil
	}
}

// resendLastLocked handles MCR: resend the current LCD in display mode,
// the last replayed report item in report mode, nothing when no stream is
// on. s.mu held.
func (s *Server) resendLastLocked() {
	item := s.lastItem
	if s.display {
		item = s.lcd
	}
	if s.reporting && item != nil {
		s.fanOutLocked(item)
	}
}

// emit handles one replayed event unless stop was signalled: the frames
// it completes replace the current LCD, in every mode; its report-stream
// items are queued to all clients in report mode and skipped in display
// mode. Either way the event used up its time slot.
func (s *Server) emit(r route, stop chan struct{}) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopReplay != stop { // stopped (or superseded) since we last looked
		return false
	}
	if lcd := r.lcd(); lcd != nil {
		s.lcd = lcd
	}
	if s.display {
		return true
	}
	for _, item := range r.reports {
		s.lastItem = item
		s.fanOutLocked(item)
	}
	return true
}

// replay walks events paced by their T deltas / Speed, looping until stop
// is closed (or, with Once, until the last event); see emit.
func (s *Server) replay(events []fixture.Event, routes []route, stop chan struct{}) {
	defer s.wg.Done()
	defer s.clockUsers.Add(-1)
	prev := events[0].T
	for {
		for i, ev := range events {
			if !s.sleep(time.Duration(float64(ev.T-prev)*float64(time.Millisecond)/s.cfg.Speed), stop) {
				return
			}
			prev = ev.T
			if !s.emit(routes[i], stop) {
				return
			}
		}
		if s.cfg.Once {
			s.finishReplay(stop)
			return
		}
		if !s.sleep(minLoopPause, stop) {
			return
		}
		prev = events[0].T
	}
}

// finishReplay releases the stream after a Once replay so a later MCr or
// Switch can start a new replayer. Reporting stays on.
func (s *Server) finishReplay(stop chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopReplay == stop {
		s.stopReplay = nil
	}
}

// sleep waits d (if positive) on the server's clock or until stop closes;
// false means stopped.
func (s *Server) sleep(d time.Duration, stop chan struct{}) bool {
	if d <= 0 {
		select {
		case <-stop:
			return false
		default:
			return true
		}
	}
	c, cancel := s.clk.NewTimer(d)
	select {
	case <-stop:
		cancel()
		return false
	case <-c:
		return true
	}
}

// clock is the time source of the replayer and the display mirror. The
// real one is the wall clock; tests substitute one they advance by hand,
// so pacing can be asserted exactly.
type clock interface {
	Now() time.Time
	// NewTimer returns a channel that receives once d has passed, and a
	// cancel func that releases the timer.
	NewTimer(d time.Duration) (<-chan time.Time, func())
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}
