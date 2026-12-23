package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/sim"
)

// dashboardPath is the Grafana dashboard for medewid's metrics. The flake's
// check source includes it, so this test also runs in `nix flake check`.
var dashboardPath = filepath.Join("..", "..", "nix", "grafana", "medewi.json")

type dashDatasource struct {
	Type string `json:"type"`
	UID  string `json:"uid"`
}

type dashTarget struct {
	Expr       string          `json:"expr"`
	RefID      string          `json:"refId"`
	Datasource *dashDatasource `json:"datasource"`
}

type dashPanel struct {
	ID          int             `json:"id"`
	Type        string          `json:"type"`
	Title       string          `json:"title"`
	Datasource  *dashDatasource `json:"datasource"`
	Targets     []dashTarget    `json:"targets"`
	Panels      []dashPanel     `json:"panels"` // a collapsed row's panels
	FieldConfig struct {
		Defaults struct {
			Unit  string `json:"unit"`
			Color struct {
				Mode string `json:"mode"`
			} `json:"color"`
			Mappings []json.RawMessage `json:"mappings"`
		} `json:"defaults"`
	} `json:"fieldConfig"`
	Options struct {
		MergeValues *bool `json:"mergeValues"`
	} `json:"options"`
}

type dashboard struct {
	UID           string      `json:"uid"`
	Title         string      `json:"title"`
	SchemaVersion int         `json:"schemaVersion"`
	Panels        []dashPanel `json:"panels"`
	Time          struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"time"`
	Templating struct {
		List []struct {
			Name  string `json:"name"`
			Type  string `json:"type"`
			Query string `json:"query"`
		} `json:"list"`
	} `json:"templating"`
}

func loadDashboard(t *testing.T) dashboard {
	t.Helper()
	b, err := os.ReadFile(dashboardPath)
	if err != nil {
		t.Fatal(err)
	}
	var d dashboard
	dec := json.NewDecoder(strings.NewReader(string(b)))
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("%s: %v", dashboardPath, err)
	}
	if dec.More() {
		t.Fatalf("%s: trailing data after the JSON object", dashboardPath)
	}
	return d
}

// allPanels flattens the rows: a collapsed row nests its panels.
func allPanels(ps []dashPanel) []dashPanel {
	var out []dashPanel
	for _, p := range ps {
		out = append(out, p)
		out = append(out, allPanels(p.Panels)...)
	}
	return out
}

// The datasource variable, referenced by every panel and query.
func isDatasourceVar(ds *dashDatasource) bool {
	return ds != nil && ds.Type == "prometheus" && (ds.UID == "${datasource}" || ds.UID == "$datasource")
}

func TestDashboardShape(t *testing.T) {
	d := loadDashboard(t)
	if d.UID != "medewi" || d.Title != "medewi" {
		t.Errorf("uid %q, title %q; want both %q (stable for links and provisioning)", d.UID, d.Title, "medewi")
	}
	if d.SchemaVersion < 39 {
		t.Errorf("schemaVersion %d; want a current Grafana's (>= 39)", d.SchemaVersion)
	}
	if d.Time.From != "now-24h" || d.Time.To != "now" {
		t.Errorf("time %s..%s; want now-24h..now", d.Time.From, d.Time.To)
	}
	var dsVar bool
	for _, v := range d.Templating.List {
		if v.Name == "datasource" && v.Type == "datasource" && v.Query == "prometheus" {
			dsVar = true
		}
	}
	if !dsVar {
		t.Error("no `datasource` template variable of type datasource, query prometheus")
	}

	var rows []string
	ids := map[int]string{}
	rateRange := regexp.MustCompile(`\brate\([^\[]*\[([^\]]*)\]`)
	for _, p := range allPanels(d.Panels) {
		if prev, dup := ids[p.ID]; dup || p.ID <= 0 {
			t.Errorf("panel %q: id %d not unique and positive (also used by %q)", p.Title, p.ID, prev)
		}
		ids[p.ID] = p.Title
		if p.Title == "" {
			t.Errorf("panel %d has no title", p.ID)
		}
		if p.Type == "row" {
			rows = append(rows, p.Title)
			continue
		}
		if !isDatasourceVar(p.Datasource) {
			t.Errorf("panel %q: datasource %+v; want the ${datasource} variable", p.Title, p.Datasource)
		}
		if len(p.Targets) == 0 {
			t.Errorf("panel %q has no query", p.Title)
		}
		switch p.Type {
		case "timeseries", "stat":
			if p.FieldConfig.Defaults.Unit == "" {
				t.Errorf("panel %q has no unit", p.Title)
			}
		case "state-timeline":
			// With merged values (the default), Grafana's state timeline
			// shows a number field whose color mode is thresholds (also
			// the default) as threshold ranges such as "-∞+" and never
			// applies its value mappings (Grafana 13.3,
			// prepareTimelineFields).
			merge := p.Options.MergeValues == nil || *p.Options.MergeValues
			if mode := p.FieldConfig.Defaults.Color.Mode; merge && (mode == "" || mode == "thresholds") {
				t.Errorf("panel %q: color mode %q with merged values hides the value mappings; use fixed", p.Title, mode)
			}
			if len(p.FieldConfig.Defaults.Mappings) == 0 {
				t.Errorf("panel %q: a state timeline without value mappings", p.Title)
			}
		default:
			t.Errorf("panel %q: type %q; want timeseries, stat or state-timeline", p.Title, p.Type)
		}
		for _, q := range p.Targets {
			if strings.TrimSpace(q.Expr) == "" {
				t.Errorf("panel %q, query %s: empty expr", p.Title, q.RefID)
			}
			if !isDatasourceVar(q.Datasource) {
				t.Errorf("panel %q, query %s: datasource %+v; want the ${datasource} variable", p.Title, q.RefID, q.Datasource)
			}
			for _, m := range rateRange.FindAllStringSubmatch(q.Expr, -1) {
				if m[1] != "$__rate_interval" {
					t.Errorf("panel %q, query %s: rate over [%s]; want [$__rate_interval]", p.Title, q.RefID, m[1])
				}
			}
		}
	}
	want := []string{"Machine now", "Usage", "Data quality"}
	if strings.Join(rows, "|") != strings.Join(want, "|") {
		t.Errorf("rows %q; want %q", rows, want)
	}
}

var (
	promString   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	promSelector = regexp.MustCompile(`([a-zA-Z_:][a-zA-Z0-9_:]*)?\{([^}]*)\}`)
	promMatcher  = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*=\s*"((?:[^"\\]|\\.)*)"`)
	promGrouping = regexp.MustCompile(`\b(?:by|without|on|ignoring|group_left|group_right)\s*\([^)]*\)`)
	promRange    = regexp.MustCompile(`\[[^\]]*\]`)
	promVariable = regexp.MustCompile(`\$\{?[a-zA-Z_][a-zA-Z0-9_]*\}?`)
	promIdent    = regexp.MustCompile(`[a-zA-Z_:][a-zA-Z0-9_:]*`)
	promKeywords = map[string]bool{
		"by": true, "without": true, "on": true, "ignoring": true, "group_left": true,
		"group_right": true, "bool": true, "and": true, "or": true, "unless": true, "offset": true,
	}
)

