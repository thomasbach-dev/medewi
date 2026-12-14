package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// These tests start from an open apply, or from a record in the store at
// start. applySim checks at the end of each that no forbidden bootloader
// key arrived and that the tripwire saw nothing.

// openEnv is a daemon with an open apply of setGain, as a transfer cut
// at block 5 leaves it.
type openEnv struct {
	applyEnv
	s  *sim.Server
	id string
}

// openApply starts a daemon on a store that holds an open apply
// (storeRecord: the transfer was cut after block 4) and waits until it
// reports. Nothing went to the bootloader, and the sim holds the
// fixture's image. The cut itself is TestApplyOutcomes' "cut transfer".
// cfg may set Switch, XmodemFault and the like.
func openApply(t *testing.T, cfg sim.Config, tune ...func(*tuning)) openEnv {
	t.Helper()
	s := applySim(t, cfg)
	st := openStore(t)
	want := storeRecord(t, st, ApplyOpen, stepEntering, "partly written: the transfer was cut after block 4 of 91")
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate, tune...)
	waitFor(t, "reports", func() bool { st := e.d.Status(); return st.Reporting && st.SpecOK })
	if a, ok := e.d.Apply(); !ok || a.State != ApplyOpen || a.ID != want.ID || !strings.Contains(a.Result, "partly written") {
		t.Fatalf("the apply is %q, %q, %q, %v; want open by a cut", a.State, a.ID, a.Result, ok)
	}
	return openEnv{applyEnv: e, s: s, id: want.ID}
}

// cutBlock5 is a sim.Config.XmodemFault that answers block 5 with NAK.
func cutBlock5(block, _ int) xmodem.Fault {
	if block == 5 {
		return xmodem.FaultNAK
	}
	return xmodem.FaultNone
}

// bootConns fails unless the sim's bootloader port took want connections.
func bootConns(t *testing.T, s *sim.Server, want int) {
	t.Helper()
	if n := s.BootloaderConns(); n != want {
		t.Errorf("bootloader connections %d, want %d", n, want)
	}
}

// stillOpen fails unless the record, in memory and in the store, is
// open with id.
func stillOpen(t *testing.T, e applyEnv, id string) {
	t.Helper()
	if a, ok := e.d.Apply(); !ok || a.State != ApplyOpen || a.ID != id {
		t.Errorf("Apply() = %q %q, %v; want open %q", a.State, a.ID, ok, id)
	}
	if _, rec := storedApply(t, e.st); rec.State != "open" || rec.ID != id {
		t.Errorf("stored %q %q; want open %q", rec.State, rec.ID, id)
	}
}

func TestOpenRefuses(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	if _, err := o.d.SetPower(reqCtx(t), PowerEco); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("SetPower: %v, want ErrApplyOpen", err)
	}
	if _, err := o.d.PlanApply(reqCtx(t), nil, false); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("PlanApply: %v, want ErrApplyOpen", err)
	}
	if _, err := o.d.DumpMCu(reqCtx(t)); err != nil {
		t.Errorf("DumpMCu: %v", err)
	}
	if st := o.d.Status(); st.Apply == nil || st.Apply.State != ApplyOpen || st.Apply.ID != o.id {
		t.Errorf("Status().Apply = %+v", st.Apply)
	}
	if _, err := o.d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := o.d.Reclaim(reqCtx(t)); err != nil {
		t.Fatalf("Reclaim: %v", err)
	}
	waitFor(t, "reports after the reclaim", func() bool { return o.d.Status().Reporting })
	stillOpen(t, o.applyEnv, o.id)
	if c := count(o.s.Received(), "MCe"); c != 0 {
		t.Errorf("MCe sent %d times", c)
	}
	bootConns(t, o.s, 0)
}

func TestRetryGood(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	if err := o.d.RetryApply(reqCtx(t), o.id); err != nil {
		t.Fatalf("RetryApply: %v", err)
	}
	got := waitApplyEnd(t, o.d)
	if got.State != ApplyClosed || got.Result != ResultApplied || got.Message != msgApplied || got.ID != o.id || got.Action != "retry" {
		t.Errorf("state %q, result %q, message %q, id %q, action %q", got.State, got.Result, got.Message, got.ID, got.Action)
	}
	if !bytes.Equal(o.s.Image(), gain30()) {
		t.Error("the sim does not hold the new image")
	}
	stored, rec := storedApply(t, o.st)
	sameJSON(t, "the stored record and Apply()", stored, got)
	if rec.State != "closed" {
		t.Errorf("stored state %q", rec.State)
	}
	bootConns(t, o.s, 1)
}

func TestRollbackGood(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	o.s.SetImage(gain30()) // the rollback has something to write
	mcu0, _ := dumpsSent(o.s)
	if err := o.d.RollbackApply(reqCtx(t), o.id); err != nil {
		t.Fatalf("RollbackApply: %v", err)
	}
	got := waitApplyEnd(t, o.d)
	if got.State != ApplyClosed || got.Result != ResultRolledBack || got.Message != msgRolledBack || got.Action != "rollback" {
		t.Errorf("state %q, result %q, message %q, action %q", got.State, got.Result, got.Message, got.Action)
	}
	if !bytes.Equal(o.s.Image(), applyImage()) {
		t.Error("the sim does not hold the old image")
	}
	if mcu, _ := dumpsSent(o.s); mcu != mcu0 {
		t.Errorf("MCu sent %d times during the rollback, want 0", mcu-mcu0)
	}
	bootConns(t, o.s, 1)
}

