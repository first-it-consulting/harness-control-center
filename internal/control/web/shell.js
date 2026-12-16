// The shell: a sidebar that is always there, a main area, and a kill switch
// that is never hidden. Every page renders into the main area.
//
// The sidebar holds the four places a person goes (a new agent, search,
// schedules, settings), the agents that matter right now, and Stop
// everything at the bottom. On a narrow screen the sidebar folds behind a
// menu button - and the kill switch stays outside that menu, because a
// control you have to open a menu to reach is not an emergency control.

import { plainState } from "./states.js";

const NAV = [
  ["home", "New agent", "#/", "Start an agent from a sentence."],
  ["agents", "Agents", "#/agents", "Every agent, what each is doing, and a search box."],
  ["schedules", "Schedules", "#/schedules", "Agents that run on a clock."],
  ["settings", "Settings", "#/settings", "Runners, models, network, secrets, agent files."],
  ["dashboard", "Dashboard", "#/dashboard", "What the runs cost over time, and this Control Center's own runner."],
];

// The detail pages that belong to one of those items, so the right one is
// lit while you are inside it.
// Runners, models, network and secrets all live under Settings now, so a
// page about one of them lights Settings.
const TABS = { runner: "settings", runners: "settings", models: "settings", network: "settings",
  credentials: "settings", harness: "settings", harnesses: "settings", new: "home", home: "home",
  agent: "agents", agents: "agents", job: "agents", jobs: "agents",
  runs: "settings", usage: "dashboard", dashboard: "dashboard",
  schedules: "schedules", settings: "settings" };

// MAX_RECENT is what fits under the four items without pushing "All
// agents" off a laptop screen.
const MAX_RECENT = 8;

// mountShell builds the layout into `mount` and returns the handles app.js
// needs: the element pages render into, the way to light the current item,
// and the way to refresh the agents area.
// tip explains a control or a mark in one sentence, and hands it to each
// way of reading the page in the way that suits it: the mouse gets the
// browser's own tooltip, a screen reader gets the sentence once through
// aria-describedby, and the eye gets a bubble on hover. Marks here are not
// focusable - a tab stop on every badge would make the page harder to walk
// through - so the bubble is the mouse's, and the sentence is everyone's.
let tipSeq = 0;

export function tip(el, text) {
  if (!el || !text) return el;
  const id = "hcc-tip-" + (++tipSeq);
  const bubble = document.createElement("span");
  bubble.className = "tip";
  bubble.setAttribute("id", id);
  bubble.setAttribute("role", "tooltip");
  // The bubble holds the element's own words again, so a reader would hear
  // them twice - once as the name, once as the description. It stays out of
  // the tree, and the sentence reaches a reader through aria-describedby,
  // which still reads a hidden node.
  bubble.setAttribute("aria-hidden", "true");
  bubble.textContent = text;
  el.classList.add("tip-host");
  el.setAttribute("title", text);
  el.setAttribute("aria-describedby", id);
  el.appendChild(bubble);
  return el;
}

