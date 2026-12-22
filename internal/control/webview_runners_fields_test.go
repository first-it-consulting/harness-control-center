package control

import "testing"

// TestRunnerFieldsBlockBadInput pins the runner add/edit fields: a bad name
// shows a message under the field and reports not-ok (so the dialog keeps Save
// dead and never POSTs), and a fixed name clears it. The address only counts
// while it is shown.
func TestRunnerFieldsBlockBadInput(t *testing.T) {
	runViewTest(t, `
const { runnerFields } = await import(new URL("__RUNNERS_JS__"));
const byTag = (el, tag) => { const out = []; (function w(n){ for (const c of n.childNodes||[]){ if (c.tagName===tag) out.push(c); if (c.childNodes) w(c); } })(el); return out; };
const hasClass = (el, c) => String(el.className||"").split(" ").includes(c);
const fire = (el, type) => { for (const fn of (el.listeners||{})[type] || []) fn({}); };
const visibleErr = (root) => byTag(root, "p").filter((p) => hasClass(p, "field-error") && !p.hidden);

// No ssh aliases: the address box is shown (kind is ssh, no host select), so it
// must be filled too.
const f = runnerFields(h, null, []);
const root = h("div", {}); root.append(...f.labels);
const name = byTag(root, "input")[0];
const where = byTag(root, "input")[1];

// Opened, it says nothing yet; sent empty, it says what is missing.
if (visibleErr(root).length || !f.clean()) throw new Error("the form opens in red");
if (f.ok() || visibleErr(root).length !== 2) throw new Error("an empty form is sent, or does not say what is missing");

// A good name with an empty address: not ok, and the address says so.
name.value = "build-box"; fire(name, "input");
if (f.ok()) throw new Error("an empty address should not be ok");
if (!visibleErr(root).some((p) => (p.textContent||"").includes("where to reach"))) throw new Error("no message for the empty address");
// Filled, both fields pass.
where.value = "user@10.0.0.5"; fire(where, "input");
if (!f.ok()) throw new Error("a good name and a filled ssh address should be ok");

// A bad name (uppercase / leading hyphen) is refused in place and blocks.
name.value = "Build Box"; fire(name, "input");
if (f.ok()) throw new Error("an uppercase name with a space was accepted");
if (!visibleErr(root).some((p) => (p.textContent||"").includes("lowercase"))) throw new Error("no message for the bad name");
if (name.value !== "Build Box") throw new Error("the bad name was not kept as typed");

// Fixed, the message clears and it is ok again.
name.value = "build-box"; fire(name, "input");
if (!f.ok()) throw new Error("a valid name should be ok again");
if (visibleErr(root).some((p) => (p.textContent||"").includes("lowercase"))) throw new Error("the name message did not clear");

// The address is the server's to refuse, and it is said here already.
for (const v of ["box:22", "a b", "-oProxyCommand=x"]) {
  where.value = v; fire(where, "input");
  if (f.clean() || f.ok()) throw new Error("the address " + v + " is taken");
}
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}
