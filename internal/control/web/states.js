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
};

export function plainState(state) {
  return PLAIN[state] || state;
}