export function mountShell(deps, mount) {
  const { h, api, fmtTime, onKill } = deps;

  const nav = h("nav", { class: "nav", "aria-label": "Main" });
  const links = [];
  for (const [name, label, href, why] of NAV) {
    const a = h("a", { class: "nav-item", href, "data-nav": name, title: why, onclick: () => setOpen(false) }, label);
    links.push(a);
    nav.append(a);
  }

  const agents = h("div", { class: "nav-agents" });
  const allCount = h("span", { class: "nav-count" });
  const allAgents = h("a", { class: "nav-item nav-all", href: "#/agents", title: "Every agent, with a search box.", onclick: () => setOpen(false) },
    h("span", {}, "All agents"), allCount);

  const kill = h("button", {
    class: "danger nav-stop", type: "button", id: "stop-all",
    title: "Kill switch: stop every job on every runner and refuse new ones",
    onclick: () => onKill(),
  }, "Stop all");

  // Logout ends this browser's session (the sign-in page follows). A
  // paired phone has no password session to end: there the same button
  // removes the device itself (setAccountLabel gives it its own word),
  // and where neither applies the button is not shown at all.
  const logout = deps.onLogout
    ? tip(h("button", {
        class: "button nav-logout", type: "button", id: "logout",
        onclick: () => deps.onLogout(),
      }, "Log out"), "End this browser's session. The paired devices stay.")
    : null;

  // setAccountLabel gives the button the phone face's word: a paired
  // device removes itself, it does not log out of a session the shell
  // never had. The tip bubble holds the words again, so its text is
  // swapped rather than a second bubble stacked on it.
  const setAccountLabel = (phone) => {
    if (!logout) return;
    const label = phone ? "Remove this device" : "Log out";
    const why = phone
      ? "Unpair this device: it will have to pair again."
      : "End this browser's session. The paired devices stay.";
    if (logout.childNodes[0]) logout.childNodes[0].textContent = label;
    else logout.textContent = label;
    logout.setAttribute("title", why);
    const bubble = logout.childNodes.find((c) => c.className === "tip");
    if (bubble) bubble.textContent = why;
  };

  const sidebar = h("aside", { class: "sidebar", id: "sidebar" },
    h("a", { class: "brand", href: "#/", title: "Start an agent, or see them all" },
      h("img", { src: "icon.svg", alt: "", width: "22", height: "22" }),
      h("span", {}, "Harness Control")),
    nav, agents, allAgents, logout, kill);

  // The narrow-screen header: a menu button, and the kill switch again,
  // outside the menu. Only one of the two is ever on screen, by CSS.
  const menu = h("button", {
    class: "nav-menu", type: "button", "aria-expanded": "false", "aria-controls": "sidebar",
    "aria-label": "Open the menu", onclick: () => setOpen(undefined, true),
  }, "Menu");
  const barTitle = h("span", { class: "bar-title" }, "Agents");
  // On a phone the drawer holds Logout (above Stop all, as on the
  // desktop); the bar itself keeps only the emergency control.
  const bar = h("header", { class: "bar" }, menu, barTitle,
    h("button", {
      class: "danger bar-stop", type: "button", id: "stop-all-compact",
      title: "Kill switch: stop every job on every runner and refuse new ones",
      onclick: () => onKill(),
    }, "Stop all"));

  const notices = h("div", { class: "stack" },
    h("section", { id: "approvals", "aria-live": "assertive", hidden: true }),
    h("div", { id: "notice", role: "status", "aria-live": "polite", hidden: true }));
  const view = h("main", { class: "page", id: "view", tabindex: "-1" });

    // What is behind the drawer is what a person meant to come back to, so
  // the space beside it is clickable, and Escape does the same thing.
  const scrim = h("div", {
    class: "nav-scrim", "aria-hidden": "true", onclick: () => setOpen(false, true),
  });
  // The whole shell lives in one wrapper: the sign-in page detaches it
  // (a signed-out page shows the card and nothing else) and afterSignin
  // re-attaches it - the same elements, the same subscriptions. The
  // wrapper is display:contents, so it is invisible to layout and the
  // sidebar and the body sit exactly where they did before.
  const parts = h("div", { class: "shell-parts" }, sidebar, scrim,
    h("div", { class: "body" }, bar, notices, view));
  mount.append(parts);
  document.addEventListener("keydown", (e) => {
    // As with the button: the keyboard goes back to the button that opened
    // the drawer, because the drawer it stands in is about to be hidden.
    if (e.key === "Escape" && menuOpen) setOpen(false, true);
  });

  // setOpen shows or hides the sidebar on a narrow screen; on a wide screen
  // the CSS ignores it and the sidebar is simply there. The button's
  // aria-expanded says what the menu does, which is true at every width;
  // the sidebar's own visibility is the CSS's business, so no aria-hidden
  // is claimed for it.
  let menuOpen = false;

  function setOpen(force, fromButton) {
    const was = menuOpen;
    menuOpen = force === undefined ? !menuOpen : force;
    if (menuOpen === was) return;
    sidebar.className = "sidebar" + (menuOpen ? " open" : "");
    menu.setAttribute("aria-expanded", menuOpen ? "true" : "false");
    menu.setAttribute("aria-label", menuOpen ? "Close the menu" : "Open the menu");
    // A drawer that covers the screen takes the keyboard with it, and gives it
    // back to the button when it closes. Without this the focus stays on (or
    // inside) what the drawer just covered, and a closed drawer - hidden by
    // CSS - would still be holding it.
    if (menuOpen) links[0].focus();
    else if (fromButton) menu.focus();
  }

  // BAR_TITLE is the narrow-screen header's name for each page: short
  // words that fit beside the menu button and the stop button.
  const BAR_TITLE = {
    home: "New agent", agents: "Agents", agent: "Agent", schedules: "Schedules",
    settings: "Settings", runs: "Runs", usage: "Dashboard", dashboard: "Dashboard", devices: "Devices",
    runners: "Runners", runner: "Runner", models: "Connections", network: "Network",
    credentials: "Secrets", harness: "Agent", harnesses: "Agents", new: "New agent",
  };

  function setActiveNav(route) {
    // An empty route is "#/", which is the front page and nothing else.
    const tab = TABS[route] || route || "home";
    for (const a of links) a.className = "nav-item" + (a.getAttribute("data-nav") === tab ? " active" : "");
    // A phone's front page is not "New agent" - it points at the agents;
    // app.js says what the page is really called there.
    barTitle.textContent = (tab === "home" && deps.homeTitle ? deps.homeTitle()
      : BAR_TITLE[route] || BAR_TITLE[tab] || "Harness Control");
  }

  // The agents area: what waits for a person first, then what is running,
  // then the rest, most recent first and short enough to fit one screen.
  // Everything here comes from one call the Control Center answers itself,
  // and the same answer is handed to the page - one fetch, not two.
  let last = null;
  let lastKey = "";
  let busy = false;
  const subs = [];
  // Subscribing hands back the way to stop, because a page that is replaced
  // must not keep listening: its closure would hold its DOM forever.
  function subscribeAgents(fn) {
    subs.push(fn);
    return () => {
      const i = subs.indexOf(fn);
      if (i >= 0) subs.splice(i, 1);
    };
  }
  function agentsNow() { return last; }

  async function refreshAgents() {
    if (busy) return;   // a runner that answers slowly must not stack calls up
    busy = true;
    let d = null;
    try {
      d = await api("GET", "/api/agents");
      last = d;
    } catch (err) {
      last = null;
      allCount.textContent = "";   // a number from before is not a fact now
      const why = err && err.status === 401 ? "Not signed in, so nothing to show yet."
        : err && err.status >= 500 ? "The Control Center could not read its agent library."
          : "No runner is reachable, so nothing to show yet.";
      agents.replaceChildren(h("p", { class: "nav-note" }, why));
      busy = false;
      return;
    }
    busy = false;
    for (const fn of subs) fn(d);
    const list = (d && d.agents) || [];
    const errors = (d && d.errors) || {};
    allCount.textContent = String(list.length);
    const needs = list.filter((a) => a.status === "needs_you");
    const running = list.filter((a) => a.status === "running");
    const rest = list.filter((a) => a.status !== "needs_you" && a.status !== "running").sort(byNewest);
    const kids = [];
    if (needs.length) kids.push(section("Needs you", needs));
    if (running.length) kids.push(section("Running", running));
    if (rest.length) kids.push(section("Recent", rest, true));
    // One runner out of five answering is not a reason to show nothing, and
    // it is not a fact worth hiding either. The line stays short - the full
    // sentence is the tooltip - because the sidebar has to stay scannable.
    const dead = Object.keys(errors);
    if (dead.length) {
      kids.push(h("p", {
        class: "nav-note",
        title: dead.join(", ") + (dead.length === 1 ? " does not answer" : " do not answer") +
          ", so the agents meant for it cannot be checked right now.",
      }, dead.join(", ") + " offline"));
    }
    if (kids.length === 0) {
      agents.replaceChildren(h("p", { class: "nav-note" }, "No agents yet. Start one with New agent."));
      lastKey = "";
      return;
    }
    // Rebuilding the rows every five seconds throws away the keyboard focus
    // of anyone standing on one, so an unchanged list is left alone. The
    // key holds every fact a row shows: its text and its tooltips, at any
    // depth - the state words live only in a tooltip, and the dot's colour
    // follows them, so a change that lands in the tooltip alone (a failed
    // agent that is now idle) must rebuild the row too.
    const key = kids.flat().map((k) => k.textContent + "#" + tips(k) + "#" + dots(k)).join("|");
    if (key !== lastKey) {
      agents.replaceChildren(...kids.flat());
      lastKey = key;
    }
  }

  // tips collects every tooltip in a subtree, nested rows included.
  function tips(k) {
    let out = k.getAttribute ? (k.getAttribute("title") || "") : "";
    for (const c of k.childNodes || []) out += tips(c);
    return out;
  }

  // dots collects the dot colours in a subtree, nested rows included: the dot
  // can change (a finished run turning green) without the text or a tooltip
  // changing, and the row must still rebuild (hcc-gb8a).
  function dots(k) {
    let out = "";
    const cls = typeof k.className === "string" ? k.className : "";
    if (cls.split(" ").includes("dot")) out += cls;
    for (const c of k.childNodes || []) out += dots(c);
    return out;
  }

  // section is a heading and its rows; the heading says how many, and a
  // section that does not fit says what it left out. No section may push the
  // kill switch off the screen.
  function section(title, list, noCount) {
    const out = [h("p", { class: "nav-sec" }, noCount ? title : title + " (" + list.length + ")")];
    // Grouping is one level deep and stays inside its section: a supervised
    // agent is listed under its supervisor and not twice. When the two sit
    // in different sections - one waits for you, one runs - each stands on
    // its own, because the section heading is the more important fact.
    const byName = new Map(list.map((a) => [a.name, a]));
    const grouped = new Set();
    for (const a of list) {
      for (const k of a.agents || []) {
        if (k !== a.name && byName.has(k)) grouped.add(k);
      }
    }
    const row = (a) => {
      const hint = a.approvals > 0 ? a.approvals + (a.approvals === 1 ? " approval" : " approvals")
        : a.waiting > 0 ? "waits for you" : "";
      const watched = (a.agents || []).length > 0 ? " - supervises " + a.agents.join(", ") : "";
      return h("a", {
        class: "nav-item nav-agent", href: "#/agent/" + encodeURIComponent(a.name),
        title: a.name + " - " + agentWords(a) + watched + (hint ? " (" + hint + ")" : ""),
        onclick: () => setOpen(false),
      }, h("span", { class: "dot " + agentDot(a), "aria-hidden": "true" }),
        h("span", { class: "nav-name" }, a.name),
        hint ? h("span", { class: "nav-hint" }, hint) : null);
    };
    const top = list.filter((a) => !grouped.has(a.name));
    for (const a of top.slice(0, MAX_RECENT)) {
      out.push(row(a));
      const kids = (a.agents || []).map((n) => byName.get(n)).filter(Boolean);
      if (kids.length > 0) {
        out.push(h("details", { class: "nav-fold" },
          h("summary", { class: "nav-fold-sum" },
            kids.length + (kids.length === 1 ? " agent under it" : " agents under it")),
          ...kids.map((k) => h("div", { class: "nav-under" }, row(k)))));
      }
    }
    if (top.length > MAX_RECENT) {
      out.push(h("a", { class: "nav-item nav-more", href: "#/agents", onclick: () => setOpen(false) },
        "+" + (top.length - MAX_RECENT) + " more"));
    }
    return out;
  }

  // setBare takes the whole shell away (sign-in, the no-password page:
  // nothing behind them works, and a "Log out" while signed out is a
  // lie) or gives it back.
  function setBare(bare) {
    if (bare) mount.replaceChildren();
    else mount.append(parts);
  }

  return { view, setActiveNav, refreshAgents, setOpen, sidebar, subscribeAgents, agentsNow, setBare, setAccountLabel };
}

