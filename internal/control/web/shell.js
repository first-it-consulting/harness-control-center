// The shell: a sidebar that is always there, a main area, and a kill switch
// that is never hidden. Every page renders into the main area.
//
// The sidebar holds the four places a person goes (a new agent, search,
// schedules, settings), the agents that matter right now, and Stop
// everything at the bottom. On a narrow screen the sidebar folds behind a
// menu button - and the kill switch stays outside that menu, because a
// control you have to open a menu to reach is not an emergency control.

const NAV = [
  ["new", "New agent", "#/new", "Start an agent from a sentence."],
  ["jobs", "Search", "#/jobs", "Find a run by state, and read what it did."],
  ["schedules", "Schedules", "#/schedules", "Agents that run on a clock."],
  ["settings", "Settings", "#/settings", "Runners, models, network, secrets, harness files."],
];

// The detail pages that belong to one of those items, so the right one is
// lit while you are inside it.
// Runners, models, network and secrets all live under Settings now, so a
// page about one of them lights Settings.
const TABS = { runner: "settings", runners: "settings", models: "settings", network: "settings",
  credentials: "settings", harness: "settings", harnesses: "settings", new: "new", job: "jobs",
  jobs: "jobs", schedules: "schedules", settings: "settings" };

// MAX_RECENT is what fits under the four items without pushing "All
// agents" off a laptop screen.
const MAX_RECENT = 8;

// mountShell builds the layout into `mount` and returns the handles app.js
// needs: the element pages render into, the way to light the current item,
// and the way to refresh the agents area.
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
  const allAgents = h("a", { class: "nav-item nav-all", href: "#/jobs", title: "Every agent and every run.", onclick: () => setOpen(false) },
    h("span", {}, "All agents"), allCount);

  const kill = h("button", {
    class: "danger nav-stop", type: "button", id: "stop-all",
    title: "Kill switch: stop every job on every runner and refuse new ones",
    onclick: () => onKill(),
  }, "Stop everything");

  const sidebar = h("aside", { class: "sidebar", id: "sidebar" },
    h("a", { class: "brand", href: "#/dashboard", title: "The Control Center's front page" },
      h("img", { src: "icon.svg", alt: "", width: "22", height: "22" }),
      h("span", {}, "Harness Control")),
    nav, agents, allAgents, kill);

  // The narrow-screen header: a menu button, and the kill switch again,
  // outside the menu. Only one of the two is ever on screen, by CSS.
  const menu = h("button", {
    class: "nav-menu", type: "button", "aria-expanded": "false", "aria-controls": "sidebar",
    "aria-label": "Open the menu", onclick: () => setOpen(undefined, true),
  }, "Menu");
  const bar = h("header", { class: "bar" }, menu,
    h("button", {
      class: "danger bar-stop", type: "button", id: "stop-all-compact",
      title: "Kill switch: stop every job on every runner and refuse new ones",
      onclick: () => onKill(),
    }, "Stop"));

  const notices = h("div", { class: "stack" },
    h("section", { id: "approvals", "aria-live": "assertive", hidden: true }),
    h("div", { id: "notice", role: "status", "aria-live": "polite", hidden: true }));
  const view = h("main", { class: "page", id: "view", tabindex: "-1" });

  mount.replaceChildren(sidebar, h("div", { class: "body" }, bar, notices, view));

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

  function setActiveNav(route) {
    const tab = TABS[route] || route || "dashboard";
    for (const a of links) a.className = "nav-item" + (a.getAttribute("data-nav") === tab ? " active" : "");
  }

  // The agents that matter now: the newest run of each, by name, at most
  // eight, and how many there are altogether.
  async function refreshAgents() {
    let jobs = [];
    try {
      const d = await api("GET", "/api/jobs");
      jobs = (d && d.jobs) || [];
    } catch {
      // An unreachable runner is a plain sentence, not a wall of errors:
      // the page you asked for is still there behind this.
      allCount.textContent = "";   // a number from before the outage is not a fact now
      agents.replaceChildren(h("p", { class: "nav-note" }, "No runner is reachable, so nothing to show yet."));
      return;
    }
    const newest = new Map();
    for (const j of jobs) if (!newest.has(j.harness)) newest.set(j.harness, j);
    allCount.textContent = String(newest.size);   // agents, not runs
    const rows = [...newest.values()].sort(byNewest).slice(0, MAX_RECENT);
    if (rows.length === 0) {
      agents.replaceChildren(h("p", { class: "nav-note" }, "No agents yet. Start one with New agent."));
      return;
    }
    agents.replaceChildren(h("p", { class: "nav-sec" }, "Recent"),
      ...rows.map((j) => h("a", {
        class: "nav-item nav-agent", href: `#/job/${encodeURIComponent(j.runner)}/${encodeURIComponent(j.id)}`,
        title: `${j.harness} - ${j.state}${j.finished ? " (" + fmtTime(j.finished) + ")" : ""}`,
        onclick: () => setOpen(false),
      }, h("span", { class: "dot " + dot(j.state) }), h("span", { class: "nav-name" }, j.harness))));
  }

  return { view, setActiveNav, refreshAgents, setOpen, sidebar };
}

// byNewest puts the run with the most recent activity first.
function byNewest(a, b) {
  return String(b.lastEvent || b.finished || b.started || "").localeCompare(
    String(a.lastEvent || a.finished || a.started || ""));
}

// dot is the colour of a run's state: green while it works, yellow when it
// waits for a person, red when it failed, grey once it is over.
function dot(state) {
  if (["queued", "provisioning", "running"].includes(state)) return "g";
  if (["waiting", "awaiting_approval"].includes(state)) return "y";
  if (["failed", "timed_out", "over_budget"].includes(state)) return "r";
  return "n";
}
