package xmodem

// frameLen is the length of one block frame: SOH, number, complement,
// the data and two CRC bytes.
const frameLen = 3 + BlockSize + 2

// Fault is what a Receiver does with one good block instead of acknowledging it.
type Fault int

// The faults a Receiver can inject.
const (
	FaultNone Fault = iota // acknowledge
	FaultNAK               // answer NAK, do not deliver
	FaultDrop              // deliver, but send no reply (a lost ACK)
)

// RecvState is where a transfer stands.
type RecvState int

// The states of a transfer.
const (
	Receiving RecvState = iota
	Ended               // EOT seen; the caller answers it
	Cancelled           // CAN CAN seen
)

// Receiver is the receiving half of XMODEM-CRC. It has no clock and no
// goroutine: the caller sends the 'C' requests and feeds what arrives.
// A frame cut short desynchronises it: it takes the bytes that follow as
// the rest of the frame.
type Receiver struct {
	// Fault, if set, is asked for every good new block: block counts
	// from 1 over the transfer, try from 1 per block.
	Fault func(block, try int) Fault

	state    RecvState
	frame    []byte // the frame being collected; empty outside a frame
	accepted int    // blocks accepted so far
	last     byte   // number of the last accepted block
	tries    int    // times the current block was asked of Fault
	cans     int    // CAN bytes in a row outside a frame
}

// Feed takes received bytes. reply is what to send back, payload the
// data of the blocks accepted in this call (128 bytes each, in order).
// After Ended or Cancelled, further input is ignored.
func (r *Receiver) Feed(in []byte) (reply, payload []byte, state RecvState) {
	for _, b := range in {
		if r.state != Receiving {
			break
		}
		if len(r.frame) > 0 {
			r.frame = append(r.frame, b)
			if len(r.frame) == frameLen {
				reply, payload = r.block(reply, payload)
				r.frame = r.frame[:0]
			}
			continue
		}
		switch b {
		case soh:
			r.cans = 0
			r.frame = append(r.frame, b)
		case eot:
			r.state = Ended
		case can:
			if r.cans++; r.cans == 2 {
				r.state = Cancelled
			}
		default:
			r.cans = 0
		}
	}
	return reply, payload, r.state
}

// block handles one complete frame and appends to reply and payload.
func (r *Receiver) block(reply, payload []byte) ([]byte, []byte) {
	f := r.frame
	num := f[1]
	body := f[3 : 3+BlockSize]
	c := crc16(body)
	if f[2] != ^num || f[3+BlockSize] != byte(c>>8) || f[4+BlockSize] != byte(c) {
		return append(reply, nak), payload
	}
	if r.accepted > 0 && num == r.last {
		// The sender did not see our ACK and sends the block again.
		return append(reply, ack), payload
	}
	if num != r.last+1 {
		return append(reply, nak), payload
	}
	fault := FaultNone
	if r.Fault != nil {
		r.tries++
		fault = r.Fault(r.accepted+1, r.tries)
	}
	if fault == FaultNAK {
		return append(reply, nak), payload
	}
	r.accepted++
	r.last = num
	r.tries = 0
	payload = append(payload, body...)
	if fault == FaultDrop {
		return reply, payload
	}
	return append(reply, ack), payload
}