func TestRetryFailsStaysOpen(t *testing.T) {
	t.Parallel()
	for _, rollback := range []bool{false, true} {
		t.Run(map[bool]string{false: "retry", true: "rollback"}[rollback], func(t *testing.T) {
			t.Parallel()
			// The transfer of the retry or rollback is cut at block 5.
			o := openApply(t, sim.Config{XmodemFault: cutBlock5},
				func(k *tuning) { k.restoreOpts.Sender = xmodem.Sender{Retries: 2} })
			call := o.d.RetryApply
			if rollback {
				call = o.d.RollbackApply
			}
			if err := call(reqCtx(t), o.id); err != nil {
				t.Fatalf("call: %v", err)
			}
			got := waitApplyEnd(t, o.d)
			if got.State != ApplyOpen || got.ID != o.id || !strings.Contains(got.Result, "partly written") {
				t.Errorf("state %q, id %q, result %q", got.State, got.ID, got.Result)
			}
			stillOpen(t, o.applyEnv, o.id)
			bootConns(t, o.s, 1)
		})
	}
}

func TestRetryWrongID(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	if err := o.d.RetryApply(reqCtx(t), "zzzzzz"); !errors.Is(err, ErrNoPlan) {
		t.Errorf("RetryApply: %v, want ErrNoPlan", err)
	}
	if err := o.d.RollbackApply(reqCtx(t), "zzzzzz"); !errors.Is(err, ErrNoPlan) {
		t.Errorf("RollbackApply: %v, want ErrNoPlan", err)
	}
	stillOpen(t, o.applyEnv, o.id)
	bootConns(t, o.s, 0)
}

func TestRetryNotOpen(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	if err := e.d.RetryApply(reqCtx(t), "abcdef"); !errors.Is(err, ErrNoOpenApply) {
		t.Errorf("RetryApply without a record: %v, want ErrNoOpenApply", err)
	}
	a := confirmed(t, e.d, setGain)
	if a.State != ApplyClosed {
		t.Fatalf("state %q", a.State)
	}
	if err := e.d.RetryApply(reqCtx(t), a.ID); !errors.Is(err, ErrNoOpenApply) {
		t.Errorf("RetryApply: %v, want ErrNoOpenApply", err)
	}
	if err := e.d.RollbackApply(reqCtx(t), a.ID); !errors.Is(err, ErrNoOpenApply) {
		t.Errorf("RollbackApply: %v, want ErrNoOpenApply", err)
	}
	bootConns(t, s, 1)
}

// sendLine sends one command line to the sim as a second client.
func sendLine(t *testing.T, s *sim.Server, cmd string) {
	t.Helper()
	c, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte(cmd + "\r\n")); err != nil {
		t.Fatal(err)
	}
}

func TestRetryRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		cfg     sim.Config
		prepare func(t *testing.T, o openEnv)
		wantErr error
	}{
		{
			name: "brew open",
			// A test-only line from a second client starts a shot.
			cfg: sim.Config{Switch: map[string][]fixture.Event{"test-brew": stream(pumpLines(40)...)}},
			prepare: func(t *testing.T, o openEnv) {
				sendLine(t, o.s, "test-brew")
				waitFor(t, "brew open", func() bool { return o.d.Status().BrewOpen })
			},
			wantErr: ErrBrewOpen,
		},
		{
			name:    "program frame",
			prepare: func(_ *testing.T, o openEnv) { showFrame(o.d, warmUpFrame, o.clk.Now()) },
			wantErr: ErrProgramRunning,
		},
		{
			name: "released",
			prepare: func(t *testing.T, o openEnv) {
				if _, err := o.d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: ErrReleased,
		},
		{
			name: "disconnected",
			prepare: func(t *testing.T, o openEnv) {
				_ = o.s.Stop()
				waitFor(t, "the disconnect", func() bool { return !o.d.Status().Connected })
			},
			wantErr: ErrDisconnected,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := openApply(t, tc.cfg)
			tc.prepare(t, o)
			if err := o.d.RetryApply(reqCtx(t), o.id); !errors.Is(err, tc.wantErr) {
				t.Errorf("RetryApply: %v, want %v", err, tc.wantErr)
			}
			if err := o.d.RollbackApply(reqCtx(t), o.id); !errors.Is(err, tc.wantErr) {
				t.Errorf("RollbackApply: %v, want %v", err, tc.wantErr)
			}
			stillOpen(t, o.applyEnv, o.id)
			bootConns(t, o.s, 0)
		})
	}
}

