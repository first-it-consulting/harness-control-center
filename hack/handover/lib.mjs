// Shared parts of the handover check (hack/handover/handover.mjs): a real
// browser over CDP with no dependencies, a report that records what the
// user would have seen, and the config file's reading. The browser code is
// the shape hack/smoke-web.mjs proved against the real app: headless
// Chrome with --remote-debugging-port=0, the raw debugger socket, and
// console errors, exceptions and failed requests collected as they arrive.

import fs from "node:fs/promises";
import os from "node:os";
import { spawn } from "node:child_process";

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const CHROME_DEFAULT = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";

// openChrome starts headless Chrome in its own throwaway profile and
// returns the debugger plumbing. The profile never touches the user's
// browser, and the port is Chrome's own choice.
export async function openChrome(dir) {
  const CHROME = process.env.CHROME || CHROME_DEFAULT;
  const profile = dir + "/chrome";
  await fs.mkdir(profile, { recursive: true });
  await fs.rm(profile + "/DevToolsActivePort", { force: true });
  const chrome = spawn(CHROME, [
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
  if (!target) {
    chrome.kill();
    throw new Error("chrome did not come up");
  }
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  let id = 0;
  const pending = new Map();
  ws.addEventListener("message", (ev) => {
    const msg = JSON.parse(ev.data);
    if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
  });
  await new Promise((res, rej) => {
    const timer = setTimeout(() => rej(new Error("the debugger socket never opened")), 30000);
    ws.addEventListener("open", () => { clearTimeout(timer); res(); });
    ws.addEventListener("error", () => { clearTimeout(timer); rej(new Error("the debugger socket failed")); });
  });
  const call = (method, params = {}) => new Promise((res) => {
    const i = ++id; pending.set(i, res); ws.send(JSON.stringify({ id: i, method, params }));
  });
  return {
    chrome,
    ws,
    call,
    async close() {
      try { ws.close(); } catch { /* already gone */ }
      chrome.kill();
    },
  };
}

// watchPage turns on the three domains and collects what the page reports:
// console errors, uncaught exceptions and failed requests. A favicon 404
// is noise; everything else is a finding the report must carry. The
// window's own errors (window.onerror) arrive through the same channels.
export async function watchPage(b) {
  const problems = [];
  let phase = "start";
  const note = (text) => {
    if (/favicon/i.test(text)) return;
    problems.push({ phase, text: String(text).slice(0, 300) });
  };
  const listener = (ev) => {
    const msg = JSON.parse(ev.data);
    if (msg.method === "Runtime.exceptionThrown") {
      note("exception: " + (msg.params.exceptionDetails?.text || "") + " " +
        (msg.params.exceptionDetails?.exception?.description || "").slice(0, 200));
    }
    if (msg.method === "Runtime.consoleAPICalled" && msg.params.type === "error") {
      note("console: " + (msg.params.args || []).map((a) => a.value || a.description || "").join(" ").slice(0, 250));
    }
    if (msg.method === "Log.entryAdded" && msg.params.entry.level === "error") {
      note("network: " + msg.params.entry.url.split("/").slice(3).join("/") + " " + msg.params.entry.text.slice(0, 200));
    }
  };
  b.ws.addEventListener("message", listener);
  await b.call("Page.enable");
  await b.call("Runtime.enable");
  await b.call("Log.enable");
  return {
    problems,
    setPhase(p) { phase = p; },
    stop() { b.ws.removeEventListener("message", listener); },
  };
}

// evalJS runs an expression in the page and returns its value.
export function makeEval(b) {
  return async function evalJS(expression, awaitPromise) {
    const r = await b.call("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: !!awaitPromise });
    const ex = r.result?.exceptionDetails;
    if (ex) throw new Error("page eval threw: " + (ex.exception?.description || ex.text || "").slice(0, 200));
    return r.result?.result?.value;
  };
}

// shot writes a screenshot of the whole page into the report directory and
// returns its file name, so the report can point at what the eye should
// confirm.
export async function shot(b, dir, name) {
  const r = await b.call("Page.captureScreenshot", { format: "png" });
  const file = name + ".png";
  await fs.writeFile(dir + "/" + file, Buffer.from(r.result.data, "base64"));
  return file;
}

// readConfig reads the flat "key: value" config file. It is deliberately
// not a YAML library: the file is one level of scalars, and a dependency
// for that is not worth the supply chain. Values keep their text; quotes
// are stripped.
export async function readConfig(path) {
  const text = await fs.readFile(path, "utf8");
  const out = {};
  for (const line of text.split("\n")) {
    const t = line.trim();
    if (!t || t.startsWith("#")) continue;
    const i = t.indexOf(":");
    if (i < 0) throw new Error(path + ": not a \"key: value\" line: " + t.split(" ")[0]);
    out[t.slice(0, i).trim()] = t.slice(i + 1).trim().replace(/^["']|["']$/g, "");
  }
  return out;
}

// Report collects one line per step and writes the Markdown the lead
// attaches to the handover. Values that match a secret (anything the
// caller registered) never appear in it - or in any of its messages.
export class Report {
  constructor(dir, secrets) {
    this.dir = dir;
    this.secrets = (secrets || []).filter((s) => s && s.length >= 6);
    this.steps = [];
    this.started = Date.now();
  }
  mask(text) {
    let t = String(text);
    for (const s of this.secrets) t = t.split(s).join("[secret]");
    return t;
  }
  step(name, verdict, detail, files) {
    const e = { name, verdict, detail: this.mask(detail || ""), files: files || [], at: Date.now() };
    this.steps.push(e);
    console.log(verdict.padEnd(9) + name + (e.detail ? " - " + e.detail.split("\n")[0].slice(0, 110) : ""));
    return e;
  }
  failed() {
    return this.steps.filter((s) => s.verdict === "FAIL");
  }
  async write() {
    const lines = [
      "# Handover check",
      "",
      "Run at " + new Date(this.started).toISOString() + ", " +
        Math.round((Date.now() - this.started) / 1000) + "s.",
      "",
      "| step | verdict | what it saw |",
      "|---|---|---|",
    ];
    for (const s of this.steps) {
      lines.push("| " + s.name + " | " + s.verdict + " | " +
        (s.detail.replace(/\|/g, "\\|").replace(/\n/g, "<br>") || "-") + " |");
    }
    lines.push("");
    for (const s of this.steps) {
      for (const f of s.files) lines.push("- `" + s.name + "`: !" + f + " (" + f + ")");
    }
    lines.push("", "**" + (this.failed().length ? "FAIL: " + this.failed().map((s) => s.name).join(", ") : "all steps passed") + "**", "");
    const file = this.dir + "/report.md";
    await fs.writeFile(file, lines.join("\n"));
    return file;
  }
}

// osTemp is where the throwaway Chrome profile lives when no report dir
// exists yet.
export const tmp = () => os.tmpdir();
