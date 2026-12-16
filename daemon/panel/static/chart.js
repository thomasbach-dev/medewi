// chart.js draws the curves of a shot on the barista's pages with uPlot.
// It has six jobs; medewid decides which shot is drawn and which is
// behind it, the script only draws and remembers.
//
// 1. The series table: the eight columns of a point, each with its short
//    name, unit, colour, line and scale.
// 2. The selection: which series are on and whether the previous shot is
//    drawn, kept in this browser's localStorage under "medewi.chart".
// 3. Every element marked data-chart becomes a chart of the shot in
//    data-brew, with the shot in data-behind drawn pale behind it.
// 4. Below the chart one chip per series switches it and shows its value
//    under the pointer, else the newest one.
// 5. A running shot (data-open="true") is asked for its new points every
//    300 ms until it has ended; the clock of its card shows its time.
// 6. A chart outlives the card around it: when htmx replaces the card,
//    the chart of the same shot and shot behind moves into the new one.
//    While a shot runs, a finger is on a chart or a mouse moved on it in
//    the last chartHold ms, its root carries chart-busy, and panelIdle
//    (panel.js) keeps the part.

// 1. The series table. A series without an axis has a scale of its own.
var chartTime = "t_ms";
var chartSeries = [
  { key: "pressure", name: "Pressure", unit: "bar", color: "#257de0", scale: "bar" },
  { key: "pressure_setpoint", name: "P set", unit: "bar", color: "#257de0", scale: "bar", dash: true },
  { key: "temp", name: "Temp", unit: "°C", color: "#f47230", scale: "degC" },
  { key: "setpoint", name: "T set", unit: "°C", color: "#f47230", scale: "degC", dash: true },
  { key: "flow", name: "Flow", unit: "ml/s", color: "#00b894", scale: "flow" },
  { key: "heat", name: "Heat", unit: "%", color: "#f2a600", scale: "heat", dp: 0 },
  { key: "volume", name: "Vol", unit: "ml", color: "#ee7fac", scale: "volume", dp: 0 },
  { key: "ticks", name: "Ticks", unit: "", color: "#6a4ce2", scale: "ticks", dp: 0 }
];
var chartPrevious = { key: "previous", name: "previous", color: "#b0b0b0", previous: true }; // the ninth chip
var chartEvery = 300; // ms between two asks of a running shot
var chartGiveUp = 10 * 60 * 1000; // a running shot is not asked for longer
var chartHold = 3000; // ms a chart stays busy after the last touch
var chartWide = window.matchMedia("(orientation: landscape) and (max-height: 32rem)");

// chartRange is [lowest, highest] of the series keys in both shots of c;
// null when they hold no value.
function chartRange(c, keys) {
  var r = null;
  [c.cur, c.beh].forEach(function (s) {
    if (!s) return;
    keys.forEach(function (k) {
      s[k].forEach(function (v) {
        if (v == null) return;
        r = r ? [Math.min(r[0], v), Math.max(r[1], v)] : [v, v];
      });
    });
  });
  return r;
}

// chartScales: bar from 0 to 12, degC fitted with a span of at least 5,
// each other series from 0 to its largest value (1 for none); x from 0
// to the newest point, at least 10 s, and over the shot behind while it
// is drawn.
function chartScales(c) {
  var s = {
    x: { time: false, range: function () { return [0, chartXMax(c)]; } },
    bar: { range: function () { return [0, 12]; } },
    degC: {
      range: function () {
        var r = chartRange(c, ["temp", "setpoint"]) || [90, 90], pad = Math.max(0, 5 - (r[1] - r[0])) / 2;
        return [r[0] - pad, r[1] + pad];
      }
    }
  };
  chartSeries.forEach(function (d) {
    if (s[d.scale]) return;
    s[d.scale] = { range: function () { var r = chartRange(c, [d.key]); return [0, r && r[1] > 0 ? r[1] : 1]; } };
  });
  return s;
}

function chartXMax(c) {
  var m = 10, a = c.cur.t_ms, b = c.beh && chartSel.previous ? c.beh.t_ms : [];
  if (a.length) m = Math.max(m, a[a.length - 1] / 1000);
  if (b.length) m = Math.max(m, b[b.length - 1] / 1000);
  return m;
}

// 2. The selection. Anything unexpected in storage gives the first visit's.
var chartKey = "medewi.chart";

function chartFirstVisit() {
  return { on: { pressure: true, pressure_setpoint: true, temp: true, flow: true }, previous: true };
}