// A retry or rollback of an apply left open (here: from the store at
// start) right after a connect: before MC? has answered, the refusal is
// "not connected", which tells a client to try again; only an MC? that
// names another XML is a spec mismatch.
func TestRetrySpecCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		mcq     []string // the sim's MC? reply
		tune    []func(*tuning)
		wait    func(t *testing.T, s *sim.Server, d *Daemon)
		wantErr error
	}{
		{
			name:    "not finished",
			mcq:     []string{},
			tune:    []func(*tuning){mcqUnanswered},
			wait:    waitSpecPending,
			wantErr: ErrDisconnected,
		},
		{
			name:    "another XML",
			mcq:     []string{"XML=other"},
			wait:    func(t *testing.T, _ *sim.Server, d *Daemon) { waitSpecMismatch(t, d) },
			wantErr: ErrSpecMismatch,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, sim.Config{Responses: map[string][]string{"MC?": tc.mcq}})
			st := openStore(t)
			want := storeRecord(t, st, ApplyOpen, stepEntering)
			gate := make(chan struct{})
			close(gate)
			e := startWith(t, s, st, nil, gate, tc.tune...)
			tc.wait(t, s, e.d)
			if err := e.d.RetryApply(reqCtx(t), want.ID); !errors.Is(err, tc.wantErr) {
				t.Errorf("RetryApply: %v, want %v", err, tc.wantErr)
			}
			if err := e.d.RollbackApply(reqCtx(t), want.ID); !errors.Is(err, tc.wantErr) {
				t.Errorf("RollbackApply: %v, want %v", err, tc.wantErr)
			}
			stillOpen(t, e, want.ID)
			bootConns(t, s, 0)
		})
	}
}

func TestApplyRetryRollbackRace(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Go(func() { errs[0] = o.d.RetryApply(reqCtx(t), o.id) })
	wg.Go(func() { errs[1] = o.d.RollbackApply(reqCtx(t), o.id) })
	wg.Wait()
	ok, running := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrApplyRunning):
			running++
		default:
			t.Errorf("error %v", err)
		}
	}
	if ok != 1 || running != 1 {
		t.Errorf("errors %v; want one nil and one ErrApplyRunning", errs)
	}
	got := waitApplyEnd(t, o.d)
	if got.Result != ResultApplied && got.Result != ResultRolledBack {
		t.Errorf("result %q", got.Result)
	}
	bootConns(t, o.s, 1)
}

// neither is the fixture's image with three rows outside every entry
// changed: neither the old nor the new image.
func neither() []byte {
	img := applyImage()
	img[0x800] ^= 0xFF
	img[0x810] ^= 0xFF
	img[0x820] ^= 0xFF
	return img
}

func TestCloseFindings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, o openEnv)
		message string
		mcm     int // MCm sent by the close
	}{
		{
			name:    "old",
			prepare: func(_ *testing.T, o openEnv) { o.s.SetImage(applyImage()) },
			message: "the machine holds the old settings",
			mcm:     1,
		},
		{
			name:    "new",
			prepare: func(_ *testing.T, o openEnv) { o.s.SetImage(gain30()) },
			message: "the machine holds the new settings",
			mcm:     1,
		},
		{
			name:    "neither",
			prepare: func(_ *testing.T, o openEnv) { o.s.SetImage(neither()) },
			message: "the machine holds neither: 3 rows differ from the old image",
			mcm:     1,
		},
		{
			name: "not connected",
			prepare: func(t *testing.T, o openEnv) {
				_ = o.s.Stop()
				waitFor(t, "the disconnect", func() bool { return !o.d.Status().Connected })
			},
			message: "not read: medewid is not connected",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := openApply(t, sim.Config{})
			tc.prepare(t, o)
			_, m0 := dumpsSent(o.s)
			got, err := o.d.CloseApply(reqCtx(t))
			if err != nil {
				t.Fatalf("CloseApply: %v", err)
			}
			if got.State != ApplyClosed || got.Result != ResultClosedByHand || got.Message != tc.message || got.ID != o.id {
				t.Errorf("state %q, result %q, message %q, id %q; want closed, %q, %q", got.State, got.Result, got.Message, got.ID, ResultClosedByHand, tc.message)
			}
			if _, m := dumpsSent(o.s); m-m0 != tc.mcm {
				t.Errorf("MCm sent %d times, want %d", m-m0, tc.mcm)
			}
			if a, _ := o.d.Apply(); a.State != ApplyClosed {
				t.Errorf("Apply().State = %q", a.State)
			}
			stored, rec := storedApply(t, o.st)
			sameJSON(t, "the stored record and the answer", stored, got)
			if rec.State != "closed" {
				t.Errorf("stored state %q", rec.State)
			}
			if st := o.d.Status(); st.Apply == nil || st.Apply.State != ApplyClosed || st.Apply.Message != tc.message {
				t.Errorf("Status().Apply = %+v", st.Apply)
			}
			if _, err := o.d.SetPower(reqCtx(t), PowerActive); errors.Is(err, ErrApplyOpen) {
				t.Errorf("SetPower after the close: %v", err)
			}
			if _, err := o.d.PlanApply(reqCtx(t), nil, false); errors.Is(err, ErrApplyOpen) {
				t.Errorf("PlanApply after the close: %v", err)
			}
			if o.d.Status().Connected {
				if _, err := o.d.SetPower(reqCtx(t), PowerActive); err != nil {
					t.Errorf("SetPower after the close: %v", err)
				}
				if _, err := o.d.PlanApply(reqCtx(t), nil, false); err != nil {
					t.Errorf("PlanApply after the close: %v", err)
				}
			}
			bootConns(t, o.s, 0)
		})
	}
}

func TestCloseNotOpen(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	if _, err := e.d.CloseApply(reqCtx(t)); !errors.Is(err, ErrNoOpenApply) {
		t.Errorf("CloseApply without a record: %v, want ErrNoOpenApply", err)
	}
	if a := confirmed(t, e.d, setGain); a.State != ApplyClosed {
		t.Fatalf("state %q", a.State)
	}
	if _, err := e.d.CloseApply(reqCtx(t)); !errors.Is(err, ErrNoOpenApply) {
		t.Errorf("CloseApply after a good apply: %v, want ErrNoOpenApply", err)
	}
	if a, _ := e.d.Apply(); a.Result != ResultApplied {
		t.Errorf("result %q", a.Result)
	}
}

