// Smoke check for the Control Center's web UI against a real server. The
// stub tests build the shell with deps of their own and the shot harness
// serves mocks, so neither ever ran the real app.js - its module order, its
// getters, its closures - in a browser. This does: a throwaway
// `control serve` on a free port, the login link kept in a variable and
// never printed, headless Chrome, every route in both themes, and any
// console error or uncaught exception fails the run. A favicon 404 is not
// an error worth failing on; anything else is.
//
//   node hack/smoke-web.mjs [--bin bin/hcc] [--port N] [--dir DIR]
//
// The run seeds one agent and three runners through the API, so the agent
// and runner routes render their real pages instead of a not-found and the
// runners list is the short table the row-menu check needs; the runners are
// socket paths that do not exist, so they answer as offline.
//
// Needs node >= 21 (the global WebSocket and fetch this uses), like
// hack/ui-snap.mjs. CHROME picks the browser; the default is the macOS one.
const args = {};
for (let i = 2; i < process.argv.length; i += 2) args[process.argv[i].replace(/^--/, "")] = process.argv[i + 1];
const nodeMajor = Number(process.versions.node.split(".")[0]);
if (nodeMajor < 21) {
  console.error("this script needs node >= 21 for a global WebSocket and fetch; this is node " + process.versions.node);
  process.exit(2);
}

const fs = await import("node:fs/promises");
const os = await import("node:os");
const net = await import("node:net");
const { spawn, execFileSync } = await import("node:child_process");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const bin = args.bin || "bin/hcc";
const dir = args.dir || await fs.mkdtemp(os.tmpdir() + "/hcc-smoke-");
const CHROME = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";

let port = Number(args.port || 0);
if (!port) {
  const probe = net.createServer();
  await new Promise((r) => probe.listen(0, "127.0.0.1", r));
  port = probe.address().port;
  await new Promise((r) => probe.close(r));
}
const listen = "127.0.0.1:" + port;

// The serve output can carry the login link, so it is collected and never
// printed; the link itself comes from `control open -print` into a variable.
const serve = spawn(bin, ["control", "serve", "-dir", dir, "-listen", listen], { stdio: ["ignore", "pipe", "pipe"] });
let serveOut = "";
serve.stdout.on("data", (d) => { serveOut += d; });
serve.stderr.on("data", (d) => { serveOut += d; });

const ROUTES = ["#/", "#/agents", "#/agent/smoke-agent", "#/runs", "#/schedules",
  "#/runners", "#/runner/smoke-runner", "#/models", "#/network", "#/credentials",
  "#/tools", "#/dashboard", "#/devices", "#/signin-settings"];

