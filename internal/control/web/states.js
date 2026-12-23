// states.js - what a run's state means in the words a person uses.
//
// The runner's state names are for logs and for the API. On screen, "waiting"
// is "waits for you" and "succeeded" is "finished": the same fact, said so
// that it can be read once without a glossary.

// TERMINAL are the states a run cannot leave.
export const TERMINAL = new Set(["succeeded", "failed", "timed_out", "cancelled", "over_budget"]);

// PLAIN says a state the way you would say it to someone over your shoulder.
const PLAIN = {
  queued: "queued",
  provisioning: "starting up",
  running: "running",
  waiting: "waits for you",
  awaiting_approval: "waits for you",
  succeeded: "finished",
  failed: "failed",
  timed_out: "ran out of time",
  over_budget: "ran out of budget",
  cancelled: "stopped",
  // not_run is not a run's state: it is what an agent that has never run is
  // called on screen, so the agent's side card says "not run yet" in a
  // neutral pill instead of "unknown" when there is no run to describe.
  not_run: "not run yet",
};

// plainState says a state the way you would say it to someone over your
// shoulder. limit is the kind of limit the run hit, as the job carries it
// ("turns" or "budget"); it only refines over_budget, and a job from a
// runner that carries none keeps the word it has always had. The kind is
// read off the job, never parsed out of the reason.
export function plainState(state, limit) {
  if (state === "over_budget" && limit === "turns") return "reached its turn limit";
  return PLAIN[state] || state;
}

// jobDot is the dot a run's state wears: the colour the runs list's pill
// and the agent page's pill wear for the same state, so a state looks the
// same wherever it is read. Green is running and finished, yellow waits
// for a person, red ended badly, grey is everything else.
export function jobDot(state) {
  if (state === "waiting" || state === "needs_you" || state === "awaiting_approval") return "y";
  if (state === "succeeded" || state === "running" || state === "provisioning" || state === "starting") return "g";
  if (state === "failed" || state === "timed_out" || state === "over_budget") return "r";
  return "n";
}

// AGENT_STATE says what an agent is right now, in the six states an agent
// can be in: it waits for a person, it runs, its last run ended badly, it
// is scheduled, nobody can tell, or it is idle. One function for every
// surface that paints an agent - the sidebar's dot and word, the list's
// Last run pill - so the two can never disagree: green is running and
// nothing else, and a run that finished is not a run that is running.
//
// The status is the backend's own verdict (it already weighs waiting
// sessions, approvals and live runs); the jobState fills in what the
// status does not say - a cancelled last run reads as failed, exactly as
// the list's pill has always read it.
export function agentState(a) {
  if (a.status === "needs_you" || a.status === "waiting" || a.status === "awaiting_approval") return "needs_you";
  if (a.status === "running") return "running";
  const s = a.jobState || "";
  if (s === "waiting" || s === "awaiting_approval") return "needs_you";
  if (s === "running" || s === "queued" || s === "provisioning" || s === "starting") return "running";
  if (a.status === "failed" || s === "failed" || s === "timed_out" || s === "over_budget" || s === "cancelled") return "failed";
  if (a.status === "scheduled") return "scheduled";
  if (a.status === "unknown") return "unknown";
  return "idle";
}

// WHY says what a word on screen means, in one sentence. It is for the
// tooltip a person reaches for when a coloured dot or a short word is not
// enough - and for the description a screen reader reads out. Keyed by what
// the badge means, never by the colour class it is painted with: the same
// colour is borrowed for a run, a runner and a schedule, and "ready" on a
// runner is not "finished" on a run.
//
// A list of pairs rather than an object, because an object that says one
// word twice keeps the last sentence quietly, and a run that was queued once
// got a runner's sentence that way.
const PAIRS = [
  ["queued", "Waiting for a free slot on its runner."],
  ["provisioning", "Its sandbox is being built now."],
  ["running", "The agent is working."],
  ["waiting", "It asked you something and is paused until you answer."],
  ["awaiting_approval", "It wants to do something you said to ask about first."],
  ["succeeded", "It finished and its artifacts were kept."],
  ["failed", "It ended badly. Its page says what went wrong."],
  ["timed_out", "It reached the time its agent allows for one run."],
  ["over_budget", "It reached the money or tokens its agent allows."],
  ["cancelled", "Someone stopped it."],
  ["needs_you", "It is waiting for you: a question, or an action to approve."],
  ["scheduled", "It is not running; it starts on its own at the time its schedule says."],
  ["off", "Its model's connection is switched off, so its next run will fail at the model. Switch it on at the Models page, or edit the agent to use another one."],
  ["idle", "It is not running and nothing waits for you."],
  ["unknown", "No runner that could run it answered, so nobody can say what it is doing."],
  ["safe", "It can do nothing beyond talking to its model."],
  ["low", "It can reach a few named hosts, act with your credentials, run unattended or start helpers - and nothing more."],
  ["medium", "It can roam under a wildcard or reach your private network: worth reading before you start."],
  ["high", "It can read secrets, roam the internet with your credentials, or decide approvals for other agents."],
  ["ready", "It answers, and it can take work."],
  ["unreachable", "It did not answer, so nothing can be asked of it right now."],
  ["installing", "Its VM images are being put in place."],
  ["killed", "Everything on it was stopped by the kill switch."],
  ["checking", "Its state is being asked for now."],
  ["update-available", "A newer version is waiting to be put on the runner."],
  ["runner-current", "That runner holds the newest copy."],
  ["runner-older", "That runner still holds an older copy; copy it again to bring it up to date."],
  ["active", "It runs again on its own, without anyone asking."],
  ["paused", "It will not start again until you resume it."],
  ["finished", "Its runs are over; it will not start again."],
  ["invalid", "This file cannot be read as an agent; opening it says what is wrong."],
  ["private-network", "Its hosts include a private network, where an agent can reach machines inside your own."],
  ["unencrypted", "The address is plain http, so what your agent sends can be read on the way."],
  ["encrypted", "The address is https, so what your agent sends is encrypted on the way."],
];

