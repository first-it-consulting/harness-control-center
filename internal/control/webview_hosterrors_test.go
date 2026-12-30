package control

import "testing"

// hostErrorSentences turns the proxy's streaks into the plain line the page
// shows: the model server named, the status and its meaning, the count and
// since-when, and whether the agent is still trying.
func TestHostErrorSentences(t *testing.T) {
	runViewTest(t, `
const { hostErrorSentences } = await import(new URL("__HE__"));
const settle = () => new Promise((r) => setTimeout(r, 0));

// A flaky model server, while the run works.
const flaky = hostErrorSentences(
  [{ host: "api.model", code: 503, count: 9, since: "2026-12-22T19:07:00Z", model: true }], true);
if (flaky.length !== 1) throw new Error("want one sentence, got " + JSON.stringify(flaky));
const s = flaky[0];
for (const w of ["model server", "answered 503", "not available", "9 times", "since ", "keeps trying"]) {
  if (!s.includes(w)) throw new Error("the model line lacks " + JSON.stringify(w) + ": " + s);
}

// A non-model host is named, and a finished run ends differently.
const other = hostErrorSentences([{ host: "search.example", code: 500, count: 1 }], false);
if (!other[0].includes("server at search.example") || !other[0].includes("server error")) {
  throw new Error("a non-model host is not named plainly: " + other[0]);
}
if (!other[0].includes("until the run ended")) throw new Error("a finished run must not say keeps trying: " + other[0]);

// A connect failure has no status: it says what could not happen, singular.
const lan = hostErrorSentences([{ host: "nas.lan.example", kind: "local-network", count: 8 }], true)[0];
if (!lan.includes("could not be reached 8 times; the agent keeps trying. If other programs") || !lan.includes("Local Network")) throw new Error("the switch in macOS is not named: " + lan);
const down = hostErrorSentences([{ host: "api.model", kind: "connect", count: 2, model: true }], true);
if (!down[0].includes("could not be reached") || !down[0].includes("2 times")) {
  throw new Error("a connect failure is wrong: " + down[0]);
}
const once = hostErrorSentences([{ host: "api.model", kind: "dns", count: 1, model: true }], true);
if (!once[0].includes("could not be resolved") || !once[0].includes("1 time;")) {
  throw new Error("a dns failure or the singular is wrong: " + once[0]);
}

// Nothing in trouble says nothing.
if (hostErrorSentences(undefined, true).length !== 0) throw new Error("undefined produced a line");
if (hostErrorSentences([], false).length !== 0) throw new Error("empty produced a line");
void settle;
console.log("OK");
`, map[string]string{"HE": "hosterrors.js"})
}
