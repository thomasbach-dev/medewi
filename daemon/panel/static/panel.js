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
//      - for panelHold ms after a message appeared in it (role="alert" or
//        role="status"), so that "Saved." or a refusal can be read.
//    The filter is asked when the 2 s are over and again when the answer
//    arrives (htmx:beforeSwap), because the user can start typing in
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
  if (el.querySelector(".dirty, details[open], .htmx-request")) return false;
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

// A poll asks for the part itself: the element that sends is the target.
function panelIsPoll(d) {
  return d.requestConfig && d.requestConfig.verb === "get" && d.elt === d.target;
}

document.addEventListener("htmx:beforeSwap", function (e) {
  var d = e.detail;
  if (panelIsPoll(d) && d.target.isConnected && !panelIdle(d.target)) d.shouldSwap = false;
});

document.addEventListener("htmx:beforeRequest", function (e) {
  var d = e.detail;
  if (!d.requestConfig || d.requestConfig.verb === "get" || !d.target || !d.elt) return;
  var form = d.elt.closest("form") || d.elt;
  var dirty = d.target.querySelectorAll(".dirty");
  for (var i = 0; i < dirty.length; i++) {
    if (!form.contains(dirty[i])) {
      e.preventDefault();
      panelSay(d.target, "Save what you typed first. Nothing was changed.");
      return;
    }
  }
});

document.addEventListener("htmx:afterRequest", function (e) {
  var xhr = e.detail.xhr;
  if (xhr && xhr.status > 0) panelOffline(false);
});
document.addEventListener("htmx:sendError", function () { panelOffline(true); });
document.addEventListener("htmx:timeout", function () { panelOffline(true); });
document.addEventListener("htmx:responseError", function (e) {
  var d = e.detail;
  if (d.requestConfig && d.requestConfig.verb !== "get" && d.target && d.target.isConnected) {
    panelSay(d.target, "Not done: medewid answered with an error (" + d.xhr.status + ").");
  }
});
