// Package daemon is medewid's core: it owns the single connection to the
// machine, reconnects with backoff, gates the report stream on a spec-name
// handshake, feeds report lines to the watch detector and the brew recorder,
// stores brews, and publishes a Status snapshot. A single command worker
// runs power changes, settings dumps and display samples on the same
// connection. The machine's "[READY]" notice sets MachineReady. With
// Config.Raw set, each connection's raw traffic goes to a rawlog session
// (dump replies are never logged), where marks are noted too. Release
// gives the machine up until a time or a Reclaim: while released the daemon
// sends nothing and does not dial; the release is persisted in the store and
// survives restarts.
//
// The only strings it sends are the handshake and stream commands "MC?",
// "MCr" and "MC ", the display mirror "MC@", the dumps "MCu" and "MCm", and
// the power toggles "MCa", "MCe" and "MCE". The one exception is an apply
// (ConfirmApply, and RetryApply and RollbackApply on an open one): it
// ends the session as a release does and sends an EEPROM image (the
// edited one, or the old one for a rollback) to the bootloader port
// through restore.Send, so through bootloader.Restore. The daemon's own
// code writes no byte to that connection.
//
// Beside that, with Config.WifiAddr set, it reads GET /mqtt of the
// machine's Wifi chip for the signal strength, not during a release or an
// apply.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/rawlog"
	"github.com/thomasbach-dev/medewi/restore"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/watch"
)

const (
	defaultSettle     = 1500 * time.Millisecond
	defaultMinBackoff = time.Second
	defaultMaxBackoff = 10 * time.Second
	defaultDisplayFor = 500 * time.Millisecond

	stopTimeout  = 2 * time.Second        // bound on the final "MC "
	storeTimeout = 5 * time.Second        // bound on each store call
	mcqIdleGap   = 300 * time.Millisecond // MC? reply collection gap
	pollConn     = 250 * time.Millisecond // liveness poll while degraded
	downReminder = time.Hour              // "still unreachable" at info at most this often
)

