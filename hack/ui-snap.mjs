// Layout check for the Control Center's web UI: one headless Chrome per
// width, signed in through the login link in the same tab (the session
// token lives in sessionStorage, so a new tab is a new visitor), then
// numbers rather than opinions about the screenshot.
//
//   1. bin/hcc control serve            (prints a login link with a token)
//   2. node hack/ui-snap.mjs --login - --path '#/settings' \
//        --widths 1770,976,400 --out /tmp/ui
//   3. --act 'a JS expression' runs once after the page loads (e.g.
//        --act 'document.querySelector("button").click()' to open a card
//        whose content only appears on a click - the pair card does).
//
// For every width it writes out/page-<width>.png and prints a line of
// metrics. A page that scrolls sideways, or a kill switch pushed off
// screen, shows up there before it shows up in a review.
//
// The login token is a secret, so it has three ways in, best first:
//
//   HCC_UI_LOGIN='http://127.0.0.1:7878/login?token=…' node hack/ui-snap.mjs
//   node hack/ui-snap.mjs --login -            (the URL on stdin)
//   node hack/ui-snap.mjs --login 'http://…'   (a command line: anyone
//       signed in on this machine can read it with ps, and it lands in the
//       shell history - use it only when the other two are awkward)
//
// What is never acceptable is the URL in a file that gets committed.
const args = {};
for (let i = 2; i < process.argv.length; i += 2) args[process.argv[i].replace(/^--/, "")] = process.argv[i + 1];
// Needs node 21 or newer: the global WebSocket and fetch this script uses
// arrived there (fetch in 18, WebSocket in 21), and on an older node the
// failure is a mysterious "WebSocket is not defined" halfway through.
const nodeMajor = Number(process.versions.node.split(".")[0]);
if (nodeMajor < 21) {
  console.error("this script needs node >= 21 for a global WebSocket and fetch; this is node " + process.versions.node);
  process.exit(2);
}

let loginURL = process.env.HCC_UI_LOGIN || args.login;
if (loginURL === "-" && process.stdin.isTTY) {
  console.error("--login - reads the URL from stdin, and stdin is a terminal here: pipe the link in, e.g. printf %s '<url>' | node hack/ui-snap.mjs --login -");
  process.exit(2);
}
if (loginURL === "-") {
  const fsPre = await import("node:fs/promises");
  loginURL = (await fsPre.readFile("/dev/stdin", "utf8")).trim();
}
if (args.login && args.login !== "-") {
  console.error("warning: the login token is on the command line, where anyone signed in on this machine can read it (ps) and it stays in the shell history; prefer HCC_UI_LOGIN or --login -.");
}
if (process.env.HCC_UI_LOGIN && args.login && args.login !== "-") {
  console.error("note: HCC_UI_LOGIN wins over --login, so the link on the command line is not the one being used - but it is still readable.");
}
const pagePath = args.path || "#/dashboard";
const widths = (args.widths || "1770,976,400").split(",").map(Number);
const outDir = args.out || "/tmp/ui-snap";
if (!loginURL) {
  console.error("usage: node hack/ui-snap.mjs --login <login URL with token> [--path '#/settings'] [--widths 1770,976,400] [--out DIR]");
  process.exit(2);
}
const origin = new URL(loginURL).origin;
const pageURL = origin + "/" + pagePath;

const fs = await import("node:fs/promises");
const { spawn } = await import("node:child_process");
const CHROME = process.env.CHROME ||
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
await fs.mkdir(outDir, { recursive: true });

// What "the layout is broken" means in numbers.
// visibleWordsJS lists what the viewport really shows. It lives outside
// the metrics template on purpose: an expression built by string
// interpolation must not contain the sequence that closes a template
// literal (slice(0, N) reads safer than [0,N)).
// Leaf text nodes keep their own box, so the words the viewport really
// shows are the leaf nodes whose box crosses the screen - no matter how
// far the page was scrolled to get there.
const visibleWordsJS = `
  const visibleWords = (max) => [...document.body.querySelectorAll("*")]
    .filter((e) => {
      const b = e.getBoundingClientRect();
      if (b.bottom <= 0 || b.top >= innerHeight || b.width === 0 || b.height === 0) return false;
      return [...e.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
    })
    .slice(0, max)
    .map((e) => e.textContent.trim().replace(/\\s+/g, " ").slice(0, 40))
    .join(" | ").slice(0, 400);`;

