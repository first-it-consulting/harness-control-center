package control

import "testing"

// TestHarnessFormLoopIntervalBlocks pins the wired loop-interval field on the
// REAL harnessEditor (not a stub): choosing "again and again" reveals the
// Pause-between-runs box, and a value the server would refuse (no unit, a
// non-duration) is marked in place and holds the editor blocked until fixed.
func TestHarnessFormLoopIntervalBlocks(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const byTag = (el, tag) => { const out = []; (function w(n){ for (const c of n.childNodes||[]){ if (c.tagName===tag) out.push(c); if (c.childNodes) w(c); } })(el); return out; };
const byName = (el, name) => byTag(el, "input").find((i) => i.getAttribute("name") === name);
const hasClass = (el, c) => String(el.className||"").split(" ").includes(c);
const fire = (el, type) => { for (const fn of (el.listeners||{})[type] || []) fn({}); };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const visibleErr = (root) => byTag(root, "p").filter((p) => hasClass(p, "field-error") && !p.hidden);

const CHECK = { valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [], reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1 };
const doc = { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: { prompt: "hi", model: { name: "m", endpoint: "http://lab.home:4000" } } };
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path === "/api/providers") return { providers: [{ name: "lab", type: "litellm", url: "http://lab.home:4000", local: true, private: true, usedBy: ["h"] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 4096, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: [] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/credentials" || path === "/api/variables") return { credentials: [], variables: [] };
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/providers/lab/models") return { models: [{ id: "m" }] };
  if (path === "/api/harness/encode") return { yaml: "x\n", check: CHECK };
  return {};
};
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const ui = { h, api, set: (el, ...kids) => { el.childNodes = []; append(el, kids); }, show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); }, fail: () => {}, say: () => {}, checkBlock: (c) => [h("div", {}, String(c.risk))], runDialog: () => {} };
const encodes = [];
const api0 = api;
const apiEnc = async (method, path, body) => { const r = await api0(method, path, body); if (path === "/api/harness/encode") encodes.push(body.doc); return r; };
ui.api = apiEnc;
const ed = await harnessEditor(ui, null, "");
void ed;
await wait(400);

// Choose "again and again" so the loop fields render.
const loopRadio = byTag(globalThis.__page, "input").find((i) => i.getAttribute("type") === "radio" && i.getAttribute("value") === "loop");
if (!loopRadio) throw new Error("no loop trigger radio");
fire(loopRadio, "change");
await wait(400);

const iv = byName(globalThis.__page, "spec.trigger.loop.interval");
if (!iv) throw new Error("the loop interval field did not render");
iv.value = "30"; fire(iv, "input");
await wait(400);
if (!hasClass(iv, "invalid")) throw new Error("a unit-less duration was not marked invalid");
if (!visibleErr(globalThis.__page).some((p) => (p.textContent||"").includes("duration"))) throw new Error("no duration message shown");
if (iv.value !== "30") throw new Error("the bad value was not kept as typed");
// The bad duration must not reach the stored document.
const lastBad = encodes[encodes.length - 1] || {};
const ivBad = lastBad.spec && lastBad.spec.trigger && lastBad.spec.trigger.loop && lastBad.spec.trigger.loop.interval;
if (ivBad !== undefined) throw new Error("a bad duration reached the document: " + JSON.stringify(ivBad));

iv.value = "10m"; fire(iv, "input");
await wait(400);
if (hasClass(iv, "invalid")) throw new Error("a good duration was still marked invalid");
const lastGood = encodes[encodes.length - 1] || {};
const ivGood = lastGood.spec && lastGood.spec.trigger && lastGood.spec.trigger.loop && lastGood.spec.trigger.loop.interval;
if (ivGood !== "10m") throw new Error("a good duration was not stored: " + JSON.stringify(ivGood));

// A redraw makes every field anew. What was refused stands there again with
// its reason: an empty field and a dead Save would leave nothing to fix.
const page = () => globalThis.__page;
const pick = (value) => fire(byTag(page(), "input").find((i) => i.getAttribute("type") === "radio" && i.getAttribute("value") === value), "change");
let tok = byName(page(), "spec.budget.maxTokens");
tok.value = "1e3"; fire(tok, "input");
pick("loop");
tok = byName(page(), "spec.budget.maxTokens");
if (tok.value !== "1e3" || !hasClass(tok, "invalid") || !ed.isBlocked()) throw new Error("a refused number is lost when the form is drawn anew: " + JSON.stringify(tok.value) + " " + tok.className);
tok.value = "5000"; fire(tok, "input");
if (ed.isBlocked()) throw new Error("the fixed number still holds Save");

// A field that goes away takes its block along.
pick("schedule");
let cron = byName(page(), "spec.trigger.schedule");
cron.value = "every day"; fire(cron, "input");
if (!ed.isBlocked()) throw new Error("a bad cron does not hold Save");
fire(byTag(page(), "input").find((i) => i.getAttribute("name") === "spec.trigger.schedule"), "input");
pick("manual");
if (byName(page(), "spec.trigger.schedule")) throw new Error("the cron is still there");
if (ed.isBlocked()) throw new Error("the cron that went away still holds Save, with nothing on the page to fix");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}
