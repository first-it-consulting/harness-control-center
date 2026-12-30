// router.js is the whole address-to-page decision, kept out of app.js so
// it can be tested without loading the app (app.js imports every page and
// touches the document at import time). views is the app's page functions
// with their dependencies already bound; the parts of the hash reach them
// as arguments.
import { hashParts } from "./states.js";

// CRUMB names each route in the top bar's breadcrumb.
const CRUMB = {
  home: "Home", agents: "Agents", agent: "Agent", runs: "Runs", runners: "Runners",
  runner: "Runner", harnesses: "Harnesses", models: "Models", network: "Network", credentials: "Secrets & variables",
  tools: "Tools", schedules: "Schedules", dashboard: "Dashboard", activity: "Activity", devices: "Devices",
  settings: "Settings", "signin-settings": "Password & sessions",
  "account-security": "Password & sessions", "account-preferences": "Preferences",
  "mcp-servers": "MCP servers", "mcp-server": "MCP server",
};

// GROUP_OF names the sidebar group a DETAIL route lives in, so the
// breadcrumb of a page that is not itself a sidebar item reads the way the
// sidebar does: group › list › page. A page that is itself a sidebar item
// (Agents, Schedules, Runs, the Setup pages, Dashboard, the account pages)
// wears its own name alone: a group in front of it would name the
// sidebar's header, not a way back - "Agents › Schedules" reads as if the
// schedules hung under the Agents page, and they sit beside it. Home keeps
// its single crumb too: the mockup draws the home page's crumb as the word
// alone, and "#/" - the address the sidebar's Home wears - is home.
const GROUP_OF = {
  agent: "Agents",
  runner: "Setup", "mcp-server": "Setup", harnesses: "Setup",
};

// ALIAS names the old addresses that redirect: their crumb is the crumb of
// where they land, not a flash of the product's name on the way through.
const ALIAS = { jobs: "agents", usage: "dashboard" };

// crumbFor is the breadcrumb for a hash's parts: the page's own name, with
// the sidebar's group in front of it when the route lives in one. The bare
// address is Home alone; an unknown address keeps the product's name.
export function crumbFor(parts) {
  // The old addresses that redirect wear the crumb of where they land.
  if (parts[0] === "settings") {
    parts = hashParts(Object.hasOwn(SETTINGS_HOME, parts[1]) ? SETTINGS_HOME[parts[1]] : "#/runners");
  } else if (parts[0] && Object.hasOwn(ALIAS, parts[0])) {
    parts = [ALIAS[parts[0]]].concat(parts.slice(1));
  }
  // An agent address without a name is the list it redirects to: it wears
  // the list's crumb, not a flash of the word "Agent" on the way through.
  if (parts[0] === "agent" && !parts[1]) parts = ["agents"];
  // One agent's page names the agent, not the word "Agent": the crumb is
  // the way back and the way around, and the name is what a person reads.
  if ((parts[0] === "agent" || parts[0] === "run") && parts[1]) {
    return [{ label: GROUP_OF.agent, href: "#/agents" }, { label: parts[1] }];
  }
  // The editor names what it edits: Agents › New agent, or Agents ›
  // <name> › Edit - the name in the middle is the agent's own page.
  if (parts[0] === "new" || (parts[0] === "harness" && !parts[1])) {
    return [{ label: "Agents" }, { label: "New agent" }];
  }
  if (parts[0] === "harness" && parts[1]) {
    return [{ label: "Agents" }, { label: parts[1], href: "#/agent/" + encodeURIComponent(parts[1]) }, { label: "Edit" }];
  }
  // A run's page - and the old session address that leads to one - names
  // the run, and the crumb walks back through the list of runs it came
  // from: Runs › <id>. The product's name is never a crumb.
  if (parts[0] === "job" || parts[0] === "sessions") {
    if (parts[2]) return [{ label: CRUMB.runs, href: "#/runs" }, { label: parts[2] }];
    return [{ label: CRUMB.runs, href: "#/runs" }];
  }
  // A runner's page names the runner, and the crumb walks back through the
  // list it came from: Setup › Runners › <name>.
  if (parts[0] === "runner" && parts[1]) {
    return [{ label: GROUP_OF.runner }, { label: CRUMB.runners, href: "#/runners" }, { label: parts[1] }];
  }
  // An MCP server's page walks back the same way: Setup › MCP servers ›
  // <name>. The tab is not in the crumb, as on the runner's page.
  if (parts[0] === "mcp-server" && parts[1]) {
    return [{ label: GROUP_OF["mcp-server"] }, { label: CRUMB["mcp-servers"], href: "#/mcp-servers" }, { label: parts[1] }];
  }
  // A harness's page walks back the same way: Setup › Harnesses › <name>.
  // The list wears its group as the mockup draws it (Setup › Harnesses);
  // the detail below walks one step further into the harness's name.
  if (parts[0] === "harnesses" && parts[1]) {
    return [{ label: "Setup" }, { label: CRUMB.harnesses, href: "#/harnesses" }, { label: parts[1] }];
  }
  const group = GROUP_OF[parts[0]];
  // An address nothing answers wears the page's own words: the product's
  // name is never a crumb, on any route.
  const page = CRUMB[parts[0]] || (parts[0] ? "Page not found" : "Home");
  return group ? [{ label: group }, { label: page }] : [{ label: page }];
}

