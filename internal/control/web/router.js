// router.js is the whole address-to-page decision, kept out of app.js so
// it can be tested without loading the app (app.js imports every page and
// touches the document at import time). views is the app's page functions
// with their dependencies already bound; the parts of the hash reach them
// as arguments.
import { hashParts } from "./states.js";

// CRUMB names each route in the top bar's breadcrumb.
const CRUMB = {
  home: "Home", agents: "Agents", agent: "Agent", runs: "Runs", runners: "Runners",
  runner: "Runner", models: "Models", network: "Network", credentials: "Secrets & variables",
  tools: "Tools", schedules: "Schedules", dashboard: "Dashboard", devices: "Devices",
  settings: "Settings", "signin-settings": "Password & sessions",
  "account-security": "Password & sessions",
  "mcp-servers": "MCP servers", "mcp-server": "MCP server",
};

// GROUP_OF names the sidebar group each route lives in, so the breadcrumb
// reads the way the sidebar does: group › page. A route outside the three
// groups (the device page, an unknown address) keeps a single crumb. Home
// keeps its single crumb too: the mockup draws the home page's crumb as the
// word alone, and "#/" - the address the sidebar's Home wears - is home.
const GROUP_OF = {
  agents: "Agents", agent: "Agents", sessions: "Agents",
  job: "Agents", jobs: "Agents", harness: "Agents", harnesses: "Agents",
  new: "Agents", schedules: "Agents", runs: "Agents",
  runners: "Setup", runner: "Setup", models: "Setup", network: "Setup",
  "mcp-servers": "Setup", "mcp-server": "Setup",
  credentials: "Setup", tools: "Setup", settings: "Setup",
  // Devices and Password & sessions belong to the account, not to a
  // sidebar group.
  devices: "Account", "signin-settings": "Account", "account-security": "Account",
  dashboard: "Observability", usage: "Observability",
};

// crumbFor is the breadcrumb for a hash's parts: the page's own name, with
// the sidebar's group in front of it when the route lives in one. The bare
// address is Home alone; an unknown address keeps the product's name.
export function crumbFor(parts) {
  // One agent's page names the agent, not the word "Agent": the crumb is
  // the way back and the way around, and the name is what a person reads.
  if (parts[0] === "agent" && parts[1]) {
    return [{ label: GROUP_OF.agent, href: "#/agents" }, { label: parts[1] }];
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
  const group = GROUP_OF[parts[0]];
  const page = CRUMB[parts[0]] || (parts[0] ? "Harness Control Center" : "Home");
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
    usage: () => views.redirect("#/dashboard"),
    agent: () => views.agent(parts[1], parts[2], parts[3]),
    job: () => views.job(parts[1], parts[2]),
    harnesses: () => views.redirect("#/agents"),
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
    devices: () => views.devices(),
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
