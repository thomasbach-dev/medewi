// The panel's own script. htmx does the rest.
//
// panelIdle is the filter of every polled part
// (hx-trigger="every 2s [panelIdle(this)]"). A part is not replaced
//   - while the user is in one of its fields,
//   - while a field holds something typed and not saved,
//   - while one of its fold-outs is open,
//   - while one of its forms waits for its answer (htmx marks it with
//     htmx-request): a power change takes up to 12 s to verify, and the
//     answer goes to the part the form was in,
//   - for panelHold ms after a message appeared in it (role="alert" or
//     role="status"), so that "Saved." or a refusal can be read.
// A replaced part comes back clean.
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

document.addEventListener("input", function (e) {
  if (e.target && e.target.classList) e.target.classList.add("dirty");
});
