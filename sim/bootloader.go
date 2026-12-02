package sim

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"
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

// The bootloader's texts, as seen on the machine on 2026-12-01.
const (
	bootMenuText  = "(q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal"
	bootFirstOut  = "\r\nConnected to AVR\r\n" + "\r\n" + bootMenuText + "\r\n"
	bootRepeatOut = "\r\n" + bootMenuText + "\r\n"
	bootExitOut   = "\r\nExit\r\n"
	bootResetOut  = "\r\nReset AVR\r\n"
	greetingFirst = "PID #1\r\n"
)

// The bootloader's delays, as seen on the machine; all divided by Speed.
const (
	bootMenuDelay    = 250 * time.Millisecond // from the reset to the first output
	bootMenuPeriod   = time.Second            // between menu repeats
	bootExitDelay    = 5 * time.Millisecond   // from q to Exit
	firmwareStartDur = 400 * time.Millisecond // from Exit (or the close) to the greeting
)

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

// bootDelay is d divided by Speed.
func (s *Server) bootDelay(d time.Duration) time.Duration {
	return time.Duration(float64(d) / s.cfg.Speed)
}

// resetLocked resets the controller: streams off, half-typed input lost,
// the line in state to. s.mu held.
func (s *Server) resetLocked(to lineState) {
	s.stopReplayLocked()
	s.stopMirrorLocked()
	s.reporting, s.display = false, false
	for c := range s.clients {
		c.line = nil
	}
	s.line = to
}

// resetToBootLocked resets the controller into its bootloader menu. s.mu
// held.
func (s *Server) resetToBootLocked() {
	s.resetLocked(lineBoot)
	s.bootEnterLocked(bootMenu)
}

// bootEnterLocked puts the bootloader in state st: it ends the timed
// sequence of the old state and starts the new one's. s.mu held.
func (s *Server) bootEnterLocked(st bootState) {
	s.boot = st
	switch st {
	case bootMenu:
		s.startSeqLocked(s.menuSeq)
	default:
		s.endSeqLocked()
	}
}

// bootInputLocked takes a chunk of input while the line is lineBoot, byte
// by byte. from is the client that sent it. s.mu held.
func (s *Server) bootInputLocked(p []byte, from net.Addr) {
	for _, b := range p {
		switch s.boot {
		case bootMenu:
			s.menuKeyLocked(b, from)
		default:
			// bootDone ignores everything.
		}
	}
}

// menuKeyLocked takes one key in the menu. s.mu held.
func (s *Server) menuKeyLocked(b byte, from net.Addr) {
	switch b {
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
	default:
		// Everything else is ignored, upper case included. 'e' (the
		// EEPROM upload) is not modelled yet.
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

// menuSeq sends the first output, then the menu every second.
func (s *Server) menuSeq(stop chan struct{}) {
	out, d := bootFirstOut, bootMenuDelay
	for s.seqStep(d, stop, func() { s.fanOutLocked([]byte(out)) }) {
		out, d = bootRepeatOut, bootMenuPeriod
	}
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

// startingSeq starts the firmware after its start-up time. How long the
// firmware needs after a reset by closing is not known; the time seen
// after q is used.
func (s *Server) startingSeq(stop chan struct{}) {
	s.seqStep(firmwareStartDur, stop, s.firmwareStartLocked)
}