// tuning holds a Daemon's internal timings and test seams. Each Daemon has
// its own copy, so tests shrink them per daemon and run in parallel.
type tuning struct {
	// MC? handshake: the machine swallows commands sent too early, so it
	// is retried mcqTries times, mcqSpacing start-to-start (also the
	// first-line timeout).
	mcqTries   int
	mcqSpacing time.Duration
	// readyTimeout bounds WaitReady per connection attempt.
	readyTimeout time.Duration
	// reportStallTimeout ends a session whose report stream has gone
	// silent: the stream runs ~4/s in every power state, so silence means a
	// dead link, a power-cycled machine or another client's "MC " (stream
	// toggles are global).
	reportStallTimeout time.Duration
	// Command worker: verifyTimeout bounds the verify-after-write poll.
	verifyTimeout, verifyPoll time.Duration
	// sendPower sends a power command (MCa, MCe, MCE) with the
	// connection's own Command timings; tests shorten the wait for a
	// first reply line, which the simulator never sends.
	sendPower func(ctx context.Context, conn *leva.Conn, cmd string) error
	// Dumps: MCm/MCu replies pause mid-stream, hence the idle gap.
	dumpFirstLine, dumpIdleGap time.Duration
	// releaseBannerTimeout bounds the wait for the idle banner after the
	// release's "MC " (banners come about once a second).
	releaseBannerTimeout time.Duration
	// dialTimeout bounds each connect attempt: a dial to a switched-off
	// machine can hang instead of failing, delaying the next one.
	dialTimeout time.Duration

	// dial connects to the machine; tests make it hang.
	dial func(ctx context.Context, addr string) (*leva.Conn, error)
	// sessionEnding runs as a session's end is derived; tests land a
	// release there.
	sessionEnding func()
	// startReports starts the report stream of a session; tests cancel
	// the session inside it.
	startReports func(ctx context.Context, conn *leva.Conn) (<-chan []byte, error)
	// releaseStoreWrite runs a release store write; tests make it fail.
	releaseStoreWrite func(ctx context.Context, write func(context.Context) error) error
	// afterReleaseWrite runs between a release store write and the
	// matching state update; tests widen that window.
	afterReleaseWrite func()

	// sampleTime gives the time of the report line being handled: a brew's
	// start, its points, the coast and quiet windows. Tests step it.
	sampleTime func() time.Time
	// now is the clock of the apply: a plan's end, a frame's age.
	now func() time.Time
	// layoutFor gives the EEPROM layout of a firmware version.
	layoutFor func(string) (backup.Layout, bool)
	// planTTL is how long a plan is good for; frameMaxAge is how old an
	// LCD frame may be for the program check.
	planTTL, frameMaxAge time.Duration
	// newID makes the id of a plan.
	newID func() string
	// backWait bounds the wait for the machine after an apply's transfer.
	backWait time.Duration
	// restoreOpts are the options of the apply's restore.Send; tests
	// shorten the sender and replace the dial.
	restoreOpts restore.Options
	// applyStoreWrite runs an apply record write; tests make it fail.
	applyStoreWrite func(ctx context.Context, write func(context.Context) error) error
	// waitQuiet waits until the line was quiet for gap after a damaged
	// dump (leva.Conn.WaitQuiet); tests watch it.
	waitQuiet func(ctx context.Context, conn *leva.Conn, gap time.Duration) error
	// displayTicks gives the display sampler's ticks and their stop;
	// displayTicked runs after each tick with whether it tried a sample.
	// Tests tick by hand.
	displayTicks  func(every time.Duration) (<-chan time.Time, func())
	displayTicked func(sampled bool)
	// wifiTicks gives the Wifi poll's ticks and their stop; wifiPolled runs
	// after each poll, a skipped one too. wifiTimeout bounds one request.
	wifiTicks   func(every time.Duration) (<-chan time.Time, func())
	wifiPolled  func()
	wifiTimeout time.Duration
}

func defaultTuning() tuning {
	return tuning{
		mcqTries:             3,
		mcqSpacing:           2 * time.Second,
		readyTimeout:         10 * time.Second,
		reportStallTimeout:   10 * time.Second,
		verifyTimeout:        10 * time.Second,
		verifyPoll:           250 * time.Millisecond,
		sendPower:            sendPower,
		dumpFirstLine:        leva.DumpFirstLine,
		dumpIdleGap:          leva.DumpIdleGap,
		releaseBannerTimeout: 3 * time.Second,
		dialTimeout:          time.Minute,
		dial:                 func(ctx context.Context, addr string) (*leva.Conn, error) { return leva.Dial(ctx, addr) },
		sessionEnding:        func() {},
		startReports:         func(ctx context.Context, conn *leva.Conn) (<-chan []byte, error) { return conn.StartReports(ctx) },
		releaseStoreWrite:    func(ctx context.Context, write func(context.Context) error) error { return write(ctx) },
		afterReleaseWrite:    func() {},
		sampleTime:           time.Now,
		now:                  time.Now,
		layoutFor:            backup.LayoutFor,
		planTTL:              15 * time.Minute,
		frameMaxAge:          30 * time.Second,
		newID:                newApplyID,
		waitQuiet:            func(ctx context.Context, conn *leva.Conn, gap time.Duration) error { return conn.WaitQuiet(ctx, gap) },
		backWait:             3 * time.Minute,
		applyStoreWrite:      func(ctx context.Context, write func(context.Context) error) error { return write(ctx) },
		displayTicks: func(every time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(every)
			return t.C, t.Stop
		},
		displayTicked: func(bool) {},
		wifiTicks: func(every time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(every)
			return t.C, t.Stop
		},
		wifiPolled:  func() {},
		wifiTimeout: wifiTimeout,
	}
}

