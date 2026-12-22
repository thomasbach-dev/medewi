package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/rawlog"
)

// shotsXML is a spec with the fields shots reads; offsets are invented.
func shotsXML(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "shots.xml")
	const x = `<cfg version="4"><values>
<value at="4" len="3" type="string">1:%</value>
<value at="7" len="6" export="Temperature PID1" type="float" unit="C"></value>
<value at="13" len="5" export="Pressure" type="float" unit="bar"></value>
<value at="19" len="5" export="Pressure SP" type="float" unit="bar"></value>
<value at="25" len="5" export="Volume" type="float" unit="ml"></value>
<value at="31" len="5" export="Flow rate" type="float" unit="ml/s"></value>
<value at="40" len="9" export="Selected profile" type="string"></value>
</values></cfg>
`
	if err := os.WriteFile(p, []byte(x), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// event is one line of a synthetic log at an offset.
type event struct {
	at   time.Duration
	data []byte
}

// shotsLog builds the events of a synthetic log.
type shotsLog struct {
	ev []event
	at time.Duration
}

func (l *shotsLog) report(pump byte, mode string, sp string, bar, vol, flow float64, label string) {
	b := bytes.Repeat([]byte(" "), 289)
	b[0], b[288] = '{', '}'
	b[2] = pump
	copy(b[4:], mode)
	copy(b[7:], " 93.00")
	copy(b[13:], fmt.Sprintf("%5.2f", bar))
	if sp == "" {
		sp = "?????"
	}
	copy(b[19:], fmt.Sprintf("%5s", sp))
	copy(b[25:], fmt.Sprintf("%5.0f", vol))
	copy(b[31:], fmt.Sprintf("%5.2f", flow))
	copy(b[40:], fmt.Sprintf("%9s", label))
	l.ev = append(l.ev, event{l.at, b})
}

// idle adds n reports every step.
func (l *shotsLog) idle(n int, step time.Duration, mode string) {
	for range n {
		l.at += step
		pump := byte('-')
		if mode == "STB" {
			pump = '?'
		}
		l.report(pump, mode, "", 0, 0, 0, "TEST A")
	}
}

func (l *shotsLog) notice(text string) {
	l.ev = append(l.ev, event{l.at + 100*time.Millisecond, []byte(text)})
}

// shot adds a shot of the profile testBackup holds: flood until 1.1 s,
// pre-infusion 1 -> 2 bar over 6 s, then 9 bar falling 0.3 bar/s; flow
// 2 ml/s, then 4 rising 0.1 ml/s per s. A flush has no Pressure SP.
func (l *shotsLog) shot(end float64, nexts []float64, flush bool) {
	t0 := l.at + 250*time.Millisecond
	s0, k, vol := 1.1, 0, 0.0
	for i := 0; float64(i)*0.25 <= end+1e-9; i++ {
		tt := float64(i) * 0.25
		for k < len(nexts) && nexts[k] < tt {
			c := nexts[k] - s0
			for _, q := range []float64{0, 3, 6} {
				if q > c {
					s0 = nexts[k] - q
					break
				}
			}
			l.ev = append(l.ev, event{t0 + time.Duration(nexts[k]*float64(time.Second)), []byte("[NEXT]")})
			k++
		}
		c, sp, bar, flow := tt-s0, "", 0.3, 2.0
		switch {
		case flush || tt < 1.1:
		case c < 6:
			sp, bar = fmt.Sprintf("%.2f", 1+c/6), 1+c/6
		default:
			sp, bar, flow = fmt.Sprintf("%.2f", 9-0.3*(c-6)), 8, 4+0.1*(c-6)
		}
		if i > 0 {
			vol += flow * 0.25
		}
		l.at = t0 + time.Duration(i)*250*time.Millisecond
		l.report('*', "PID", sp, bar, vol, flow, "TEST A")
	}
}

// rawDir writes the events as one raw-log session from 10:00 UTC on
// 2026-11-10, rotating every rotate.
func (l *shotsLog) rawDir(t *testing.T, rotate time.Duration) string {
	t.Helper()
	dir := t.TempDir()
	var mu sync.Mutex
	start := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	now := start
	lg, err := rawlog.Open(rawlog.Config{Dir: dir, Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }, RotateEvery: rotate, Buffer: len(l.ev) + 16})
	if err != nil {
		t.Fatal(err)
	}
	s := lg.Session()
	for _, e := range l.ev {
		mu.Lock()
		now = start.Add(e.at)
		mu.Unlock()
		s.Tap("rx", append(append([]byte{}, e.data...), '\r', '\n'))
	}
	s.Close()
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	if n := lg.Dropped(); n != 0 {
		t.Fatalf("dropped %d", n)
	}
	return dir
}

