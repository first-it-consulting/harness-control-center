// The shell: a grouped sidebar, a top bar on every page, and a kill switch
// that is never hidden. Every page renders into the main area.
//
// The sidebar groups the places a person goes (AGENTS / SETUP /
// OBSERVABILITY), folds the agents that matter under "Agents", and ends in
// the account menu. The top bar carries the breadcrumb, the ⌘K search, the
// theme switch and the kill switch - one button that is "Stop all" while
// the fleet accepts jobs and "Resume all" while any runner refuses them.
// On a narrow screen the sidebar folds behind a menu button - and the kill
// switch stays on the bar, outside that menu, because a control you have
// to open a menu to reach is not an emergency control.

import { agentState, plainState } from "./states.js";
import { dot } from "./components.js";
import { icon, logoMark, setIcon } from "./icons.js";
import { initTheme } from "./theme.js";
import { savePrefs, subscribePrefs } from "./prefs.js";

// The sidebar groups, in order. Each item has an icon name (icons.js) and
// the hash it leads to. "Agents" folds out the live agents.
const GROUPS = [
  { name: "Agents", items: [
    { id: "home", label: "Home", href: "#/", ico: "home" },
    { id: "agents", label: "Agents", href: "#/agents", ico: "agents", fold: true },
    { id: "schedules", label: "Schedules", href: "#/schedules", ico: "schedules" },
    { id: "runs", label: "Runs", href: "#/runs", ico: "runs" },
  ] },
  { name: "Setup", items: [
    { id: "runners", label: "Runners", href: "#/runners", ico: "runners" },
    { id: "harnesses", label: "Harnesses", href: "#/harnesses", ico: "harness" },
    { id: "models", label: "Models", href: "#/models", ico: "models" },
    { id: "mcp-servers", label: "MCP servers", href: "#/mcp-servers", ico: "mcp" },
    { id: "network", label: "Network", href: "#/network", ico: "network" },
    { id: "credentials", label: "Secrets & variables", href: "#/credentials", ico: "secrets" },
    { id: "tools", label: "Tools", href: "#/tools", ico: "tools" },
  ] },
  { name: "Observability", items: [
    { id: "dashboard", label: "Dashboard", href: "#/dashboard", ico: "dashboard" },
    { id: "activity", label: "Activity", href: "#/activity", ico: "activity" },
  ] },
];

// The detail pages that light one of the items above while you are inside
// them.
const TABS = { runner: "runners", runners: "runners", models: "models", network: "network",
  "mcp-servers": "mcp-servers", "mcp-server": "mcp-servers",
  credentials: "credentials", tools: "tools", harness: "agents", harnesses: "harnesses", new: "agents", home: "home",
  agent: "agents", agents: "agents", job: "runs", jobs: "agents", runs: "runs", sessions: "runs",
  usage: "dashboard", dashboard: "dashboard", schedules: "schedules", settings: "runners" };
// Devices and Password & sessions have no sidebar row of their own - they
// live under the account - so no route name maps them to a nav item; the
// account itself wears the light for them (setActiveNav below).

// MAX_RECENT is how many of the recently used agents the fold shows after
// the ones that wait or run, which always show.
const MAX_RECENT = 5;

let tipSeq = 0;

// tip explains a control in one sentence for the mouse (title + bubble) and
// for a screen reader (aria-describedby). Marks are not focusable.
export function tip(el, text) {
  if (!el || !text) return el;
  const id = "hcc-tip-" + (++tipSeq);
  const bubble = document.createElement("span");
  bubble.className = "tip";
  bubble.setAttribute("id", id);
  bubble.setAttribute("role", "tooltip");
  bubble.setAttribute("aria-hidden", "true");
  bubble.textContent = text;
  el.classList.add("tip-host");
  el.setAttribute("title", text);
  el.setAttribute("aria-describedby", id);
  el.appendChild(bubble);
  return el;
}