// sendPower is tuning.sendPower's default: conn.Command.
func sendPower(ctx context.Context, conn *leva.Conn, cmd string) error {
	_, err := conn.Command(ctx, cmd)
	return err
}

// Config configures a Daemon. Zero durations and zero Brew/Watch configs
// select the defaults.
type Config struct {
	Addr string // machine command port, host:port
	// BootloaderAddr is the machine's bootloader port, for an apply
	// (default: Addr's host with port 2323, restore.BootloaderAddr).
	BootloaderAddr string
	Spec           *leva.RecordSpec // parsed vendor XML
	SpecName       string           // must equal the machine's MC? "XML=" value
	Store          *store.Store
	Brew           brew.Config
	Watch          watch.Config
	// EventExec, if set, runs via /bin/sh -c for each detector event.
	EventExec string
	// Settle is WaitReady's settle time (default 1.5 s).
	Settle time.Duration
	// BackoffMin and BackoffMax bound the reconnect delay, which doubles
	// per failed attempt (defaults 1 s and 10 s). The cap bounds how late a
	// power-on is noticed: a cold boiler reaches its setpoint in 3–4 min.
	BackoffMin, BackoffMax time.Duration
	// DisplayEvery, if positive, samples the LCD mirror this often for
	// DisplayFor (default 500 ms) between reports, not during a shot or a
	// flush; zero disables sampling.
	DisplayEvery, DisplayFor time.Duration
	// WifiAddr is the web interface of the machine's Wifi chip, host:port,
	// polled for the signal strength every WifiEvery; an empty address or a
	// zero interval disables it. It must not be a port of the serial line.
	WifiAddr  string
	WifiEvery time.Duration
	// Registry receives the Prometheus metrics; nil disables them.
	Registry prometheus.Registerer
	// Raw logs the raw machine traffic of every session; nil disables it.
	Raw *rawlog.Log
}

// Daemon owns the machine connection. Create it with New and start it with Run.
type Daemon struct {
	cfg Config
	tn  tuning // set before Run; read-only afterwards

	mu   sync.RWMutex // guards st, conn, rs and sess
	st   Status
	conn *leva.Conn      // set while st.Connected; the worker's connection
	rs   *rawlog.Session // the current session's raw log, for marks; nil if none
	sess *sessionHandle  // the running session, from before Dial to its end; nil if none

	wake chan struct{} // buffer 1: a release or reclaim nudges the reconnect loop
	// releaseMu serialises each release store access with its state update
	// (Release, Reclaim, Run's startup read), so the two never diverge.
	releaseMu sync.Mutex
	// lastBrewMu serialises refreshLastBrew's read and set, so an older
	// read never overwrites a newer one.
	lastBrewMu sync.Mutex

	// readLabels are the trimmed slot labels of the last machine read and
	// readProfiles their profile ids; haveRead says there is one. selected
	// is the last trimmed selected profile label of the stream ("" if none,
	// masked or empty). All four are guarded by mu.
	readLabels   []string
	readProfiles []*int64
	haveRead     bool
	selected     string

	ap applyState // the plan and the apply record
	// applyHold, under mu, keeps the daemon off port 23 while an apply
	// hands the machine to the bootloader: no session starts, the
	// reconnect loop does not dial, the worker runs no request.
	applyHold bool
	runCtx    context.Context // Run's ctx; set before the worker starts
	applyWG   sync.WaitGroup  // the running apply (runApply)

	reqs       chan *request // to the command worker
	workerDone chan struct{} // closed when the worker has exited

	// Owned by the Run goroutine.
	det    *watch.Detector
	rec    *brew.Recorder
	brewID int64     // row of the open brew; 0 if none or BeginBrew failed
	brewAt time.Time // its started_at, the base of the points' t_ms

	hooks        sync.WaitGroup // running event hooks
	decodeErrors atomic.Uint64  // report lines skipped (checksum or decode)
	met          *metrics
	attempts     int    // Dial calls so far; Run goroutine only
	down         outage // failed dials since the last successful one; Run goroutine only
}

