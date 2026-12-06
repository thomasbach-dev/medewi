package sim

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/xmodem"
)

// The simulated serial line: who takes the input and makes the output.
type lineState int

const (
	lineFirmware lineState = iota // the firmware runs (the default)
	lineBoot                      // the bootloader runs
	lineStarting                  // the firmware is starting: input dropped, nothing sent
)

// The bootloader's states while the line is lineBoot.
type bootState int

const (
	bootMenu      bootState = iota // shows its menu, takes the menu keys
	bootWaiting                    // waits for an XMODEM transfer
	bootReceiving                  // receives an XMODEM transfer
	bootDone                       // silent, ignores all input
)

// The bootloader's texts, as seen on the machine: the menu and the prompt
// on 2026-11-30, Exit, Reset AVR, BAD FORMAT and the greeting on
// 2026-12-01.
const (
	bootMenuText  = "(q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal"
	bootFirstOut  = "\r\nConnected to AVR\r\n" + "\r\n" + bootMenuText + "\r\n"
	bootRepeatOut = "\r\n" + bootMenuText + "\r\n"
	bootExitOut   = "\r\nExit\r\n"
	bootResetOut  = "\r\nReset AVR\r\n"
	greetingFirst = "PID #1\r\n"
	bootPromptOut = "\r\nWaiting for XMODEM...\r\n"
)

// bootBadFormatOut is the end of a transfer without an end record: 49 CAN
// bytes, then the text with no line end after it.
var bootBadFormatOut = strings.Repeat(string(xmodem.CAN), 49) + "\r\nBAD FORMAT"

// The bootloader's delays, as seen on the machine; all divided by Speed.
const (
	bootMenuDelay    = 250 * time.Millisecond // from the reset to the first output
	bootMenuPeriod   = time.Second            // between menu repeats
	bootExitDelay    = 5 * time.Millisecond   // from q to Exit
	firmwareStartDur = 400 * time.Millisecond // from Exit (or the close) to the greeting
	bootPromptDelay  = 12 * time.Millisecond  // from e to the prompt
	bootFirstCDelay  = 500 * time.Millisecond // from the prompt to the first C
	bootCPeriod      = time.Second            // between C requests
	badFormatDelay   = 57 * time.Millisecond  // from EOT to BAD FORMAT
)

// minBootDelay is the floor of the bootloader's delays at high Speed, like
// minFramePeriod of the display mirror: a sequence must not spin.
const minBootDelay = time.Millisecond

// BootloaderAddr returns the bootloader listener address, or nil if none.
func (s *Server) BootloaderAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bootLn == nil {
		return nil
	}
	return s.bootLn.Addr()
}

// BootloaderForbidden returns how many forbidden menu keys the bootloader
// has seen, from either port.
func (s *Server) BootloaderForbidden() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forbidden
}

// BootloaderConns returns how many connections the bootloader port has
// accepted, also those it closed at once (too many clients) and those
// that sent nothing.
func (s *Server) BootloaderConns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bootConns
}

// bootDelay is d divided by Speed, at least minBootDelay.
func (s *Server) bootDelay(d time.Duration) time.Duration {
	return max(time.Duration(float64(d)/s.cfg.Speed), minBootDelay)
}

// resetLocked resets the controller: streams off, half-typed input lost,
// the line in state to. s.mu held.
func (s *Server) resetLocked(to lineState) {
	s.stopReplayLocked()
	s.stopMirrorLocked()
	s.reporting, s.display = false, false
	for c := range s.clients {
		c.pending = nil
	}
	s.line = to
}

// resetToBootLocked resets the controller into its bootloader menu. Input
// is dropped until the menu's first output has gone out. s.mu held.
func (s *Server) resetToBootLocked() {
	s.resetLocked(lineBoot)
	s.bootShown = false
	s.bootEnterLocked(bootMenu)
}

// bootEnterLocked puts the bootloader in state st: it ends the timed
// sequence of the old state and starts the new one's. s.mu held.
func (s *Server) bootEnterLocked(st bootState) {
	s.boot = st
	switch st {
	case bootMenu:
		s.startSeqLocked(s.menuSeq)
	case bootWaiting:
		s.startSeqLocked(s.waitSeq)
	default:
		s.endSeqLocked()
	}
}

// bootInputLocked takes a chunk of input while the line is lineBoot: menu
// keys byte by byte, the rest of the chunk to the XMODEM receiver once a
// transfer runs. from is the client that sent it. s.mu held.
func (s *Server) bootInputLocked(p []byte, from net.Addr) {
	if !s.bootShown {
		// Guess: input that arrives before the menu's first output is
		// dropped; source: none; a client must wait for the menu.
		return
	}
	for i, b := range p {
		switch s.boot {
		case bootMenu:
			s.menuKeyLocked(b, from)
		case bootWaiting, bootReceiving:
			s.xmodemInputLocked(p[i:])
			return
		default:
			return // bootDone ignores everything
		}
	}
}

// xmodemInputLocked feeds a transfer's input to the receiver. Each
// accepted block is in the image before its reply goes out, to all
// clients. s.mu held.
func (s *Server) xmodemInputLocked(p []byte) {
	reply, payload, st := s.recv.Feed(p)
	if len(payload) > 0 {
		if s.boot == bootWaiting {
			s.bootEnterLocked(bootReceiving) // no more C requests
		}
		s.writeImageLocked(payload, s.hex)
	}
	if len(reply) > 0 {
		s.fanOutLocked(reply)
	}
	switch st {
	case xmodem.Ended:
		if s.hex.sawEnd() {
			s.fanOutLocked([]byte{xmodem.ACK})
			s.bootEnterLocked(bootDone)
			return
		}
		// Guess: only a missing end record makes the format bad; source:
		// one case seen.
		s.boot = bootDone // no ACK; the bootloader takes no more input
		s.startSeqLocked(s.badFormatSeq)
	case xmodem.Cancelled:
		// Guess: a transfer the sender cancels ends in silence; source:
		// none.
		s.bootEnterLocked(bootDone)
	}
}

