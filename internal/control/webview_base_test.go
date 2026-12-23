package control

import "testing"

// The Versions row offers the base a runner says it can add, asks first, and
// shows a build of an image no runner reports yet; its image is updated apart.
func TestVersionsAddABase(t *testing.T) {
	runViewTest(t, `
const { harnessPage, versionLine } = await import(new URL("__HARNESSES_JS__"));
globalThis.location = { hash: "" };
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const settle = async () => { for (let i = 0; i < 12; i++) await new Promise((r) => setTimeout(r, 0)); };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const versions = [{ runner: "mac", image: "claude-code", version: "2.1.353" }, { runner: "both", image: "claude-code", version: "2.1.354" }, { runner: "both", image: "claude-code-wolfi", version: "2.1.353" }, { runner: "old", image: "claude-code", version: "2.1.354" }];
let updates = {};
const posted = [];
const api = async (method, path, body) => {
  if (method === "POST" && path.endsWith("/update")) { posted.push(body); return {}; }
  if (method === "POST") return {};
  if (path === "/api/harness-catalog") return { harnesses: [{ name: "claude-code", displayName: "Claude Code", thinkingTokens: 0, agents: [], versions }] };
  if (path === "/api/runners") return [
    { name: "mac", status: { target: "local", images: ["claude-code"], addableImages: ["claude-code-wolfi", "claude-code-future"], harnessUpdates: updates } },
    { name: "both", status: { target: "local", images: ["claude-code", "claude-code-wolfi"] } },
    { name: "old", status: { target: "local", images: ["claude-code"] } }];
  if (path.startsWith("/api/harness-registry/")) return { version: "2.1.354", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  throw new Error("unexpected " + method + " " + path);
};
let page;
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: (...k) => { page = k.flat().find((x) => x && x.tagName === "section"); }, say: () => {}, fail: (e) => { throw e; } };
// labels opens every row's menu in turn and keeps what adds a base. The last
// menu stays open, so an entry of an earlier one is opened again by its row.
const labels = () => walk(page, (c) => c.tagName === "button" && String(c.getAttribute("aria-label") || "").startsWith("More for")).filter((m) => {
  m.click();
  const has = walk(document.body, (c) => c.tagName === "button" && c.textContent.startsWith("Add Wolfi (glibc)")).length > 0;
  m.click();
  return has;
});
const addOn = (m) => { m.click(); walk(document.body, (c) => c.tagName === "button" && c.textContent.startsWith("Add Wolfi (glibc)"))[0].click(); };

await harnessPage(ui, "claude-code");
await settle();
let add = labels();
if (add.length !== 1) throw new Error("the base is offered " + add.length + " times, want once (on mac)");
if (page.textContent.includes("future")) throw new Error("a base without words for it is offered");
if (walk(page, (c) => c.nodeType === 1 && c.textContent === "Wolfi (glibc)").length === 0) throw new Error("the second image does not say its base");

let asked = "";
globalThis.onShowModal = (d) => {
  if (d.id !== "ask") return;
  asked = d.textContent;
  if (posted.length) throw new Error("it was built without asking: " + JSON.stringify(posted));
  walk(d, (c) => c.tagName === "button" && c.textContent === answer)[0].click();
};
let answer = "Cancel";
addOn(add[0]);
await settle();
if (!asked.includes("no agent changes until you choose it")) throw new Error("the question does not say what it does: " + asked);
if (posted.length) throw new Error("Cancel builds it");
answer = "Add it";
addOn(labels()[0]);
await settle();
if (JSON.stringify(posted) !== JSON.stringify([{ runner: "mac", action: "add", base: "wolfi" }])) throw new Error("sent " + JSON.stringify(posted));

// The update chip of the second image moves that image.
posted.length = 0;
const chips = walk(page, (c) => c.tagName === "button" && c.textContent.trim() === "update");
if (chips.length !== 2) throw new Error("update is offered " + chips.length + " times, want on mac and on the Wolfi image of both");
chips[1].click();
await settle();
if (JSON.stringify(posted) !== JSON.stringify([{ runner: "both", action: "update", base: "wolfi" }])) throw new Error("sent " + JSON.stringify(posted));

// While it builds the image stands there, and is not offered again; a
// failure can be tried again.
updates = { "claude-code-wolfi": { state: "building", phase: "fetching glibc", at: new Date().toISOString() } };
await harnessPage(ui, "claude-code");
await settle();
if (!page.textContent.includes("fetching glibc") || !page.textContent.includes("not there yet")) throw new Error("the build is not to be seen: " + page.textContent);
const order = walk(page, (c) => c.tagName === "tr").map((r) => r.textContent).filter((t) => /^(mac|both|old)/.test(t)).map((t) => t.replace(/^(mac|both|old).*$/, "$1") + (t.includes("Wolfi") ? "+" : ""));
if (!order.join().endsWith("mac,mac+,both,both+,old")) // another tab lists the images too
  throw new Error("the rows stand as " + order.join());
if (labels().length) throw new Error("a base that is being built is offered again");

// Ready: the image takes its place with its version, without a reload.
updates = { "claude-code-wolfi": { state: "ready", detail: "2.1.353" } };
versions.splice(1, 0, { runner: "mac", image: "claude-code-wolfi", version: "2.1.353" });
await new Promise((r) => setTimeout(r, 2300));
await settle();
if (page.textContent.includes("not there yet") || walk(page, (c) => c.tagName === "tr" && c.textContent.startsWith("mac") && c.textContent.includes("Wolfi (glibc)") && c.textContent.includes("2.1.353")).length !== 1) throw new Error("a finished image does not show without a reload: " + page.textContent);
versions.splice(1, 1);

posted.length = 0;
updates = { "claude-code-wolfi": { state: "failed", detail: "the disk is full" } };
await harnessPage(ui, "claude-code");
await settle();
walk(page, (c) => c.tagName === "button" && c.textContent.trim() === "retry")[0].click();
await settle();
if (JSON.stringify(posted) !== JSON.stringify([{ runner: "mac", action: "add", base: "wolfi" }])) throw new Error("the retry sent " + JSON.stringify(posted));

const line = versionLine([{ runner: "a", image: "claude-code", version: "2.1.353" }, { runner: "a", image: "claude-code-wolfi", version: "2.1.353" }]).text;
if (!line.includes("1 runner")) throw new Error("a runner with two bases counts twice: " + line);
console.log("OK");
`, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

// The form shows the base only where there is a choice, keeps one no runner
// has on screen with the way out, and stores nothing for the default.
func TestFormChoosesABase(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const CHECK = { valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [], reach: { hosts: [] }, maxTokens: 1, maxCostUSD: 1 };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
let images, base, encoded, page, given = "";
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images, tools: {}, harnesses: { "claude-code-wolfi": [{ name: "claude-code", version: "9.9.9" }], "claude-code": [{ name: "claude-code", version: "2.1.353" }] } } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/harness-catalog") return { harnesses: [{ name: "claude-code", displayName: "Claude Code", thinkingTokens: 0, base: given, agents: [], versions: [] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 4096, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: [] };
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" }, spec: { runtime: "claude-code", target: "local", prompt: "hi", sandbox: base ? { image: "claude-code", base } : { image: "claude-code" } } } };
  if (path === "/api/harness/encode") { encoded = JSON.parse(JSON.stringify(body.doc)); return { yaml: "x\n", check: CHECK }; }
  if (path.endsWith("credentials") || path === "/api/variables") return { credentials: [], variables: [] };
  return {};
};
const ui = { h, api, set: (el, ...kids) => { el.childNodes = []; append(el, kids); }, show: (...kids) => { page = h("div", {}); append(page, kids); }, fail: (e) => { throw e; }, say: () => {}, checkBlock: () => [], runDialog: () => {} };
const open = async (i, b) => { images = i; base = b; await harnessEditor(ui, null, ""); await wait(400); return walk(page, (c) => c.tagName === "select" && c.getAttribute("name") === "spec.sandbox.base")[0]; };

if (await open(["base", "claude-code"], "")) throw new Error("a choice of one is offered");
if (page.textContent.includes("9.9.9")) throw new Error("the harness wears the version of its other base");
const sel = await open(["base", "claude-code", "claude-code-wolfi"], "");
if (!sel) throw new Error("the base cannot be chosen");
sel.value = "wolfi"; for (const f of sel.listeners.change) f({});
await wait(400);
if (encoded.spec.sandbox.base !== "wolfi" || encoded.spec.sandbox.image !== "claude-code") throw new Error("stored " + JSON.stringify(encoded.spec.sandbox));
if (!page.textContent.includes("same rights as the default")) throw new Error("the choice is not explained");
const again = walk(page, (c) => c.tagName === "select" && c.getAttribute("name") === "spec.sandbox.base")[0];
again.value = ""; for (const f of again.listeners.change) f({});
await wait(400);
if ("base" in encoded.spec.sandbox) throw new Error("the default is written down: " + JSON.stringify(encoded.spec.sandbox));

// The harness gives a base: the first choice says so, Alpine is a choice that
// is written down, and one the runner lacks is said although the agent did not
// name it.
given = "wolfi";
const g = await open(["base", "claude-code", "claude-code-wolfi"], "");
const labels = walk(g, (c) => c.tagName === "option").map((o) => o.textContent).join("|");
if (labels !== "use harness (Wolfi (glibc))|Alpine|Wolfi (glibc)") throw new Error("the choices are " + labels);
if (!page.textContent.includes("same rights as the default")) throw new Error("what the harness gives is not explained");
g.value = "alpine"; for (const f of g.listeners.change) f({});
await wait(400);
if (encoded.spec.sandbox.base !== "alpine") throw new Error("staying on Alpine is not stored: " + JSON.stringify(encoded.spec.sandbox));
if (!(await open(["base", "claude-code"], "")) || !page.textContent.includes("No runner this agent may run on has it")) throw new Error("a base the harness gives and the runner lacks is not said");
given = "";

if (!(await open(["base", "claude-code"], "wolfi")) || !page.textContent.includes("No runner this agent may run on has it")) throw new Error("an agent on a base that is gone does not say so");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// A base goes again from its own row, after a question that names the agents on
// it; and the older versions of two bases on one runner are told apart.
func TestVersionsRemoveABase(t *testing.T) {
	runViewTest(t, `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));
globalThis.location = { hash: "" };
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const settle = async () => { for (let i = 0; i < 12; i++) await new Promise((r) => setTimeout(r, 0)); };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
let images = ["claude-code", "claude-code-wolfi"];
const sent = [], said = [];
const api = async (method, path) => {
  if (method === "DELETE") { sent.push(path); images = ["claude-code"]; return { freed: 1500000000 }; }
  if (method === "POST") return {};
  if (path === "/api/harness-catalog") return { harnesses: [{ name: "claude-code", displayName: "Claude Code", thinkingTokens: 0, agents: [], versions: images.map((image) => ({ runner: "mac", image, version: "2.1.354", prev: image === "claude-code" ? "2.1.340" : "2.1.350" })) }] };
  if (path === "/api/runners") return [{ name: "mac", status: { target: "local", images, removableImages: images.slice(1) } }];
  if (path === "/api/harnesses") return [{ name: "glibc-agent", image: "claude-code-wolfi" }, { name: "plain", image: "claude-code" }];
  if (path.endsWith("/kept")) return [{ version: "2.1.354", current: true, size: 1 }, { version: path.includes("wolfi") ? "2.1.350" : "2.1.340", size: 1000, builtAt: "2026-12-20T10:00:00Z" }];
  if (path.startsWith("/api/harness-registry/")) return { version: "2.1.354", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  throw new Error("unexpected " + method + " " + path);
};
let page;
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: (...k) => { page = k.flat().find((x) => x && x.tagName === "section"); }, say: (t) => said.push(t), fail: (e) => { throw e; } };
await harnessPage(ui, "claude-code");
await settle();

const toggles = () => walk(page, (c) => c.tagName === "button" && c.textContent.includes("1 older version"));
toggles()[0].click();
await settle();
if (!page.textContent.includes("2.1.340") || page.textContent.includes("2.1.350")) throw new Error("the first row opens the wrong versions: " + page.textContent);
toggles()[1].click();
await settle();
if (!page.textContent.includes("2.1.340") || !page.textContent.includes("2.1.350")) throw new Error("the two rows do not keep their versions apart: " + page.textContent);

const entry = () => walk(document.body, (c) => c.tagName === "button" && c.textContent.startsWith("Remove Wolfi (glibc)"));
const menus = () => walk(page, (c) => c.tagName === "button" && String(c.getAttribute("aria-label") || "").startsWith("More for"));
menus()[0].click();
if (entry().length) throw new Error("the default image can be removed");
menus()[0].click();
let asked = "", answer = "Cancel";
globalThis.onShowModal = (d) => { if (d.id !== "ask") return; asked = d.textContent; walk(d, (c) => c.tagName === "button" && c.textContent === answer)[0].click(); };
for (const a of ["Cancel", "Remove it"]) {
  answer = a;
  menus()[1].click();
  entry()[0].click();
  await settle();
  if (!asked.includes("The agent glibc-agent runs on it") || asked.includes("plain")) throw new Error("the question does not name who uses it: " + asked);
  if (a === "Cancel" && sent.length) throw new Error("Cancel removes it");
}
if (sent.join() !== "/api/runners/mac/images/claude-code-wolfi") throw new Error("sent " + sent.join());
if (walk(page, (c) => c.tagName === "tr" && c.textContent.includes("Wolfi")).length) throw new Error("the removed image is still in the table");
if (!said.join().includes("free again")) throw new Error("nothing says that it is done: " + said.join());
console.log("OK");
`, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

// The harness page offers a base only where a runner has a second one, saves
// it, and names the runners whose agents could not start.
func TestHarnessPageSetsTheBase(t *testing.T) {
	runViewTest(t, `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));
globalThis.location = { hash: "" };
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const settle = async () => { for (let i = 0; i < 12; i++) await new Promise((r) => setTimeout(r, 0)); };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
let versions = [{ runner: "mac", image: "claude-code", version: "1" }], base = "", sent = null, page;
const api = async (method, path, body) => {
  if (method === "PUT") { sent = body; return {}; }
  if (method === "POST") return {};
  if (path === "/api/harness-catalog") return { harnesses: [{ name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, base, agents: [], versions }] };
  if (path === "/api/runners") return [];
  if (path.startsWith("/api/harness-registry/")) return { version: "1", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  throw new Error("unexpected " + method + " " + path);
};
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: (...k) => { page = k.flat().find((x) => x && x.tagName === "section"); }, say: () => {}, fail: (e) => { throw e; } };
const open = async () => { await harnessPage(ui, "claude-code"); await settle(); return walk(page, (c) => c.tagName === "select" && walk(c, (o) => o.textContent === "Wolfi (glibc)").length)[0]; };
if (await open()) throw new Error("a choice nobody has is offered");
versions = [...versions, { runner: "both", image: "claude-code", version: "1" }, { runner: "both", image: "claude-code-wolfi", version: "1" }];
const sel = await open();
if (!sel) throw new Error("the base cannot be chosen");
sel.value = "wolfi"; for (const f of sel.listeners.change) f({});
if (!page.textContent.includes("Not on mac:") || page.textContent.includes("Not on mac, both")) throw new Error("the runner without it is not named: " + page.textContent);
walk(page, (c) => c.tagName === "button" && c.textContent === "Save")[0].click();
await settle();
if (!sent || sent.base !== "wolfi" || sent.thinkingTokens !== 8000) throw new Error("saved " + JSON.stringify(sent));
versions = versions.slice(0, 1); base = "wolfi";
if (!(await open())) throw new Error("a base that is set but gone everywhere cannot be taken back");
console.log("OK");
`, map[string]string{"HARNESSES_JS": "harnesses.js"})
}