// New returns a Daemon for cfg with defaults applied.
func New(cfg Config) *Daemon {
	if cfg.Settle <= 0 {
		cfg.Settle = defaultSettle
	}
	if cfg.BackoffMin <= 0 {
		cfg.BackoffMin = defaultMinBackoff
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = defaultMaxBackoff
	}
	cfg.BackoffMax = max(cfg.BackoffMax, cfg.BackoffMin)
	if cfg.BootloaderAddr == "" {
		cfg.BootloaderAddr, _ = restore.BootloaderAddr(cfg.Addr) // "" if Addr has no port: an apply is refused
	}
	if cfg.DisplayFor <= 0 {
		cfg.DisplayFor = defaultDisplayFor
	}
	if cfg.Brew == (brew.Config{}) {
		cfg.Brew = brew.DefaultConfig()
	}
	if cfg.Watch == (watch.Config{}) {
		cfg.Watch = watch.DefaultConfig()
	}
	rec := brew.NewRecorder(cfg.Brew)
	rec.NewSession()
	return &Daemon{
		cfg:        cfg,
		tn:         defaultTuning(),
		st:         Status{Power: PowerUnknown},
		reqs:       make(chan *request),
		wake:       make(chan struct{}, 1),
		workerDone: make(chan struct{}),
		det:        watch.NewDetector(cfg.Watch),
		rec:        rec,
		met:        newMetrics(cfg.Registry),
		down:       outage{every: downReminder},
	}
}

// Run closes brews left open by a crash, reads the persisted release and
// the apply record (see loadApply), then connects and reconnects until
// ctx is done, waiting out any release before each dial. Before
// returning it stops the report stream (bounded by 2 s), closes the
// connection, stores any brew Recorder.Abort returns and waits for
// running event hooks. Store errors are logged, never fatal, with one
// exception: Run fails when it cannot read the release or the apply
// record (it never dials while either is unknown), and on a config
// without Spec or Store.
func (d *Daemon) Run(ctx context.Context) error {
	if d.cfg.Spec == nil || d.cfg.Store == nil {
		close(d.workerDone) // requests fail instead of waiting for a worker
		return errors.New("daemon: Config.Spec and Config.Store are required")
	}
	defer d.hooks.Wait()

	sctx, cancel := storeCtx(ctx)
	if n, err := d.cfg.Store.CloseDangling(sctx); err != nil {
		slog.Error("closing dangling brews", "err", err)
	} else if n > 0 {
		slog.Warn("marked brews left open by a crash as truncated-crash", "count", n)
	}
	d.releaseMu.Lock()
	until, released, err := d.cfg.Store.Release(sctx)
	cancel()
	if err != nil {
		d.releaseMu.Unlock()
		close(d.workerDone)
		return fmt.Errorf("daemon: reading the machine release: %w", err)
	}
	if released && until.After(time.Now()) {
		slog.Info("machine released", "until", until.Local().Format(time.DateTime))
		d.update(func(s *Status) { s.ReleasedUntil = &until })
	}
	d.releaseMu.Unlock()
	// The apply record: an open one stays open; a running one is picked
	// up once the first session reports. Nothing goes to the bootloader.
	sctx, cancel = storeCtx(ctx)
	resume, err := d.loadApply(sctx)
	cancel()
	if err != nil {
		close(d.workerDone)
		return fmt.Errorf("daemon: reading the apply record: %w", err)
	}
	d.loadReadLabels()
	d.runCtx = ctx
	// Deferred before the worker's end, so it runs after it: no apply can
	// start once the worker is gone. A transfer is not cut by ctx; Run
	// returns after it.
	defer d.applyWG.Wait()
	go d.worker(ctx)
	defer func() { <-d.workerDone }()
	var wifi sync.WaitGroup
	wifi.Go(func() { d.wifiLoop(ctx) })
	defer wifi.Wait()
	if resume != nil {
		d.startResume(resume)
	}
	d.refreshLastBrew(ctx)
	d.checkFields()

	backoff := d.cfg.BackoffMin
	for {
		waited, ok := d.waitReleased(ctx)
		if !ok {
			return nil
		}
		if waited {
			backoff = d.cfg.BackoffMin
			d.down = outage{every: downReminder} // the release, not the machine, kept it away
		}
		if d.session(ctx) {
			backoff = d.cfg.BackoffMin
		}
		if !d.sleepWake(ctx, backoff) {
			return nil
		}
		backoff = min(backoff*2, d.cfg.BackoffMax)
	}
}

