package control

import "testing"

// The number box keeps what was typed in sight and refuses it out loud: a
// browser's own number box hands the form "" for a letter it still shows.
func TestNumBox(t *testing.T) {
	runViewTest(t, `
const { numBox } = await import(new URL("__NUMBOX_JS__"));
let last = null;
const port = numBox(h, { min: 1, max: 65535 }, 7443, { "aria-label": "Port" }, (ok) => { last = ok; });
if (port.el.getAttribute("type") !== "text" || port.el.getAttribute("inputmode") !== "numeric") throw new Error("not a text box for numbers");
if (!port.ok() || port.value() !== 7443 || !port.err.hidden) throw new Error("a good value is refused: " + port.err.textContent);
for (const v of ["", " ", "e", "1e3", "0x10", "+5", "-1", "1.5", "0", "65536", "8,00", "80 80"]) {
  port.el.value = v;
  port.el.fire("input");
  if (last !== false || port.err.hidden || !port.err.textContent) throw new Error("takes " + JSON.stringify(v));
  if (port.el.value !== v) throw new Error("the box rewrote what was typed: " + port.el.value);
}
port.el.value = " 8,443 ";
port.el.fire("input");
if (last !== true || port.value() !== 8443) throw new Error("a grouped number with spaces is refused: " + port.err.textContent + " " + port.value());
const price = numBox(h, { min: 0, max: 999.99, float: true }, 0.25);
if (!price.ok() || price.value() !== 0.25) throw new Error("a fraction is refused where it belongs");
price.el.value = "1000";
if (price.ok()) throw new Error("a price over the bound is taken");
console.log("OK");
`, map[string]string{"NUMBOX_JS": "numbox.js"})
}
