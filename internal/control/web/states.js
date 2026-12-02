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

// WHY says what a word on screen means, in one sentence. It is for the
// tooltip a person reaches for when a coloured dot or a short word is not
// enough - and for the keyboard, where a mouse hover is not available.
// Keyed by the plain token the API uses, not by the label shown.
const WHY = {
  // A run's state.
  queued: "Waiting for a free slot on its runner.",
  provisioning: "Its sandbox is being built now.",
  running: "The agent is working.",
  waiting: "It asked you something and is paused until you answer.",
  awaiting_approval: "It wants to do something you said to ask about first.",
  succeeded: "It finished and its results were kept.",
  failed: "It ended badly. Its page says what went wrong.",
  timed_out: "It reached the time its harness allows for one run.",
  over_budget: "It reached the money or tokens its harness allows.",
  cancelled: "Someone stopped it.",
  // An agent's state on the list of agents.
  needs_you: "It is waiting for you: a question, or an action to approve.",
  scheduled: "It is not running; it starts on its own at the time its schedule says.",
  idle: "It is not running and nothing waits for you.",
  unknown: "No runner that could run it answered, so nobody can say what it is doing.",
  // Risk.
  low: "It can do very little: no network, no credentials, no secrets.",
  medium: "It can do something worth reading before you start it.",
  high: "It can reach out, or act with your credentials, or keep running without you.",
  // A runner's state.
  ready: "It answers, and it can take work.",
  unreachable: "It did not answer, so nothing can be asked of it right now.",
  queued: "Something is happening on it that has not finished.",
  installing: "Its VM images are being put in place.",
  killed: "Everything on it was stopped by the kill switch.",
  // A schedule's state.
  active: "It runs again on its own, without anyone asking.",
  paused: "It will not start again until you resume it.",
};

export function why(token) {
  return WHY[token] || "";
}