// checkFields warns once for each field name the spec lacks.
func (d *Daemon) checkFields() {
	have := make(map[string]bool, len(d.cfg.Spec.Values))
	for _, v := range d.cfg.Spec.Values {
		have[v.Name] = true
	}
	for _, n := range brew.FieldNames {
		if !have[n] {
			slog.Warn("spec lacks field; its value stays unknown", "field", n)
		}
	}
}

// session runs one connection from Dial to its end. It reports whether
// StartReports succeeded, which resets the reconnect backoff. It does not
// start while released or while an apply holds the machine; a Release or
// an apply ends it through sctx's cancel cause (errReleased, errApplying),
// and then it sends nothing unless reports had started, in which case it
// sends "MC " and checks for the idle banner.
func (d *Daemon) session(ctx context.Context) (started bool) {
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	h := &sessionHandle{cancel: cancel, done: make(chan struct{})}
	d.mu.Lock()
	if d.releasedNow() || d.applyHold {
		d.mu.Unlock()
		return false
	}
	d.sess = h
	d.mu.Unlock()
	// Deferred first, so it runs last: Release returns once everything below
	// has finished.
	defer func() {
		d.mu.Lock()
		d.sess = nil
		d.mu.Unlock()
		close(h.done)
	}()
	released := func() bool { return errors.Is(context.Cause(sctx), errReleased) }
	applying := func() bool { return errors.Is(context.Cause(sctx), errApplying) }

	if d.attempts++; d.attempts > 1 {
		d.met.reconnects.Inc()
	}
	dctx, dcancel := context.WithTimeout(sctx, d.tn.dialTimeout)
	conn, err := d.tn.dial(dctx, d.cfg.Addr) // dctx bounds only the connect
	dcancel()
	if err != nil {
		if sctx.Err() == nil {
			now := time.Now()
			lvl, reminder := d.down.fail(now)
			if reminder {
				slog.Info("machine still unreachable", "addr", d.cfg.Addr, "failed_dials", d.down.fails,
					"unreachable_for", d.down.unreachableFor(now).Round(time.Second), "err", err)
			} else {
				slog.Log(sctx, lvl, "dial failed", "addr", d.cfg.Addr, "err", err)
			}
		}
		return false
	}
	if n, dur, ok := d.down.end(time.Now()); ok {
		slog.Info("machine reachable again", "addr", d.cfg.Addr, "failed_dials", n,
			"unreachable_for", dur.Round(time.Second))
	}
	// Deferred in reverse: disconnected (and its conn.Close) runs first, the
	// tap is removed next, the raw session closes last. The final "MC " is
	// sent in the loop body before any of them runs, so it is logged.
	reporting := false // set once StartReports succeeded
	rs := d.cfg.Raw.Session()
	defer rs.Close()
	if d.cfg.Raw != nil {
		defer conn.Tap(rs.Tap)()
	}
	d.mu.Lock()
	d.rs = rs
	d.mu.Unlock()
	d.met.frags.attach(conn)
	// A brew cut off by the connection ending is lost, unless a release or a
	// clean shutdown ended the session. Derived at the end, so a shutdown
	// racing a lost connection still counts as a shutdown.
	defer func() {
		d.tn.sessionEnding()
		cut := brew.TruncatedLost
		switch {
		case released() || applying():
			cut = brew.TruncatedReleased
			if h.banner == nil { // no banner check ran
				// Before the reports nothing was sent and the banners
				// tell; after them no "MC " went out, so none is claimed.
				// An apply goes on only on the banner its own stop saw:
				// a cancel inside StartReports may leave a stream on.
				b := !reporting && conn.Banners() > 0 && !applying()
				h.banner = &b
			}
		case ctx.Err() != nil:
			cut = brew.TruncatedShutdown
		}
		d.disconnected(ctx, conn, cut)
	}()

	rctx, rcancel := context.WithTimeout(sctx, d.tn.readyTimeout)
	err = leva.WaitReady(rctx, conn, d.cfg.Settle)
	rcancel()
	switch {
	case sctx.Err() != nil: // released or shut down: nothing sent yet
		return false
	case errors.Is(err, context.DeadlineExceeded):
		// Banners are silent while reporting: the stream may still be on
		// from a daemon killed without "MC ". But a bootloader left up by
		// a cut transfer shares the serial line and shows no banner
		// either: there each byte presses a menu key. So "MC " goes out
		// only when this connection saw report records or display frames.
		if conn.StreamLines() == 0 {
			slog.Warn("machine not ready: no banner and no stream: sending nothing; reconnecting")
			return false
		}
		slog.Warn("machine not ready: no banner, but a stream: stopping it and reconnecting")
		d.stopReports(sctx, conn)
		return false
	case err != nil:
		slog.Warn("connection lost before ready", "err", err)
		return false
	}
	fw := leva.FirmwareVersion(conn.ID())
	d.update(func(s *Status) { s.Connected, s.Firmware = true, fw })
	d.mu.Lock()
	d.conn = conn
	d.mu.Unlock()
	slog.Info("connected", "addr", d.cfg.Addr, "firmware", fw)

	name, ok := d.xmlName(sctx, conn)
	if !ok {
		return false
	}
	rs.SetXML(name)
	if name != d.cfg.SpecName {
		slog.Error("machine XML does not match the loaded spec; not starting reports",
			"machine", name, "spec", d.cfg.SpecName)
		d.met.specMismatch.Set(1)
		d.update(func(s *Status) { s.SpecMismatch = true })
		d.holdUntilEnd(sctx, conn)
		return false
	}
	d.update(func(s *Status) { s.SpecOK = true })

	reports, err := d.tn.startReports(sctx, conn)
	if err != nil {
		if sctx.Err() == nil {
			slog.Warn("starting reports failed", "err", err)
		}
		return false
	}
	reporting = true
	slog.Info("reports started")
	samplerDone := make(chan struct{})
	if d.cfg.DisplayEvery > 0 {
		dctx, dcancel := context.WithCancel(sctx)
		defer dcancel()
		go func() {
			defer close(samplerDone)
			d.sampleDisplay(dctx, conn)
		}()
	} else {
		close(samplerDone)
	}
	stall := time.NewTimer(d.tn.reportStallTimeout)
	defer stall.Stop()
	// Both close with the connection; reports ending ends the session.
	notices, frames := conn.Notices(), conn.DisplayFrames()
	for {
		select {
		case <-sctx.Done():
			// A sample still in flight could send MC@ or MCr after "MC "
			// and leave the machine streaming; the sampler ends with sctx.
			<-samplerDone
			if released() || applying() {
				b := d.stopForRelease(ctx, conn, applying())
				h.banner = &b
			} else {
				d.stopReports(sctx, conn)
			}
			return true
		case <-stall.C:
			slog.Warn("report stream silent; reconnecting", "after", d.tn.reportStallTimeout)
			return true
		case line, ok := <-reports:
			if !ok {
				slog.Warn("connection lost", "err", conn.Err())
				return true
			}
			d.handle(ctx, line) // ctx, not sctx: a release must not kill event hooks
			stall.Reset(d.tn.reportStallTimeout)
		case n, ok := <-notices:
			if !ok {
				notices = nil
				continue
			}
			d.notice(ctx, n)
		case f, ok := <-frames:
			if !ok {
				frames = nil
				continue
			}
			d.frame(f)
		}
	}
}