// crc16 is XMODEM's CRC (polynomial 0x1021, start 0).
func crc16(data []byte) uint16 {
	var c uint16
	for _, b := range data {
		c ^= uint16(b) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// noEndRecord is a net.Conn that spoils the end record of the image
// text as it passes (its ':' becomes 'X', the frame's CRC is made
// again), so the sim's bootloader sees a transfer without an end record
// and answers it with its BAD FORMAT.
type noEndRecord struct {
	net.Conn
	block byte // the XMODEM block number that holds the end record's ':'
	pos   int  // its place in the block
}

func (c *noEndRecord) Write(p []byte) (int, error) {
	if len(p) == 3+xmodem.BlockSize+2 && p[0] == 0x01 && p[1] == c.block {
		q := bytes.Clone(p)
		body := q[3 : 3+xmodem.BlockSize]
		body[c.pos] = 'X'
		crc := crc16(body)
		q[3+xmodem.BlockSize], q[4+xmodem.BlockSize] = byte(crc>>8), byte(crc)
		return c.Conn.Write(q)
	}
	return c.Conn.Write(p)
}

func TestAdviceRollback(t *testing.T) {
	t.Parallel()
	text := bootloader.Text(gain30())
	off := bytes.LastIndexByte(text, ':')
	s := applySim(t, sim.Config{})
	var dials atomic.Int32
	e := startApply(t, s, nil, func(k *tuning) {
		k.restoreOpts.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var nd net.Dialer
			c, err := nd.DialContext(ctx, "tcp", addr)
			if err != nil || dials.Add(1) > 1 {
				return c, err // only the first transfer is spoiled
			}
			return &noEndRecord{Conn: c, block: byte(off/xmodem.BlockSize + 1), pos: off % xmodem.BlockSize}, nil
		}
	})
	got := confirmed(t, e.d, setGain)
	if got.State != ApplyOpen || got.Advice != "rollback" || !strings.Contains(got.Result, "refused") {
		t.Errorf("state %q, advice %q, result %q; want open, rollback, refused", got.State, got.Advice, got.Result)
	}
	// A rollback of the refused apply clears the advice and closes it.
	waitFor(t, "reports after the refused transfer", func() bool { return e.d.Status().Reporting })
	if err := e.d.RollbackApply(reqCtx(t), got.ID); err != nil {
		t.Fatalf("RollbackApply: %v", err)
	}
	if a := waitApplyEnd(t, e.d); a.Result != ResultRolledBack || a.Advice != "" {
		t.Errorf("result %q, advice %q", a.Result, a.Advice)
	}
}

// storeRecord writes an apply record of setGain on the fixture into st:
// state, the steps, the old image the fixture's and the new one gain30.
// A retry or rollback carries the advice "rollback", as after a
// transfer the bootloader refused.
func storeRecord(t *testing.T, st *store.Store, state ApplyState, steps ...string) Apply {
	t.Helper()
	return storeRecordWith(t, st, state, "apply", nil, steps...)
}

// storeRecordWith is storeRecord; fn, if not nil, changes the Apply last.
func storeRecordWith(t *testing.T, st *store.Store, state ApplyState, action string, fn func(*Apply), steps ...string) Apply {
	t.Helper()
	f := applyFixture(t)
	a := Apply{
		ID:       "abc234",
		State:    state,
		Action:   action,
		Firmware: "3.2",
		Changes:  []ApplyChange{{Path: "Alpha/Gain", Old: "12.5%", New: "30.0%"}},
		Power:    PowerActive,
	}
	for _, s := range steps {
		a.Steps = append(a.Steps, ApplyStep{At: time.Now(), Text: s})
	}
	if state == ApplyOpen {
		a.Result = "partly written: the transfer was cut after block 4 of 91"
		a.Message = a.Result
	}
	if action == "retry" || action == "rollback" {
		a.Advice = "rollback"
	}
	if fn != nil {
		fn(&a)
	}
	doc, err := json.Marshal(applyDoc{Apply: a, Sets: []ApplySet{setGain}, MCu: f.MCu, MCm: f.MCm})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveApply(context.Background(), store.ApplyRecord{
		ID: a.ID, State: string(state), OldImage: f.Image, NewImage: gain30(), Doc: doc, Updated: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return a
}

// startWith runs a daemon on s with st as its store, then tune. Its
// dials of port 23 (also those of tune) wait until gate is closed, so a
// test sees the record before the first session.
func startWith(t *testing.T, s *sim.Server, st *store.Store, reg *prometheus.Registry, gate chan struct{}, tune ...func(*tuning)) applyEnv {
	t.Helper()
	wait := func(k *tuning) {
		dial := k.dial
		k.dial = func(ctx context.Context, addr string) (*leva.Conn, error) {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return dial(ctx, addr)
		}
	}
	return runApplyDaemon(t, s, func(c *Config) {
		c.Store = st
		if reg != nil { // a nil *Registry in the interface is not nil
			c.Registry = reg
		}
	}, append(tune, wait)...)
}

func TestStartRunning(t *testing.T) {
	t.Parallel()
	partly := gain30()
	copy(partly[0x10:], applyImage()[0x10:]) // the checksum new, the rest old
	for _, tc := range []struct {
		name    string
		action  string
		steps   []string
		image   []byte // the sim's image
		state   ApplyState
		result  string // closed: the result; open: in the reason
		message string
		mcm     int    // MCm sent
		advice  string // Advice afterwards
		entered bool   // the record carries the marker Entered
	}{
		{
			name: "nothing was sent", action: "apply", image: gain30(),
			state: ApplyClosed, result: ResultNotApplied,
			message: "not applied: nothing was sent (medewid stopped)",
		},
		{
			// The apply was open before the retry: it stays open.
			name: "a retry that sent nothing", action: "retry", image: gain30(),
			state:   ApplyOpen,
			result:  "retry not sent: medewid stopped; the apply is still open",
			message: "retry not sent: medewid stopped; the apply is still open",
			advice:  "rollback",
		},
		{
			name: "a rollback that sent nothing", action: "rollback", image: gain30(),
			state:   ApplyOpen,
			result:  "rollback not sent: medewid stopped; the apply is still open",
			message: "rollback not sent: medewid stopped; the apply is still open",
			advice:  "rollback",
		},
		// Records from before the marker: the step's text counts.
		{
			name: "the new image", action: "apply", steps: []string{stepEnteredBefore}, image: gain30(),
			state: ApplyClosed, result: ResultApplied, message: msgApplied, mcm: 1,
		},
		{
			name: "the old image", action: "apply", steps: []string{stepEnteredBefore}, image: applyImage(),
			state: ApplyOpen, result: "MCm: ", message: "MCm: ", mcm: 1,
		},
		{
			name: "partly written", action: "apply", steps: []string{stepEnteredBefore}, image: partly,
			state: ApplyOpen, result: "MCm: ", message: "MCm: ", mcm: 1,
		},
		{
			name: "a rollback that ended", action: "rollback", steps: []string{stepEnteredBefore}, image: applyImage(),
			state: ApplyClosed, result: ResultRolledBack, message: msgRolledBack, mcm: 1,
		},
		{
			// The marker counts, not the step's words: a later medewid
			// may word the step otherwise.
			name: "the step worded otherwise", action: "apply", steps: []string{"entering the bootloader"},
			entered: true, image: gain30(),
			state: ApplyClosed, result: ResultApplied, message: msgApplied, mcm: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, sim.Config{})
			s.SetImage(tc.image)
			st := openStore(t)
			storeRecordWith(t, st, ApplyRunning, tc.action, func(a *Apply) { a.Entered = tc.entered }, tc.steps...)
			gate := make(chan struct{})
			e := startWith(t, s, st, nil, gate)
			waitFor(t, "the record", func() bool { _, ok := e.d.Apply(); return ok })
			if a, _ := e.d.Apply(); tc.steps != nil && a.State != ApplyRunning {
				t.Errorf("before the first session the record is %q, want running", a.State)
			}
			close(gate)
			got := waitApplyEnd(t, e.d)
			if got.State != tc.state || !strings.Contains(got.Result, tc.result) || !strings.Contains(got.Message, tc.message) {
				t.Errorf("state %q, result %q, message %q, findings %q; want %q, %q, %q", got.State, got.Result, got.Message, got.Findings, tc.state, tc.result, tc.message)
			}
			if got.ID != "abc234" || got.Advice != tc.advice {
				t.Errorf("id %q, advice %q; want abc234, %q", got.ID, got.Advice, tc.advice)
			}
			waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
			if tc.state == ApplyOpen {
				if _, err := e.d.SetPower(reqCtx(t), PowerEco); !errors.Is(err, ErrApplyOpen) {
					t.Errorf("SetPower: %v, want ErrApplyOpen", err)
				}
			}
			if _, m := dumpsSent(s); m != tc.mcm {
				t.Errorf("MCm sent %d times, want %d", m, tc.mcm)
			}
			stored, rec := storedApply(t, e.st)
			sameJSON(t, "the stored record and Apply()", stored, got)
			if rec.State != string(tc.state) {
				t.Errorf("stored state %q", rec.State)
			}
			bootConns(t, s, 0)
			if !bytes.Equal(s.Image(), tc.image) {
				t.Error("the sim's image changed")
			}
		})
	}
}

// While the start-up has not decided, the record is running: a plan is
// refused, and so are a release and a power switch.
func TestStartRunningRefuses(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	s.SetImage(gain30())
	st := openStore(t)
	storeRecord(t, st, ApplyRunning, stepEntering)
	gate := make(chan struct{})
	e := startWith(t, s, st, nil, gate)
	waitFor(t, "the record", func() bool { _, ok := e.d.Apply(); return ok })
	if _, err := e.d.PlanApply(reqCtx(t), nil, false); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("PlanApply: %v, want ErrApplyRunning", err)
	}
	if _, err := e.d.Release(reqCtx(t), time.Now().Add(time.Hour)); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("Release: %v, want ErrApplyRunning", err)
	}
	if err := e.d.RetryApply(reqCtx(t), "abc234"); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("RetryApply: %v, want ErrApplyRunning", err)
	}
	close(gate)
	if a := waitApplyEnd(t, e.d); a.Result != ResultApplied {
		t.Errorf("result %q", a.Result)
	}
	bootConns(t, s, 0)
}

