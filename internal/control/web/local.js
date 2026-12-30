import { ask } from "./ask.js";
// "Run agents on this Mac": the local runner (ADR-0016), set up from the
// Control Center with one button. The server does the work (GET and POST
// /api/local); this panel shows its state and follows the setup step by
// step. On a computer that cannot run local agents it shows nothing.

const STATES = {
  running: ["working…", "running"],
  done: ["done", "succeeded"],
  skipped: ["already done", "queued"],
  failed: ["failed", "failed"],
};

// replaceQuestion says what a setup would take away, as the server found it:
// the runner that is there now and the one that would be. Versions alone do
// not tell two programs apart, so each is named with its path.
export function replaceQuestion(x) {
  const now = (x.nowVersion || "not running") + (x.nowProgram ? "\n" + x.nowProgram : "");
  return "Replace the runner on this Mac? It restarts and runs this Control Center's hcc from then on."
    + "\n\nNow: " + now + "\n\nAfter: " + x.version + "\n" + x.program;
}

// setupLocal starts the setup of this Mac's runner. update says the person
// asked for its update; whatever else would be replaced, the server names
// and this asks. It answers false when the person said no.
export async function setupLocal(api, update) {
  try {
    await api("POST", "/api/local/setup", { update: Boolean(update) });
    return true;
  } catch (err) {
    const x = err && err.data && err.data.replace;
    if (!x) throw err;
    if (!(await ask(replaceQuestion(x), "Replace and restart"))) return false;
    await api("POST", "/api/local/setup", { update: Boolean(update), replace: true });
    return true;
  }
}

// localParts is what the local runner's state says, as parts both the
// dashboard panel and the runners page use: ready (agents can run here),
// body (the setup's text, steps and buttons while it is not ready), and
// actions (the buttons of a ready runner). reload is called after a
// button changed something. v is GET /api/local's answer.
export function localParts(ui, v, reload) {
  const { h, api, fail, say } = ui;
  // The phone face cannot start or stop this Mac's runner - the remote
  // listener refuses those writes - so the panel says where the act
  // happens instead of offering buttons that answer 403.
  const phone = Boolean(ui.remote);

  const step = (s) => {
    const [label, kind] = STATES[s.state] || [s.state, "queued"];
    let detail = s.state === "skipped" ? "" : s.detail || "";
    if (s.state === "running" && s.bytes) detail = (detail ? detail + ": " : "") + Math.round(s.bytes / (1 << 20)) + " MiB";
    return h("li", {}, h("span", { class: "badge " + kind }, label), " ", s.title, detail && h("span", { class: "muted" }, " — " + detail));
  };

  const setup = async () => {
    try {
      if (await setupLocal(api)) say("Setting up the runner on this Mac…");
    } catch (err) {
      fail(err);
    }
    reload();
  };

  // Listing a runner that runs already touches nothing of it.
  const add = async () => {
    try {
      await api("POST", "/api/local/register");
      say("The runner on this Mac is listed here now.");
    } catch (err) {
      fail(err);
    }
    reload();
  };

  const stop = async () => {
    if (!(await ask("Stop the runner on this Mac? Its jobs stop, and it no longer starts at login. Setting it up again starts it."))) return;
    try {
      await api("POST", "/api/local/stop");
      say("The runner on this Mac is stopped.");
    } catch (err) {
      fail(err);
    }
    reload();
  };

  const st = v.setup;
  const ready = v.ready && v.registered && !st.running;
  const steps = st.steps.length > 0 && h("ol", { class: "steps" }, st.steps.map(step));
  const actions = phone ? [] : [
    h("button", { onclick: setup }, "Check for updates"),
    h("button", { class: "danger", onclick: stop }, "Stop the runner"),
  ];
  let body;
  if (st.running) {
    body = [h("p", {}, "Setting up… This takes about a minute; the first time, it downloads about 210 MB."), steps];
  } else if (ready) {
    body = [st.finished && steps];
  } else if (v.answering && !v.registered) {
    body = phone
      ? [h("p", {}, "The runner on this Mac is running, but this Control Center does not list it yet; listing it is done on your computer.")]
      : [
        h("p", {}, "The runner on this Mac is running, but this Control Center does not list it yet."),
        h("div", { class: "actions" }, h("button", { class: "primary", onclick: add }, "Add it here")),
      ];
  } else {
    const again = v.images && v.config;
    body = [
      h("p", {}, again
        ? "The runner on this Mac is set up but not running."
        : "Run agents right here, without a server. Each agent gets its own VM with no network of its own; it reaches only what its setup allows."),
      !again && h("p", { class: "muted" }, "This downloads the VM images (about 210 MB) and Claude Code, and starts the runner in the background, as you. Nothing needs administrator rights."),
      st.error && h("div", { class: "error-box" }, st.error),
      steps,
      phone
        ? h("p", { class: "muted" }, "The runner on this Mac is started from your computer.")
        : h("div", { class: "actions" }, h("button", { class: "primary", onclick: setup }, again ? "Start the runner" : st.error ? "Try again" : "Set up this Mac")),
    ];
  }
  return { ready, running: st.running, body, actions };
}

// arrangeRunners is the runners page's order: this Mac's runner first,
// the others by name. local is GET /api/local's answer when this
// computer can run agents, else null. While this Mac's runner is not
// ready, its card is left out (setup is true): a setup card stands in its
// place.
export function arrangeRunners(runners, local, ready) {
  const isLocal = (r) => local !== null && r.socket !== undefined && r.socket === local.socket;
  const setup = local !== null && !ready;
  const out = runners.filter((r) => !(setup && isLocal(r)));
  out.sort((a, b) => (isLocal(b) - isLocal(a)) || a.name.localeCompare(b.name));
  return { runners: out, setup, isLocal };
}

// localPanel returns an element that fills itself in; ui has the app's
// helpers. compact: only when something is to be done (the dashboard).
export function localPanel(ui, compact) {
  const { h, api, set, fail } = ui;
  const box = h("div", {});
  let timer = null;

  const render = (v) => {
    if (v.supported) {
      set(box);
      return;
    }
    const p = localParts(ui, v, load);
    if (compact && p.ready) {
      set(box);
      return;
    }
    const body = p.ready
      ? [h("p", {}, "Agents can run on this Mac: any agent set to ", h("code", {}, "target: local"), " runs here, in VMs of Apple's own Virtualization framework."),
        ...p.body, h("div", { class: "actions" }, ...p.actions)]
      : p.body;
    set(box, h("div", { class: "card local" }, h("h2", {}, "This Mac"), ...body));
    // Follow a running setup; stop when the panel is gone.
    clearTimeout(timer);
    if (p.running) timer = setTimeout(() => box.isConnected && load(), 1000);
  };

  const load = async () => {
    try {
      render(await api("GET", "/api/local"));
    } catch (err) {
      fail(err);
    }
  };
  load();
  return box;
}
