// Layout check for the Control Center's web UI: one headless Chrome per
// width, signed in through the login link in the same tab (the session
// token lives in sessionStorage, so a new tab is a new visitor), then
// numbers rather than opinions about the screenshot.
//
//   1. bin/hcc control serve            (prints a login link with a token)
//   2. node hack/ui-snap.mjs --login 'http://127.0.0.1:7878/login?token=…' \
//        --path '#/settings' --widths 1770,976,400 --out /tmp/ui
//
// For every width it writes out/page-<width>.png and prints a line of
// metrics. A page that scrolls sideways, or a kill switch pushed off
// screen, shows up there before it shows up in a review.
//
// The login token is a secret: pass it on this command line only, never in
// a file that gets committed.
const args = {};
for (let i = 2; i < process.argv.length; i += 2) args[process.argv[i].replace(/^--/, "")] = process.argv[i + 1];
const loginURL = args.login;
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
const metrics = `(() => {
  const r = (el) => (el ? el.getBoundingClientRect() : null);
  const kill = document.getElementById("stop-all");
  const killBar = document.getElementById("stop-all-compact");
  const visible = (el) => { if (!el) return false; const b = r(el); return b.width > 0 && b.height > 0 && b.right <= innerWidth + 0.5 && b.left >= -0.5; };
  const page = document.getElementById("view");
  const wide = [...document.querySelectorAll("#view *")].filter((e) => e.scrollWidth - e.clientWidth > 1)
    .map((e) => e.className).filter((c) => c).slice(0, 4);
  return {
    innerWidth: innerWidth,
    hash: location.hash.slice(0, 60),
    pageScrollX: document.documentElement.scrollWidth - innerWidth,
    viewScrollX: page ? page.scrollWidth - page.clientWidth : null,
    viewWidth: page ? Math.round(r(page).width) : null,
    killSwitch: visible(kill) ? "sidebar" : visible(killBar) ? "bar" : "MISSING",
    wideElements: wide,
    text: (document.body.innerText || "").slice(0, 60).replace(/\\s+/g, " "),
  };
})()`;

for (const width of widths) {
  const height = Number(args.height || 1000);
  const port = 9333 + (width % 40);
  const proc = spawn(CHROME, [
    "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
    `--remote-debugging-port=${port}`, `--user-data-dir=${outDir}/profile-${width}`,
    `--window-size=${width},${height}`, "about:blank",
  ], { stdio: "ignore" });
  try {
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
    await new Promise((res) => ws.addEventListener("open", res));
    const goto = async (url, ms) => { await call("Page.navigate", { url }); await sleep(ms); };

    await call("Page.enable");
    await call("Runtime.enable");   // without this, page exceptions are never sent
    // Chrome's window has a minimum width, so ask the renderer for the
    // width under test instead of trusting --window-size.
    await call("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 700 });
    await goto(loginURL, 2500);   // signs in, keeps the token in this tab
    await goto(pageURL, 4000);    // the page loads over a few fetches

    const res = await call("Runtime.evaluate", { expression: metrics, returnByValue: true });
    const shot = await call("Page.captureScreenshot", { format: "png" });
    if (shot.result?.data) await fs.writeFile(`${outDir}/page-${width}.png`, Buffer.from(shot.result.data, "base64"));
    console.log(width + "px  " + JSON.stringify(res.result?.result?.value));
    ws.close();
  } finally {
    proc.kill();
  }
}