// The machine does not report after a restart: the record is open after
// tuning.backWait.
func TestStartRunningNotBack(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	st := openStore(t)
	storeRecord(t, st, ApplyRunning, stepEntering)
	var (
		clk    atomic.Pointer[testClock]
		failed atomic.Bool
	)
	gate := make(chan struct{})
	e := startWith(t, s, st, nil, gate, func(k *tuning) {
		k.dial = func(context.Context, string) (*leva.Conn, error) {
			if failed.CompareAndSwap(false, true) {
				clk.Load().Advance(3*time.Minute + time.Second)
			}
			return nil, errors.New("test: port 23 stays closed")
		}
	})
	clk.Store(e.clk)
	close(gate)
	got := waitApplyEnd(t, e.d)
	if got.State != ApplyOpen || got.Result != "the machine did not come back within 3 minutes" {
		t.Errorf("state %q, result %q", got.State, got.Result)
	}
	bootConns(t, s, 0)
}

func TestStartOpen(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	st := openStore(t)
	want := storeRecord(t, st, ApplyOpen, stepEntering, "partly written: the transfer was cut after block 4 of 91")
	reg := prometheus.NewRegistry()
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, reg, gate)
	waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
	a, ok := e.d.Apply()
	if !ok || a.State != ApplyOpen || a.ID != want.ID || a.Result != want.Result {
		t.Errorf("Apply() = %q %q %q, %v", a.State, a.ID, a.Result, ok)
	}
	if st := e.d.Status(); st.Apply == nil || st.Apply.State != ApplyOpen {
		t.Errorf("Status().Apply = %+v", st.Apply)
	}
	if v := val(t, reg, "medewi_apply_open"); v != 1 {
		t.Errorf("medewi_apply_open = %v, want 1", v)
	}
	if _, err := e.d.PlanApply(reqCtx(t), nil, false); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("PlanApply: %v, want ErrApplyOpen", err)
	}
	if _, m := dumpsSent(s); m != 0 {
		t.Errorf("MCm sent %d times", m)
	}
	bootConns(t, s, 0)
}