// menuKeyLocked takes one key in the menu. s.mu held.
func (s *Server) menuKeyLocked(b byte, from net.Addr) {
	switch b {
	case 'e':
		s.recv = &xmodem.Receiver{Fault: s.cfg.XmodemFault}
		s.hex = &hexStream{}
		s.bootEnterLocked(bootWaiting)
	case 'q':
		s.boot = bootDone // the bootloader takes no more keys while it exits
		s.startSeqLocked(s.quitSeq)
	case 'r':
		s.forbiddenKeyLocked(b, from)
		s.fanOutLocked([]byte(bootResetOut))
		s.bootEnterLocked(bootDone)
	case 'c', 'f', 'p', 'b', 's':
		// Guess: c f p b s have no effect in the simulator (never tested;
		// they are only counted).
		s.forbiddenKeyLocked(b, from)
	case 'E':
		// Guess: E clears the EEPROM; the simulator only counts it; source:
		// ito manual p. 34; not seen, only the upper-case C was seen to do
		// nothing.
		s.forbiddenKeyLocked(b, from)
	default:
		// Everything else is ignored, the other upper-case keys included.
	}
}

// forbiddenKeyLocked counts a forbidden key and says so on stderr, like the
// tripwire. s.mu held.
func (s *Server) forbiddenKeyLocked(b byte, from net.Addr) {
	s.forbidden++
	fmt.Fprintf(os.Stderr, "sim: BOOTLOADER: forbidden key '%c' from %s\n", b, from)
}

// programmerGoneLocked handles the close of a programming client: when it
// was the last one, the controller resets into its firmware. This also
// happens when the firmware already runs (after q): it resets once more,
// as seen on the machine. s.mu held.
func (s *Server) programmerGoneLocked() {
	if s.stopped {
		return
	}
	for c := range s.clients {
		if c.programming {
			return
		}
	}
	s.resetLocked(lineStarting)
	s.startSeqLocked(s.startingSeq)
}

// firmwareStartLocked starts the firmware: clean state, and the greeting
// to every client as one item. s.mu held.
func (s *Server) firmwareStartLocked() {
	s.resetLocked(lineFirmware)
	s.endSeqLocked()
	var sb strings.Builder
	sb.WriteString(greetingFirst)
	for _, l := range s.cfg.Responses["MCh"] {
		sb.WriteString(l)
		sb.WriteString("\r\n")
	}
	s.fanOutLocked([]byte(sb.String()))
}

// startSeqLocked ends the running timed sequence, if any, and starts seq
// in its own goroutine with a fresh stop channel. The goroutine is in s.wg
// and counted in clockUsers until it exits. s.mu held.
func (s *Server) startSeqLocked(seq func(stop chan struct{})) {
	s.endSeqLocked()
	stop := make(chan struct{})
	s.seqStop = stop
	s.wg.Add(1)
	s.clockUsers.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.clockUsers.Add(-1)
		seq(stop)
	}()
}

// endSeqLocked signals the running timed sequence, if any, to exit. s.mu
// held.
func (s *Server) endSeqLocked() {
	if s.seqStop != nil {
		close(s.seqStop)
		s.seqStop = nil
	}
}

// seqStep waits d / Speed, then runs step under s.mu unless stop closed
// or another sequence took over; false means the sequence is over.
func (s *Server) seqStep(d time.Duration, stop chan struct{}, step func()) bool {
	if !s.sleep(s.bootDelay(d), stop) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seqStop != stop {
		return false
	}
	step()
	return true
}

// menuSeq sends the first output, then the menu every second. From the
// first output on, the bootloader takes input.
func (s *Server) menuSeq(stop chan struct{}) {
	out, d := bootFirstOut, bootMenuDelay
	for s.seqStep(d, stop, func() {
		s.fanOutLocked([]byte(out))
		s.bootShown = true
	}) {
		out, d = bootRepeatOut, bootMenuPeriod
	}
}

// waitSeq sends the prompt, then the XMODEM C requests until the first
// block comes.
func (s *Server) waitSeq(stop chan struct{}) {
	if !s.seqStep(bootPromptDelay, stop, func() { s.fanOutLocked([]byte(bootPromptOut)) }) {
		return
	}
	d := bootFirstCDelay
	for s.seqStep(d, stop, func() { s.fanOutLocked([]byte{'C'}) }) {
		d = bootCPeriod
	}
}

// badFormatSeq sends BAD FORMAT after a transfer without an end record.
func (s *Server) badFormatSeq(stop chan struct{}) {
	s.seqStep(badFormatDelay, stop, func() {
		s.fanOutLocked([]byte(bootBadFormatOut))
		s.endSeqLocked() // the sequence is over
	})
}

// quitSeq is the bootloader's exit after q: Exit, then the firmware starts.
func (s *Server) quitSeq(stop chan struct{}) {
	exited := s.seqStep(bootExitDelay, stop, func() {
		s.fanOutLocked([]byte(bootExitOut))
		s.line = lineStarting
	})
	if exited {
		s.startingSeq(stop)
	}
}

// startingSeq starts the firmware after its start-up time.
func (s *Server) startingSeq(stop chan struct{}) {
	// Guess: the firmware also starts 400 ms after a reset by closing;
	// source: the 400 ms seen after q; after a close only "within 1.2 s"
	// was seen.
	s.seqStep(firmwareStartDur, stop, s.firmwareStartLocked)
}
