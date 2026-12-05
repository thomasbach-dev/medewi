package restore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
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
	host, p, err := net.SplitHostPort(machine)
	if err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", errors.New("the port is not a number from 1 to 65535")
	}
	if n == bootloaderPort {
		return "", fmt.Errorf("%q is the bootloader port; give the port-23 address", machine)
	}
	return net.JoinHostPort(host, strconv.Itoa(bootloaderPort)), nil
}