func TestApplyMetrics(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{XmodemFault: cutBlock5})
	reg := prometheus.NewRegistry()
	e := startApply(t, s, func(c *Config) { c.Registry = reg }, func(k *tuning) {
		k.restoreOpts.Sender = xmodem.Sender{Retries: 2}
	})
	if v := val(t, reg, "medewi_apply_open"); v != 0 {
		t.Errorf("medewi_apply_open before = %v, want 0", v)
	}
	if a := confirmed(t, e.d, setGain); a.State != ApplyOpen {
		t.Fatalf("state %q", a.State)
	}
	if v := val(t, reg, "medewi_apply_open"); v != 1 {
		t.Errorf("medewi_apply_open while open = %v, want 1", v)
	}
	if _, err := e.d.CloseApply(reqCtx(t)); err != nil {
		t.Fatal(err)
	}
	if v := val(t, reg, "medewi_apply_open"); v != 0 {
		t.Errorf("medewi_apply_open after the close = %v, want 0", v)
	}
	if v := val(t, reg, "medewi_applies_total", "result", ResultClosedByHand); v != 1 {
		t.Errorf("medewi_applies_total{result=closed-by-hand} = %v, want 1", v)
	}
}

// A good apply counts its result once.
func TestApplyMetricsApplied(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	reg := prometheus.NewRegistry()
	e := startApply(t, s, func(c *Config) { c.Registry = reg })
	if a := confirmed(t, e.d, setGain); a.Result != ResultApplied {
		t.Fatalf("result %q", a.Result)
	}
	if v := val(t, reg, "medewi_applies_total", "result", ResultApplied); v != 1 {
		t.Errorf("medewi_applies_total{result=applied} = %v, want 1", v)
	}
	if v := val(t, reg, "medewi_apply_open"); v != 0 {
		t.Errorf("medewi_apply_open = %v, want 0", v)
	}
}

// The record's dumps survive the store byte for byte: the MCu prints its
// degree sign in Latin-1, which is no valid UTF-8.
func TestApplyDocKeepsBytes(t *testing.T) {
	t.Parallel()
	in := applyDoc{MCu: []string{applyLeaf("Temp", "-\xb0")}, MCm: applyFixture(t).MCm}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out applyDoc
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.MCu, in.MCu) || !slices.Equal(out.MCm, in.MCm) {
		t.Errorf("MCu %q, want %q; MCm equal %v", out.MCu, in.MCu, slices.Equal(out.MCm, in.MCm))
	}
}

