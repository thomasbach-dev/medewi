package restore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// SessionLimit is the deadline of one bootloader session.
const SessionLimit = 5 * time.Minute

// bootloaderPort is the machine's bootloader port.
const bootloaderPort = 2323

// Options configures Send. Zero fields get defaults.
type Options struct {
	Dial   func(ctx context.Context, addr string) (net.Conn, error) // default bootloader.Dial
	Wire   func(sent bool, p []byte)                                // bootloader.Options.Wire
	Sender xmodem.Sender                                            // limits; tests shorten them
	// Banner is called once when the idle banner carries the wanted
	// firmware, before the first byte goes out, with the number of blocks.
	Banner func(firmware string, blocks int)
}

// Result is what one session did.
type Result struct {
	Outcome bootloader.Outcome
	Seen    string // firmware version in the banner, "" if none was seen
	Blocks  int    // blocks the image takes
	Err     error  // nil only for bootloader.Sent
}

// DialError is Result.Err when the dial failed: nothing was sent. Its
// text is the dial's error.
type DialError struct{ Err error }

func (e *DialError) Error() string { return e.Err.Error() }

func (e *DialError) Unwrap() error { return e.Err }

// Send dials addr, runs bootloader.Restore with img and firmware under
// SessionLimit, and returns how far it got. It writes nothing itself.
func Send(ctx context.Context, addr string, img []byte, firmware string, o Options) Result {
	dial := o.Dial
	if dial == nil {
		dial = bootloader.Dial
	}
	res := Result{
		Outcome: bootloader.NotStarted,
		Blocks:  (len(bootloader.Text(img)) + xmodem.BlockSize - 1) / xmodem.BlockSize,
	}
	sctx, cancel := context.WithTimeout(ctx, SessionLimit)
	defer cancel()
	c, err := dial(sctx, addr)
	if err != nil {
		res.Err = &DialError{Err: err}
		return res
	}
	res.Outcome, res.Err = bootloader.Restore(sctx, c, img, bootloader.Options{
		Wire:     o.Wire,
		Sender:   o.Sender,
		Firmware: firmware,
		Banner: func(line string) {
			res.Seen = leva.FirmwareVersion(line)
			if res.Seen != firmware && firmware != "" {
				return // Restore stops before the first byte
			}
			if o.Banner != nil {
				o.Banner(res.Seen, res.Blocks)
			}
		},
	})
	return res
}

// BootloaderAddr returns machine's host with port 2323. It refuses a
// machine address that is itself port 2323.
func BootloaderAddr(machine string) (string, error) {
	return CheckAddrs(machine, "")
}

// AddrError is an address that CheckAddrs refuses. Its text starts with
// the address in quotes; the caller puts the flag or variable it came
// from in front ("--machine", "--bootloader", an environment variable).
type AddrError struct {
	Bootloader bool   // the bootloader address is refused, else the machine's
	Addr       string // the address as given
	reason     string // the text after the quoted address
}

func (e *AddrError) Error() string { return strconv.Quote(e.Addr) + e.reason }

// CheckAddrs checks the machine's port-23 address and the bootloader
// address, and returns the bootloader address: boot as given, or for ""
// the machine's host with port 2323. The rules: both are HOST:PORT with a
// port from 1 to 65535 (read as a number, so "02323" is 2323); the
// machine's port is not 2323; the bootloader has the machine's host (in
// any case) and not the machine's port. A refusal is an *AddrError.
// levarestore and medewid check their flags with it.
func CheckAddrs(machine, boot string) (string, error) {
	host, port, err := splitAddr(machine)
	if err != nil {
		return "", &AddrError{Addr: machine, reason: ": " + err.Error()}
	}
	if port == bootloaderPort {
		return "", &AddrError{Addr: machine, reason: ": that is the bootloader port; give the port-23 address"}
	}
	if boot == "" {
		return net.JoinHostPort(host, strconv.Itoa(bootloaderPort)), nil
	}
	bhost, bport, err := splitAddr(boot)
	switch {
	case err != nil:
		return "", &AddrError{Bootloader: true, Addr: boot, reason: ": " + err.Error()}
	case strings.EqualFold(bhost, host) && bport == port:
		return "", &AddrError{Bootloader: true, Addr: boot, reason: " is the machine's port-23 address; give the bootloader's address"}
	case !strings.EqualFold(bhost, host):
		return "", &AddrError{Bootloader: true, Addr: boot, reason: fmt.Sprintf(": its host is not the machine's host %q; both ports are on the machine", host)}
	}
	return boot, nil
}

// splitAddr splits HOST:PORT and reads the port as a number from 1 to
// 65535.
func splitAddr(addr string) (host string, port int, err error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", 0, errors.New("the port is not a number from 1 to 65535")
	}
	return host, int(n), nil
}