export function mountShell(deps, mount) {
  const { h, api, onKill, onResumeAll } = deps;
  const theme = initTheme();

  const links = [];
  const nav = h("nav", { class: "nav", "aria-label": "Main" });
  const foldBox = h("div", { class: "nav-fold-box" });
  // groupEls keeps each group's header and its items so device mode can hide
  // a whole group without querying the DOM.
  const groupEls = [];
  for (const group of GROUPS) {
    const header = h("p", { class: "nav-group" }, group.name.toUpperCase());
    nav.append(header);
    const items = [];
    for (const item of group.items) {
      const a = h("a", {
        class: "nav-item", href: item.href, "data-nav": item.id,
        onclick: () => setOpen(false),
      }, icon(item.ico, "nav-ico"), h("span", { class: "nav-label" }, item.label));
      if (item.fold) a.append(h("span", { class: "nav-caret", "aria-hidden": "true" }, "▾"));
      links.push(a);
      items.push(a);
      nav.append(a);
      if (item.fold) nav.append(foldBox);
    }
    groupEls.push({ name: group.name.toUpperCase(), header, items });
  }

  const allCount = h("span", { class: "nav-count" });
  // One sentence, one run of text with single spaces, as the mockup writes
  // it: "All agents (23) →". Flex items would put the row's gap between the
  // words, which is not what the sentence is.
  const allAgents = h("a", { class: "nav-item nav-all", href: "#/agents", onclick: () => setOpen(false) },
    h("span", {}, "All agents "), allCount, h("span", {}, " →"));

  // --- the account, at the foot of the sidebar ---
  // The menu is the account's popover, in the LiteLLM shape: who you are at
  // the top, then the pages and the acts under it. Every row is a 16px
  // glyph and its words at a comfortable press height; the header repeats
  // the foot's face - the same avatar, name and role - so the menu opens as
  // the account's own card.
  const menuAvatar = h("span", { class: "avatar", "aria-hidden": "true" }, "Y");
  const menuName = h("span", { class: "account-name" }, "You");
  const menuSub = h("span", { class: "account-sub" }, "Owner");
  const accountHead = h("div", { class: "account-menu-head" },
    menuAvatar, h("span", { class: "account-text" }, menuName, menuSub));
  // The Dark mode row is the top bar's button in another door: one act, and
  // the switch says which is on - on is dark. The moon wears in both
  // themes; paintTheme below keeps the switch in step.
  const themeRow = h("button", {
    class: "account-menu-item account-theme", type: "button", role: "switch",
    "aria-checked": "true", "aria-label": "Dark mode",
    onclick: () => toggleTheme(),
  }, icon("moon", "account-menu-ico"), h("span", {}, "Dark mode"), h("span", { class: "switch", "aria-hidden": "true" }));
  const accountMenu = h("div", { class: "account-menu", hidden: true },
    accountHead, h("div", { class: "account-menu-div" }),
    h("a", { class: "account-menu-item", href: "#/devices",
      onclick: () => setAccountOpen(false) },
      icon("devices", "account-menu-ico"), h("span", {}, "Devices")),
    h("a", { class: "account-menu-item", href: "#/account-preferences",
      onclick: () => setAccountOpen(false) },
      icon("prefs", "account-menu-ico"), h("span", {}, "Preferences")),
    h("a", { class: "account-menu-item", href: "#/signin-settings",
      onclick: () => setAccountOpen(false) },
      icon("lock", "account-menu-ico"), h("span", {}, "Password & sessions")),
    themeRow);
  // Logout ends this browser's session. A paired phone has no password
  // session to end: there the same button removes the device itself
  // (setAccountLabel gives it its own word and sentence).
  const logoutLabel = h("span", { class: "account-menu-label" }, "Log out");
  const logout = deps.onLogout
    ? tip(h("button", { class: "account-menu-item account-logout", type: "button", id: "logout",
        onclick: () => { setAccountOpen(false); deps.onLogout(); } },
        icon("logout", "account-menu-ico"), logoutLabel),
        "End this browser's session. The paired devices stay.")
    : null;
  if (logout) accountMenu.append(h("div", { class: "account-menu-div" }), logout);
  // The foot wears the signed-in face (the mockup's .user): initials, the
  // name, the role under it, and the caret that says the menu opens up.
  const accountAvatar = h("span", { class: "avatar", "aria-hidden": "true" }, "Y");
  const accountName = h("span", { class: "account-name" }, "You");
  const accountSub = h("span", { class: "account-sub" }, "Owner");
  const accountCaret = icon("chevronUp", "account-caret");
  const account = h("button", {
    class: "account", type: "button", "aria-haspopup": "true", "aria-expanded": "false",
    onclick: () => setAccountOpen(accountMenu.hidden),
  }, accountAvatar, h("span", { class: "account-text" }, accountName, accountSub), accountCaret);
  const accountWrap = h("div", { class: "account-wrap" }, account, accountMenu);

  // initials reduces a name to the letters the avatar wears: the first letter
  // of two words ("My Phone" -> MP), the whole word when a one-word name is
  // two letters or fewer ("HW" -> HW), or the first letter alone otherwise
  // ("You" -> Y). A name is never cut mid-word.
  function initials(name) {
    const words = String(name).trim().split(/\s+/).filter(Boolean);
    if (!words.length) return "?";
    if (words.length >= 2) return (words[0].charAt(0) + words[1].charAt(0)).toUpperCase();
    const one = words[0];
    return one.length <= 2 ? one.toUpperCase() : one.charAt(0).toUpperCase();
  }
  // paintAccount wears the name this face is signed in as: a paired device's
  // own name, the owner's name from the Control Center's own setting, or
  // "You" until one is set. The role under it follows the face: a paired
  // device is not the owner, it is a device the owner paired.
  let ownerName = "";
  function paintAccount() {
    const name = deps.deviceName || ownerName || "You";
    const role = deps.deviceName ? "Paired device" : "Owner";
    accountName.textContent = name;
    accountAvatar.textContent = initials(name);
    accountSub.textContent = role;
    menuName.textContent = name;
    menuAvatar.textContent = initials(name);
    menuSub.textContent = role;
  }
  paintAccount();

  // The badge wears the Control Center's own version, read from the API so
  // no build has to remember to update it. It sits under the name: at the
  // sidebar's width the name and a badge do not share one line. A version
  // that does not answer leaves the brand as it was.
  const brandVer = h("span", { class: "brand-ver", hidden: true });
  // The foot's two answers - the owner's name and the version - are read by
  // startFoot(), which the app calls once it is signed in. At mount the
  // session may not be read from its book yet, and a call that goes out
  // anonymous answers 401: the name and the badge would then never arrive
  // on a hard reload, and the login page would log two 401s it cannot use.
  function startFoot() {
    // The owner's name is one setting the Password & sessions page holds;
    // reading it here keeps the foot in step with it without every page
    // asking again. A paired device wears its own name and the listener
    // refuses the read, so it never asks.
    if (!deps.deviceName) {
      api("GET", "/api/account").then((d) => {
        if (d && d.name) {
          ownerName = d.name;
          paintAccount();
        }
      }).catch(() => {});
    }
    api("GET", "/api/version").then((d) => {
      const v = String((d && d.version) || "");
      if (!v) return;
      brandVer.textContent = v === "dev" ? "dev" : (v.charAt(0) === "v" ? v : "v" + v);
      brandVer.hidden = false;
    }).catch(() => {});
  }

  // The brand is the mark, the short name and the version on one line: the
  // full name lives in the page title and the sign-in page, where there is
  // room for it.
  const sidebar = h("aside", { class: "sidebar", id: "sidebar" },
    h("a", { class: "brand", href: "#/", title: "Harness Control Center" },
      logoMark("brand-mark"),
      h("span", { class: "brand-name" }, "hcc"),
      brandVer),
    nav, accountWrap);

  // --- the top bar: breadcrumb, search, theme, and the kill switch ---
  const menu = h("button", {
    class: "nav-menu", type: "button", "aria-expanded": "false", "aria-controls": "sidebar",
    "aria-label": "Open the menu", onclick: () => setOpen(undefined, true),
  }, "Menu");
  const crumb = h("nav", { class: "crumbs", "aria-label": "Breadcrumb" });
  // The name lives in an attribute, not only in the words: on a phone the
  // words are hidden and the button wears only its icon.
  const paletteBtn = h("button", {
    class: "palette", type: "button", "aria-label": "Search or jump to",
    onclick: () => openPalette(),
  }, icon("search"), h("span", {}, "Search or jump to…"), h("kbd", {}, "⌘K"));
  const themeBtn = h("button", {
    class: "theme", type: "button", onclick: () => toggleTheme(),
  });
  // The kill switch lives in the top bar, so it is on screen at every width
  // and never inside the menu.
  // The kill switch reads as a button, not a mystery: icon and words. Only
  // the very narrowest screens drop the words (the CSS hides .stop-label
  // below ~480px); the aria-label and title stay either way.
  // It is ONE control with two faces: red "Stop all" while the fleet
  // accepts jobs, and the primary "Resume all" while any runner refuses
  // them - the way back is where the way out was, never a second button
  // to go looking for.
  const stopIco = icon("stop");
  const stopLabel = h("span", { class: "stop-label" }, "Stop all");
  const stopBar = h("button", {
    class: "danger stop", type: "button", id: "stop-all",
    title: "Kill switch: stop every job on every runner and refuse new ones",
    "aria-label": "Stop all",
    onclick: () => (stopped ? onResumeAll() : onKill()),
  }, stopIco, stopLabel);

  // stopped is the shell's one fact about the fleet: whether any runner
  // refuses new jobs. refreshRunners keeps it in step with the Control
  // Center; paintStop and paintKillBanner wear it.
  let stopped = false;
  function paintStop() {
    stopBar.className = stopped ? "primary stop" : "danger stop";
    setIcon(stopIco, stopped ? "play" : "stop");
    stopLabel.textContent = stopped ? "Resume all" : "Stop all";
    stopBar.setAttribute("aria-label", stopped ? "Resume all" : "Stop all");
    stopBar.setAttribute("title", stopped
      ? "Resume all: every runner accepts jobs again, and the schedules Stop all paused come back"
      : "Kill switch: stop every job on every runner and refuse new ones");
  }

  // The banner is the kill switch's other face: while any runner refuses
  // new jobs, every page says so in words, and the way back is one press
  // away beside the Runners page that explains it.
  const killBanner = h("section", { id: "kill-banner", class: "kill-banner", hidden: true });
  function paintKillBanner(names) {
    if (!names.length) {
      killBanner.hidden = true;
      killBanner.replaceChildren();
      return;
    }
    const n = names.length;
    killBanner.replaceChildren(
      h("p", { class: "kill-banner-line", title: names.join(", ") },
        "Stop all is active: ", n === 1 ? "1 runner refuses" : n + " runners refuse", " new jobs."),
      // One name for the way back, the same on the banner and the bar: the
      // dialog it opens is the same dialog. "Accept jobs again" is the
      // per-runner act's name (the row, the agent's warn box), never this.
      h("div", { class: "actions" },
        h("button", { class: "primary", type: "button", onclick: () => onResumeAll() }, "Resume all…"),
        h("a", { class: "button", href: "#/runners" }, "Runners")));
    killBanner.hidden = false;
  }

  // refreshRunners keeps the shell's two faces in step with the fleet:
  // which runners refuse new jobs. The app runs it on its own beat, and
  // after every act that changes the answer.
  let runnersBusy = false;
  async function refreshRunners() {
    if (runnersBusy) return;
    runnersBusy = true;
    let list = null;
    try { list = await api("GET", "/api/runners"); } catch { list = null; }
    runnersBusy = false;
    if (!Array.isArray(list)) return; // no answer: leave what is painted
    for (const fn of runnerSubs.slice()) fn(list);
    const killed = list.filter((r) => r && r.status && r.status.killed).map((r) => r.name);
    stopped = killed.length > 0;
    paintStop();
    paintKillBanner(killed);
  }

  function paintTheme() {
    const dark = theme.get() === "graphite";
    themeBtn.textContent = "";
    themeBtn.append(icon(dark ? "moon" : "sun"));
    themeBtn.setAttribute("aria-label", dark ? "Switch to the light theme" : "Switch to the dark theme");
    themeBtn.setAttribute("title", dark ? "Switch to the light theme" : "Switch to the dark theme");
    // The menu's Dark mode row wears the same state: the switch is on in
    // the dark theme.
    themeRow.setAttribute("aria-checked", dark ? "true" : "false");
  }
  paintTheme();
  // A preference change from anywhere - the Preferences page's save,
  // another face, the start-up load - keeps the button in step.
  subscribePrefs(paintTheme);

  // The moon button and the menu's Dark mode row are one act: the choice
  // paints at once and is saved, so every face wears it. The toggle always
  // writes an explicit choice - a "system" theme leaves via the Preferences
  // page. A save the server refuses (a phone, an unreachable Control
  // Center) leaves this page painted as asked; the next read wears what
  // the server holds.
  function toggleTheme() {
    const next = theme.get() === "graphite" ? "light" : "dark";
    theme.setPref(next);
    paintTheme();
    savePrefs((p) => ({ ...p, theme: next }), api).catch(() => {});
  }

  const bar = h("header", { class: "bar" }, menu, crumb, paletteBtn, themeBtn, stopBar);

  const notices = h("div", { class: "stack" },
    killBanner,
    h("div", { id: "silent", class: "warn-box", role: "status", hidden: true }),
    h("section", { id: "approvals", "aria-live": "assertive", hidden: true }),
    h("div", { id: "notice", role: "status", "aria-live": "polite", hidden: true }));
  const view = h("main", { class: "page", id: "view", tabindex: "-1" });

  const scrim = h("div", { class: "nav-scrim", "aria-hidden": "true", onclick: () => setOpen(false, true) });
  const parts = h("div", { class: "shell-parts" }, sidebar, scrim,
    h("div", { class: "body" }, bar, notices, view));
  mount.append(parts);
  document.addEventListener("keydown", (e) => {
    // Escape closes the account menu first, one level at a time, and puts
    // the focus back on the button that opened it.
    if (e.key === "Escape" && !accountMenu.hidden) { setAccountOpen(false); account.focus(); return; }
    if (e.key === "Escape" && menuOpen) setOpen(false, true);
    // The palette closes on Escape here as well: a browser build that has
    // been typed in does not always run the dialog's own cancel, and a
    // palette that will not close is a trap. The dialog's close puts the
    // focus back where it was, as a person left it.
    if (e.key === "Escape" && paletteDialog.open) { e.preventDefault(); paletteDialog.close(); }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); openPalette(); }
  });
  // A press anywhere outside the account's own box closes its menu, the
  // way every popover does. The button and the menu are inside the box, so
  // the button's own toggle is never fought by this.
  document.addEventListener("click", (e) => {
    if (!accountMenu.hidden && !accountWrap.contains(e.target)) setAccountOpen(false);
  });

  let menuOpen = false;
  function setOpen(force, fromButton) {
    const was = menuOpen;
    menuOpen = force === undefined ? !menuOpen : force;
    if (menuOpen === was) return;
    sidebar.className = "sidebar" + (menuOpen ? " open" : "");
    menu.setAttribute("aria-expanded", menuOpen ? "true" : "false");
    menu.setAttribute("aria-label", menuOpen ? "Close the menu" : "Open the menu");
    if (menuOpen) links[0].focus();
    else if (fromButton) menu.focus();
  }

  function setAccountOpen(open) {
    accountMenu.hidden = !open;
    account.setAttribute("aria-expanded", open ? "true" : "false");
    // The caret follows the menu: up while it waits, down while it is open.
    setIcon(accountCaret, open ? "chevron" : "chevronUp");
  }

  // --- the ⌘K palette: a small jump-to over the destinations and agents ---
  // The dialog lives in the document from the start: showModal() on a
  // detached dialog opens nothing a person can see, and the palette would
  // be a button that does nothing.
  const paletteDialog = h("dialog", { class: "palette-dialog" });
  mount.append(paletteDialog);
  function openPalette() {
    setAccountOpen(false);
    const input = h("input", { type: "search", placeholder: "Jump to a page or an agent…", "aria-label": "Jump to" });
    const list = h("div", { class: "palette-list" });
    // The palette wears the sidebar's own shape: a head per group, the
    // page's icon beside its words, the agent's dot beside its name. Every
    // agent is findable - the list scrolls inside its frame instead of
    // capping itself - and Devices and Password & sessions are pages like
    // the others, under the account head where the sidebar keeps them too.
    const groups = () => [
      { head: "Pages", items: GROUPS.flatMap((g) => g.items).map((i) => ({ label: i.label, href: i.href, ico: i.ico })) },
      // The agents in the order the sidebar's fold shows them, so the two
      // lists never disagree about who comes first.
      { head: "Agents", items: agentsInSidebarOrder((last && last.agents) || []).map((a) => ({ label: a.name, href: "#/agent/" + encodeURIComponent(a.name), dot: agentDot(a) })) },
      { head: "Account", items: [
        { label: "Devices", href: "#/devices", ico: "devices" },
        { label: "Preferences", href: "#/account-preferences", ico: "prefs" },
        { label: "Password & sessions", href: "#/signin-settings", ico: "lock" },
      ] },
    ];
    // The list answers to the keyboard too: the arrows walk the hits and
    // Enter follows the one under the mark, so a person who lives on ⌘K
    // never has to reach for the mouse.
    let sel = 0;
    function paintSel() {
      const rs = [...list.querySelectorAll(".palette-row")];
      rs.forEach((r, i) => {
        if (i === sel) r.classList.add("sel"); else r.classList.remove("sel");
      });
      if (rs[sel] && rs[sel].scrollIntoView) rs[sel].scrollIntoView({ block: "nearest" });
    }
    const render = () => {
      const q = input.value.trim().toLowerCase();
      const kids = [];
      let total = 0;
      for (const g of groups()) {
        const rows = g.items.filter((e) => e.label.toLowerCase().includes(q));
        if (!rows.length) continue;
        total += rows.length;
        kids.push(h("div", { class: "palette-head" }, g.head));
        for (const e of rows) {
          kids.push(h("a", {
            class: "palette-row", href: e.href, onclick: () => paletteDialog.close(),
          }, e.ico ? icon(e.ico, "palette-ico") : null,
            e.dot ? dot(h, e.dot) : null, h("span", {}, e.label)));
        }
      }
      if (total === 0) kids.push(h("p", { class: "muted" }, "Nothing matches."));
      list.replaceChildren(...kids);
      sel = 0;
      paintSel();
    };
    input.addEventListener("input", render);
    input.addEventListener("keydown", (e) => {
      const rs = [...list.querySelectorAll(".palette-row")];
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (!rs.length) return;
        sel = (sel + (e.key === "ArrowDown" ? 1 : rs.length - 1)) % rs.length;
        paintSel();
      } else if (e.key === "Enter") {
        e.preventDefault();
        if (rs[sel]) rs[sel].click();
      }
    });
    render();
    paletteDialog.replaceChildren(h("div", { class: "palette-box" }, input, list,
      h("div", { class: "palette-foot" }, "↑↓ to move · Enter to open · Esc to close")));
    if (typeof paletteDialog.showModal === "function" && !paletteDialog.open) paletteDialog.showModal();
    input.focus();
  }

  // --- the agents fold: what waits for you, then what runs, then the rest ---
  let last = null;
  let lastKey = "";
  let busy = false;
  // A poke (a run submitted, a turn ended) that arrives while a fetch is in
  // flight is not dropped: the pass in flight may have started before the
  // fact the poke carries, so one more pass runs after it. Without this the
  // poke after "Run now" could be the one that gets swallowed, and the row
  // would wear "idle" until the next beat. The shell's own beat is not a
  // poke: its overlapping ticks stay dropped, or a slow runner would be
  // asked twice in a row forever.
  let again = false;
  // The agent whose page is open: on that page the mockup lights the
  // agent's own sub-row, not the "Agents" parent above it.
  let activeAgent = null;
  const subs = [];
  function subscribeAgents(fn) {
    subs.push(fn);
    return () => { const i = subs.indexOf(fn); if (i >= 0) subs.splice(i, 1); };
  }
  function agentsNow() { return last; }

  // The fleet answer rides the same beat, for pages that show runners of
  // their own (Home's RUNNERS card): the shell already asks, so a page
  // never fans the same work out a second time.
  const runnerSubs = [];
  function subscribeRunners(fn) {
    runnerSubs.push(fn);
    return () => { const i = runnerSubs.indexOf(fn); if (i >= 0) runnerSubs.splice(i, 1); };
  }

  async function refreshAgents(poke) {
    if (busy) { if (poke) again = true; return; }
    busy = true;
    let d = null;
    try { d = await api("GET", "/api/agents"); last = d; } catch (err) {
      // A missed answer empties nothing: the list stands until the next one.
      // The line over the page says that the Control Center is silent.
      if (last && !(err && err.status)) {
        busy = false;
        if (again) { again = false; refreshAgents(); }
        return;
      }
      last = null;
      allCount.textContent = "";
      // The fold lists agents and nothing else: when it cannot answer, it
      // says so about the agent library, never about the runners.
      const why = err && err.status === 401 ? "Not signed in, so nothing to show yet."
        : "The Control Center could not read its agent library.";
      foldBox.replaceChildren(h("p", { class: "nav-note" }, why));
      busy = false;
      if (again) { again = false; refreshAgents(); }
      return;
    }
    busy = false;
    for (const fn of subs) fn(d);
    renderFold((d && d.agents) || [], (d && d.errors) || {});
    if (again) { again = false; refreshAgents(); }
  }

  // renderFold paints the sub-list from the last answer: what waits, what
  // runs, then the most recently used - indented with a guide line and no
  // group labels (the mockup). What waits or runs always shows; of the rest
  // only the MAX_RECENT most recent do, and "All agents (N)" says the rest.
  // It also runs when the open page changes, so the lit row follows.
  function renderFold(list, errors) {
    allCount.textContent = " (" + list.length + ")";
    const { needs, running, rest } = sidebarOrder(list);
    const shown = needs.concat(running, rest.slice(0, MAX_RECENT));
    // The agent whose page is open wears its own row even when the fold
    // would leave it out: the Tools page's agent table, the search palette
    // and a deep link all open agents the five recent rows do not hold.
    // The pin sits above "All agents (N)" and wears the light, so the
    // sidebar always says where you are. When the library cannot name the
    // open agent at all, no row can wear the light, and the "Agents"
    // parent takes it instead.
    let pinned = null;
    if (activeAgent && !shown.some((a) => a.name === activeAgent)) {
      pinned = list.find((a) => a && a.name === activeAgent) || null;
    }
    const rows = shown.concat(pinned ? [pinned] : []).map(row);
    if (activeAgent) {
      const parent = links.find((a) => a.getAttribute("data-nav") === "agents");
      if (parent) parent.classList.toggle("active", !pinned && !rows.some((r) => r.classList.contains("active")));
    }
    // One runner out of five answering is not a reason to show nothing, and
    // it is not a fact worth hiding either. The line stays short - the full
    // sentence is the tooltip - because the sidebar has to stay scannable.
    const dead = Object.keys(errors);
    const note = dead.length ? h("p", {
      class: "nav-note",
      title: dead.join(", ") + (dead.length === 1 ? " does not answer" : " do not answer") +
        ", so the agents meant for it cannot be checked right now.",
    }, dead.join(", ") + " offline") : null;
    if (rows.length === 0 && !note) {
      foldBox.replaceChildren(h("p", { class: "nav-note" }, "No agents yet"));
      lastKey = "";
      return;
    }
    // The key is judged before anything is built. The shared "All agents"
    // link rides inside the fold's sub-list, and building a sub-list moves
    // the link into it: a pass that turns out to be a no-op would strand
    // the link in a sub-list nobody wears, and the fold would lose it
    // until the next change - the link that showed for a few seconds after
    // a click and then vanished. The link's own visibility is part of the
    // key too: the sixth agent left out of the fold changes nothing else
    // about the rows, and the link has to appear with it.
    const link = rest.length > MAX_RECENT;
    const parts = rows.map((r) => r.textContent + "#" + tips(r) + "#" + dots(r));
    if (note) parts.push(note.textContent + "#" + tips(note) + "#" + dots(note));
    const key = (activeAgent || "") + "|" + (link ? "all" : "-") + "|" + parts.join("|");
    if (key === lastKey) return;
    // The link shows only when agents are left out of the fold: when every
    // agent fits, "All agents (N)" would lead nowhere new.
    const sub = rows.length === 0 ? null
      : h("div", { class: "nav-sub" }, ...rows, link ? allAgents : null);
    const kids = [sub, note].filter(Boolean);
    foldBox.replaceChildren(...kids);
    lastKey = key;
  }

  function tips(k) {
    let out = k.getAttribute ? (k.getAttribute("title") || "") : "";
    for (const c of k.childNodes || []) out += tips(c);
    return out;
  }
  function dots(k) {
    let out = "";
    const cls = typeof k.className === "string" ? k.className : "";
    if (cls.split(" ").includes("dot")) out += cls;
    for (const c of k.childNodes || []) out += dots(c);
    return out;
  }

  function row(a) {
    // The mockup's count: a small round yellow badge with the number, at the
    // row's right. The words behind it say what the number means. Beside it
    // at the row's end, the word for what the agent is doing NOW: "idle",
    // "running" or "scheduled". The word never sits beside the name, which
    // would squeeze it.
    //
    // The word says the present and the dot's colour says the state: a
    // green dot that only means "finished" once read as "running", so
    // running and scheduled wear their word; an agent whose last run failed
    // and that runs nothing now wears a red dot with the word "idle",
    // because the word must not claim a failure is still happening - the
    // list's Last run pill carries the result. A waiting agent wears NO
    // word: its dot is already yellow and its badge already says the number,
    // so a word would only crowd the name - the badge's own title keeps the
    // whole phrase ("waits for you", "N open sessions waiting"). An unknown
    // state wears nothing rather than a wrong one.
    const st = agentState(a);
    const NOW = { idle: "idle", running: "running", scheduled: "scheduled", failed: "idle" };
    const stateWord = NOW[st]
      ? h("span", { class: "muted nav-state" }, NOW[st])
      : null;
    // The badge is the number of things waiting for a person: approvals
    // first - they are the sharper ask - then the open sessions that wait.
    // A waiting agent wears its count even for one, as the mockup's row
    // does ("Job offers 1"): a yellow dot on its own says nothing to a
    // person who does not know what the dot means.
    const count = a.approvals > 0 ? String(a.approvals)
      : a.waiting > 0 ? String(a.waiting) : null;
    const words = a.approvals > 0
      ? a.approvals + (a.approvals === 1 ? " approval" : " approvals") + " waiting"
      : a.waiting > 1 ? a.waiting + " open sessions waiting"
      : a.waiting === 1 ? "waits for you" : "";
    // The muted count beside the name only when the badge already wears
    // the approvals: then the waiting sessions need a word of their own.
    // When the badge wears the waiting count itself, a second "(N)" would
    // only repeat it.
    const many = a.approvals > 0 && a.waiting > 1
      ? h("span", { class: "muted", title: a.waiting + " open sessions" }, " (" + a.waiting + ")")
      : null;
    return h("a", {
      class: "nav-item nav-agent" + (a.name === activeAgent ? " active" : ""),
      href: "#/agent/" + encodeURIComponent(a.name),
      title: a.name + " — " + agentWords(a), onclick: () => setOpen(false),
    }, h("span", { class: "dot " + agentDot(a), "aria-hidden": "true" }),
      h("span", { class: "nav-name" }, a.name, many),
      count ? h("span", { class: "nav-badge", title: words, "aria-label": words }, count) : null,
      stateWord);
  }

  function setBare(bare) {
    if (bare) mount.replaceChildren();
    else mount.append(parts);
  }

  // setBreadcrumb replaces the top bar's trail; crumbs is an array of
  // {label, href?} with the last one the current page. A piece that is not
  // last and carries a href is a link; the last piece is marked as here.
  function setBreadcrumb(crumbs) {
    const list = crumbs || [];
    crumb.replaceChildren(...list.flatMap((c, i) => {
      const last = i === list.length - 1;
      const piece = !last && c.href
        ? h("a", { href: c.href }, c.label)
        : h("span", last ? { class: "crumb-here" } : {}, c.label);
      return i === 0 ? [piece] : [h("span", { class: "crumb-sep" }, "›"), piece];
    }));
  }

  // setDeviceMode trims the sidebar to what a paired device may use: the
  // SETUP and OBSERVABILITY groups are hidden, the agents fold stays.
  function setDeviceMode(on) {
    for (const g of groupEls) {
      const hide = on && (g.name === "SETUP" || g.name === "OBSERVABILITY");
      g.header.hidden = hide;
      for (const it of g.items) it.hidden = hide;
    }
    foldBox.hidden = false;
  }

  // setAccountLabel gives the button the phone face's word: a paired device
  // removes itself, it does not log out of a session the shell never had.
  // The words live in the row's own span, beside the glyph, so the label is
  // found by reference and not by position. The tip bubble holds the words
  // again, so its text is swapped rather than a second bubble stacked on it.
  const setAccountLabel = (phone) => {
    if (!logout) return;
    const label = phone ? "Remove this device" : "Log out";
    const why = phone
      ? "Unpair this device: it will have to pair again."
      : "End this browser's session. The paired devices stay.";
    if (logoutLabel) logoutLabel.textContent = label;
    else logout.textContent = label;
    logout.setAttribute("title", why);
    const bubble = Array.from(logout.childNodes).find((c) => c.className === "tip");
    if (bubble) bubble.textContent = why;
    // The foot's name follows the face too: a device's own name, "You" on a
    // browser.
    paintAccount();
  };

  return { view, setActiveNav, refreshAgents, refreshRunners, setOpen, sidebar, subscribeAgents, subscribeRunners,
    agentsNow, setBare, setAccountLabel, setBreadcrumb, setDeviceMode, startFoot };

  // setActiveNav lights the sidebar's row for a page. On one agent's page
  // the agent's own sub-row is lit and the "Agents" parent stays plain, as
  // the mockup has it: the agent is passed as the second argument.
  function setActiveNav(route, agent) {
    activeAgent = agent || null;
    const tab = TABS[route] || route || "home";
    for (const a of links) {
      const on = a.getAttribute("data-nav") === tab && !(activeAgent && tab === "agents");
      a.className = "nav-item" + (on ? " active" : "");
    }
    if (route === "devices" || route === "signin-settings" || route === "account-preferences") account.classList.add("active");
    else account.classList.remove("active");
    if (last) renderFold((last && last.agents) || [], (last && last.errors) || {});
  }
}

