package control

import "testing"

// An update is followed until it has ended, however long it takes: the page
// gave up after five minutes and called an update failed that was going well.
func TestUpdateIsFollowedToItsEnd(t *testing.T) {
	runViewTest(t, `
const { followAttempt, shortStep } = await import(new URL("__RUNNERS_JS__"));
const must = (ok, why) => { if (!ok) throw new Error(why); };
const play = (answers, opts) => { let i = 0; return followAttempt(async () => { const a = answers[Math.min(i++, answers.length - 1)]; if (a instanceof Error) throw a; return a; }, { wait: 0, ...opts }); };
const going = (line) => ({ running: true, log: line ? [line] : [] });

// Far longer than the old limit of 150 looks, and then well.
const steps = [];
must(await play([...Array(400).fill(going("== image 'claude-code'")), { running: false }], { onStep: (s) => steps.push(s) }) === null, "a long update is called failed");
must(steps.length === 400 && shortStep(steps[0]) === "image 'claude-code'", "the step is not told: " + steps[0]);
must(shortStep("x".repeat(90)).length === 44, "a long step is not cut");

// Its own error is the error.
must((await play([going(), { running: false, error: "no space left" }])).message === "no space left", "the installer's error is lost");
// A few calls that fail while the runner starts again are no failure.
must(await play([going(), new Error("x"), new Error("x"), going(), { running: false }], { silence: 3 }) === null, "a short silence ends the wait");
must(/has not answered/.test((await play([going(), new Error("x")], { silence: 3 })).message), "a Control Center that is gone is waited for for ever");
// A Control Center that was started again knows nothing of it.
must(/started again/.test((await play([going(), Object.assign(new Error("none"), { status: 404 })])).message), "a forgotten update counts as done");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}