const metrics = visibleWordsJS + `(() => {
  const r = (el) => (el ? el.getBoundingClientRect() : null);
  const kill = document.getElementById("stop-all");
  const killBar = document.getElementById("stop-all-compact");
  const visible = (el) => { if (!el) return false; const b = r(el); return b.width > 0 && b.height > 0 && b.right <= innerWidth + 0.5 && b.left >= -0.5; };
  const page = document.getElementById("view");
  // wide = any element whose box sticks out past the viewport: that is
  // what pushes the whole page sideways, and a shifted page clips the
  // sidebar's words on the left. #view scroll overflow is separate.
  const wide = [...document.querySelectorAll("body *")].filter((e) => e.getBoundingClientRect().right > innerWidth + 0.5)
    .map((e) => (e.tagName + "." + (e.className || "")).toString().slice(0, 36)).slice(0, 4);
  // clippedText names an element whose own words do not fit it: a label
  // or nav row cut on the left is a bug a screenshot only shows if you
  // happen to look. overflow:hidden/clip hides the words; a visible
  // overflow is a deliberate badge overlap, not a clip.
  const clipped = [];
  for (const e of document.querySelectorAll("#view *, .sidebar *, .bar *")) {
    const cs = getComputedStyle(e);
    if (cs.overflowX !== "hidden" && cs.overflowX !== "clip") continue;
    if (e.scrollWidth - e.clientWidth > 1 && (e.textContent || "").trim()) {
      clipped.push((e.tagName + "." + (e.className || "")).slice(0, 40));
      if (clipped.length >= 4) break;
    }
  }
  // checkboxBesideLabel: a checkbox inside a label sits beside its words,
  // not centred above them - the box's middle is left of the text's start.
  let checkbox = "none";
  for (const box of document.querySelectorAll("label input[type=checkbox]")) {
    const lb = box.closest("label");
    if (!lb || box.offsetParent === null) continue;
    const bb = r(box);
    const words = [...lb.childNodes].filter((n) => n.nodeType === 3 && n.textContent.trim())[0];
    if (!words) continue;
    const range = document.createRange();
    range.selectNodeContents(words);
    const wb = range.getBoundingClientRect();
    checkbox = bb.right <= wb.left + 2 ? "beside" : "not-beside";
    break;
  }
  return {
    innerWidth: innerWidth,
    hash: location.hash.slice(0, 60),
    pageScrollX: document.documentElement.scrollWidth - innerWidth,
    viewScrollX: page ? page.scrollWidth - page.clientWidth : null,
    viewWidth: page ? Math.round(r(page).width) : null,
    killSwitch: visible(kill) ? "sidebar" : visible(killBar) ? "bar" : "MISSING",
    wideElements: wide,
    clippedText: clipped,
    checkbox: checkbox,
    // The words the viewport actually shows: a line read from the top of
    // a long page says nothing about what an act opened at the bottom.
    // (A scroll container inside #view can still show its own part; the
    // screenshot is the authority for that.)
    text: visibleWords(14),
  };
})()`;

