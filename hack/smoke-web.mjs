// Smoke check for the Control Center's web UI against a real server. The
// stub tests build the shell with deps of their own and the shot harness
// serves mocks, so neither ever ran the real app.js - its module order, its
// getters, its closures - in a browser. This does: a throwaway
// `control serve` on a free port, the login link kept in a variable and
// never printed, headless Chrome, every route in both themes, and any
// console error or uncaught exception fails the run. A favicon 404 is not
// an error worth failing on, and neither is a 502 from a proxied call to
// the deliberately absent seeded runners and connection; anything else is. Every
// route also has to prove it rendered - its h1, its crumb, its lit sidebar
// row and the seeded rows its list carries - because silence alone proved
// nothing: the choose-a-password card was silent too.
//
//   node hack/smoke-web.mjs [--bin bin/hcc] [--port N] [--dir DIR]
//
// The run seeds one agent and four runners through the API, so the agent
// and runner routes render their real pages instead of a not-found and the
// runners list is the short table the row-menu check needs. Three runners
// are socket paths that do not exist, so they answer as offline; the fourth
// is an ssh name that cannot resolve, and its row is the one that wears a
// menu (Install Runner) for the row-menu and row-guard checks to click.
// It also sets a
// password for the link session: without one the first view is the
// choose-a-password card and the shell stays detached, so every route
// below would render nothing but that card.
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

// A fake runner on a Unix socket: it answers the runner's read-only API
// with one job that finished today, so the Agents page's "Runs today"
// figure has something true to count. Nothing is ever started on it.
const http = await import("node:http");
const fakeSock = dir + "/fake-runner.sock";
const fake = http.createServer((req, res) => {
  const send = (code, body) => {
    res.writeHead(code, { "Content-Type": "application/json" });
    res.end(JSON.stringify(body));
  };
  const jobList = () => {
    const at = new Date().toISOString();
    return [
      { id: "smoke-today-1", harness: "smoke-agent", state: "succeeded", created: at, started: at, finished: at },
      // An open session and the run queued behind it: the slot story the
      // runs and the agents pages wear, seeded for the smoke to read.
      { id: "smoke-session-1", harness: "smoke-agent", state: "waiting", session: true, created: at, started: at, lastEvent: at },
      { id: "smoke-queued-1", harness: "smoke-queued", state: "queued", created: at },
    ];
  };
  if (req.method === "GET" && req.url === "/v1/jobs") return send(200, jobList());
  // One job's detail: a run address redirects through it, and without the
  // route the Control Center answers 404 and the browser logs it.
  if (req.method === "GET" && /^\/v1\/jobs\/[^/]+$/.test(req.url)) {
    const id = req.url.split("/")[3];
    const j = jobList().find((x) => x.id === id);
    return j ? send(200, j) : send(404, { error: "no such job: " + id });
  }
  // The job's console: the agent page reads it once the run address lands
  // on it, and without the route the browser logs the 404.
  if (req.method === "GET" && /^\/v1\/jobs\/[^/]+\/console$/.test(req.url)) {
    res.writeHead(200, { "Content-Type": "text/plain; charset=utf-8" });
    return res.end("HCC-GUEST-UP runtime=claude-code\nsmoke-agent is running.\n");
  }
  if (req.method === "GET" && req.url === "/v1/schedules") return send(200, []);
  if (req.method === "GET" && req.url === "/v1/approvals") return send(200, []);
  if (req.method === "GET" && req.url === "/v1/info") {
    return send(200, { target: "server:smoke-fake", images: [], maxConcurrent: 2, maxDiskMiB: 1024, running: 1, queued: 1, waiting: 1, killed: false, schedules: 0, version: "v0.1.6" });
  }
  return send(404, { error: "no such path" });
});
await new Promise((r) => fake.listen(fakeSock, r));