// labelMatcher is one equality matcher of a selector, name{label="value"}.
type labelMatcher struct{ metric, label, value string }

// promMetrics returns the metric names and the equality label matchers a
// PromQL expression uses. It knows enough PromQL for dashboard queries:
// function calls, aggregations with by/without, vector matching, ranges.
func promMetrics(expr string) (names []string, matchers []labelMatcher) {
	for _, m := range promSelector.FindAllStringSubmatch(expr, -1) {
		for _, lm := range promMatcher.FindAllStringSubmatch(m[2], -1) {
			matchers = append(matchers, labelMatcher{m[1], lm[1], lm[2]})
		}
	}
	s := promSelector.ReplaceAllString(expr, "$1 ")
	s = promString.ReplaceAllString(s, " ")
	s = promGrouping.ReplaceAllString(s, " ")
	s = promRange.ReplaceAllString(s, " ")
	s = promVariable.ReplaceAllString(s, " ")
	for _, loc := range promIdent.FindAllStringIndex(s, -1) {
		id := s[loc[0]:loc[1]]
		rest := strings.TrimLeft(s[loc[1]:], " \t\n")
		if promKeywords[id] || strings.HasPrefix(rest, "(") {
			continue // operator, or a function or aggregation
		}
		if loc[0] > 0 && (s[loc[0]-1] >= '0' && s[loc[0]-1] <= '9' || s[loc[0]-1] == '.') {
			continue // the exponent or unit of a number, e.g. 1e3
		}
		names = append(names, id)
	}
	return names, matchers
}