function chartSelRead() {
  try {
    var s = JSON.parse(localStorage.getItem(chartKey));
    if (!s || !s.on || typeof s.on !== "object" || Array.isArray(s.on) || typeof s.previous !== "boolean") return chartFirstVisit();
    var sel = { on: {}, previous: s.previous };
    chartSeries.forEach(function (d) { sel.on[d.key] = s.on[d.key] === true; });
    return sel;
  } catch (e) {
    return chartFirstVisit();
  }
}

function chartSelSave() {
  try { localStorage.setItem(chartKey, JSON.stringify(chartSel)); } catch (e) { /* kept for this page only */ }
}

var chartSel = chartSelRead();

// 3. Building a chart. A shot's points are kept by columns, as the route
// sends them.
function chartEmpty() {
  var s = {};
  s[chartTime] = [];
  chartSeries.forEach(function (d) { s[d.key] = []; });
  return s;
}

function chartAppend(s, p) {
  var n = (p[chartTime] || []).length;
  Object.keys(s).forEach(function (k) {
    for (var i = 0; i < n; i++) s[k].push(p[k] && p[k][i] != null ? p[k][i] : null);
  });
}

// chartData merges both shots by time into uPlot's columns: x in seconds,
// the shot behind's eight series, then the shot's own. A row of one shot
// leaves the other's columns undefined, which uPlot steps over; a missing
// value (null) leaves a gap.
function chartData(c) {
  var a = c.cur, b = c.beh || chartEmpty(), i = 0, j = 0, n = chartSeries.length, out = [[]];
  chartSeries.forEach(function () { out.push([], []); });
  while (i < a.t_ms.length || j < b.t_ms.length) {
    var fromB = j < b.t_ms.length && (i >= a.t_ms.length || b.t_ms[j] < a.t_ms[i]);
    out[0].push((fromB ? b.t_ms[j] : a.t_ms[i]) / 1000);
    chartSeries.forEach(function (d, k) {
      out[1 + k].push(fromB ? b[d.key][j] : undefined);
      out[1 + n + k].push(fromB ? undefined : a[d.key][i]);
    });
    if (fromB) j++; else i++;
  }
  return out;
}

function chartBuild(el) {
  var c = { root: el, brew: el.dataset.brew, behind: el.dataset.behind || "", cur: chartEmpty(), beh: null, chips: [] };
  var series = [{}];
  [0.35, 1].forEach(function (alpha) {
    chartSeries.forEach(function (d) {
      var s = { label: d.name, scale: d.scale, stroke: d.color, width: alpha < 1 ? 1 : 2, alpha: alpha, show: false, points: { show: false } };
      if (d.dash) s.dash = [5, 4];
      series.push(s);
    });
  });
  var soft = "#5a5a5a", grid = { stroke: "#e6e6e6", width: 1 }, font = "10px sans-serif", w = el.clientWidth || 300;
  c.u = new uPlot({
    width: w,
    height: Math.round(w * 0.55),
    series: series,
    scales: chartScales(c),
    legend: { show: false },
    cursor: { y: false, points: { show: false }, drag: { x: false, y: false, setScale: false } },
    axes: [
      { stroke: soft, font: font, size: 24, grid: grid, ticks: { show: false },
        values: function (u, v) { return v.map(function (x) { return x + " s"; }); } },
      { scale: "bar", stroke: soft, font: font, size: 26, grid: grid, ticks: { show: false },
        label: "bar", labelFont: font, labelSize: 12, labelGap: 0 },
      { scale: "degC", side: 1, stroke: soft, font: font, size: 30, grid: { show: false }, ticks: { show: false },
        label: "°C", labelFont: font, labelSize: 12, labelGap: 0 }
    ],
    hooks: { setCursor: [function () { chartChips(c); }] }
  }, chartData(c), el);
  chartChipsBuild(c);
  chartSize(c);
  c.ro = new ResizeObserver(function () { chartSize(c); });
  c.ro.observe(el);
  chartPointer(c);
  chartShow(c);
  chartStart(c);
  return c;
}

// chartSize: 55 % of the width, and the screen's height less the chips'
// row in landscape on a low screen. uPlot sets the size of its .u-wrap
// itself, so the height cannot come from the style sheet.
function chartSize(c) {
  var w = c.root.clientWidth, h = Math.round(w * 0.55);
  if (chartWide.matches) h = window.innerHeight - c.chipsEl.offsetHeight - 8;
  if (w > 0 && (w !== c.u.width || h !== c.u.height)) c.u.setSize({ width: w, height: h });
}

