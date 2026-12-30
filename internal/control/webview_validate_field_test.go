package control

import "testing"

// TestHarnessFormNumberFieldValidates pins the wired number field: a bad entry
// is refused where it is typed (a message under the field, the box marked
// invalid) and the bad value never reaches the document, while a good entry -
// typed with grouping, as the range is shown - is stored as the plain number.
// It also proves the box keeps what the person typed instead of swallowing it,
// which is the whole reason a number box was replaced with a text box.
func TestHarnessFormNumberFieldValidates(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const byTag = (el, tag) => { const out = []; (function w(n){ for (const c of n.childNodes||[]){ if (c.tagName===tag) out.push(c); if (c.childNodes) w(c); } })(el); return out; };
const byName = (el, name) => byTag(el, "input").find((i) => i.getAttribute("name") === name);
const hasClass = (el, c) => (el.className || "").split(" ").includes(c);
const fire = (el) => { for (const fn of (el.listeners||{}).input || []) fn({}); };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

const CHECK = { valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [], reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1 };
const doc = { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: { prompt: "hi", model: { name: "m", endpoint: "http://lab.home:4000" } } };
const encodes = [];
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path === "/api/providers") return { providers: [{ name: "lab", type: "litellm", url: "http://lab.home:4000", local: true, private: true, usedBy: ["h"] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 4096, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: [] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/providers/lab/models") return { models: [{ id: "m" }] };
  if (path === "/api/harness/encode") { encodes.push(body.doc); return { yaml: "x\n", check: CHECK }; }
  return {};
};
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const ui = { h, api, set: (el, ...kids) => { el.childNodes = []; append(el, kids); }, show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); }, fail: () => {}, say: () => {}, checkBlock: (c) => [h("div", {}, String(c.risk))], runDialog: () => {} };
await harnessEditor(ui, null, "");
await wait(400);

const el = byName(globalThis.__page, "spec.model.contextWindow");
if (!el) throw new Error("no context window field on the form");

// The Max turns field shows a soft, non-blocking note at 1 or 2 and none at 5.
const turns = byName(globalThis.__page, "spec.budget.maxTurns");
if (!turns) throw new Error("no max turns field on the form");
const hints = () => byTag(globalThis.__page, "p").filter((p) => hasClass(p, "field-hint") && !p.hidden);
turns.value = "2";
fire(turns);
if (!hints().some((p) => (p.textContent || "").includes("Few tasks finish"))) {
  throw new Error("max turns 2 did not show the soft hint");
}
if (hasClass(turns, "invalid")) throw new Error("the soft hint must not mark the field invalid");
turns.value = "5";
fire(turns);
if (hints().some((p) => (p.textContent || "").includes("Few tasks finish"))) {
  throw new Error("max turns 5 should not show the soft hint");
}

// A letter is kept, not swallowed, and refused in place.
el.value = "12e";
fire(el);
if (el.value !== "12e") throw new Error("the box threw the letters away: " + el.value);
if (!hasClass(el, "invalid")) throw new Error("a bad number is not marked invalid");
const errs = byTag(globalThis.__page, "p").filter((p) => hasClass(p, "field-error"));
if (!errs.some((p) => !p.hidden && (p.textContent || "").includes("whole number"))) throw new Error("no inline whole-number message shown");
await wait(400);
const last = encodes[encodes.length - 1] || {};
if (last.spec && last.spec.model && last.spec.model.contextWindow !== undefined) throw new Error("a bad value reached the document: " + JSON.stringify(last.spec.model.contextWindow));

// A good value, typed with grouping, clears the error and is stored as a number.
el.value = "1,000,000";
fire(el);
if (hasClass(el, "invalid")) throw new Error("a good number is still marked invalid");
await wait(400);
const ok = encodes[encodes.length - 1] || {};
if (!ok.spec || !ok.spec.model || ok.spec.model.contextWindow !== 1000000) throw new Error("the grouped number was not stored as 1000000: " + JSON.stringify(ok.spec && ok.spec.model));
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}
