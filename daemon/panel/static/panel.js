// The panel's own script. htmx does the rest.
//
// panelIdle is the filter of every polled part that can hold a field
// (hx-trigger="every 2s [panelIdle(this)]"): the part is not replaced while
// the user is in one of its fields, has typed into one and not saved, or
// has opened one of its fold-outs. A replaced part comes back clean.
function panelIdle(el) {
  if (el.querySelector(".dirty, details[open]")) return false;
  var a = document.activeElement;
  return !(a && el.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName));
}

document.addEventListener("input", function (e) {
  if (e.target && e.target.classList) e.target.classList.add("dirty");
});
