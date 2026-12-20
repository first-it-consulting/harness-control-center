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

// LIVE are the states a run is in while it is going: queued for a slot,
// starting, working, or waiting for a person. A second run of the same
// agent would take another slot beside any of them, so starting one is a
// decision and not a start - Run now asks first, whoever began the run.
export const LIVE = new Set(["queued", ...HOLDING]);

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

// liveJobs are the runs that are going - queued, starting, working or
// waiting - newest first, or only the ones of one agent when a name is
// given. A run started by a schedule or a loop is a live job like any
// other: the list reads the jobs, not who began them.
export function liveJobs(jobs, harness) {
  return (jobs || [])
    .filter((j) => Boolean(j) && LIVE.has(j.state) && (!harness || j.harness === harness))
    .sort((a, b) => startedAt(b) - startedAt(a));
}

// holders are the runs that occupy a slot on one runner.
export function holders(jobs, runner) {
  return (jobs || []).filter((j) => j.runner === runner && HOLDING.has(j.state));
}

// queuedWhy is the slot story in its parts: the runner that is full, how
// many of its slots are held, the runs holding them grouped by name with
// their counts, and how many of them are sessions waiting for a person.
// The UI links the names and the pill's title wears the plain sentence;
// null when the runner's limits are not known, so nothing is guessed.
export function queuedWhy(j, jobs, status) {
  if (!j || j.state !== "queued" || !status || !status.maxConcurrent) return null;
  const occ = holders(jobs, j.runner);
  const byName = new Map();
  let open = 0;
  for (const x of occ) {
    const e = byName.get(x.harness) || { n: 0, open: 0 };
    e.n += 1;
    if (isOpenSession(x)) { e.open += 1; open += 1; }
    byName.set(x.harness, e);
  }
  return { runner: j.runner, busy: occ.length, max: status.maxConcurrent, holders: [...byName.entries()], open };
}

// queuedReason is the slot story as one plain sentence, the long form the
// pill's title wears: every holder named, the open sessions named as such.
export function queuedReason(j, jobs, status) {
  const w = queuedWhy(j, jobs, status);
  if (!w) return "";
  const who = w.holders.map(([name, e]) =>
    name + (e.n > 1 ? " ×" + e.n : "") + (e.open ? " (session waiting for you)" : ""));
  return "waiting for a free slot on " + w.runner + ": " + w.busy + " of " + w.max +
    " in use by " + who.join(", ") + ".";
}

// queuedReasonPlain is the short form the row's line and the agent page
// wear: the names grouped, the open sessions said once at the end.
export function queuedReasonPlain(j, jobs, status) {
  const w = queuedWhy(j, jobs, status);
  if (!w) return "";
  const who = w.holders.map(([name, e]) => name + (e.n > 1 ? " ×" + e.n : ""));
  return "waiting for a free slot on " + w.runner + " · " + w.busy + " of " + w.max +
    " in use by " + who.join(", ") +
    (w.open ? " (" + w.open + (w.open === 1 ? " session" : " sessions") + " waiting for you)" : "");
}

// freeSlots says how many of a runner's slots a new run would find free:
// null when the runner's limits are not known, so nothing is guessed.
export function freeSlots(status) {
  if (!status || !status.maxConcurrent) return null;
  return Math.max(0, status.maxConcurrent - (status.running || 0));
}