// slots.js is the slot story a full runner tells. A runner counts a session
// that waits for a person as running - its VM stays up until the session
// ends - so a queue behind it can look like a machine at work when it is
// really two questions waiting on you. These are the counts and the words
// of that story: which runs hold a slot, which of them are open sessions,
// why a queued run is queued, and how many slots a new run would take.
// Pure reads of the jobs list and a runner's own status; no DOM here.

// OPEN are the states a run is in while it waits for a person: a question
// asked (waiting) or an action held (awaiting_approval). The conversation
// is open in both, and either can be ended from wherever the run is shown.
export const OPEN = new Set(["waiting", "awaiting_approval"]);

// HOLDING are the states that occupy a slot: the run is up, whether it is
// starting, working, or waiting for a person. The runner's own running
// count is exactly these, so the list can say who holds a slot without
// asking the runner again.
export const HOLDING = new Set(["provisioning", "running", "waiting", "awaiting_approval"]);

export const isOpenSession = (j) => Boolean(j) && OPEN.has(j.state);

// startedAt is the sort key for a run: the moment as a number, so runs
// sort as times and not as sentences.
export function startedAt(j) {
  const t = Date.parse(j.started || j.created);
  return Number.isNaN(t) ? 0 : t;
}

// openSessions are the runs waiting for a person, newest first, or only
// the ones of one agent when a name is given.
export function openSessions(jobs, harness) {
  return (jobs || [])
    .filter((j) => isOpenSession(j) && (!harness || j.harness === harness))
    .sort((a, b) => startedAt(b) - startedAt(a));
}

// holders are the runs that occupy a slot on one runner.
export function holders(jobs, runner) {
  return (jobs || []).filter((j) => j.runner === runner && HOLDING.has(j.state));
}

// queuedReason says why a queued run is queued: the runner it waits for is
// full, and who holds its slots. The runner reports no reason of its own,
// so the jobs list and the runner's own limits are read here; a runner
// whose limits are not known leaves the reason unsaid rather than guessed.
export function queuedReason(j, jobs, status) {
  if (!j || j.state !== "queued") return "";
  if (!status || !status.maxConcurrent) return "";
  const occ = holders(jobs, j.runner);
  const who = occ.map((x) => x.harness + (isOpenSession(x) ? " (session waiting for you)" : ""));
  return "waiting for a free slot on " + j.runner + ": " + occ.length + " of " + status.maxConcurrent +
    " in use" + (who.length ? " by " + who.join(", ") : "") + ".";
}

// freeSlots says how many of a runner's slots a new run would find free:
// null when the runner's limits are not known, so nothing is guessed.
export function freeSlots(status) {
  if (!status || !status.maxConcurrent) return null;
  return Math.max(0, status.maxConcurrent - (status.running || 0));
}