// testBackup writes a synthetic MCm backup: slot 1 "TEST A" in use, with
// pre-infusion points 0 s 1 bar, 3 s 1.5 bar, 6 s 2 bar and shot points
// 0 s 9 bar, 10 s 6 bar; flood 0.7 bar. Values are invented.
func testBackup(t *testing.T, label string) string {
	t.Helper()
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 1, label, nil)
	base := 0x04FF + 0x0D
	for i, p := range [][2]float64{{0, 1}, {3, 1.5}, {6, 2}} {
		tr, br := int(p[0]*10)+1, int(p[1]*10)+181
		off := base + 4*i
		img[off], img[off+1], img[off+2], img[off+3] = byte(tr), byte(tr>>8), byte(br), byte(br>>8)
	}
	backuptest.SetShotPoint32(img, 1, 1, 0, 9)
	backuptest.SetShotPoint32(img, 1, 2, 10, 6)
	img[0x04F6] = 7
	var lines []string
	for a := 0; a < len(img); a += 16 {
		lines = append(lines, backuptest.Rec(a, img[a:a+16]))
	}
	lines = append(lines, ":00000001F")
	p := filepath.Join(t.TempDir(), "2026-11-10T090000Z_3.2_test.mcm.hex")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// shotsDir is a raw log with a [READY], a shot, a flush, and a shot with
// two skips.
func shotsDir(t *testing.T) string {
	var l shotsLog
	l.idle(8, 250*time.Millisecond, "PID")
	l.notice("[READY]")
	l.idle(8, 250*time.Millisecond, "PID")
	l.shot(20, nil, false)
	l.idle(24, 250*time.Millisecond, "PID")
	l.shot(5, nil, true)
	l.idle(24, 250*time.Millisecond, "PID")
	l.shot(12, []float64{2.6, 3.1}, false)
	l.idle(24, 250*time.Millisecond, "PID")
	return l.rawDir(t, time.Hour)
}

func jsonRows(t *testing.T, out string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		rows = append(rows, m)
	}
	return rows
}

func TestShots(t *testing.T) {
	noEnv(t)
	inCET(t)
	xml, dir, bk := shotsXML(t), shotsDir(t), testBackup(t, "TEST A")
	code, out, errs := runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", bk, "--format", "jsonl")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	rows := jsonRows(t, out)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want the two shots:\n%s", len(rows), out)
	}
	one, two := rows[0], rows[1]
	if one["run"] != 1.0 || one["pi_s"] != 7.25 || one["pi_ml"] != 15.0 || one["ready"] != "yes" || one["main_s"] != 12.75 {
		t.Errorf("shot 1: %v", one)
	}
	if two["run"] != 3.0 || two["pi_s"] != 3.25 || fmt.Sprint(two["skips"]) != "[2.6 3.1]" {
		t.Errorf("shot 2: %v", two)
	}

	code, out, errs = runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", bk)
	if code != 0 || errs != "" {
		t.Fatalf("text: exit %d, stderr %q", code, errs)
	}
	ls := strings.Split(strings.TrimSpace(out), "\n")
	if len(ls) != 3 || !strings.HasPrefix(ls[0], "RUN  START") || !strings.Contains(ls[2], " 2.6,3.1 ") ||
		!strings.Contains(ls[1], " 2026-11-10 11:00:") {
		t.Errorf("text:\n%s", out)
	}
	code, out, _ = runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", bk, "--format", "csv", "--run", "3")
	if ls := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(ls) != 2 || !strings.HasPrefix(ls[1], "3,") {
		t.Errorf("csv --run 3: exit %d\n%s", code, out)
	}
	code, out, errs = runCmd(t, "--xml", xml, "shots", "--dir", dir, "--format", "csv", "--run-at", "2026-11-10 10:00:04 UTC")
	if ls := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(ls) != 2 || !strings.HasPrefix(ls[1], "1,") {
		t.Errorf("--run-at: exit %d, stderr %q\n%s", code, errs, out)
	}
	code, _, errs = runCmd(t, "--xml", xml, "shots", "--dir", dir, "--run-at", "2026-11-10 10:00:31 UTC")
	if code != 1 || !strings.Contains(errs, "flush") {
		t.Errorf("--run-at a flush: exit %d, stderr %q", code, errs)
	}
}