// chartShow applies the selection and the points to c.
function chartShow(c) {
  var u = c.u, n = chartSeries.length;
  u.batch(function () {
    chartSeries.forEach(function (d, k) {
      var on = !!chartSel.on[d.key], behind = on && chartSel.previous && !!c.beh;
      if (u.series[1 + k].show !== behind) u.setSeries(1 + k, { show: behind });
      if (u.series[1 + n + k].show !== on) u.setSeries(1 + n + k, { show: on });
    });
    u.setData(chartData(c));
  });
  chartChips(c);
}

// 4. The chips.
function chartChipsBuild(c) {
  var box = document.createElement("div");
  box.className = "chips";
  chartSeries.forEach(function (d) { box.appendChild(chartChip(c, d)); });
  if (c.behind) box.appendChild(chartChip(c, chartPrevious));
  c.root.appendChild(box);
  c.chipsEl = box;
}

function chartChip(c, d) {
  var b = document.createElement("button"), line = document.createElement("i");
  b.type = "button";
  b.className = "chip";
  if (d.dash) line.className = "dash";
  line.style.borderColor = d.color;
  b.appendChild(line);
  b.appendChild(document.createTextNode(d.name));
  var ch = { d: d, el: b, v: document.createElement("b"), was: document.createElement("span"), unit: document.createElement("span") };
  ch.was.className = "was";
  if (!d.previous) { // the ninth chip shows no value
    b.appendChild(ch.v);
    b.appendChild(ch.was);
    b.appendChild(ch.unit);
  }
  b.addEventListener("click", function () { chartToggle(d); });
  c.chips.push(ch);
  return b;
}

// chartAt is the index of the point of shot s nearest to t ms; -1 for
// none, and for a t before or after the shot by more than one sample
// interval (its mean step), so that a shot that has ended shows a dash.
function chartAt(s, t) {
  var a = s.t_ms, lo = 0, hi = a.length - 1;
  if (hi < 0 || t == null) return -1;
  var step = hi > 0 ? (a[hi] - a[0]) / hi : 0;
  if (t < a[0] - step || t > a[hi] + step) return -1;
  while (lo < hi) {
    var m = (lo + hi) >> 1;
    if (a[m] < t) lo = m + 1; else hi = m;
  }
  if (lo > 0 && t - a[lo - 1] < a[lo] - t) lo--;
  return lo;
}

function chartFmt(d, s, i) {
  var v = i < 0 ? null : s[d.key][i];
  return v == null ? "–" : v.toFixed(d.dp === 0 ? 0 : 1);
}

// chartChips writes the values of both shots at uPlot's cursor (a dash
// for a shot that has none there); with no cursor, each shot's newest.
function chartChips(c) {
  if (!c.u) return; // uPlot calls before it is set up
  var idx = c.u.cursor.idx, was = c.beh && chartSel.previous, i, j;
  if (idx != null && c.u.data[0][idx] != null) {
    var t = c.u.data[0][idx] * 1000;
    i = chartAt(c.cur, t);
    j = was ? chartAt(c.beh, t) : -1;
  } else {
    i = c.cur.t_ms.length - 1;
    j = was ? c.beh.t_ms.length - 1 : -1;
  }
  c.chips.forEach(function (ch) {
    var d = ch.d, on = d.previous ? chartSel.previous : !!chartSel.on[d.key];
    ch.el.classList.toggle("off", !on);
    ch.el.setAttribute("aria-pressed", on);
    if (d.previous) return;
    ch.v.textContent = on ? chartFmt(d, c.cur, i) : "";
    ch.was.textContent = on && was ? "/ " + chartFmt(d, c.beh, j) : "";
    ch.unit.textContent = on ? d.unit : "";
    [ch.v, ch.was, ch.unit].forEach(function (e) { e.hidden = !e.textContent; });
  });
}

// chartToggle switches a series (or the shot behind) on every chart.
function chartToggle(d) {
  if (d.previous) chartSel.previous = !chartSel.previous;
  else chartSel.on[d.key] = !chartSel.on[d.key];
  chartSelSave();
  chartCharts.forEach(chartShow);
}

// 5. Loading. A failed ask keeps what is there; the next tick asks again.
function chartFetch(brew, from) {
  return fetch("/panel/shots/" + brew + "/points?from=" + from).then(function (r) {
    if (!r.ok) throw new Error("points: " + r.status);
    return r.json();
  });
}