// SETTINGS_HOME is where each old "#/settings/<page>" bookmark goes now that
// the Settings hub is the sidebar's job. A plain object, checked with
// Object.hasOwn, so "#/settings/toString" cannot reach a prototype member.
const SETTINGS_HOME = {
  runners: "#/runners", models: "#/models", network: "#/network",
  credentials: "#/credentials", tools: "#/tools", agents: "#/agents",
  runs: "#/runs", devices: "#/devices", "signin-settings": "#/signin-settings",
};

export function resolveRoute(hash, views) {
  const parts = hashParts(hash);
  const routes = {
    // The old front pages all lead to the one list of agents now. The runs
    // table and the spend view did not lose their value, they just moved
    // out of the way, and Settings reaches both.
    home: () => views.home(),
    jobs: () => views.redirect("#/agents"),
    agents: () => views.agents(),
    runs: () => views.runs(parts[1] || "", parts[2] || ""),
    dashboard: () => views.usage(),
    activity: () => views.activity(),
    usage: () => views.redirect("#/dashboard"),
    // A fourth segment names the tab while a conversation is mounted
    // (#/agent/<name>/<runner>/<id>/<tab>), so a deep link to one run
    // survives a tab switch instead of losing the run to the tab.
    agent: () => views.agent(parts[1], parts[2], parts[3], parts[4]),
    // "#/run/<name>" is the address a person types for an agent's own page
    // by its name. It lands there too, and the page says so in plain words
    // when the library holds no such name; the bare "#/run" goes back to
    // the list, as an address with nothing in it should.
    run: () => (parts[1] ? views.agent(parts[1], parts[2], parts[3], parts[4]) : views.redirect("#/agents")),
    job: () => views.job(parts[1], parts[2]),
    // The Harnesses catalogue: the bare address lists, a name opens one, and
    // a third segment names the tab (#/harnesses/<name>/versions) so a deep
    // link and back and forward reach it.
    harnesses: () => views.harnesses(parts[1], parts[2]),
    harness: () => views.harness(parts[1]),
    new: () => views.harness(""),
    runners: () => views.runners(),
    runner: () => views.runner(parts[1], parts[2]),
    credentials: () => views.credentials(parts[1]),
    models: () => views.models(),
    network: () => views.network(),
    "mcp-servers": () => views.mcpServers(),
    "mcp-server": () => views.mcpServer(parts[1], parts[2]),
    tools: () => views.tools(parts[1]),
    schedules: () => views.schedules(),
    sessions: () => (parts[1] && parts[2] ? views.sessions(parts[1], parts[2]) : views.redirect("#/agents")),
    devices: () => views.devices(parts[1]),
    // The Preferences page: the account pages keep the "account-" prefix
    // the old "#/settings/<page>" bookmarks wore, and the crumb wears the
    // page's own name alone, as the other account pages do.
    "account-preferences": () => views.preferences(),
    // The Settings hub is gone: the sidebar's groups are its successor. An
    // old "#/settings/<page>" bookmark lands on that page now; the bare hub
    // (and anything else under it) lands on the first setup page.
    settings: () => views.redirect(Object.hasOwn(SETTINGS_HOME, parts[1]) ? SETTINGS_HOME[parts[1]] : "#/runners"),
    // Settings > Password & sessions: the password and signing every
    // browser out. The alias the page is also known by lands on the same
    // one.
    "signin-settings": () => views.signinSettings(),
    "account-security": () => views.redirect("#/signin-settings"),
  };
  // Object.hasOwn, so a hash like "#/toString" cannot reach a member of
  // Object.prototype through the table.
  if (parts[0] === "") return views.home();
  if (Object.hasOwn(routes, parts[0])) return routes[parts[0]]();
  return views.notFound();
}