// A retry whose transfer does not start leaves the apply open, with its
// id and its advice.
func TestRetryNotSent(t *testing.T) {
	t.Parallel()
	text := bootloader.Text(gain30())
	off := bytes.LastIndexByte(text, ':')
	s := applySim(t, sim.Config{})
	var dials atomic.Int32
	e := startApply(t, s, nil, func(k *tuning) {
		k.restoreOpts.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
			if dials.Add(1) > 1 {
				return nil, errors.New("test: no answer")
			}
			var nd net.Dialer
			c, err := nd.DialContext(ctx, "tcp", addr)
			if err != nil {
				return nil, err
			}
			return &noEndRecord{Conn: c, block: byte(off/xmodem.BlockSize + 1), pos: off % xmodem.BlockSize}, nil
		}
	})
	first := confirmed(t, e.d, setGain)
	if first.State != ApplyOpen || first.Advice != "rollback" {
		t.Fatalf("state %q, advice %q", first.State, first.Advice)
	}
	waitFor(t, "reports after the refused transfer", func() bool { return e.d.Status().Reporting })
	if err := e.d.RetryApply(reqCtx(t), first.ID); err != nil {
		t.Fatalf("RetryApply: %v", err)
	}
	got := waitApplyEnd(t, e.d)
	want := "retry not sent: the bootloader port did not answer: test: no answer; the apply is still open"
	if got.State != ApplyOpen || got.ID != first.ID || got.Advice != "rollback" || got.Result != want || got.Message != want {
		t.Errorf("state %q, id %q, advice %q, result %q, message %q; want open, %q, rollback, %q", got.State, got.ID, got.Advice, got.Result, got.Message, first.ID, want)
	}
	// The first reason stays, also through a second retry that sends nothing.
	if first.FirstOpen == "" || first.FirstOpen != first.Result || got.FirstOpen != first.FirstOpen {
		t.Errorf("FirstOpen %q, then %q; want the first result %q both times", first.FirstOpen, got.FirstOpen, first.Result)
	}
	waitFor(t, "reports after the retry", func() bool { return e.d.Status().Reporting })
	if err := e.d.RetryApply(reqCtx(t), first.ID); err != nil {
		t.Fatalf("second RetryApply: %v", err)
	}
	got = waitApplyEnd(t, e.d)
	if got.State != ApplyOpen || got.Result != want || got.FirstOpen != first.FirstOpen {
		t.Errorf("after the second retry: state %q, result %q, FirstOpen %q; want open, %q, %q", got.State, got.Result, got.FirstOpen, want, first.FirstOpen)
	}
	stored, rec := storedApply(t, e.st)
	sameJSON(t, "the stored record and Apply()", stored, got)
	if rec.State != "open" {
		t.Errorf("stored state %q", rec.State)
	}
	waitFor(t, "reports after the retry", func() bool { return e.d.Status().Reporting })
	if _, err := e.d.SetPower(reqCtx(t), PowerEco); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("SetPower: %v, want ErrApplyOpen", err)
	}
	if _, err := e.d.PlanApply(reqCtx(t), nil, false); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("PlanApply: %v, want ErrApplyOpen", err)
	}
	if n := dials.Load(); n != 3 {
		t.Errorf("restore dials %d, want 3", n)
	}
	bootConns(t, s, 1)
}

// A record stored before FirstOpen existed reads as before; an open one
// takes its result as the first reason, and a retry keeps it.
func TestStartOpenOldRecord(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	st := openStore(t)
	want := storeRecord(t, st, ApplyOpen, stepEntering, "partly written: the transfer was cut after block 4 of 91")
	rec, ok, err := st.Apply(context.Background())
	if err != nil || !ok {
		t.Fatalf("Apply: %v, %v", ok, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Doc, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc["Apply"].(map[string]any), "FirstOpen")
	if rec.Doc, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveApply(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate, func(k *tuning) {
		k.restoreOpts.Dial = func(context.Context, string) (net.Conn, error) { return nil, errors.New("test: no answer") }
	})
	waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
	a, _ := e.d.Apply()
	if a.State != ApplyOpen || a.Result != want.Result || a.FirstOpen != want.Result {
		t.Errorf("Apply() = %q, result %q, FirstOpen %q; want open, %q, %q", a.State, a.Result, a.FirstOpen, want.Result, want.Result)
	}
	if err := e.d.RetryApply(reqCtx(t), want.ID); err != nil {
		t.Fatalf("RetryApply: %v", err)
	}
	got := waitApplyEnd(t, e.d)
	if got.State != ApplyOpen || got.FirstOpen != want.Result || got.Result == want.Result {
		t.Errorf("after the retry: state %q, result %q, FirstOpen %q; want open, a new result, FirstOpen %q", got.State, got.Result, got.FirstOpen, want.Result)
	}
	bootConns(t, s, 0)
}

// A rollback whose stop sees no idle banner sends nothing and leaves the
// apply open.
func TestRollbackNoBanner(t *testing.T) {
	t.Parallel()
	// Only the banner on connect: after "MC " no idle banner comes.
	s := applySim(t, sim.Config{BannerInterval: time.Hour})
	st := openStore(t)
	want := storeRecord(t, st, ApplyOpen, stepEntering, "partly written: the transfer was cut after block 4 of 91")
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate, func(k *tuning) { k.releaseBannerTimeout = 300 * time.Millisecond })
	waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
	if err := e.d.RollbackApply(reqCtx(t), want.ID); err != nil {
		t.Fatalf("RollbackApply: %v", err)
	}
	got := waitApplyEnd(t, e.d)
	msg := "rollback not sent: the machine did not go idle; the apply is still open"
	if got.State != ApplyOpen || got.ID != want.ID || got.Message != msg || got.Action != "rollback" {
		t.Errorf("state %q, id %q, message %q, action %q; want open, %q, %q", got.State, got.ID, got.Message, got.Action, want.ID, msg)
	}
	if _, rec := storedApply(t, e.st); rec.State != "open" {
		t.Errorf("stored state %q", rec.State)
	}
	bootConns(t, s, 0)
}