// agentWords says an agent's state the way you would say it over someone's
// shoulder. "cannot tell" is a state too: a runner that does not answer is
// not evidence that an agent is idle.
function agentWords(a) {
  if (a.status === "needs_you") return "needs you";
  if (a.status === "unknown") return "cannot tell - a runner did not answer";
  return plainState(a.status === "scheduled" ? "scheduled" : a.status);
}

// agentDot is the colour of that state. A run that ended well earns a green
// dot; an agent that never ran, or a runner that did not answer, stays grey
// (hcc-gb8a). Running and waiting keep their colours.
function agentDot(a) {
  if (a.status === "needs_you") return "y";
  if (a.status === "running") return "g";
  if (a.status === "failed") return "r";
  if (a.status === "idle" && a.jobState === "succeeded") return "g";
  return "n";
}

// byNewest puts the agent with the most recent activity first. A future
// scheduled run is not activity: it does not belong in a "Recent" order.
//
// The comparison is on the instant, never on the text: one runner writes
// "2026-12-02T09:30:00Z" and another writes the same moment as
// "2026-12-02T10:30:00+01:00", and comparing the strings puts the older one
// first because "1" sorts above "0". A time that cannot be read is not a
// moment at all, so it goes last - a real time always beats an unreadable
// one, and an agent that has never run never sits on top of the list.
function byNewest(a, b) {
  const x = instant(a);
  const y = instant(b);
  if (x === null) return y === null ? 0 : 1;
  if (y === null) return -1;
  return y - x;
}

// instant is the number of milliseconds the words describe, or null when
// they describe no moment.
function instant(a) {
  const t = Date.parse(a.lastEvent || a.finished || "");
  return Number.isNaN(t) ? null : t;
}