// The order the sidebar's fold shows agents in: what waits for a person
// first, then what runs, then the rest newest first. Both the fold and the
// palette ask for this, so the two lists never disagree about who comes
// first; the fold caps the rest at MAX_RECENT, the palette lists them all.
function sidebarOrder(list) {
  const needs = list.filter((a) => a.status === "needs_you");
  const running = list.filter((a) => a.status === "running");
  const rest = list.filter((a) => a.status !== "needs_you" && a.status !== "running").sort(byNewest);
  return { needs, running, rest };
}

function agentsInSidebarOrder(list) {
  const { needs, running, rest } = sidebarOrder(list || []);
  return needs.concat(running, rest);
}

function agentWords(a) {
  const st = agentState(a);
  if (st === "needs_you") return "needs you";
  if (st === "unknown") return "cannot tell — a runner did not answer";
  if (st === "failed") return plainState(a.jobState || "failed");
  if (st === "scheduled") return "scheduled";
  if (st === "running") return "running";
  return "idle";
}

function agentDot(a) {
  // The dot is the agent's state, from the one function the list's pill
  // asks too: green runs, yellow waits for a person, red ended badly with
  // nothing running, grey is idle. A run that finished is grey - the old
  // green for a good run read as "running" to everyone it met.
  switch (agentState(a)) {
    case "needs_you": return "y";
    case "running": return "g";
    case "failed": return "r";
    default: return "n";
  }
}

function byNewest(a, b) {
  const x = instant(a);
  const y = instant(b);
  if (x === null) return y === null ? 0 : 1;
  if (y === null) return -1;
  return y - x;
}

function instant(a) {
  const t = Date.parse(a.lastEvent || a.finished || "");
  return Number.isNaN(t) ? null : t;
}