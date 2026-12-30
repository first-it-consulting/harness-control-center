// The write rules of the handover check, as data, so a test (guard_test.mjs)
// can prove every step's list refuses the dangerous routes without starting
// a browser. handover.mjs builds these with its config and feeds them to the
// CDP write guard in lib.mjs.

// The agent name lives in the YAML's metadata.name (desktop save/run) or in
// body.name (the phone's run-by-name). Both must name a throwaway.
export function handoverNameInYaml(yaml) {
  if (typeof yaml !== "string") return false;
  // The one metadata block, read line by line: its own name is the line at the
  // block's first indentation. Anything else - no block, two of them, a flow
  // mapping, a name twice - is no answer, and no answer is a no.
  const lines = yaml.split("\n");
  const at = lines.flatMap((l, i) => (/^metadata:/.test(l) ? [i] : []));
  if (at.length !== 1 || lines[at[0]].trim() !== "metadata:") return false;
  const block = [];
  for (const l of lines.slice(at[0] + 1)) { if (/^\S/.test(l)) break; if (l.trim()) block.push(l); }
  const indent = ((block[0] || "").match(/^ +/) || [""])[0];
  const names = block.filter((l) => l.startsWith(indent + "name:"));
  return indent !== "" && names.length === 1 && /^handover-[a-z0-9-]+$/.test(names[0].slice(indent.length + 5).trim());
}

// buildWrites returns the per-step write allowlists for a given config, plus
// the always-allowed read-POSTs. A "METHOD /regex/" string is a path-only
// write; an object {method, path, body} also checks the parsed request body.
export function buildWrites({ runner, sshRunner, sshUpdate }) {
  const SAVE_AGENT = {
    method: "PUT", path: "^/api/harnesses$",
    body: (o) => handoverNameInYaml(o.yaml) && (o.replaces === "" || /^handover-[a-z0-9-]+$/.test(o.replaces || "")),
  };
  const START_RUN = {
    method: "POST", path: "^/api/runs$",
    body: (o) => o.runner === runner && ((/^handover-[a-z0-9-]+$/.test(o.name || "")) || handoverNameInYaml(o.yaml)),
  };
  const CATALOG_UPDATE = {
    method: "POST", path: "^/api/harness-catalog/[^/]+/update$",
    body: (o) => o.runner === runner || (!!sshUpdate && !!sshRunner && o.runner === sshRunner),
  };
  const RUN_WRITES = [
    SAVE_AGENT,
    "DELETE ^/api/harnesses/handover-[a-z0-9-]+$",
    START_RUN,
    "POST ^/api/runners/" + runner + "/jobs/[a-z0-9-]+/(cancel|end|messages)$",
    "DELETE ^/api/runners/" + runner + "/schedules/[a-z0-9-]+$",
  ];
  const STOP_ALL = ["POST ^/api/kill$", "POST ^/api/resume$"];
  const READ_ONLY = [];
  // The key of the check's own model server.
  const FAKE_KEY = ["PUT ^/api/credentials/handover-fake$", "DELETE ^/api/credentials/handover-fake$", "DELETE ^/api/runners/" + runner + "/credentials/handover-fake$"];
  // POSTs that persist nothing - decode/encode/check a harness, list a
  // provider's models. Reads wearing a POST; every step may make them.
  const READ_POSTS = [
    "POST ^/api/harness/decode$",
    "POST ^/api/harness/encode$",
    "POST ^/api/check$",
    "POST ^/api/providers/[^/]+/models$",
  ];
  return {
    READ_ONLY, READ_POSTS, RUN_WRITES, SAVE_AGENT, START_RUN, CATALOG_UPDATE,
    steps: {
      version: READ_ONLY,
      "guard-selftest": READ_ONLY,
      pages: [SAVE_AGENT, ...FAKE_KEY],
      "agent-crud": [SAVE_AGENT, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"],
      cli: [SAVE_AGENT],
      "list-lines": READ_ONLY,
      forms: [SAVE_AGENT, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"],
      "forms-text": [SAVE_AGENT, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"],
      "home-start": [...RUN_WRITES, ...FAKE_KEY],
      "run-plain": RUN_WRITES,
      "run-tools": RUN_WRITES,
      "run-effort": RUN_WRITES,
      "run-maxturns": RUN_WRITES,
      "run-session": RUN_WRITES,
      "run-schedule": RUN_WRITES,
      "run-mcp": RUN_WRITES,
      activity: [SAVE_AGENT, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"],
      "activity-runner": RUN_WRITES,
      "missed-reads": READ_ONLY,
      "signin-end": ["POST ^/api/signout$"],
      "base-add": [CATALOG_UPDATE],
      "run-wolfi": RUN_WRITES,
      "base-default": [...RUN_WRITES, "PUT ^/api/harness-catalog/claude-code$"],
      "base-remove": ["DELETE ^/api/runners/" + runner + "/images/claude-code-wolfi$"],
      "versions-rebuild": [CATALOG_UPDATE],
      // Only a runner named as sshRunner, and only with --ssh-update.
      "versions-ssh": [CATALOG_UPDATE],
      "model-trouble": [...RUN_WRITES, "PUT ^/api/runners/" + runner + "/credentials/handover-fake$", "DELETE ^/api/runners/" + runner + "/credentials/handover-fake$"],
      artifacts: [...RUN_WRITES, "POST ^/api/runners/" + runner + "/jobs/[a-z0-9-]+/download$"],
      // The one step that may stop and resume everything; the run empties its
      // list unless every listed runner is a QA socket.
      "two-runners": [SAVE_AGENT],
      "unsaved-run": [SAVE_AGENT],
      device: [SAVE_AGENT, "POST ^/api/remote/paircode$", "POST ^/api/pair$", "DELETE ^/api/devices/handover-phone$"],
      "stop-all": [...RUN_WRITES, ...STOP_ALL],
    },
  };
}

// Routes that must be refused on EVERY step's list - the writes that touch a
// machine or the account. A step that ever allows one is a bug.
export const DANGEROUS = [
  ["POST", "/api/local/setup"],
  ["POST", "/api/local/stop"],
  ["POST", "/api/kill"],
  ["POST", "/api/resume"],
  ["POST", "/api/runners/p2/kill"],
  ["POST", "/api/runners/p2/resume"],
  ["POST", "/api/runners"],
  ["DELETE", "/api/runners/p2"],
  ["PUT", "/api/runners/p2"],
  ["POST", "/api/runners/p2/install"],
  ["POST", "/api/service"],
  ["PUT", "/api/remote"],
  ["PUT", "/api/account"],
  ["POST", "/api/password"],
  ["DELETE", "/api/harnesses/user-agent"],
];
