package control

import "testing"

// The harness list stays one line per harness with twenty runners, and the
// count beside it is the number of runners an update is on offer for.
func TestHarnessVersionLine(t *testing.T) {
	runViewTest(t, `
const { versionLine } = await import(new URL("__HARNESSES_JS__"));
const many = (n, version) => Array.from({ length: n }, (_, i) => ({ runner: "r" + i, version }));
const eq = (vs, text, unknown) => {
  const got = versionLine(vs);
  if (got.text !== text || got.unknown !== unknown) throw new Error("got " + JSON.stringify(got) + ", want " + text + " / " + unknown);
};
eq([...many(17, "2.1.355"), ...many(2, "2.1.353"), ...many(1, "")], "2.1.355 on 17 of 20 runners", 1);
eq(many(3, "2.1.355"), "2.1.355 on all 3 runners", 0);
eq(many(2, "2.1.355"), "2.1.355 on both runners", 0);
eq(many(1, "2.1.355"), "2.1.355 on 1 runner", 0);
eq(many(2, ""), "version unknown on 2 runners", 0);
eq([{ version: "2.1.9" }, { version: "2.1.10" }], "2.1.10 on 1 of 2 runners", 0);
console.log("OK");
`, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

// An update over ssh as the page lives it: the click shows building at once
// though the runner's own status knows nothing, the row offers no second
// click meanwhile, and when it ends Installed shows the new version and the
// chip is gone - all without a reload.
func TestHarnessVersionsFollowAnUpdateToItsEnd(t *testing.T) {
	runViewTest(t, `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));
globalThis.location = { hash: "" };
const byTag = (el, tag) => {
  const out = [];
  (function w(n) { for (const c of n.childNodes || []) { if (c.tagName === tag) out.push(c); if (c.childNodes) w(c); } })(el);
  return out;
};
const cls = (el) => el.className || "";
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
let phase = "idle";
let posts = 0;
const api = async (method, path) => {
  if (path === "/api/harness-catalog" && method === "GET") return { harnesses: [{
    name: "claude-code", displayName: "Claude Code", agents: [],
    versions: [
      { runner: "far", image: "claude-code", version: phase === "done" ? "2.1.355" : "2.1.353", prev: phase === "done" ? "2.1.353" : "" },
      { runner: "busy", image: "claude-code", version: "2.1.353" },
      { runner: "broken", image: "claude-code", version: "2.1.353" }],
  }] };
  if (path === "/api/runners") return [
    { name: "far", status: { target: "server:far", harnessUpdates: phase === "building"
      ? { "claude-code": { state: "waiting", phase: "Waiting for 1 running jobs to finish…", at: new Date().toISOString() } } : undefined } },
    { name: "busy", status: { target: "server:busy" }, installing: { started: new Date().toISOString(), step: "Uploading the installer" } },
    { name: "broken", status: { target: "server:broken", harnessUpdates: { "claude-code": { state: "failed", detail: "no route to host", at: new Date().toISOString() } } } },
  ];
  if (path.startsWith("/api/harness-registry/")) return { version: "2.1.355", released: "2026-12-22", checksum: "sha512-abc" };
  if (method === "POST" && path.endsWith("/update")) { posts++; phase = "building"; return {}; }
  throw new Error("unexpected call " + method + " " + path);
};
await harnessPage({
  h, api, say: (m) => { throw new Error("a toast: " + m); }, fail: (e) => { throw e; },
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.tagName === "section"); },
}, "claude-code", "versions");
const tick = (ms) => new Promise((r) => setTimeout(r, ms || 0));
await tick();
const root = globalThis.__page;
const row = (name) => byTag(root.childNodes[2], "tr").find((r) => hasText(r, name));
const chipOf = (name) => byTag(row(name), "button").find((b) => cls(b).includes("update-pill"));
const tabText = () => byTag(root, "button").find((b) => cls(b).includes("tab") && hasText(b, "Versions")).textContent;
if (!tabText().includes("3 updates")) throw new Error("the tab does not count what the registry offers: " + tabText());
if (chipOf("busy")) throw new Error("a runner being installed still offers an update");
if (!hasText(row("busy"), "runner updating")) throw new Error("the row does not say the runner is being updated");
if (!chipOf("broken").getAttribute("title").includes("no route to host")) throw new Error("the retry chip hides the reason: " + chipOf("broken").getAttribute("title"));
chipOf("far").click();
await tick(); await tick();
if (!hasText(row("far"), "waiting")) throw new Error("the click shows nothing: " + row("far").textContent);
if (chipOf("far")) throw new Error("a second click is on offer while the update runs");
phase = "done";
for (let i = 0; i < 60 && !hasText(row("far"), "2.1.355"); i++) await tick(100);
if (!hasText(row("far"), "2.1.355") || chipOf("far")) throw new Error("the row did not follow the update to its end: " + row("far").textContent);
if (!hasText(row("far"), "1 older version")) throw new Error("the older version does not show");
if (!tabText().includes("2 updates")) throw new Error("the tab count is stale: " + tabText());
if (posts !== 1) throw new Error("posts: " + posts);
console.log("OK");
`, map[string]string{"HARNESSES_JS": "harnesses.js"})
}
