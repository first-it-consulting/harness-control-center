// The write rules of the handover check, as data, so a test (guard_test.mjs)
// can prove every step's list refuses the dangerous routes without starting
// a browser. handover.mjs builds these with its config and feeds them to the
// CDP write guard in lib.mjs.

// The agent name lives in the YAML's metadata.name (desktop save/run) or in
// body.name (the phone's run-by-name). Both must name a throwaway.
export function handoverNameInYaml(yaml) {
  const m = typeof yaml === "string" && yaml.match(/metadata:\s+name:\s*([^\s]+)/);
  return !!(m && /^handover-[a-z0-9-]+$/.test(m[1]));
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
  ];
  const READ_ONLY = [];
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
      pages: READ_ONLY,
      "list-lines": READ_ONLY,
      forms: [SAVE_AGENT, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"],
      "run-plain": RUN_WRITES,
      "run-tools": RUN_WRITES,
      "run-effort": RUN_WRITES,
      "run-maxturns": RUN_WRITES,
      "run-session": RUN_WRITES,
      "run-schedule": RUN_WRITES,
      "run-mcp": RUN_WRITES,
      "versions-rebuild": [CATALOG_UPDATE],
      "versions-ssh": READ_ONLY,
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
