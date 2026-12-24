// hosterrors.js turns a job's egress host streaks into the plain sentences the
// agent page and a live session show, so a person can see WHY a run looks
// stuck: the model server answering 503, or rejecting the key, while the agent
// retries. The wording lives here once; the views only render what it returns.
//
// The streaks come from the proxy (job.hostErrors), where the model endpoint is
// flagged so the sentence can say "the model server" rather than a host name.

import { fmtWhen } from "./format.js";

// What a status code means, in the few words that fit the sentence. Unknown
// codes fall back to the number alone.
const PHRASE = {
  401: "rejected the key",
  403: "refused the request",
  408: "timed out",
  429: "too many requests",
  500: "server error",
  502: "bad gateway",
  503: "not available",
  504: "timed out",
};
// A failure with no status: what the connection could not do.
const KIND = {
  connect: "could not be reached",
  "local-network": "could not be reached",
  tls: "the secure connection failed",
  dns: "could not be resolved",
};

// What the person can do about it, where there is something. macOS asks once
// whether a program may use the local network and keeps its answer in the
// settings; a runner in the background has nobody to ask.
const HELP = {
  "local-network": " If other programs on this Mac reach it, macOS is keeping hcc out of your local network: allow hcc in System Settings, Privacy & Security, Local Network.",
};

function times(n) { return n + (n === 1 ? " time" : " times"); }

// clock is the time as every other line of the page writes it, with the day
// when it was not today.
function clock(t) {
  return isNaN(new Date(t)) ? "" : fmtWhen(t);
}

// hostErrorSentences(errors, running) -> array of sentences. errors is the
// job's hostErrors (may be empty/undefined); running says whether the run is
// still going (so the line ends "the agent keeps trying") or already over.
export function hostErrorSentences(errors, running) {
  if (!errors || !errors.length) return [];
  return errors.map((e) => {
    const who = e.model ? "model server" : "server at " + e.host;
    const what = e.kind
      ? (KIND[e.kind] || "could not be reached")
      : "answered " + e.code + " (" + (PHRASE[e.code] || "an error") + ")";
    const since = clock(e.since);
    const tail = running ? "; the agent keeps trying." : ", until the run ended.";
    return "The " + who + " " + what + " " + times(e.count || 1) +
      (since ? " since " + since : "") + tail + (HELP[e.kind] || "");
  });
}
