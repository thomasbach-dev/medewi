package daemon

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// samples are three samples 250 ms apart from start; PressureSP, Volume
// and Ticks stay nil.
func samples(start time.Time) []brew.Sample {
	var out []brew.Sample
	for i := range 3 {
		out = append(out, brew.Sample{
			At:   start.Add(time.Duration(i) * 250 * time.Millisecond),
			Temp: f64(91 - 0.1*float64(i)), Setpoint: f64(91), Pressure: f64(float64(i)),
			Flow: f64(5), Heat: f64(12),
		})
	}
	return out
}

func TestPanelPoints(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	ctx := t.Context()
	start := dec(9, 7, 0)
	id := e.closed(start, brew.Shot, store.Reported{})
	if err := e.st.AddPoints(ctx, id, start, samples(start)); err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, string, string) {
		rec := panelGet(t, e.h, path, "barista")
		return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
	}

	code, body, ct := get(shotPath(id, "/points"))
	if code != http.StatusOK || !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%d %q: %s", code, ct, body)
	}
	for _, want := range []string{`"open":false`, `"t_ms":[0,250,500]`, `"setpoint":[91,91,91]`, `"pressure_setpoint":[null,null,null]`, `"volume":[null,null,null]`, `"ticks":[null,null,null]`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}

	_, body, _ = get(shotPath(id, "/points?from=2"))
	if !strings.Contains(body, `"t_ms":[500]`) || !strings.Contains(body, `"temp":[90.8]`) {
		t.Errorf("from=2: %s", body)
	}
	for _, from := range []string{"3", "99"} {
		_, body, _ = get(shotPath(id, "/points?from="+from))
		for _, col := range []string{"t_ms", "temp", "setpoint", "pressure", "flow", "heat", "pressure_setpoint", "volume", "ticks"} {
			if !strings.Contains(body, `"`+col+`":[]`) {
				t.Errorf("from=%s: no empty %s in %s", from, col, body)
			}
		}
	}

	open, err := e.st.BeginBrew(ctx, start.Add(time.Hour), store.Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if _, body, _ = get(shotPath(open, "/points")); !strings.Contains(body, `"open":true`) {
		t.Errorf("open brew: %s", body)
	}

	for path, want := range map[string]int{
		shotPath(id, "/points?from=-1"): http.StatusBadRequest,
		shotPath(id, "/points?from=x"):  http.StatusBadRequest,
		shotPath(9999, "/points"):       http.StatusNotFound,
	} {
		if code, _, _ := get(path); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

func TestPanelShotChart(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	start := dec(9, 7, 0)
	with := e.closed(start, brew.Shot, store.Reported{})
	if err := e.st.AddPoints(t.Context(), with, start, samples(start)); err != nil {
		t.Fatal(err)
	}
	want := `data-chart data-brew="` + id(with) + `" data-open="false"`
	for _, path := range []string{"/panel/shots", shotPath(with, "")} {
		body := e.get(path, "barista")
		wantHTML(t, body, want, `class="chart"`)
		lacksHTML(t, body, "No curve stored.", "data-behind")
	}
	wantHTML(t, e.get("/", "barista"), want)

	without := e.closed(dec(9, 8, 0), brew.Shot, store.Reported{})
	for _, path := range []string{"/panel/shots", shotPath(without, "")} {
		body := e.get(path, "barista")
		wantHTML(t, body, "No curve stored.")
		lacksHTML(t, body, "data-chart")
	}
}

func TestPanelChartFiles(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	shot := e.closed(dec(9, 7, 0), brew.Shot, store.Reported{})
	files := []string{"uplot.min.js", "uplot.min.css", "chart.js"}
	wantHTML(t, e.get("/", "barista"), files...)
	wantHTML(t, e.get(shotPath(shot, ""), "barista"), files...)
	lacksHTML(t, e.get("/", "regular"), files...)
}

func TestPanelShotBehind(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	withPoints := func(shot int64, start time.Time) int64 {
		t.Helper()
		if err := e.st.AddPoints(t.Context(), shot, start, samples(start)); err != nil {
			t.Fatal(err)
		}
		return shot
	}
	shot := func(recipe int64, start time.Time) int64 {
		return withPoints(e.shot(recipe, start, store.Reported{}, false), start)
	}
	a := shot(cappuccino, dec(8, 7, 40))
	other := shot(espresso, dec(8, 7, 50))
	d := shot(cappuccino, dec(9, 7, 0))
	extra := shot(cappuccino, dec(9, 7, 30))
	flush := e.closed(dec(8, 7, 55), brew.Flush, store.Reported{})
	unlinked := withPoints(e.closed(dec(9, 7, 45), brew.Shot, store.Reported{}), dec(9, 7, 45))

	behind := func(id int64) string { return `data-behind="` + strconvID(id) + `"` }
	prev := "previous shot of this coffee"
	body := e.get(shotPath(d, ""), "barista")
	wantHTML(t, body, behind(a), `behind: Tue 8 Dec 07:40 · 30.0 s`,
		`<a href="/panel/shots/`+id(a)+`">open</a>`,
		`<a href="/panel/coffees/`+id(*e.brewOf(d).CoffeeID)+`/shots?pick=`+id(d)+`">other…</a>`,
		prev, `href="/panel/shots/`+id(a)+`"`)
	lacksHTML(t, body, behind(other))
	// The two links sit in a line of their own below the row of actions,
	// so the row's button keeps one line on a phone.
	coffee := `<a href="/panel/coffees/` + id(*e.brewOf(d).CoffeeID) + `/shots">shots of this coffee</a>`
	wantHTML(t, body, `<p class="meta"><a href="/panel/shots/`+id(a)+`">`+prev+`</a> · `+coffee+`</p>`)

	body = e.get(shotPath(a, ""), "barista")
	lacksHTML(t, body, "data-behind", "behind:", prev)
	wantHTML(t, body, `<p class="meta">`+coffee+`</p>`)

	body = e.get(shotPath(unlinked, ""), "barista")
	lacksHTML(t, body, "data-behind", "behind:", prev, "shots of this coffee")

	// ?with= names another shot of the coffee; anything else is the default.
	wantHTML(t, e.get(shotPath(d, "?with="+id(extra)), "barista"), behind(extra))
	for _, with := range []string{"x", "999999", "", id(d), id(flush), id(other)} {
		body := e.get(shotPath(d, "?with="+with), "barista")
		wantHTML(t, body, behind(a))
	}
}

// A picked shot behind (?with=) stays behind the card that Save, Move and
// Leave answer with; without one the default stays.
func TestPanelShotKeepsWith(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, _ := e.twoRecipes()
	a := e.shot(cappuccino, dec(8, 7, 40), store.Reported{}, false)
	d := e.shot(cappuccino, dec(9, 7, 0), store.Reported{}, false)
	extra := e.shot(cappuccino, dec(9, 7, 30), store.Reported{}, false)
	for _, s := range []int64{a, d, extra} {
		if err := e.st.AddPoints(t.Context(), s, e.brewOf(s).StartedAt, samples(e.brewOf(s).StartedAt)); err != nil {
			t.Fatal(err)
		}
	}
	behind := func(id int64) string { return `data-behind="` + strconvID(id) + `"` }
	hidden := `<input type="hidden" name="with" value="` + id(extra) + `">`

	page := e.get(shotPath(d, "?with="+id(extra)), "barista")
	wantHTML(t, page, behind(extra), hidden)
	if n := countHTML(page, hidden); n != 2 {
		t.Errorf("%d hidden with inputs, want 2 (Save and Move to…)", n)
	}
	for name, post := range map[string]func(url.Values) string{
		"save":  func(v url.Values) string { v.Set("note", "x"); return e.post(shotPath(d, ""), v) },
		"move":  func(v url.Values) string { v.Set("recipe_id", id(cappuccino)); return e.post(shotPath(d, "/move"), v) },
		"leave": func(v url.Values) string { return e.post(shotPath(d, "/leave"), v) },
	} {
		body := post(url.Values{"with": {id(extra)}})
		if !strings.Contains(body, behind(extra)) || !strings.Contains(body, hidden) {
			t.Errorf("%s with ?with=: the card lost the picked shot: %s", name, body)
		}
		body = post(url.Values{})
		if !strings.Contains(body, behind(a)) || strings.Contains(body, `name="with"`) {
			t.Errorf("%s without: want the default behind and no with: %s", name, body)
		}
	}
	// The default needs no with.
	lacksHTML(t, e.get(shotPath(d, ""), "barista"), `name="with"`)
}
