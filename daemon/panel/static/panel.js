// The panel's own script. htmx does the rest. It has three jobs, all
// about not losing what the user did and not leaving them guessing.
//
// 1. panelIdle: a polled part (hx-trigger="every 2s [panelIdle(this)]") is
//    not replaced
//      - while the user is in one of its fields,
//      - while a field holds something typed and not saved,
//      - while one of its fold-outs is open,
//      - while one of its forms waits for its answer (htmx marks it with
//        htmx-request): a power change takes up to 12 s to verify, and
//        the answer goes to the part the form was in,
//      - while a chart in it is busy (chart.js marks it with chart-busy):
//        a running shot's chart grows, or a finger is on a chart,
//      - for panelHold ms after a message appeared in it (role="alert" or
//        role="status"), so that "Saved." or a refusal can be read.
//    The filter is asked when the 2 s are over and again when the answer
//    arrives (htmx:before:swap), because the user can start typing in
//    between. A replaced part comes back clean.
//
// 2. An action in a part that holds something typed and not saved, in
//    another form than the one being sent, is not sent: its answer would
//    replace the part and wipe the typing. The part says so instead.
//
// 3. When medewid does not answer, a line at the top says so, until an
//    answer comes again.
var panelHold = 8000;
var panelSeen = new WeakMap(); // a message element -> when it was first seen

function panelIdle(el) {
  if (el.querySelector(".dirty, details[open], .htmx-request, .chart-busy")) return false;
  var a = document.activeElement;
  if (a && el.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName)) return false;
  var msgs = el.querySelectorAll('[role="alert"], [role="status"]');
  for (var i = 0; i < msgs.length; i++) {
    if (!panelSeen.has(msgs[i])) panelSeen.set(msgs[i], Date.now());
    if (Date.now() - panelSeen.get(msgs[i]) < panelHold) return false;
  }
  return true;
}

// panelSay shows text as a message at the end of el, once.
function panelSay(el, text) {
  var old = el.querySelector(".msg.local");
  if (old) old.remove();
  var p = document.createElement("p");
  p.className = "msg local";
  p.setAttribute("role", "alert");
  p.textContent = text;
  el.appendChild(p);
}

function panelOffline(on) {
  var bar = document.getElementById("offline");
  if (on && !bar) {
    bar = document.createElement("p");
    bar.id = "offline";
    bar.setAttribute("role", "alert");
    bar.textContent = "medewid does not answer. What you see may be old.";
    document.body.insertBefore(bar, document.body.firstChild);
  } else if (!on && bar) {
    bar.remove();
  }
}

document.addEventListener("input", function (e) {
  if (e.target && e.target.classList) e.target.classList.add("dirty");
});

// Written for htmx 4: events are "htmx:before:request" and the like, and
// their detail holds one context (ctx) with the element that asked
// (sourceElement), the target, the request and, once it is there, the
// response. A request or a swap is stopped with preventDefault.

// htmx 4 swaps every answer by default. The panel answers what a part
// cannot show with a 4xx or 5xx of plain text: that must not replace a part.
htmx.config.noSwap = [204, 304, "4xx", "5xx"];

function panelVerb(ctx) {
  return ((ctx.request && ctx.request.method) || "GET").toUpperCase();
}

// A poll asks for the part itself: the element that asks is the target.
function panelIsPoll(ctx) {
  return panelVerb(ctx) === "GET" && ctx.sourceElement === ctx.target;
}

document.addEventListener("htmx:before:swap", function (e) {
  var ctx = e.detail.ctx;
  if (ctx && ctx.target && panelIsPoll(ctx) && ctx.target.isConnected && !panelIdle(ctx.target)) e.preventDefault();
});

document.addEventListener("htmx:before:request", function (e) {
  var ctx = e.detail.ctx;
  if (!ctx || panelVerb(ctx) === "GET" || !ctx.target || !ctx.sourceElement) return;
  var form = ctx.sourceElement.closest("form") || ctx.sourceElement;
  var dirty = ctx.target.querySelectorAll(".dirty");
  for (var i = 0; i < dirty.length; i++) {
    if (!form.contains(dirty[i])) {
      e.preventDefault();
      panelSay(ctx.target, "Save what you typed first. Nothing was changed.");
      return;
    }
  }
});

// Any answer means medewid is there; a request that got none means it is not.
document.addEventListener("htmx:after:request", function () { panelOffline(false); });
document.addEventListener("htmx:error", function (e) {
  var ctx = e.detail.ctx;
  if (ctx && ctx.request && !ctx.response) panelOffline(true);
});
document.addEventListener("htmx:response:error", function (e) {
  var ctx = e.detail.ctx;
  if (ctx && panelVerb(ctx) !== "GET" && ctx.target && ctx.target.isConnected) {
    panelSay(ctx.target, "Not done: medewid answered with an error (" + ctx.response.status + ").");
  }
});