// xmlName asks MC? up to tuning.mcqTries times, mcqSpacing apart, for the
// machine's "XML=" name. The machine swallows commands sent shortly after
// connect, so one unanswered MC? is normal.
func (d *Daemon) xmlName(ctx context.Context, conn *leva.Conn) (string, bool) {
	name, err := leva.QueryXMLName(ctx, conn, d.tn.mcqTries, d.tn.mcqSpacing, mcqIdleGap)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			slog.Warn("MC? failed", "err", err)
		}
		return "", false
	case name == "":
		slog.Warn("no XML= reply to MC?; reconnecting", "tries", d.tn.mcqTries)
		return "", false
	}
	return name, true
}

// holdUntilEnd keeps a spec-mismatched connection open, sending nothing,
// until ctx is done or the connection ends.
func (d *Daemon) holdUntilEnd(ctx context.Context, conn *leva.Conn) {
	t := time.NewTicker(pollConn)
	defer t.Stop()
	for conn.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
	slog.Warn("connection lost", "err", conn.Err())
}

// stopReports sends "MC " even when ctx is already done, bounded by stopTimeout.
func (d *Daemon) stopReports(ctx context.Context, conn *leva.Conn) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if err := conn.StopReports(sctx); err != nil {
		slog.Debug("stopping reports failed", "err", err)
	}
}