func TestPromMetrics(t *testing.T) {
	names, ms := promMetrics(`60 * sum by (state) (rate(a_total{state="x", job=~"j"}[$__rate_interval]))` +
		` and ignoring(state) b == 0 or on() max(c{s="y"}) offset 1h + 1e3`)
	if strings.Join(names, ",") != "a_total,b,c" {
		t.Errorf("names %q; want a_total,b,c", names)
	}
	want := []labelMatcher{{"a_total", "state", "x"}, {"c", "s", "y"}}
	if len(ms) != len(want) || ms[0] != want[0] || ms[1] != want[1] {
		t.Errorf("matchers %+v; want %+v", ms, want)
	}
}

// scrapeExported runs medewid against the sim, with the raw log on, and
// returns the metric names it exports and the label pairs of their samples.
func scrapeExported(t *testing.T) (names, labels map[string]bool) {
	t.Helper()
	machine, xml := startSim(t)
	chip := httptest.NewServer(sim.WifiHandler(-70, 20000))
	t.Cleanup(chip.Close)
	r := start(t, append(baseArgs(t, machine, xml), "--insecure-http",
		"--wifi-every", "5m", "--wifi-addr", chip.Listener.Addr().String())...)
	waitStatus(t, "http://"+r.addr, http.DefaultClient, func(m map[string]any) bool {
		return m["connected"] == true
	})
	waitMetric(t, r, "medewi_wifi_rssi_dbm ") // no series before the first poll
	names, labels = map[string]bool{}, map[string]bool{}
	sample := regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{([^}]*)\})? `)
	for _, line := range strings.Split(metricsText(t, r), "\n") {
		if f := strings.Fields(line); len(f) >= 3 && f[0] == "#" && f[1] == "TYPE" {
			names[f[2]] = true
			continue
		}
		m := sample.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, lm := range promMatcher.FindAllStringSubmatch(m[2], -1) {
			labels[m[1]+"|"+lm[1]+"="+lm[2]] = true
		}
	}
	if len(names) == 0 {
		t.Fatal("scrape found no metrics")
	}
	return names, labels
}

// TestDashboardMetricsExported fails when a dashboard query uses a metric,
// or a label value, that medewid does not export.
func TestDashboardMetricsExported(t *testing.T) {
	clearEnv(t)
	d := loadDashboard(t)
	names, labels := scrapeExported(t)
	used := 0
	for _, p := range allPanels(d.Panels) {
		for _, q := range p.Targets {
			ns, ms := promMetrics(q.Expr)
			if len(ns) == 0 {
				t.Errorf("panel %q, query %s: no metric in %q", p.Title, q.RefID, q.Expr)
			}
			for _, n := range ns {
				used++
				if !names[n] {
					t.Errorf("panel %q, query %s: medewid does not export %s", p.Title, q.RefID, n)
				}
			}
			for _, m := range ms {
				if !labels[m.metric+"|"+m.label+"="+m.value] {
					t.Errorf("panel %q, query %s: no %s sample with %s=%q", p.Title, q.RefID, m.metric, m.label, m.value)
				}
			}
		}
	}
	if used == 0 {
		t.Error("dashboard uses no metric")
	}
}
