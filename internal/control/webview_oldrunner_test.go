package control

import (
	"strings"
	"testing"
)

// oldRunnerPrelude keeps the deleted-agent view harness, but lets each test
// supply the runner list and the version an install would put on a server.
func oldRunnerPrelude() string {
	p := strings.Replace(deletedAgentPrelude, "let HARNESS = false;",
		"let HARNESS = true;\nlet RUNNERS = [];\nlet RUNNER_VERSION = { version: \"v2.0.0\" };\nlet VERSION_CALLS = 0;", 1)
	p = strings.Replace(p, `if (path === "/api/runners") return [];`,
		`if (path === "/api/runners") return RUNNERS;
  if (path === "/api/runner-version") { VERSION_CALLS++; return RUNNER_VERSION; }`, 1)
	if p == deletedAgentPrelude || !strings.Contains(p, "VERSION_CALLS") {
		panic("the old-runner test prelude no longer matches the deleted-agent harness")
	}
	return p
}

func TestOldRunnerHintOnShownRun(t *testing.T) {
	runViewTest(t, oldRunnerPrelude()+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
RUNNERS = [{ name: "r", ssh: "server:r", status: { target: "local", version: "v1.0.0", running: 0, queued: 0, maxConcurrent: 2, killed: false } }];
RUNNER_VERSION = { version: "v2.0.0" };
const { root } = await mount();
const text = say(root);
check(text.includes("r runs an older hcc (v1.0.0). Some things may fail there that are already fixed."),
  "the old-runner hint is missing: " + text);
const link = walk(root).find((c) => c.tagName === "a" && c.getAttribute("href") === "#/runners");
check(link, "the old-runner hint has no Runners page link: " + text);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestOldRunnerHintFailedRunAndLocalUpdate(t *testing.T) {
	runViewTest(t, oldRunnerPrelude()+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("failed", { runtime: { name: "claude-code", version: "v0.0.1" } }); REMOTE = false;
RUNNERS = [{ name: "r", socket: "/tmp/r.sock", localUpdate: "v2.0.0", status: { target: "local", version: "v1.0.0", running: 0, queued: 0, maxConcurrent: 2, killed: false } }];
RUNNER_VERSION = { version: "v2.0.0" };
const { root } = await mount();
const text = say(root);
check(text.includes("This run failed, and r runs an older hcc (v1.0.0). It may already be fixed: update the runner and run it again."),
  "the failed-run hint is wrong or uses the job's runtime instead of the runner's current version: " + text);
check(!text.includes("This run failed on an older hcc"), "the old failed-run hint is still present: " + text);
check(!text.includes("Some things may fail there"), "the failed run wears the normal hint: " + text);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestOldRunnerHintOnlyFailedStateGetsStrongerLine(t *testing.T) {
	runViewTest(t, oldRunnerPrelude()+`
HARNESS = true; JOB_MODE = "ok"; REMOTE = false;
RUNNERS = [{ name: "r", socket: "/tmp/r.sock", localUpdate: "v2.0.0", status: { target: "local", version: "v1.0.0", running: 0, queued: 0, maxConcurrent: 2, killed: false } }];
RUNNER_VERSION = { version: "v2.0.0" };
for (const state of ["timed_out", "over_budget", "cancelled", "succeeded", "running"]) {
  JOB = makeJob(state);
  const { root } = await mount();
  const text = say(root);
  check(text.includes("r runs an older hcc (v1.0.0). Some things may fail there that are already fixed."),
    state + " did not get the normal hint: " + text);
  check(!text.includes("This run failed, and"), state + " got the failed-only hint: " + text);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestOldRunnerHintForRunNowRunner(t *testing.T) {
	runViewTest(t, oldRunnerPrelude()+`
HARNESS = true; JOB_MODE = "ok"; JOB = null; REMOTE = false; CHECK.target = "local";
RUNNERS = [{ name: "r", ssh: "server:r", status: { target: "local", version: "v1.0.0", running: 0, queued: 0, maxConcurrent: 2, killed: false } }];
RUNNER_VERSION = { version: "v2.0.0" };
const { root } = await mount({ runner: "", id: "" });
check(say(root).includes("r runs an older hcc (v1.0.0). Some things may fail there that are already fixed."),
  "Run now's only runner does not get the hint: " + say(root));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestOldRunnerHintSuppressions(t *testing.T) {
	runViewTest(t, oldRunnerPrelude()+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
const old = () => ({ name: "r", ssh: "server:r", status: { target: "local", version: "v1.0.0", running: 0, queued: 0, maxConcurrent: 2, killed: false } });
RUNNERS = [old()]; RUNNER_VERSION = { version: "v2.0.0" }; VERSION_CALLS = 0;
let mounted = await mount();
check(VERSION_CALLS > 0, "the agent page did not read the version an update would install");
check(say(mounted.root).includes("runs an older hcc"), "the positive case has no hint: " + say(mounted.root));
RUNNERS = [old()]; RUNNER_VERSION = { version: "v1.0.0" };
mounted = await mount();
check(!say(mounted.root).includes("runs an older hcc"), "a current runner gets the hint: " + say(mounted.root));
RUNNERS = [{ ...old(), installing: { started: "2026-12-23T00:00:00Z" } }]; RUNNER_VERSION = { version: "v2.0.0" };
mounted = await mount();
check(!say(mounted.root).includes("runs an older hcc"), "an updating runner gets the hint: " + say(mounted.root));
REMOTE = true; RUNNERS = [{ ...old(), localUpdate: "v2.0.0" }]; VERSION_CALLS = 0;
mounted = await mount();
check(!say(mounted.root).includes("runs an older hcc"), "a paired device gets the hint: " + say(mounted.root));
check(VERSION_CALLS === 0, "a paired device was asked for the update version");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