// disconnected closes conn, ends any open episode and resets the state.
// A pumping brew is stored with kind cut (why the session ended), a
// coasting one with its own kind.
func (d *Daemon) disconnected(ctx context.Context, conn *leva.Conn, cut brew.Kind) {
	d.mu.Lock()
	d.conn, d.st.Connected = nil, false // new requests are refused from here
	d.rs = nil
	d.met.status(d.st)
	d.mu.Unlock()
	_ = conn.Close() // aborts a request still running on conn
	d.met.frags.detach(conn)
	if sum := d.rec.Abort(cut); sum != nil {
		d.finish(ctx, *sum)
	}
	d.rec.NewSession() // a pump run found running at the next connect is waited out
	d.det = watch.NewDetector(d.cfg.Watch)
	d.update(func(s *Status) {
		*s = Status{
			Power: PowerUnknown, LastBrew: s.LastBrew, ReleasedUntil: s.ReleasedUntil,
			Apply: s.Apply, ReadRefusal: s.ReadRefusal,
		}
		d.selected = ""
	})
}

// handle processes one report line (CR+LF stripped).
func (d *Daemon) handle(ctx context.Context, raw []byte) {
	d.met.lines.Inc()
	payload, err := leva.VerifyChecksum(raw)
	if err != nil {
		d.decodeErrors.Add(1)
		d.met.decodeErrors.Inc()
		slog.Debug("report line skipped", "err", err)
		return
	}
	power := powerFromPayload(payload)
	rec, err := d.cfg.Spec.Decode(payload)
	if err != nil {
		d.decodeErrors.Add(1)
		d.met.decodeErrors.Inc()
		slog.Debug("report line skipped", "err", err)
		d.update(func(s *Status) {
			s.Power, s.Ready, s.Reporting = power, d.det.Ready() && power == PowerActive, true
		})
		return
	}
	for _, ev := range d.det.Feed(rec) {
		d.emit(ctx, ev)
	}

	smp := brew.SampleFrom(rec, payload, d.tn.sampleTime())
	res := d.rec.Feed(smp)
	sel := selectedLabel(rec)
	if res.Waiting {
		// It began before this session: its first part is a truncated brew
		// or was never seen. A second brew would count a second dose.
		slog.Info("the pump is running at the session's start; this run is not recorded")
	}
	// With both set, Closed is the previous brew and Points the new one's.
	if res.Closed != nil {
		d.finish(ctx, *res.Closed)
	}
	if res.Opened {
		d.begin(ctx, smp.At, d.reported(sel, smp.Setpoint))
	}
	if len(res.Points) > 0 && d.brewID != 0 {
		sctx, cancel := storeCtx(ctx)
		if err := d.cfg.Store.AddPoints(sctx, d.brewID, d.brewAt, res.Points); err != nil {
			slog.Error("storing brew points", "id", d.brewID, "err", err)
		}
		cancel()
	}
	if res.Water != nil {
		d.water(*res.Water)
	}

	if smp.Heat != nil {
		d.met.heaterPercent.Set(*smp.Heat)
	}
	ready, open := d.det.Ready() && power == PowerActive, d.rec.Open()
	d.update(func(s *Status) {
		d.selected = sel
		d.markStale(s)
		s.Power, s.Ready, s.BrewOpen, s.Reporting = power, ready, open, true
		s.Temp, s.Setpoint = smp.Temp, smp.Setpoint
		if power == PowerEco || power == PowerStandby || power == PowerCold {
			s.MachineReady = false
		}
	})
}

