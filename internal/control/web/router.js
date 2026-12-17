// router.js is the whole address-to-page decision, kept out of app.js so
// it can be tested without loading the app (app.js imports every page and
// touches the document at import time). views is the app's page functions
// with their dependencies already bound; the parts of the hash reach them
// as arguments.
import { hashParts } from "./states.js";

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
    tools: () => views.tools(parts[1]),
    schedules: () => views.schedules(),
    sessions: () => (parts[1] && parts[2] ? views.sessions(parts[1], parts[2]) : views.redirect("#/agents")),
    devices: () => views.devices(),
    // The Settings hub is gone: the sidebar's groups are its successor. An
    // old "#/settings/<page>" bookmark lands on that page now; the bare hub
    // (and anything else under it) lands on the first setup page.
    settings: () => views.redirect(Object.hasOwn(SETTINGS_HOME, parts[1]) ? SETTINGS_HOME[parts[1]] : "#/runners"),
    // Settings > Sign-in: the password and signing every browser out.
    "signin-settings": () => views.signinSettings(),
  };
  // Object.hasOwn, so a hash like "#/toString" cannot reach a member of
  // Object.prototype through the table.
  if (parts[0] === "") return views.home();
  if (Object.hasOwn(routes, parts[0])) return routes[parts[0]]();
  return views.notFound();
}