let chrome = null;
let ws = null;
let failed = false;
try {
  for (let i = 0; i < 80; i++) {
    try {
      await fetch("http://" + listen + "/");
      break;
    } catch { /* not up yet */ }
    if (serve.exitCode !== null) throw new Error("control serve exited with " + serve.exitCode + ": " + serveOut.slice(-400));
    await sleep(250);
  }
  const loginURL = execFileSync(bin, ["control", "open", "-dir", dir, "-print"], { encoding: "utf8" }).trim();
  if (!loginURL) throw new Error("control open -print printed no link");

  const profile = dir + "/chrome";
  await fs.mkdir(profile, { recursive: true });
  await fs.rm(profile + "/DevToolsActivePort", { force: true });
  chrome = spawn(CHROME, [
    "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
    "--remote-debugging-port=0", "--user-data-dir=" + profile,
    "--window-size=1280,900", "about:blank",
  ], { stdio: "ignore" });
  let cport = 0;
  for (let i = 0; i < 80 && !cport; i++) {
    await sleep(250);
    try {
      cport = Number((await fs.readFile(profile + "/DevToolsActivePort", "utf8")).split("\n")[0]);
    } catch { /* Chrome has not written it yet */ }
  }
  if (!cport) throw new Error("chrome wrote no DevToolsActivePort in 20s");
  let target = null;
  for (let i = 0; i < 80 && !target; i++) {
    await sleep(250);
    try {
      const list = await (await fetch("http://127.0.0.1:" + cport + "/json/list")).json();
      target = list.find((t) => t.type === "page");
    } catch { /* not up yet */ }
  }
  if (!target) throw new Error("chrome did not come up");

  ws = new WebSocket(target.webSocketDebuggerUrl);
  let id = 0;
  const pending = new Map();
  const problems = [];
  // Which phase a problem arrived in: the login redirect, the seed, or a
  // route visit. A problem outside every route slice still fails the run,
  // and without the phase it would be an anonymous line at the end.
  let phase = "login";
  const note = (text) => { if (!/favicon/i.test(text)) problems.push({ phase, text: text.slice(0, 300) }); };
  ws.addEventListener("message", (ev) => {
    const msg = JSON.parse(ev.data);
    if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
    if (msg.method === "Runtime.exceptionThrown") {
      note("exception: " + (msg.params.exceptionDetails?.text || "") + " " + (msg.params.exceptionDetails?.exception?.description || "").slice(0, 200));
    }
    if (msg.method === "Runtime.consoleAPICalled" && msg.params.type === "error") {
      note("console: " + (msg.params.args || []).map((a) => a.value || a.description || "").join(" ").slice(0, 250));
    }
    if (msg.method === "Log.entryAdded" && msg.params.entry.level === "error") {
      note("network: " + msg.params.entry.url.split("/").slice(3).join("/") + " " + msg.params.entry.text.slice(0, 200));
    }
  });
  const call = (method, params = {}) => new Promise((res) => {
    const i = ++id; pending.set(i, res); ws.send(JSON.stringify({ id: i, method, params }));
  });
  await new Promise((res, rej) => {
    const timer = setTimeout(() => rej(new Error("the debugger socket never opened")), 30000);
    ws.addEventListener("open", () => { clearTimeout(timer); res(); });
    ws.addEventListener("error", (ev) => { clearTimeout(timer); rej(new Error("the debugger socket failed: " + (ev.message || ""))); });
  });
  const evalJS = async (expression, awaitPromise) => {
    const r = await call("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: !!awaitPromise });
    return r.result?.result?.value;
  };

  await call("Page.enable");
  await call("Runtime.enable");
  await call("Log.enable");
  await call("Page.navigate", { url: loginURL });
  await sleep(2500);

  // One agent and three runners, so the agent and runner routes render
  // their real pages and the runners list is the short table the row-menu
  // check needs. The session token is read here from the page's own book
  // and never leaves the browser as output.
  phase = "seed";
  const seed = await evalJS(`(async () => {
    const s = sessionStorage.getItem("hcc-session") || localStorage.getItem("hcc-stay-session") || "";
    const yaml = ["apiVersion: hcc/v1alpha1", "kind: Harness", "metadata:", "  name: smoke-agent",
      "spec:", "  runtime: claude-code", "  prompt: Write a haiku.", "  sandbox:", "    image: claude-code", ""].join("\\n");
    const a = await fetch("/api/harnesses", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ yaml: yaml, replaces: "" }) });
    const post = (name, sock) => fetch("/api/runners", { method: "POST", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ name: name, socket: sock }) });
    const rs = await Promise.all([post("smoke-runner", "/tmp/hcc-smoke-absent.sock"),
      post("smoke-runner-2", "/tmp/hcc-smoke-absent-2.sock"),
      post("smoke-runner-3", "/tmp/hcc-smoke-absent-3.sock")]);
    return { agent: a.status, runner: rs.map((r) => r.status).join(",") };
  })()`, true);
  console.log("seed: agent " + (seed && seed.agent) + ", runners " + (seed && seed.runner));
  await sleep(500);

  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    for (const route of ROUTES) {
      phase = route + " (" + theme + ")";
      const mark = problems.length;
      await evalJS(`location.hash = ${JSON.stringify(route)}`);
      await sleep(1100);
      const got = problems.slice(mark);
      console.log(route.padEnd(21) + theme.padEnd(9) + (got.length ? "PROBLEMS " + JSON.stringify(got.map((p) => p.text)) : "clean"));
    }
  }
  // The row menu on the last row of the runners list: the case the user
  // hit - a short table whose last row sits at the card's edge, the menu
  // clipped by the card's overflow. The list is a layer on the body now:
  // every item's box has to be inside the viewport and on top of it
  // (elementFromPoint at the item's centre returns the item), and the
  // menu has to close again when the trigger is pressed a second time.
  phase = "row menu";
  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      location.hash = "#/runners";
      await new Promise((r) => setTimeout(r, 1400));
      const rows = [...document.querySelectorAll("table.list-table tr.row")];
      if (rows.length < 3) return "the runners list has " + rows.length + " rows, not 3";
      const last = rows[rows.length - 1];
      last.scrollIntoView({ block: "center" });
      await new Promise((r) => setTimeout(r, 300));
      const dots = last.querySelector("button.row-menu");
      if (!dots) return "the last row has no menu";
      dots.click();
      await new Promise((r) => setTimeout(r, 300));
      const layer = document.querySelector(".row-pop-layer");
      if (!layer) return "the menu did not open";
      if (layer.parentElement !== document.body) return "the menu is not a layer on the body";
      const bad = [];
      const vw = innerWidth;
      const vh = innerHeight;
      const lr = layer.getBoundingClientRect();
      if (lr.left < 0 || lr.top < 0 || lr.right > vw || lr.bottom > vh) bad.push("the layer is outside the viewport");
      const items = [...layer.querySelectorAll(".row-menu-item")];
      if (!items.length) return "the menu opened empty";
      for (const it of items) {
        const r = it.getBoundingClientRect();
        if (r.left < 0 || r.top < 0 || r.right > vw || r.bottom > vh) { bad.push(it.textContent.trim() + " is outside the viewport"); continue; }
        const hit = document.elementFromPoint((r.left + r.right) / 2, (r.top + r.bottom) / 2);
        if (!hit || !it.contains(hit)) bad.push(it.textContent.trim() + " is covered by something else");
      }
      dots.click();
      await new Promise((r) => setTimeout(r, 200));
      if (document.querySelector(".row-pop-layer")) bad.push("the menu did not close");
      return bad.length ? bad.join("; ") : "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "row menu (" + theme + ")", text: String(res) });
      console.log("#/runners row menu".padEnd(21) + theme.padEnd(9) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log("#/runners row menu".padEnd(21) + theme.padEnd(9) + "clean");
    }
  }
  phase = "shutdown";
  await sleep(1500);
  failed = problems.length > 0;
  if (failed) {
    console.log("SMOKE FAILED: " + problems.length + " console error(s) or exception(s)");
    for (const p of problems) console.log("  [" + p.phase + "] " + p.text);
  } else {
    console.log("SMOKE OK: every route clean in both themes");
  }
} catch (err) {
  failed = true;
  console.error("SMOKE ERROR: " + (err && err.message));
} finally {
  if (ws) ws.close();
  if (chrome) {
    chrome.kill();
    // Chrome deletes and rewrites its profile while it dies; removing the
    // directory under it crashes the cleanup with ENOTEMPTY, so wait for
    // the exit first and then retry a few times.
    await Promise.race([new Promise((r) => chrome.once("exit", r)), sleep(5000)]);
  }
  serve.kill();
  await sleep(500);
  try {
    await fs.rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 300 });
  } catch (err) {
    console.error("warning: could not remove " + dir + ": " + (err && err.message));
  }
}
process.exit(failed ? 1 : 0);