// chartBehind loads the shot behind once; a failed ask is made again on
// the next tick.
function chartBehind(c) {
  if (!c.behind || c.beh || c.behPending) return;
  c.behPending = true;
  chartFetch(c.behind, 0).then(function (p) {
    c.behPending = false;
    if (c.dead) return;
    c.beh = chartEmpty();
    chartAppend(c.beh, p);
    chartShow(c);
  }, function () { c.behPending = false; });
}

function chartStart(c) {
  c.live = c.root.dataset.open === "true";
  c.started = Date.now();
  if (c.live) c.timer = setInterval(function () { chartTick(c); }, chartEvery);
  chartBusy(c);
  chartTick(c);
}

function chartTick(c) {
  chartBehind(c);
  if (c.pending) return;
  if (c.live && Date.now() - c.started > chartGiveUp) { chartStop(c); return; }
  c.pending = true;
  chartFetch(c.brew, c.cur.t_ms.length).then(function (p) {
    c.pending = false;
    if (c.dead) return;
    c.loaded = true;
    if (!p.open) c.ended = true;
    chartAppend(c.cur, p);
    chartShow(c);
    chartClock(c);
    if (!p.open) chartStop(c);
  }, function () { c.pending = false; });
}

// chartStop: the shot has ended (or ran too long); the next poll of the
// part may bring its finished card.
function chartStop(c) {
  c.live = false;
  clearInterval(c.timer);
  chartBusy(c);
}

function chartClock(c) {
  var card = c.root.closest(".card"), clock = card && card.querySelector("[data-chart-clock]"), a = c.cur.t_ms;
  if (clock && a.length) clock.textContent = (a[a.length - 1] / 1000).toFixed(1) + " s";
}

// 6. Living with htmx.
var chartCharts = new Map(); // brew + ":" + behind -> chart
var chartRoots = new WeakSet(); // the elements that are a chart's root

function chartBusy(c) {
  c.root.classList.toggle("chart-busy", !!(c.live || c.over || Date.now() < c.holdUntil));
}

// chartPointer: a finger on the chart keeps it busy, and for chartHold
// ms after it is lifted; a mouse for chartHold ms after its last move, so
// that a mouse left on the chart does not hold the part for ever. A
// finger makes no mouse moves for uPlot: its moves set the cursor here.
function chartPointer(c) {
  c.holdUntil = 0;
  function hold() {
    c.holdUntil = Date.now() + chartHold;
    clearTimeout(c.holdTimer);
    c.holdTimer = setTimeout(function () { chartBusy(c); }, chartHold + 50);
    chartBusy(c);
  }
  // A mouse holds only by moving: a card swapped in under a mouse at
  // rest fires pointerenter, and that must not hold the part again.
  c.root.addEventListener("pointerenter", function (e) {
    if (e.pointerType === "mouse") return;
    c.over = true;
    hold();
  });
  c.root.addEventListener("pointermove", function (e) {
    if (e.pointerType === "mouse") hold();
  });
  c.root.addEventListener("pointerleave", function (e) {
    c.over = false;
    if (e.pointerType !== "mouse") {
      c.u.setCursor({ left: -10, top: -10 });
      hold();
    } else {
      c.holdUntil = 0;
      chartBusy(c);
    }
  });
  c.u.over.addEventListener("pointermove", function (e) {
    if (e.pointerType === "mouse") return;
    var r = c.u.over.getBoundingClientRect();
    c.u.setCursor({ left: e.clientX - r.left, top: e.clientY - r.top });
  });
}

// chartScan makes every new data-chart element a chart, or puts the kept
// chart of its key in its place, and destroys the charts that are gone.
function chartScan() {
  document.querySelectorAll("[data-chart]").forEach(function (el) {
    if (chartRoots.has(el)) return;
    var key = el.dataset.brew + ":" + (el.dataset.behind || ""), c = chartCharts.get(key);
    if (c && !c.root.isConnected) {
      c.root.dataset.open = el.dataset.open;
      el.replaceWith(c.root);
      // Not loaded yet, or given up before the end: load the rest.
      if (!c.loaded || (!c.ended && !c.live)) chartTick(c);
      chartBehind(c);
      return;
    }
    chartRoots.add(el);
    chartCharts.set(key, chartBuild(el));
  });
  chartCharts.forEach(function (c, key) {
    if (c.root.isConnected) return;
    c.dead = true;
    clearInterval(c.timer);
    clearTimeout(c.holdTimer);
    c.ro.disconnect();
    c.u.destroy();
    chartCharts.delete(key);
  });
}

document.addEventListener("DOMContentLoaded", chartScan);
document.addEventListener("htmx:after:swap", chartScan);
