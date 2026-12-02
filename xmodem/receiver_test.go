package xmodem

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// pipePort connects Sender.Send to a Receiver in-process. Recv yields one
// 'C' first, then the queued replies, else ErrTimeout.
type pipePort struct {
	r         *Receiver
	started   bool
	queue     []byte
	delivered []byte
}

func (p *pipePort) Write(frame []byte) (int, error) {
	reply, data, state := p.r.Feed(frame)
	p.delivered = append(p.delivered, data...)
	p.queue = append(p.queue, reply...)
	if state == Ended {
		p.queue = append(p.queue, ACK)
	}
	return len(frame), nil
}

func (p *pipePort) Recv(time.Duration) (byte, error) {
	if !p.started {
		p.started = true
		return 'C', nil
	}
	if len(p.queue) == 0 {
		return 0, ErrTimeout
	}
	b := p.queue[0]
	p.queue = p.queue[1:]
	return b, nil
}

// testFrame builds the frame of block n with the given data.
func testFrame(n byte, data []byte) []byte {
	f := append([]byte{soh, n, ^n}, data...)
	c := crc16(data)
	return append(f, byte(c>>8), byte(c))
}

func TestReceiveClean(t *testing.T) {
	p := &pipePort{r: &Receiver{}}
	data := payload(300)
	if err := (Sender{}).Send(context.Background(), p, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.delivered, padded(data)) || len(p.delivered) != 3*BlockSize {
		t.Fatalf("delivered %d bytes, want the padded payload", len(p.delivered))
	}
}

func TestReceiveSplitFeed(t *testing.T) {
	r := &Receiver{}
	frame := testFrame(1, payload(BlockSize))
	var replies []byte
	for i, b := range frame {
		reply, data, _ := r.Feed([]byte{b})
		if i < len(frame)-1 && (len(reply) != 0 || len(data) != 0) {
			t.Fatalf("output before the last byte (byte %d)", i)
		}
		replies = append(replies, reply...)
	}
	if !bytes.Equal(replies, []byte{ACK}) {
		t.Fatalf("replies = %x, want one ACK", replies)
	}
}

func TestReceiveFaultNAK(t *testing.T) {
	var asked [][2]int
	r := &Receiver{Fault: func(block, try int) Fault {
		asked = append(asked, [2]int{block, try})
		if block == 2 && try == 1 {
			return FaultNAK
		}
		return FaultNone
	}}
	p := &pipePort{r: r}
	data := payload(300)
	if err := (Sender{}).Send(context.Background(), p, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.delivered, padded(data)) {
		t.Fatal("delivered data differs")
	}
	want := [][2]int{{1, 1}, {2, 1}, {2, 2}, {3, 1}}
	if len(asked) != len(want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	for i := range want {
		if asked[i] != want[i] {
			t.Fatalf("asked %v, want %v", asked, want)
		}
	}
}

func TestReceiveLostACK(t *testing.T) {
	r := &Receiver{Fault: func(block, try int) Fault {
		if block == 2 && try == 1 {
			return FaultDrop
		}
		return FaultNone
	}}
	p := &pipePort{r: r}
	data := payload(300)
	if err := (Sender{AckTimeout: time.Millisecond}).Send(context.Background(), p, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.delivered, padded(data)) {
		t.Fatalf("delivered %d bytes, want %d with no duplicate", len(p.delivered), 3*BlockSize)
	}
}

func TestReceiveBadCRC(t *testing.T) {
	r := &Receiver{}
	frame := testFrame(1, payload(BlockSize))
	frame[10] ^= 1
	reply, data, state := r.Feed(frame)
	if !bytes.Equal(reply, []byte{0x15}) || len(data) != 0 || state != Receiving {
		t.Fatalf("reply %x, payload %d bytes, state %v", reply, len(data), state)
	}
}

func TestReceiveWrongNumber(t *testing.T) {
	r := &Receiver{}
	if reply, _, _ := r.Feed(testFrame(1, payload(BlockSize))); !bytes.Equal(reply, []byte{ACK}) {
		t.Fatalf("block 1: reply %x", reply)
	}
	reply, data, _ := r.Feed(testFrame(3, payload(BlockSize)))
	if !bytes.Equal(reply, []byte{0x15}) || len(data) != 0 {
		t.Fatalf("block 3: reply %x, payload %d bytes", reply, len(data))
	}
}

func TestReceiveEOT(t *testing.T) {
	r := &Receiver{}
	reply, _, state := r.Feed([]byte{0x04})
	if len(reply) != 0 || state != Ended {
		t.Fatalf("reply %x, state %v", reply, state)
	}
	reply, data, state := r.Feed(testFrame(1, payload(BlockSize)))
	if len(reply) != 0 || len(data) != 0 || state != Ended {
		t.Fatalf("after the end: reply %x, payload %d bytes, state %v", reply, len(data), state)
	}
}

func TestReceiveCancel(t *testing.T) {
	r := &Receiver{}
	if _, _, state := r.Feed([]byte{0x18, 0x18}); state != Cancelled {
		t.Fatalf("state = %v, want Cancelled", state)
	}
	r = &Receiver{}
	in := append([]byte{0x18}, testFrame(1, payload(BlockSize))...)
	reply, _, state := r.Feed(in)
	if state != Receiving || !bytes.Equal(reply, []byte{ACK}) {
		t.Fatalf("state %v, reply %x", state, reply)
	}
}

func TestReceiveWraps(t *testing.T) {
	p := &pipePort{r: &Receiver{}}
	if err := (Sender{}).Send(context.Background(), p, payload(258*BlockSize)); err != nil {
		t.Fatal(err)
	}
	if len(p.delivered) != 258*BlockSize {
		t.Fatalf("delivered %d bytes", len(p.delivered))
	}
}
