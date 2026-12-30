package control

import "testing"

// A Runners page opened while an update is going on knows of it, follows it to
// its end, and never calls it failed for going on. The page once offered the
// update again; the click was refused as "running already", and the row said
// "update failed" while the update was doing well.
func TestRunnerListFollowsARunningUpdate(t *testing.T) {
	runViewTest(t, `
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnersView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
globalThis.location = { hash: "" };
const refs = ["seen", "unseen", "broken"].map((name) => ({ name, ssh: name }));
const version = { seen: "v0.1.5", unseen: "v0.1.5", broken: "v0.1.5" };
const install = {
  seen: { running: true, log: ["== kernel"] },
  unseen: { running: true, log: ["== image"] },
  broken: { running: true, log: ["== image"] },
};
// The list was read a moment before "unseen" began elsewhere.
refs[0].installing = { started: new Date().toISOString(), step: "== kernel" };
refs[2].installing = { started: new Date().toISOString(), step: "== image" };
const posts = [];
let reload = null;
const api = async (method, path) => {
  if (path === "/api/ssh-hosts") return { hosts: [] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs.map((r) => ({ ...r }));
  if (path === "/api/local") return { ready: true, registered: true, socket: "", setup: { running: false, steps: [] } };
  const name = path.split("/")[3];
  if (path.endsWith("/install")) {
    if (method === "POST") { posts.push(name); throw Object.assign(new Error("the runner installation is running already"), { status: 400 }); }
    return { ...install[name] };
  }
  return { name, ssh: name, status: { target: "server:" + name, running: 0, queued: 0, maxConcurrent: 2, version: version[name] } };
};
const said = [];
const root = document.createElement("div");
const set = (el, ...kids) => { el.replaceChildren(); for (const k of kids.flat()) if (k) el.append(typeof k === "string" ? document.createTextNode(k) : k); };
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
const open = () => runnersView({ h, api, say: (m) => said.push(m), fail: (e) => { throw e; }, show: (...k) => set(root, ...k), set,
  every: (ms, fn) => { reload = fn; }, updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r)), deviceName: null });
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const row = (name) => walk(root).find((e) => e.tagName === "tr" && walk(e).some((c) => c.className === "row-name" && c.textContent === name));
const pill = (name) => walk(row(name)).find((b) => b.tagName === "button" && (b.className || "").includes("update-pill"));
await open();
await tick(30);
if (!pill("seen").textContent.includes("updating")) throw new Error("the running update is offered again: " + pill("seen").textContent);
if (row("seen").textContent.includes("installing")) throw new Error("a runner that answers is called installing");
pill("unseen").fire("click");
await tick(50);
if (posts.join() !== "unseen") throw new Error("posts: " + posts);
if (!pill("unseen").textContent.includes("updating")) throw new Error("refused as running already, and shown as " + pill("unseen").textContent);
// Coming back to the page does not follow the same update a second time.
await open();
for (const n of ["seen", "unseen"]) { install[n].running = false; version[n] = "v0.1.6"; }
Object.assign(install.broken, { running: false, error: "the disk is full" });
for (const r of refs) delete r.installing;
await reload();
await tick(2600);
await reload(); // the page that is open now reads on its own clock
await tick(30);
for (const n of ["seen", "unseen"]) {
  if (pill(n)) throw new Error(n + " still wears " + pill(n).textContent);
  if (said.filter((m) => m === "Updated " + n + " to v0.1.6.").length !== 1) throw new Error("notices: " + said.join(" | "));
}
if (!pill("broken").textContent.includes("update failed") || !pill("broken").getAttribute("title").includes("the disk is full")) throw new Error("the failure is not told");
// Brought up to date some other way, the old failure goes.
version.broken = "v0.1.6";
await reload();
await tick(30);
if (pill("broken")) throw new Error("an up-to-date runner still wears " + pill("broken").textContent);
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}