const WHY = new Map(PAIRS);

// why is the sentence behind a badge. limit refines over_budget the way
// plainState does, so a pill that says "reached its turn limit" cannot wear
// a tooltip about money and tokens.
export function why(token, limit) {
  if (token === "over_budget" && limit === "turns") {
    return "It reached the number of agent turns its harness allows.";
  }
  return WHY.get(token) || "";
}

// whyKeys is for the test that nothing in the list was said twice.
export function whyKeys() {
  return PAIRS.map(([k]) => k);
}

// hashParts turns the address in the bar into the parts a route is chosen
// from: "#/agent/r1/job%201" is the page for agent "r1", job "1" - the
// escapes are the author's, so they are undone. A broken escape is not a
// reason to lose the page: decodeURIComponent throws, and a throw inside the
// router leaves a blank screen where a name was only mistyped, so that part
// keeps the text as written and the router answers it as an unknown page.
export function hashParts(hash) {
  return String(hash || "").replace(/^#\/?/, "").split("/").map(decodePart);
}

function decodePart(part) {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

// FIELD_LABELS turns a spec path into the label the form shows for it, so a
// validation error reads "Sandbox image: ..." instead of "spec.sandbox.image:
// ...". Built from the labels harness-form.js actually shows; a path that is
// not here stays raw. The backend strings are left alone: the CLI and
// "hcc explain" print them, and they are what a bug report quotes.
const FIELD_LABELS = [
  ["metadata.name", "Name"],
  ["metadata.description", "Description"],
  ["spec.target", "Runs on"],
  ["spec.sandbox.image", "Sandbox image"],
  ["spec.sandbox.base", "Base"],
  ["spec.prompt", "What should the agent do?"],
  ["spec.model", "Model"],
  ["spec.permissions.tools.install", "Tools"],
  ["spec.trigger", "When it runs"],
  ["spec.sandbox.timeout", "Longest run time"],
  ["spec.sandbox.cpus", "CPUs"],
  ["spec.sandbox.memoryMiB", "Memory"],
  ["spec.sandbox.diskMiB", "Artifacts it can hand back (MiB)"],
  ["spec.budget.maxCostUSD", "Most money (USD)"],
  ["spec.budget.maxTokens", "Most tokens"],
  ["spec.permissions.subagents.max", "Helper agents it may start"],
  ["spec.supervisor", "Supervised by"],
];

// fieldLabel is the label for path, or null: an exact key, else the longest
// dotted prefix (so spec.model.cpus is "Model").
function fieldLabel(path) {
  let best = null;
  for (const [key, label] of FIELD_LABELS) {
    if (path === key) return label;
    if (path.startsWith(key + ".") && (best === null || key.length > best[0].length)) best = [key, label];
  }
  return best === null ? null : best[1];
}

// labelProblem turns "spec.x.y: message" into "Label: message" when the form
// has a label for x.y; anything else is returned as it is.
function labelProblem(line) {
  const i = line.indexOf(": ");
  if (i <= 0) return line;
  const label = fieldLabel(line.slice(0, i));
  return label === null ? line : label + ": " + line.slice(i + 2);
}

// problemItems turns the reasons a harness file is not valid into list items:
// the sentence a person acts on first, and under it, quietly, what the YAML
// library said - which is what they paste into a bug report, not what they fix.
export function problemItems(h, errors) {
  return (errors || []).map((e) => {
    const lines = String(e).split("\n");
    const rest = lines.slice(1).map((l) => l.trim()).filter(Boolean);
    return h("li", {}, labelProblem(lines[0].trim()), ...rest.map((l) => h("div", { class: "muted" }, l)));
  });
}

// fitsRunner says whether an agent with target may run on the runner r (GET
// /api/runners' entry): a pin ("local:<name>") means that one runner, a plain
// target every runner of its kind. A runner that does not answer fits none.
export function fitsRunner(target, r) {
  if (!r || !r.status) return false;
  if (String(target || "").startsWith("local:")) return r.status.target === "local" && r.name === target.slice("local:".length);
  return r.status.target === target;
}
