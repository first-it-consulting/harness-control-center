// textrules.js says of a typed text what the server would say after Save:
// addresses, hosts, headers, names, durations. Each rule answers "" when the
// text is fine or a short sentence that says what is wrong with it; an empty
// text is fine to all of them (whether a field may stay empty is the form's
// to know). The server checks everything again - these only spare the person
// the round trip, and a Go test holds the two together
// (textrules_parity_test.go).

const LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;
const isIP = (h) => IPV4.test(h) || h.includes(":");

// hostProblem: a full DNS name, as the egress rules want it. wildcard allows
// one leading "*." over at least two labels.
export function hostProblem(raw, { wildcard = false } = {}) {
  let host = String(raw).trim().toLowerCase().replace(/\.$/, "");
  if (host === "") return "";
  if (/^[a-z]+:\/\//.test(host)) return "write the host name only, without " + host.split("//")[0] + "//";
  if (isIP(host.replace(/^\[|\]$/g, ""))) return host + " is an IP address; use a host name";
  if (host.startsWith("*.")) {
    if (!wildcard) return "exact host names only, no *";
    host = host.slice(2);
    if (!host.includes(".")) return "*." + host + " is too broad; use e.g. *.example.com";
  }
  const labels = host.split(".");
  if (host.length > 253 || labels.some((l) => !LABEL.test(l))) return "\"" + raw.trim() + "\" is not a host name";
  if (labels.length < 2) return "\"" + raw.trim() + "\" needs its full name, e.g. " + host + ".example.com";
  return "";
}

const portProblem = (p) => (/^\d+$/.test(p) && Number(p) >= 1 && Number(p) <= 65535 ? "" : "\"" + p + "\" is not a port (1 to 65535)");

// policyHostsProblem: one host per line, each with its ports ("host",
// "host:443", "host:22/443"), as the Network page writes them.
export function policyHostsProblem(raw) {
  const lines = String(raw).split(/[\n,;\s]+/).filter(Boolean);
  if (lines.length > 64) return "at most 64 hosts";
  for (const l of lines) {
    const i = l.indexOf(":");
    const host = i < 0 ? l : l.slice(0, i);
    const why = /^[a-z]+:\/\//i.test(l) || (l.match(/:/g) || []).length > 1 ? hostProblem(l) : hostProblem(host, { wildcard: true })
      || (i < 0 ? "" : l.slice(i + 1).split("/").map(portProblem).find(Boolean) || "");
    if (why) return why;
  }
  return "";
}

// hostListProblem: exact names with commas or spaces between them.
export function hostListProblem(raw) {
  return String(raw).split(/[\s,]+/).filter(Boolean).map((h) => hostProblem(h)).find(Boolean) || "";
}

// urlProblem: an address without a login, a query or a fragment. https says
// that http is not enough.
export function urlProblem(raw, { https = false } = {}) {
  const s = String(raw).trim();
  if (s === "") return "";
  const m = s.match(/^([a-z][a-z0-9+.-]*):\/\/([^/?#]*)([^?#]*)([?#].*)?$/i);
  if (!m) return "must start with " + (https ? "https://" : "http:// or https://");
  const scheme = m[1].toLowerCase();
  if (scheme !== "https" && (https || scheme !== "http")) return "must start with " + (https ? "https://" : "http:// or https://");
  if (m[2].includes("@")) return "must not carry a login; the key goes into its own field";
  if (m[4]) return "must not carry a query or a fragment (" + m[4][0] + "…)";
  const hp = m[2].match(/^(\[[^\]]*\]|[^:]*)(?::(.*))?$/);
  if (!hp || hp[1] === "") return "has no host name";
  if (hp[2] !== undefined && portProblem(hp[2])) return portProblem(hp[2]);
  if (m[3] && !/^(\/[A-Za-z0-9._~-]+)*\/?$/.test(m[3])) return "has a path with characters that are not allowed: " + m[3];
  return hostProblem(hp[1]);
}

const RESERVED_HEADERS = new Set(["host", "content-length", "transfer-encoding", "connection", "upgrade", "te", "trailer", "proxy-authorization", "keep-alive"]);

// headerProblem: a request header a key may travel in.
export function headerProblem(raw) {
  const s = String(raw).trim();
  if (s === "") return "";
  if (!/^[A-Za-z0-9-]{1,64}$/.test(s)) return "a header name holds letters, digits and '-' only";
  return RESERVED_HEADERS.has(s.toLowerCase()) ? s + " is set by the proxy itself; use another header" : "";
}

// nameProblem: the name of a secret, a set, a connection, a server, a policy.
export function nameProblem(raw) {
  const s = String(raw).trim();
  return s === "" || LABEL.test(s) ? "" : "lowercase letters, digits and '-', not at the start or the end, at most 63";
}

// sshAddressProblem: where ssh finds a runner. A port or an option belongs
// into the ssh configuration, which is used as it stands.
export function sshAddressProblem(raw) {
  const s = String(raw).trim();
  if (s === "" || /^[A-Za-z0-9_][A-Za-z0-9._@-]{0,252}$/.test(s)) return "";
  if (/^[^:\s]+:\d+$/.test(s)) return "without the port; a port goes into ~/.ssh/config";
  return "a host or user@host: letters, digits, '.', '_' and '-' only";
}

// socketPathProblem: a runner's socket on this computer.
export function socketPathProblem(raw) {
  const s = String(raw).trim();
  if (s === "") return "";
  if (!s.startsWith("/")) return "a full path, starting with /";
  return s !== "/" && (s.endsWith("/") || s.split("/").slice(1).some((p) => p === "" || p === "." || p === "..")) ? "a plain path, without //, . or .. and not ending in /" : "";
}

const RESERVED_ENV = /^(PATH|HOME|USER|LOGNAME|SHELL|TERM|PWD|IFS|ENV|BASH_ENV|PROMPT_COMMAND|NODE_OPTIONS|PYTHONSTARTUP|PYTHONPATH|NO_PROXY|[A-Z]*_PROXY|LD_.*|DYLD_.*|ANTHROPIC_.*|CLAUDE_.*|HCC_.*|MAX_THINKING_TOKENS|DISABLE_.*)$/i;

// envNameProblem: the name of an environment variable an agent gets.
export function envNameProblem(raw) {
  const s = String(raw).trim();
  if (s === "") return "";
  if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(s)) return "letters, digits and _ only, not starting with a digit";
  return RESERVED_ENV.test(s) ? s + " is set by the sandbox itself; use another name" : "";
}

// secretFileProblem: where below the agent's home a secret may be written.
export function secretFileProblem(raw) {
  const s = String(raw).trim();
  if (s === "") return "";
  const parts = s.split("/");
  if (!/^[A-Za-z0-9._-]+(\/[A-Za-z0-9._-]+){0,7}$/.test(s) || parts.includes("..") || parts.includes(".")) return "a plain path below the agent's home, e.g. .kube/config";
  return /^(\.claude(\/.*)?|\.claude\.json|\.(bash|zsh)rc|\.profile|\.bash_(profile|login|logout)|\.ssh\/(rc|environment|authorized_keys))$/.test(s)
    ? s + " is read by the shell or the agent itself as instructions; choose another file" : "";
}

const UNIT = { h: 3600, m: 60, s: 1 };

// seconds is a Go duration ("1h30m") in seconds, or NaN.
export function seconds(raw) {
  const s = String(raw).trim();
  if (!/^(\d+(\.\d+)?[hms])+$/.test(s)) return NaN;
  return [...s.matchAll(/(\d+(?:\.\d+)?)([hms])/g)].reduce((n, m) => n + Number(m[1]) * UNIT[m[2]], 0);
}

// durationProblem: a duration between min and max (both written as
// durations); off allows the word.
export function durationProblem(raw, { min, max, off = false } = {}) {
  const s = String(raw).trim();
  if (s === "" || (off && s === "off")) return "";
  const n = seconds(s);
  if (Number.isNaN(n)) return "write a time like 30m, 1h30m or 72h";
  if (n < seconds(min) || n > seconds(max)) return "must be between " + min + " and " + max;
  return "";
}

// listenNamesProblem: the extra names a person reaches this computer by: a
// name or an address, without a port.
export function listenNamesProblem(raw) {
  for (const h of String(raw).split(/[\s,]+/).filter(Boolean)) {
    if (IPV4.test(h) || (h.match(/:/g) || []).length > 1) continue;
    if (h.includes(":")) return h + ": write it without the port";
    if (!h.toLowerCase().split(".").every((l) => /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(l))) return "\"" + h + "\" is neither a name nor an address";
  }
  return "";
}