for (const width of widths) {
  const height = Number(args.height || 1000);
  // Port 0: Chrome picks a free one and writes it beside the profile. The
  // arithmetic this script used to do (9333 + width % 40) gave two widths
  // that share a remainder the same port, and a second Chrome that cannot
  // bind it leaves the script talking to the first one - screenshots of the
  // wrong width, printed as if they were the width asked for.
  const profile = `${outDir}/profile-${width}`;
  // A run that ended hard (Ctrl-C, a Chrome that died) leaves the port file
  // behind, and reading it before the new Chrome writes its own sends this
  // script to a browser that is not there, or to the old one - the exact
  // mistake the port arithmetic used to make.
  await fs.rm(`${profile}/DevToolsActivePort`, { force: true });
  await fs.mkdir(profile, { recursive: true });
  const proc = spawn(CHROME, [
    "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
    "--remote-debugging-port=0", `--user-data-dir=${profile}`,
    `--window-size=${width},${height}`, "about:blank",
  ], { stdio: "ignore" });
  try {
    let port = 0;
    for (let i = 0; i < 80 && !port; i++) {
      await sleep(250);
      try {
        port = Number((await fs.readFile(`${profile}/DevToolsActivePort`, "utf8")).split("\n")[0]);
      } catch { /* Chrome has not written it yet */ }
      if (!port && proc.exitCode !== null) {
        throw new Error("chrome exited with code " + proc.exitCode + " before writing its port (profile " + profile +
          "); is another Chrome still using it?");
      }
    }
    if (!port) throw new Error("chrome wrote no DevToolsActivePort in " + profile + " within 20s");

    let target;
    for (let i = 0; i < 80 && !target; i++) {
      await sleep(250);
      try {
        const list = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
        target = list.find((t) => t.type === "page");
      } catch { /* not up yet */ }
    }
    if (!target) throw new Error("chrome did not come up on port " + port);

    const ws = new WebSocket(target.webSocketDebuggerUrl);
    let id = 0;
    const pending = new Map();
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
      if (msg.method === "Runtime.exceptionThrown") {
        console.error("PAGE EXCEPTION:", JSON.stringify(msg.params.exceptionDetails).slice(0, 400));
      }
    });
    const call = (method, params = {}) => new Promise((res) => {
      const i = ++id; pending.set(i, res); ws.send(JSON.stringify({ id: i, method, params }));
    });
    // A ws that never opens (the wrong port, a Chrome on its way out) used to
    // wait forever, so finally never ran and the browser stayed alive.
    await new Promise((res, rej) => {
      const timer = setTimeout(() => rej(new Error("the debugger socket on port " + port + " never opened")), 30000);
      ws.addEventListener("open", () => { clearTimeout(timer); res(); });
      ws.addEventListener("error", (ev) => {
        clearTimeout(timer);
        rej(new Error("the debugger socket on port " + port + " failed: " + (ev.message || "see chrome's own output")));
      });
    });
    const goto = async (url, ms) => { await call("Page.navigate", { url }); await sleep(ms); };

    await call("Page.enable");
    await call("Runtime.enable");   // without this, page exceptions are never sent
    // Chrome's window has a minimum width, so ask the renderer for the
    // width under test instead of trusting --window-size.
    await call("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 700 });
    await goto(loginURL, 2500);   // signs in, keeps the token in this tab
    await goto(pageURL, 4000);    // the page loads over a few fetches
    if (args.act) {
      await call("Runtime.evaluate", { expression: "(() => {" + args.act + "})()" });
      await sleep(1200);          // whatever the act started (a fetch, a draw)
      // Then look where the act lives: an act often opens something in
      // a section far down a long page (a picker in a form), and a
      // screenshot of the top of an un-scrolled page shows none of it.
      await call("Runtime.evaluate", { expression: `(() => {
        const host = document.querySelector("${args.focus || ".picker-host"}");
        if (host) host.scrollIntoView({ block: "start" });
      })()` });
      await sleep(400);
    }

    const res = await call("Runtime.evaluate", { expression: metrics, returnByValue: true });
    // Where an act stashed an answer (window.__probe), print it beside
    // the metrics: a form page can scroll its own sections, and the
    // metrics alone cannot say what is what.
    if (args.act) {
      const probe = await call("Runtime.evaluate", { expression: "window.__probe || ''", returnByValue: true });
      if (probe.result?.result?.value) console.log("  probe: " + probe.result.result.value);
    }
    const shot = await call("Page.captureScreenshot", { format: "png" });
    if (shot.result?.data) await fs.writeFile(`${outDir}/page-${width}.png`, Buffer.from(shot.result.data, "base64"));
    console.log(width + "px  " + JSON.stringify(res.result?.result?.value));
    ws.close();
  } finally {
    proc.kill();
  }
}