// begin stores a newly opened brew with what the report that opened it
// said. On error the brew goes unrecorded.
func (d *Daemon) begin(ctx context.Context, at time.Time, rep store.Reported) {
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	id, err := d.cfg.Store.BeginBrew(sctx, at, rep)
	if err != nil {
		slog.Error("storing new brew; it goes unrecorded", "err", err)
		id = 0
	} else {
		slog.Info("brew opened", "id", id)
	}
	d.brewID, d.brewAt = id, at
}

// finish stores a closed brew's summary, links a brew that looked like a
// shot to a recipe and refreshes LastBrew. A failed link is only logged:
// the summary is stored by then.
func (d *Daemon) finish(ctx context.Context, sum brew.Summary) {
	d.met.brewClosed(sum)
	id := d.brewID
	d.brewID = 0
	if id == 0 {
		slog.Warn("brew closed but not stored", "kind", sum.Kind)
		return
	}
	sctx, cancel := storeCtx(ctx)
	err := d.cfg.Store.FinishBrew(sctx, id, sum)
	cancel()
	if err != nil {
		slog.Error("storing brew summary", "id", id, "err", err)
		return
	}
	link := ""
	if sum.Normal == brew.Shot {
		sctx, cancel := storeCtx(ctx)
		link, err = d.cfg.Store.LinkBrew(sctx, id, d.tn.now())
		cancel()
		if err != nil {
			slog.Error("linking brew", "id", id, "err", err)
		}
	}
	var vol any = sum.VolumeML
	if sum.VolumeUnknown {
		vol = "unknown"
	}
	slog.Info("brew closed", "id", id, "kind", sum.Kind, "duration", sum.Duration,
		"peak_bar", sum.PeakBar, "volume_ml", vol, "link", link)
	d.refreshLastBrew(ctx)
}

// water handles a finished wand draw: water that is not a brew.
func (d *Daemon) water(w brew.WaterDraw) {
	d.met.waterDrawn(w)
	slog.Debug("water draw", "volume_ml", w.VolumeML, "duration", w.Duration)
}

// refreshLastBrew sets the status's last brew to the newest closed brew.
func (d *Daemon) refreshLastBrew(ctx context.Context) {
	d.lastBrewMu.Lock()
	defer d.lastBrewMu.Unlock()
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	b, err := d.cfg.Store.LastClosedBrew(sctx)
	if err != nil {
		slog.Error("loading last brew", "err", err)
		return
	}
	if b != nil {
		d.update(func(s *Status) { s.LastBrew = b })
	}
}

// storeCtx bounds a store call. It survives ctx's cancellation, so a brew
// closed during shutdown is still written.
func storeCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
}

// sleepCtx waits d (nothing if d <= 0); false means ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