func TestShotsWithoutSettings(t *testing.T) {
	noEnv(t)
	xml, dir := shotsXML(t), shotsDir(t)
	code, out, errs := runCmd(t, "--xml", xml, "shots", "--dir", dir, "--format", "jsonl")
	if code != 0 || !strings.Contains(errs, "--settings") {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	for _, r := range jsonRows(t, out) {
		if r["pi_s"] != nil || r["flow_start"] != nil || r["temp_start"] != 93.0 || r["ready"] != "yes" {
			t.Errorf("row %v", r)
		}
	}
}

func TestShotsLabelMismatch(t *testing.T) {
	noEnv(t)
	xml, dir, bk := shotsXML(t), shotsDir(t), testBackup(t, "TEST B")
	code, out, _ := runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", bk, "--format", "jsonl")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	r := jsonRows(t, out)[0]
	if r["pi_s"] != nil || !strings.Contains(fmt.Sprint(r["notes"]), `the shot ran profile "TEST A"; the backup's profile in use is "TEST B" (slot 1)`) {
		t.Errorf("row %v", r)
	}
}

// READY lies two raw logs before the window: shots reads back for it.
func TestShotsReadyLookBack(t *testing.T) {
	noEnv(t)
	var l shotsLog
	l.idle(2, 5*time.Second, "PID")
	l.notice("[READY]") // 10:00:10
	l.idle(420, 5*time.Second, "PID")
	l.shot(10, nil, false) // 10:35:10.25
	l.idle(8, 250*time.Millisecond, "PID")
	dir := l.rawDir(t, 10*time.Minute)
	xml := shotsXML(t)
	code, out, errs := runCmd(t, "--xml", xml, "shots", "--dir", dir, "-s", "2026-11-10 10:35 UTC", "--format", "jsonl")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	if r := jsonRows(t, out)[0]; r["ready"] != "yes" || r["ready_s"] != 2100.15 {
		t.Errorf("row %v", r)
	}
	// From the 10:20 log on, the standby before the shot says no.
	var s shotsLog
	s.idle(2, 5*time.Second, "PID")
	s.notice("[READY]")
	s.idle(250, 5*time.Second, "PID")
	s.idle(10, 5*time.Second, "STB")
	s.idle(160, 5*time.Second, "PID")
	s.shot(10, nil, false)
	s.idle(8, 250*time.Millisecond, "PID")
	dir = s.rawDir(t, 10*time.Minute)
	_, out, _ = runCmd(t, "--xml", xml, "shots", "--dir", dir, "-s", "2026-11-10 10:35 UTC", "--format", "jsonl")
	if r := jsonRows(t, out)[0]; r["ready"] != "no" {
		t.Errorf("after standby: %v", r)
	}
}

func TestShotsUsage(t *testing.T) {
	noEnv(t)
	xml, dir := shotsXML(t), shotsDir(t)
	mcu := filepath.Join(t.TempDir(), "2026-11-10T090000Z_3.2_x.mcu.txt")
	if err := os.WriteFile(mcu, []byte(strings.Join(backuptest.ValidMCu(), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A damaged sibling: an .mcm.hex file that holds MCu text.
	bad := filepath.Join(t.TempDir(), "2026-11-10T090000Z_3.2_y.mcu.txt")
	for _, p := range []string{bad, strings.TrimSuffix(bad, ".mcu.txt") + ".mcm.hex"} {
		if err := os.WriteFile(p, []byte(strings.Join(backuptest.ValidMCu(), "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--run", "1", "--run-at", "10:00"}, 2, "--run-at does not combine with --run"},
		{[]string{"--settings", filepath.Join(dir, "missing")}, 1, "--settings"},
		{[]string{"--settings", mcu}, 2, "no MCm dump next to it: the profiles are read from the EEPROM image; give the backup's .mcm.hex file"},
		{[]string{"--run", "x"}, 2, "--run"},
		{[]string{"--settings", bad}, 2, "damaged backup, line 1"}, // its sibling is taken, then refused
	} {
		code, out, errs := runCmd(t, append([]string{"--xml", xml, "shots", "--dir", dir}, tc.args...)...)
		if code != tc.code || out != "" || !strings.Contains(errs, tc.want) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want %d, %q", tc.args, code, out, errs, tc.code, tc.want)
		}
	}
	if code, _, errs := runCmd(t, "shots", "--dir", dir); code != 2 || !strings.Contains(errs, "XML") {
		t.Errorf("no XML: exit %d, %q", code, errs)
	}
}

// TestShotsSettingsSibling: --settings with the MCu file of a backup takes
// its MCm file from next to it, as levabak does (#122 usability run).
func TestShotsSettingsSibling(t *testing.T) {
	noEnv(t)
	inCET(t)
	xml, dir, bk := shotsXML(t), shotsDir(t), testBackup(t, "TEST A")
	mcu := strings.TrimSuffix(bk, ".mcm.hex") + ".mcu.txt"
	if err := os.WriteFile(mcu, []byte(strings.Join(backuptest.ValidMCu(), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, want, _ := runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", bk, "--format", "jsonl")
	code, out, errs := runCmd(t, "--xml", xml, "shots", "--dir", dir, "--settings", mcu, "--format", "jsonl")
	if code != 0 || out != want {
		t.Errorf("--settings MCU: exit %d, stderr %q\n got %s\nwant %s", code, errs, out, want)
	}
	if !strings.Contains(errs, "levalog: --settings: the EEPROM image is "+bk) {
		t.Errorf("stderr does not name the MCm file it took: %q", errs)
	}
}