// The changes keep a degree sign through the store: Old is the MCu's
// value made UTF-8, New takes its unit.
func TestChangesRoundTrip(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	_, changes, err := edit(applyLayout, backup.ParseMCu(f.MCu), f.Image, []ApplySet{{Path: "Alpha/Temp", Value: "92"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Old != "-°" || changes[0].New != "92°" {
		t.Fatalf("changes %+v", changes)
	}
	st := openStore(t)
	d := New(daemonConfig("127.0.0.1:1", st))
	e := &applyEntry{
		Apply: Apply{ID: "abc234", State: ApplyOpen, Firmware: "3.2", Changes: changes},
		mcu:   f.MCu, mcm: f.MCm, old: f.Image, img: f.Image,
	}
	if err := d.saveApply(e, e.Apply); err != nil {
		t.Fatal(err)
	}
	if stored, _ := storedApply(t, st); !slices.Equal(stored.Changes, changes) {
		t.Errorf("stored changes %+v, want %+v", stored.Changes, changes)
	}
}

// Connected without a report: the close says so.
func TestCloseNoReport(t *testing.T) {
	t.Parallel()
	// Another XML name: the daemon connects but never starts reports.
	s := applySim(t, sim.Config{Responses: map[string][]string{"MC?": {"XML=other"}}})
	st := openStore(t)
	storeRecord(t, st, ApplyOpen, stepEntering)
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate)
	waitFor(t, "connected", func() bool { return e.d.Status().Connected })
	got, err := e.d.CloseApply(reqCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if msg := "not read: medewid has no report from the machine yet"; got.State != ApplyClosed || got.Message != msg {
		t.Errorf("state %q, message %q; want closed, %q", got.State, got.Message, msg)
	}
	if _, m := dumpsSent(s); m != 0 {
		t.Errorf("MCm sent %d times", m)
	}
}

// A close whose record write fails twice is refused: the apply stays
// open in the store and in memory.
func TestCloseStoreFails(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	st := openStore(t)
	want := storeRecord(t, st, ApplyOpen, stepEntering)
	var failing atomic.Bool
	reg := prometheus.NewRegistry()
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, reg, gate, func(k *tuning) {
		k.applyStoreWrite = func(ctx context.Context, write func(context.Context) error) error {
			if failing.Load() {
				return errors.New("disk full")
			}
			return write(ctx)
		}
	})
	waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
	failing.Store(true)
	if _, err := e.d.CloseApply(reqCtx(t)); !errors.Is(err, ErrApplyStore) {
		t.Errorf("CloseApply: %v, want ErrApplyStore", err)
	}
	if a, _ := e.d.Apply(); a.State != ApplyOpen || a.Message != want.Message {
		t.Errorf("Apply() = %q, %q", a.State, a.Message)
	}
	if st := e.d.Status(); st.Apply == nil || st.Apply.State != ApplyOpen {
		t.Errorf("Status().Apply = %+v", st.Apply)
	}
	if _, rec := storedApply(t, e.st); rec.State != "open" {
		t.Errorf("stored state %q", rec.State)
	}
	if v := val(t, reg, "medewi_apply_open"); v != 1 {
		t.Errorf("medewi_apply_open = %v, want 1", v)
	}
	if _, err := e.d.SetPower(reqCtx(t), PowerEco); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("SetPower: %v, want ErrApplyOpen", err)
	}
	failing.Store(false)
	if got, err := e.d.CloseApply(reqCtx(t)); err != nil || got.State != ApplyClosed {
		t.Errorf("CloseApply again: %q, %v", got.State, err)
	}
}

// A record the start-up cannot read stops Run with an error that names
// it; Run never dials.
func TestStartBadRecord(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	if err := st.SaveApply(context.Background(), store.ApplyRecord{
		ID: "abc234", State: "open", Doc: []byte("{not json"), Updated: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	d := New(daemonConfig("127.0.0.1:1", st))
	var dials atomic.Int32
	d.tn.dial = func(context.Context, string) (*leva.Conn, error) {
		dials.Add(1)
		return nil, errors.New("test: no dial")
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitLong)
	defer cancel()
	err := d.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "apply record") {
		t.Errorf("Run = %v, want an error naming the apply record", err)
	}
	if n := dials.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
}

// In every write of the record the marker Entered is set exactly when
// the steps hold stepEntering: a retry clears both, the transfer sets
// both in one write.
func TestEnteredMarker(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	s.SetImage(applyImage())
	st := openStore(t)
	storeRecordWith(t, st, ApplyOpen, "apply", func(a *Apply) { a.Entered = true }, stepEntering)
	type write struct {
		state         string
		entered, step bool
	}
	var (
		mu     sync.Mutex
		writes []write
	)
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate, func(k *tuning) {
		k.applyStoreWrite = func(ctx context.Context, w func(context.Context) error) error {
			if err := w(ctx); err != nil {
				return err
			}
			a, rec := storedApply(t, st)
			mu.Lock()
			writes = append(writes, write{rec.State, a.Entered, slices.Contains(stepTexts(a), stepEntering)})
			mu.Unlock()
			return nil
		}
	})
	waitFor(t, "reports", func() bool { return e.d.Status().Reporting })
	if err := e.d.RetryApply(reqCtx(t), "abc234"); err != nil {
		t.Fatalf("RetryApply: %v", err)
	}
	if got := waitApplyEnd(t, e.d); got.State != ApplyClosed || got.Result != ResultApplied {
		t.Errorf("state %q, result %q", got.State, got.Result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) < 2 || writes[0].state != "running" || writes[0].entered || !writes[len(writes)-1].entered {
		t.Errorf("writes %+v: want the retry's first unmarked, the last marked", writes)
	}
	for i, w := range writes {
		if w.entered != w.step {
			t.Errorf("write %d %+v: the marker and the step disagree", i, w)
		}
	}
}