const ROUTES = ["#/", "#/agents", "#/agent/smoke-agent", "#/agent/smoke-agent/settings", "#/agent/smoke-agent-7", "#/runs", "#/schedules",
  "#/runners", "#/runner/smoke-runner", "#/models", "#/mcp-servers", "#/mcp-server/smoke-mcp", "#/network", "#/credentials",
  "#/tools", "#/tools/sets", "#/tools/agents", "#/tools/runners", "#/dashboard", "#/activity", "#/devices", "#/signin-settings",
  "#/account-preferences", "#/account-security", "#/job/smoke-runner/gone-job", "#/sessions/smoke-runner/gone-session",
  "#/harness", "#/harness/smoke-agent", "#/agent/smoke-agent/runs", "#/agent/smoke-agent/maydo",
  "#/usage", "#/jobs", "#/harnesses", "#/harnesses/claude-code", "#/harnesses/claude-code/versions", "#/settings/models", "#/nowhere"];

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
  const note = (text) => {
    if (/favicon/i.test(text)) return;
    // The seeded runners are socket paths that do not exist and the seeded
    // connection is a host that does not resolve, so every proxied call to
    // them (the settings, credentials and provider-models handlers) answers
    // 502 - the right answer to a dead upstream - and the browser logs that
    // as a failed resource whatever the page makes of it. That is the
    // fixture's condition, not a bug; a 502 anywhere else, or any other
    // status on those names, still fails the run.
    if (/502/.test(text) && (/api\/runners\/smoke-(runner|ssh)/.test(text) || /api\/providers\/smoke-conn\/models/.test(text))) return;
    // The gone-run route asks for a run that does not exist on purpose:
    // the 404 is the fixture's condition, and the page's own words are
    // the message - a second one from the browser would be noise.
    if (/404/.test(text) && /api\/runners\/smoke-runner\/jobs\/gone-job/.test(text)) return;
    problems.push({ phase, text: text.slice(0, 300) });
  };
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
      "spec:", "  runtime: claude-code", "  prompt: Write a haiku.", "  sandbox:", "    image: claude-code",
      "  permissions:", "    tools:", "      install: [curl, jq]", ""].join("\\n");
    const a = await fetch("/api/harnesses", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ yaml: yaml, replaces: "" }) });
    // A second agent, so the crumb and the header can be watched when one
    // detail page gives way to another the way the palette's jump walks.
    const yaml2 = yaml.replace("smoke-agent", "smoke-agent-2");
    await fetch("/api/harnesses", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ yaml: yaml2, replaces: "" }) });
    // Five more, so the library outgrows the sidebar fold's five recent
    // rows: the library is alphabetical, so smoke-agent-7 is one the fold
    // leaves out, and its page must still wear a lit row (the pin).
    for (const n of [3, 4, 5, 6, 7]) {
      const yn = yaml.replace("smoke-agent", "smoke-agent-" + n);
      await fetch("/api/harnesses", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ yaml: yn, replaces: "" }) });
    }
    const post = (name, sock) => fetch("/api/runners", { method: "POST", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ name: name, socket: sock }) });
    const rs = await Promise.all([post("smoke-runner", "/tmp/hcc-smoke-absent.sock"),
      post("smoke-runner-2", "/tmp/hcc-smoke-absent-2.sock"),
      post("smoke-runner-3", "/tmp/hcc-smoke-absent-3.sock"),
      // The ssh runner cannot resolve, so it answers as unreachable and
      // its row wears a menu: the list's only row with one to click.
      fetch("/api/runners", { method: "POST", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ name: "smoke-ssh", ssh: "smoke.invalid" }) })]);
    // A link session with no password yet lands on the choose-a-password
    // card and the shell stays detached; the password is set here so the
    // reload below takes the signed-in path. The words are a fixture, not
    // a secret: the server and its directory are thrown away with the run.
    const pw = await fetch("/api/password", { method: "POST", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ current: "", new: "smoke-not-a-secret-000000" }) });
    // One row of seeded data for every list page that can carry one, so
    // the render check below can ask for a visible row and not only for a
    // title. Runs and schedules have no seed path - jobs and schedules
    // belong to a live runner, and these runners are deliberately dead -
    // so those two routes are checked for their honest empty state.
    const pol = await fetch("/api/policies", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ policies: [{ name: "smoke-net", description: "The smoke run's own policy", hosts: [{ host: "smoke.example" }] }] }) });
    const sec = await fetch("/api/credentials/smoke-secret", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ kind: "secret", hosts: [], scheme: "", port: 0, header: "", secret: "smoke-not-a-secret-000000" }) });
    const prov = await fetch("/api/providers", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ providers: [{ name: "smoke-conn", type: "ollama", url: "http://smoke.invalid:11434" }] }) });
    const mcp = await fetch("/api/mcp-servers/smoke-mcp", { method: "PUT", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ yaml: "url: https://smoke.example/mcp" }) });
    return { agent: a.status, runner: rs.map((r) => r.status).join(","), password: pw.status, policy: pol.status, secret: sec.status, provider: prov.status, mcp: mcp.status };
  })()`, true);
  console.log("seed: agent " + (seed && seed.agent) + ", runners " + (seed && seed.runner) + ", password " + (seed && seed.password)
    + ", policy " + (seed && seed.policy) + ", secret " + (seed && seed.secret) + ", provider " + (seed && seed.provider)
    + ", mcp " + (seed && seed.mcp));
  // The reload leaves the choose-a-password card and mounts the shell: the
  // session is in the tab's own book, and the password is set now.
  await evalJS(`location.reload()`);
  await sleep(2500);

  // What each route must show once it has rendered: the h1 the page wears,
  // the crumb's last piece, the sidebar row lit (the account button for the
  // two pages with no row of their own), and the seeded data the list must
  // carry. "No console error" alone proved nothing: a route that renders
  // nothing at all - the shell detached, the choose-a-password card, a page
  // that never mounted - is silent, and silence used to read as clean.
  // The crumbs and the lit row are what the pages actually wear: Home
  // wears its own word alone, and a page that is itself a sidebar item
  // wears its own name alone (the product's name is never a crumb); the
  // agents page names its own narrowing ("All agents"); one agent's page
  // lights the agent's own sub-row in the fold and leaves the parent
  // plain, as the mockup has it.
  const EXPECT = {
    "#/":                    { h1: "What should an agent do?", crumb: "Home", nav: "home" },
    "#/agents":              { h1: "Agents",                   crumb: "All agents",         nav: "agents",      row: "smoke-agent" },
    "#/agent/smoke-agent":   { h1: "smoke-agent",              crumb: "smoke-agent",        agentRow: true },
    // The Settings tab deep link: the page wears the edit form, whose save
    // bar says so before anything changed.
    "#/agent/smoke-agent/settings": { h1: "smoke-agent",       crumb: "smoke-agent",        agentRow: true, text: "Nothing to save yet." },
    // The agent the fold leaves out: its page must still wear a lit row,
    // pinned above "All agents", or the sidebar says nothing about where
    // you are.
    "#/agent/smoke-agent-7": { h1: "smoke-agent-7",            crumb: "smoke-agent-7",      agentRow: true },
    "#/runs":                { h1: "Runs",                     crumb: "Runs",               nav: "runs",        empty: "No runs match this list." },
    "#/schedules":           { h1: "Schedules",                crumb: "Schedules",          nav: "schedules",   empty: "No schedules yet." },
    "#/runners":             { h1: "Runners",                  crumb: "Runners",            nav: "runners",     rows: 3 },
    "#/runner/smoke-runner": { h1: "smoke-runner",             crumb: "smoke-runner",       nav: "runners",     text: "smoke-runner" },
    "#/models":              { h1: "Models",                   crumb: "Models",             nav: "models",      row: "smoke-conn" },
    "#/mcp-servers":         { h1: "MCP servers",              crumb: "MCP servers",        nav: "mcp-servers", row: "smoke-mcp" },
    "#/mcp-server/smoke-mcp": { h1: "smoke-mcp",               crumb: "smoke-mcp",          nav: "mcp-servers", text: "smoke.example" },
    "#/network":             { h1: "Network",                  crumb: "Network",            nav: "network",     row: "smoke-net" },
    "#/credentials":         { h1: "Secrets & variables",      crumb: "Secrets & variables", nav: "credentials", row: "smoke-secret" },
    "#/tools":               { h1: "Tools",                    crumb: "Tools",              nav: "tools",       rows: 5 },
    "#/tools/sets":          { h1: "Tools",                    crumb: "Tools",              nav: "tools",       rows: 5, row: "Python" },
    "#/tools/agents":        { h1: "Tools",                    crumb: "Tools",              nav: "tools",       rows: 7, row: "smoke-agent" },
    "#/tools/runners":       { h1: "Tools",                    crumb: "Tools",              nav: "tools",       rows: 4, row: "smoke-runner" },
    "#/activity":            { h1: "Activity",                 crumb: "Activity",           nav: "activity" },
    "#/dashboard":           { h1: "Dashboard",                crumb: "Dashboard",          nav: "dashboard" },
    "#/devices":             { h1: "Devices",                  crumb: "Devices",            nav: null },
    "#/signin-settings":     { h1: "Password & sessions",      crumb: "Password & sessions", nav: null },
    "#/account-preferences": { h1: "Preferences",              crumb: "Preferences",         nav: null },
    // The deep link the account menu retired: it redirects to the page
    // above, so it has to land on it wearing the same face.
    "#/account-security":    { h1: "Password & sessions",      crumb: "Password & sessions", nav: null },
    // A run nobody keeps: the page's own words are the one message, and
    // the crumb walks back through the runs.
    "#/job/smoke-runner/gone-job": { h1: "That run cannot be read", crumb: "gone-job", nav: "runs" },
    "#/sessions/smoke-runner/gone-session": { h1: "That run cannot be read", crumb: "gone-session", nav: "runs" },
    // The editor, new and existing: the crumb names what it edits.
    "#/harness": { h1: "New agent", crumb: "New agent", nav: "agents" },
    "#/harness/smoke-agent": { h1: "smoke-agent", crumb: "Edit", nav: "agents" },
    // The agent's own tabs, deep linked.
    "#/agent/smoke-agent/runs": { h1: "smoke-agent", crumb: "smoke-agent", agentRow: true },
    "#/agent/smoke-agent/maydo": { h1: "smoke-agent", crumb: "smoke-agent", agentRow: true },
    // The old addresses wear the crumb of where they land.
    "#/usage": { h1: "Dashboard", crumb: "Dashboard", nav: "dashboard" },
    "#/jobs": { h1: "Agents", crumb: "All agents", nav: "agents" },
    // The Harnesses catalogue: the list, and one harness's page.
    "#/harnesses": { h1: "Harnesses", crumb: "Harnesses", nav: "harnesses", row: "Claude Code" },
    "#/harnesses/claude-code": { h1: "Claude Code", crumb: "Claude Code", nav: "harnesses", text: "Thinking" },
    "#/harnesses/claude-code/versions": { h1: "Claude Code", crumb: "Claude Code", nav: "harnesses", text: "What an update does" },
    "#/settings/models": { h1: "Models", crumb: "Models", nav: "models" },
    // An address nothing answers wears the page's own words, and lights
    // nothing.
    "#/nowhere": { h1: "Page not found", crumb: "Page not found", nav: "none" },
  };
  // renderCheck is the expression that proves a route rendered: it waits
  // for the page to mount and its list to fill, then judges the h1, the
  // crumb, the lit row and the seeded data, and answers with the h1 it
  // found and whatever is wrong.
  const renderCheck = (e) => `(async () => {
    const e = ${JSON.stringify(e)};
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    const rows = () => [...document.querySelectorAll("#view table.list-table tr.row")]
      .filter((r) => r.getBoundingClientRect().height > 0);
    const text = () => (document.querySelector("#view") || { textContent: "" }).textContent || "";
    const ready = () => {
      const h1 = document.querySelector("#view h1");
      if (!h1 || h1.textContent.trim() !== e.h1) return false;
      if (e.rows !== undefined && rows().length < e.rows) return false;
      if (e.row !== undefined && !rows().some((r) => r.textContent.includes(e.row))) return false;
      if (e.empty !== undefined && !text().includes(e.empty)) return false;
      return true;
    };
    for (let i = 0; i < 40 && !ready(); i++) await wait(200);
    const bad = [];
    const h1 = document.querySelector("#view h1");
    const h1t = h1 ? h1.textContent.trim() : "(no h1)";
    const here = document.querySelector(".crumbs .crumb-here");
    const crumbt = here ? here.textContent.trim() : "(no crumb)";
    if (!document.querySelector(".sidebar")) bad.push("the shell is not attached");
    else if (e.agentRow) {
      if (!document.querySelector(".sidebar a.nav-agent.active")) bad.push("no agent row lit in the sidebar fold");
    } else if (e.nav === "none") {
      // An address nothing answers lights nothing: not a sidebar row, not
      // the account.
      if (document.querySelector(".sidebar a.nav-item.active") || document.querySelector(".account.active")) {
        bad.push("something is lit on an unknown address");
      }
    } else if (e.nav !== null && e.nav !== undefined) {
      if (!document.querySelector('.sidebar a.nav-item.active[data-nav="' + e.nav + '"]')) bad.push("no sidebar row lit for " + e.nav);
    } else if (!document.querySelector(".account.active")) bad.push("the account button is not lit");
    if (h1t !== e.h1) bad.push("h1 is " + JSON.stringify(h1t) + ", not " + JSON.stringify(e.h1));
    if (crumbt !== e.crumb) bad.push("crumb is " + JSON.stringify(crumbt) + ", not " + JSON.stringify(e.crumb));
    const n = rows().length;
    if (e.rows !== undefined && n < e.rows) bad.push(n + " visible rows, not " + e.rows);
    if (e.row !== undefined && !rows().some((r) => r.textContent.includes(e.row))) bad.push("no visible row carries " + e.row);
    if (e.text !== undefined && !text().includes(e.text)) bad.push("the page does not carry " + e.text);
    if (e.empty !== undefined && !text().includes(e.empty)) bad.push("the page does not say " + JSON.stringify(e.empty));
    return { h1: h1t, bad: bad };
  })()`;

  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    for (const route of ROUTES) {
      phase = route + " (" + theme + ")";
      const mark = problems.length;
      await evalJS(`location.hash = ${JSON.stringify(route)}`);
      await sleep(1100);
      const res = await evalJS(renderCheck(EXPECT[route]), true);
      const got = problems.slice(mark);
      const bad = (res && res.bad) || ["the render check answered nothing"];
      if (bad.length || got.length) problems.push({ phase: route + " (" + theme + ")", text: bad.join("; ") });
      console.log(route.padEnd(21) + theme.padEnd(9)
        + (bad.length || got.length ? "PROBLEMS " + JSON.stringify(bad.concat(got.map((p) => p.text))) : "clean")
        + "  h1=" + JSON.stringify(res && res.h1));
    }
  }
  // At 1024 nothing may be hidden: every table on a list page fits its
  // card, so no column is cut off and no sideways scroll appears (the
  // secrets table's Updated column and dots were, before its columns
  // became fixed fractions).
  phase = "1024 overflow";
  await call("Emulation.setDeviceMetricsOverride", { width: 1024, height: 900, deviceScaleFactor: 1, mobile: false });
  const mark1024 = problems.length;
  await evalJS(`location.hash = "#/credentials"`);
  await sleep(1100);
  const over = await evalJS(`(() => {
    const bad = [];
    for (const w of document.querySelectorAll(".table-wrap")) {
      if (w.scrollWidth > w.clientWidth + 1) bad.push("a table overflows its wrap by " + (w.scrollWidth - w.clientWidth) + "px");
      // No cell's text may reach into the next cell's box: the Updated
      // column ran into the dots at 1024 before it wore its own room.
      for (const row of w.querySelectorAll("tr")) {
        const tds = [...row.querySelectorAll("td")];
        for (let i = 0; i < tds.length; i++) {
          const r = document.createRange();
          r.selectNodeContents(tds[i]);
          const box = r.getBoundingClientRect();
          if (box.width === 0) continue;
          const limit = i + 1 < tds.length ? tds[i + 1].getBoundingClientRect().left : tds[i].getBoundingClientRect().right;
          if (box.right > limit + 0.5) bad.push("a cell's text reaches into the next cell by " + Math.round(box.right - limit) + "px");
        }
      }
    }
    return bad;
  })()`);
  await call("Emulation.clearDeviceMetricsOverride");
  if ((over && over.length) || problems.length !== mark1024) {
    problems.push({ phase: "1024 overflow", text: JSON.stringify(over || []) });
  }
  console.log("1024 overflow".padEnd(21) + "clean".padEnd(9)
    + ((over && over.length) ? "PROBLEMS " + JSON.stringify(over) : "clean"));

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
      let changes = 0;
      const onHash = () => { changes += 1; };
      window.addEventListener("hashchange", onHash);
      const before = location.hash;
      location.hash = "#/runners";
      // The list fills after the view's first fetches; wait for the rows
      // rather than guessing a delay, and say what the page holds if they
      // never come.
      let rows = [];
      for (let i = 0; i < 60 && !rows.length; i++) {
        await new Promise((r) => setTimeout(r, 250));
        rows = [...document.querySelectorAll("table.list-table tr.row")];
      }
      window.removeEventListener("hashchange", onHash);
      if (rows.length < 3) {
        let apiSays = "?";
        try {
          const s = sessionStorage.getItem("hcc-session") || localStorage.getItem("hcc-stay-session") || "";
          const resp = await fetch("/api/runners?status=false", { headers: { "X-HCC-Session": s } });
          const body = await resp.json();
          apiSays = resp.status + " with " + (Array.isArray(body) ? body.length : "?") + " refs";
        } catch (e) { apiSays = "fetch failed: " + (e && e.message); }
        return "hash went " + before + " -> " + location.hash + " (" + changes + " hashchange), "
          + rows.length + " rows after 15s; api says " + apiSays + "; page says: "
          + (document.body.innerText || "").replace(/\\s+/g, " ").slice(0, 220);
      }
      // The menu sits on the ssh runner's row - the socket runners offer
      // nothing, so they wear no dots - and the list re-renders as the
      // statuses arrive, so look for the row afresh until it wears one.
      let target = null;
      for (let i = 0; i < 40 && !target; i++) {
        const live = [...document.querySelectorAll("table.list-table tr.row")];
        if (live.length >= 3) target = [...live].reverse().find((r) => r.querySelector("button.row-menu")) || null;
        if (!target) await new Promise((r) => setTimeout(r, 250));
      }
      if (!target) return "no row wears a menu";
      target.scrollIntoView({ block: "center" });
      await new Promise((r) => setTimeout(r, 300));
      const dots = target.querySelector("button.row-menu");
      if (!dots) return "the row lost its menu";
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
  // The list's update pill and the row menu: the smoke fleet has no update
  // path, so no row wears the pill, and the row menu wears Edit and Remove
  // like the agents' one instead of repeating the row's own click.
  phase = "runners pill";
  {
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      location.hash = "#/runners";
      let rows = [];
      for (let i = 0; i < 60 && !rows.length; i++) {
        await new Promise((r) => setTimeout(r, 250));
        rows = [...document.querySelectorAll("table.list-table tr.row")];
      }
      if (!rows.length) return "the list never filled";
      const bad = [];
      if (document.querySelectorAll("#view button.update-pill").length) bad.push("a seeded row wears the update pill");
      rows[0].querySelector(".row-menu").click();
      await new Promise((r) => setTimeout(r, 200));
      const layer = document.body.querySelector(".row-pop-layer");
      const items = layer ? [...layer.querySelectorAll(".row-menu-item")].map((b) => b.textContent) : [];
      if (!items.some((t) => t.indexOf("Edit") >= 0)) bad.push("the row menu has no Edit: " + items.join(" | "));
      if (!items.some((t) => t.indexOf("Remove") >= 0)) bad.push("the row menu has no Remove: " + items.join(" | "));
      if (items.some((t) => t.indexOf("Open runner page") >= 0)) bad.push("the menu repeats the row click");
      return bad.length ? bad.join("; ") : "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "runners pill", text: String(res) });
      console.log("runners pill".padEnd(21) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log("runners pill".padEnd(21) + "clean");
    }
  }
  // The Settings tab's YAML view in the real app: the textarea holds the
  // stored harness as the server encodes it - apiVersion, metadata, spec -
  // not the stub's one-line fixture. The view's tools ride above it: the
  // defaults switch opens the server's effective spec with the
  // default-only lines muted, and closes again.
  phase = "settings yaml";
  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      location.hash = "#/agent/smoke-agent/settings";
      await new Promise((r) => setTimeout(r, 900));
      const sw = [...document.querySelectorAll("#view .segmented button")].find((b) => b.textContent === "YAML");
      if (!sw) return "no Form / YAML switch";
      sw.click();
      await new Promise((r) => setTimeout(r, 400));
      const ta = document.querySelector("#view textarea.yaml");
      if (!ta || ta.hidden) return "no yaml view";
      const v = ta.value || "";
      const bad = [];
      for (const word of ["apiVersion:", "metadata:", "spec:"]) {
        if (v.indexOf(word) < 0) bad.push("the yaml lacks " + word);
      }
      // The view's tools: the defaults switch, the download and the
      // import above the text area. The switch opens the server's
      // effective spec - the stored agent wrote no target or budget, so
      // default-only lines are there to be muted - and closes again.
      const tools = document.querySelector("#view .yaml-tools");
      if (!tools || tools.hidden) bad.push("no yaml tools");
      else {
        const btns = [...tools.querySelectorAll("button")].map((b) => b.textContent);
        if (!btns.includes("Download") || !btns.includes("Import")) bad.push("no download or import button");
        const sw = tools.querySelector("input.switch");
        const pre = document.querySelector("#view pre.yaml-defaults");
        if (!sw) bad.push("no defaults switch");
        if (!pre) bad.push("no defaults view");
        if (sw && pre) {
          sw.click();
          await new Promise((r) => setTimeout(r, 600));
          if (pre.hidden) bad.push("the defaults view did not open");
          if (!ta.hidden) bad.push("the text area stayed up beside the defaults view");
          if (!pre.querySelector(".yaml-def")) bad.push("no default-only line is muted");
          if ((pre.textContent || "").indexOf("target: local") < 0) bad.push("the defaults view lacks the effective spec");
          const legend = document.querySelector("#view .yaml-legend");
          if (!legend || legend.hidden) bad.push("the legend above the view is missing");
          else if ((legend.textContent || "").indexOf("Grey lines are defaults.") < 0) bad.push("the legend does not say what grey means");
          sw.click();
          await new Promise((r) => setTimeout(r, 300));
          if (!pre.hidden) bad.push("the defaults view did not close");
          if (legend && !legend.hidden) bad.push("the legend stayed up with the view closed");
          if (ta.hidden) bad.push("the text area did not come back");
        }
      }
      return bad.length ? bad.join("; ") : "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "settings yaml (" + theme + ")", text: String(res) });
      console.log("settings yaml".padEnd(21) + theme.padEnd(9) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log("settings yaml".padEnd(21) + theme.padEnd(9) + "clean");
    }
  }
  // The agents row menu's Edit lands on the agent's Settings tab.
  phase = "agents edit";
  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      location.hash = "#/agents";
      await new Promise((r) => setTimeout(r, 700));
      const row = [...document.querySelectorAll("table.list-table tr.row")]
        .find((r) => (r.textContent || "").includes("smoke-agent"));
      if (!row) return "no smoke-agent row";
      const dots = row.querySelector("button.row-menu");
      if (!dots) return "the row wears no menu";
      dots.click();
      await new Promise((r) => setTimeout(r, 250));
      const layer = document.body.querySelector(".row-pop-layer");
      if (!layer) return "the menu did not open";
      const edit = [...layer.querySelectorAll(".row-menu-item")].find((b) => (b.textContent || "") === "Edit");
      if (!edit) return "the menu has no Edit";
      edit.click();
      await new Promise((r) => setTimeout(r, 700));
      const bad = [];
      if (location.hash !== "#/agent/smoke-agent/settings") bad.push("Edit landed on " + location.hash);
      const act = document.querySelector("#view .tab.active");
      if (!act || act.textContent !== "Settings") bad.push("the active tab is " + (act && act.textContent));
      return bad.length ? bad.join("; ") : "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "agents edit (" + theme + ")", text: String(res) });
      console.log("agents edit".padEnd(21) + theme.padEnd(9) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log("agents edit".padEnd(21) + theme.padEnd(9) + "clean");
    }
  }
  // The crumb and the header follow the address when one detail page gives
  // way to another: runner A then runner B, agent A then agent B, the hops
  // the palette's jump walks without a reload between them.
  phase = "detail crumb";
  for (const theme of ["graphite", "light"]) {
    await evalJS(`document.documentElement.dataset.theme = ${JSON.stringify(theme)}`);
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      const settle = (ms) => new Promise((r) => setTimeout(r, ms));
      const bad = [];
      const crumbLast = () => {
        const here = document.querySelector(".crumbs .crumb-here");
        return here ? (here.textContent || "").trim() : "";
      };
      const hop = async (from, to, want) => {
        location.hash = from;
        await settle(700);
        location.hash = to;
        await settle(700);
        if (crumbLast() !== want) bad.push("the crumb ends " + crumbLast() + ", not " + want);
        const h1 = document.querySelector("#view h1");
        if (!h1 || h1.textContent !== want) bad.push("the header names " + (h1 ? h1.textContent : "nothing"));
      };
      await hop("#/runner/smoke-runner", "#/runner/smoke-runner-2", "smoke-runner-2");
      await hop("#/agent/smoke-agent", "#/agent/smoke-agent-2", "smoke-agent-2");
      return bad.length ? bad.join("; ") : "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "detail crumb (" + theme + ")", text: String(res) });
      console.log("detail crumb".padEnd(21) + theme.padEnd(9) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log("detail crumb".padEnd(21) + theme.padEnd(9) + "clean");
    }
  }

  // The Agents page's figures count the jobs of today: the fake runner
  // answers with one finished job of today, so "Runs today" has to read at
  // least one. It read zero while the page painted its rows from the
  // sidebar's cached payload and never fetched the jobs of its own.
  phase = "agents figures";
  {
    const mark = problems.length;
    // The fake runner joins only for this check and leaves again: while it
    // is on the list the agent page fetches its job's details and the Runs
    // page stops being empty, and neither belongs to the fleet the rest
    // of the run walks. The path is a Node variable; this runs in the
    // page, so it goes in as text.
    await evalJS(`(async () => {
      const s = sessionStorage.getItem("hcc-session") || localStorage.getItem("hcc-stay-session") || "";
      const reg = await fetch("/api/runners", { method: "POST", headers: { "X-HCC-Session": s, "Content-Type": "application/json" }, body: JSON.stringify({ name: "smoke-fake", socket: ${JSON.stringify(fakeSock)} }) });
      return reg.status;
    })()`, true);
    await sleep(2000);
    const res = await evalJS(`(async () => {
      location.hash = "#/agents";
      let stats = [];
      for (let i = 0; i < 60 && !stats.length; i++) {
        await new Promise((r) => setTimeout(r, 250));
        stats = [...document.querySelectorAll("#view .stat")];
      }
      if (!stats.length) return "the figures never rendered";
      const runs = stats.map((s) => s.textContent || "").find((t) => t.indexOf("Runs today") >= 0);
      const m = runs && runs.match(/Runs today(\\d+)/);
      if (!m) return "no Runs today figure: " + runs;
      if (Number(m[1]) < 1) return "Runs today reads " + m[1] + " with a finished job seeded today";
      return "clean";
    })()`, true);
    // The slot story on the runs page and the line on the agents page: the
    // queued run wears why it is queued, the open session's row carries the
    // menu that ends it, and the agents page counts the session.
    const res2 = await evalJS(`(async () => {
      location.hash = "#/runs";
      let rows = [];
      for (let i = 0; i < 60 && !rows.length; i++) {
        await new Promise((r) => setTimeout(r, 250));
        rows = [...document.querySelectorAll("#view table tbody tr")];
      }
      if (!rows.length) return "no run rows";
      const textOf = (tr) => tr.textContent || "";
      const q = rows.find((tr) => textOf(tr).includes("smoke-queued"));
      if (!q) return "no queued row";
      if (textOf(q).includes("waiting for a free slot")) return "the queued row still wears the story inline: " + textOf(q).slice(0, 240);
      const sub = rows.find((tr) => (tr.className || "").includes("row-sub") && textOf(tr).includes("smoke-fake"));
      if (!sub) return "no slot story line under the queued row";
      const want = "waiting for a free slot on smoke-fake · 1 of 2 in use by smoke-agent (1 session waiting for you)";
      if (!textOf(sub).includes(want)) return "slot story line wears no short story: " + textOf(sub).slice(0, 240);
      const w = rows.find((tr) => textOf(tr).includes("waits for you"));
      if (!w) return "no waiting session row";
      const menu = [...w.querySelectorAll("button")].find((b) => String(b.getAttribute("aria-label") || "").startsWith("More for"));
      if (!menu) return "the waiting row carries no menu";
      location.hash = "#/agents";
      for (let i = 0; i < 60; i++) {
        await new Promise((r) => setTimeout(r, 250));
        const link = [...document.querySelectorAll("#view a")].find((a) => (a.textContent || "").includes("open session"));
        if (link) {
          if (link.textContent.trim() !== "1 open session →") return "the agents line says: " + link.textContent;
          return "clean";
        }
      }
      return "no open sessions line on the agents page";
    })()`, true);
    // A run address whose run the runner keeps: it lands on the agent's
    // page, not on a dead link - the redirect the run-not-found page's
    // other half never takes.
    const res3 = await evalJS(`(async () => {
      location.hash = "#/job/smoke-fake/smoke-today-1";
      for (let i = 0; i < 60 && !location.hash.startsWith("#/agent/smoke-agent"); i++) {
        await new Promise((r) => setTimeout(r, 250));
      }
      if (!location.hash.startsWith("#/agent/smoke-agent")) return "the run address stayed at " + location.hash;
      const h1 = document.querySelector("#view h1");
      if (!h1 || h1.textContent !== "smoke-agent") return "the agent page did not mount: " + (h1 ? h1.textContent : "none");
      return "clean";
    })()`, true);
    await evalJS(`(async () => {
      const s = sessionStorage.getItem("hcc-session") || localStorage.getItem("hcc-stay-session") || "";
      const del = await fetch("/api/runners/smoke-fake", { method: "DELETE", headers: { "X-HCC-Session": s } });
      return del.status;
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || res2 !== "clean" || res3 !== "clean" || got.length) {
      problems.push({ phase: "agents figures", text: String(res) + " / " + String(res2) + " / " + String(res3) });
      console.log("agents figures".padEnd(21) + "PROBLEMS " + JSON.stringify([res, res2, res3].concat(got.map((p) => p.text))));
    } else {
      console.log("agents figures".padEnd(21) + "clean");
    }
  }

  // The row guard on the two lists whose rows open a page: the dots open
  // their menu and leave the hash alone, and the row's name opens the page
  // - the click that belongs to the row and the click that belongs to its
  // control are never mistaken for one another.
  phase = "row guard";
  for (const [route, want] of [["#/agents", "#/agent/smoke-agent"], ["#/runners", "#/runner/"]]) {
    const mark = problems.length;
    const res = await evalJS(`(async () => {
      location.hash = ${JSON.stringify(route)};
      let rows = [];
      for (let i = 0; i < 60 && !rows.length; i++) {
        await new Promise((r) => setTimeout(r, 250));
        rows = [...document.querySelectorAll("table.list-table tr.row")];
      }
      if (!rows.length) return "no rows on " + ${JSON.stringify(route)};
      let row = rows[0];
      if (${JSON.stringify(route)} === "#/runners") {
        // The menu sits on the ssh runner's row; take that row for both
        // halves of the check.
        for (let i = 0; i < 40; i++) {
          const hit = [...document.querySelectorAll("table.list-table tr.row")].find((r) => r.querySelector("button.row-menu"));
          if (hit) { row = hit; break; }
          await new Promise((r) => setTimeout(r, 250));
        }
      }
      const dots = row.querySelector("button.row-menu");
      if (!dots) return "the row has no menu";
      const before = location.hash;
      dots.click();
      await new Promise((r) => setTimeout(r, 250));
      if (!document.querySelector(".row-pop-layer")) return "the menu did not open";
      if (location.hash !== before) return "the dots navigated the row: " + before + " -> " + location.hash;
      dots.click();
      await new Promise((r) => setTimeout(r, 150));
      if (document.querySelector(".row-pop-layer")) return "the menu did not close";
      const name = row.querySelector(".row-name");
      if (!name) return "the row has no name cell";
      name.click();
      await new Promise((r) => setTimeout(r, 350));
      if (!location.hash.startsWith(${JSON.stringify(want)})) {
        return "the name did not open the page: " + location.hash;
      }
      return "clean";
    })()`, true);
    const got = problems.slice(mark);
    if (res !== "clean" || got.length) {
      problems.push({ phase: "row guard (" + route + ")", text: String(res) });
      console.log(("row guard " + route).padEnd(21) + "PROBLEMS " + JSON.stringify([res].concat(got.map((p) => p.text))));
    } else {
      console.log(("row guard " + route).padEnd(21) + "clean");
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
  fake.close();
  serve.kill();
  await sleep(500);
  try {
    await fs.rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 300 });
  } catch (err) {
    console.error("warning: could not remove " + dir + ": " + (err && err.message));
  }
}
process.exit(failed ? 1 : 0);