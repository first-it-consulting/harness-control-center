package control

import "testing"

// "Add it here" lists the runner and nothing more; whatever would replace it
// asks first and names both programs, and a no replaces nothing.
func TestLocalRunnerIsNotReplacedUnasked(t *testing.T) {
	runViewTest(t, `
const { localParts, setupLocal } = await import(new URL("__LOCAL_JS__"));
const calls = [];
let asked = null;
const api = async (method, path, body) => {
  calls.push(method + " " + path + (body ? " " + JSON.stringify(body) : ""));
  if (path === "/api/local/setup" && !(body && body.replace)) {
    const e = new Error("confirm it first");
    e.data = { replace: { nowVersion: "v1", nowProgram: "/repo/bin/hcc", version: "v2", program: "/other/bin/hcc" } };
    throw e;
  }
  return {};
};
const all = (el, tag) => {
  const out = [];
  (function w(n) { for (const c of n.childNodes || []) { if (String(c.tagName).toLowerCase() === tag) out.push(c); w(c); } })(el);
  return out;
};
globalThis.onShowModal = (d) => { asked = d; };
const tick = () => new Promise((r) => setTimeout(r, 0));
const p = localParts({ h, api, fail: (e) => { throw e; }, say: () => {} },
  { answering: true, registered: false, ready: true, setup: { running: false, steps: [] } }, () => {});
const add = p.body.flatMap((n) => all(n, "button")).find((b) => b.textContent === "Add it here");
if (!add) throw new Error("no Add it here");
add.click();
await tick();
if (calls.join() !== "POST /api/local/register") throw new Error("adding did more than listing: " + calls.join("; "));

const answer = async (label) => {
  calls.length = 0; asked = null;
  const done = setupLocal(api, true);
  await tick();
  if (!asked) throw new Error("it did not ask");
  for (const w of ["v1", "/repo/bin/hcc", "v2", "/other/bin/hcc"]) if (!asked.textContent.includes(w)) throw new Error("the question lacks " + w + ": " + asked.textContent);
  all(asked, "button").find((b) => b.textContent === label).click();
  return done;
};
if (await answer("Cancel") !== false || calls.some((c) => c.includes('"replace":true'))) throw new Error("a no replaced it: " + calls.join("; "));
if (await answer("Replace and restart") !== true || !calls.some((c) => c.includes('"replace":true'))) throw new Error("a yes did nothing: " + calls.join("; "));
console.log("OK");
`, map[string]string{"LOCAL_JS": "local.js"})
}
