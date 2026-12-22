// The client's mirror of the server's field rules (internal/spec). A field
// should say what the server will say, before a person clicks Save: the save
// bar otherwise only learns a harness is bad after a round trip, and a number
// box that silently drops a letter (type=number keeps "" for "abc") lets a
// whole form look fine until it fails to save with no obvious cause.
//
// This file holds the NUMERIC ranges only, as data, keyed by the same dotted
// path the server uses. The Go<->JS parity test (internal/control) feeds a
// fixture of good and bad samples per rule through BOTH the real spec
// validator and checkNumber here, so the two cannot drift: a bound changed on
// one side and not the other fails that test. Durations, hosts, names and the
// rest are text rules and live apart from these.
//
// Two checks, on purpose:
//   checkNumber - exactly what the server accepts (the parity test uses this).
//   formCheck   - what a FORM refuses: checkNumber, plus it refuses a typed 0
//                 on the fields the server would silently turn into its
//                 default, so a cost of 0 is not saved as $1.00.

// Grouped like the UI shows token counts: 1000000 -> "1,000,000".
export function group(n) {
  return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

// A pasted value often carries spaces around it. Trim it where it is shown,
// not only in the saved file, so the field reads as what will be stored.
export function trim(v) {
  return typeof v === "string" ? v.trim() : v;
}

// A plain number, the way a person types it. Not "1e3", not "+5", not "0x10"
// - those are what the server's YAML reader might turn into a number, but a
// form asks for a plain count and says so when it does not get one. A grouped
// number ("8,000") is accepted, since that is how the range is shown.
const WHOLE = /^\d+$/;
const FLOAT = /^\d+(\.\d+)?$/;
const GROUPED = /^\d{1,3}(,\d{3})+$/;

// NUM maps a spec path to its numeric rule.
//   min, max    the accepted range (a range rule).
//   gt0         no fixed floor: any value above 0 up to max (a cost).
//   zeroOk      a value of 0 is accepted by the SERVER on its own - either it
//               is a real meaning ("no limit") or the server default-fills it.
//   zeroMeansDefault  a typed 0 is the server's DEFAULT, not a real limit, so
//               formCheck refuses it and tells the person to leave it empty.
//   dflt        that default, for formCheck's message.
//   float       the value may carry a fraction.
export const NUM = {
  "spec.model.contextWindow": { min: 8192, max: 1000000, zeroOk: true, unit: "tokens" },
  "spec.model.maxOutputTokens": { min: 1024, max: 262144, zeroOk: true, unit: "tokens" },
  "spec.model.thinkingTokens": { min: 1024, max: 262144, zeroOk: true, unit: "tokens" },
  "spec.budget.maxTokens": { min: 1, max: 1000000000, zeroOk: true, zeroMeansDefault: true, dflt: 1000000 },
  "spec.budget.maxCostUSD": { gt0: true, max: 1000, zeroOk: true, zeroMeansDefault: true, dflt: 1, float: true },
  "spec.budget.maxTurns": { min: 1, max: 1000, zeroOk: true },
  "spec.sandbox.cpus": { min: 1, max: 16, zeroOk: true, zeroMeansDefault: true, dflt: 1 },
  "spec.sandbox.memoryMiB": { min: 128, max: 65536, zeroOk: true, zeroMeansDefault: true, dflt: 1024 },
  "spec.sandbox.diskMiB": { min: 256, max: 262144, zeroOk: true, zeroMeansDefault: true, dflt: 4096 },
  "spec.permissions.subagents.max": { min: 0, max: 16 },
  "spec.supervise.maxStarts": { min: 1, max: 50, zeroOk: true, zeroMeansDefault: true, dflt: 5 },
  "spec.supervise.approve.maxPerDay": { min: 1, max: 500, zeroOk: true, zeroMeansDefault: true, dflt: 50 },
  "spec.trigger.loop.maxIterations": { min: 1, max: 1000 },
};

// parseNumber turns a field's text into the number the form should save, or
// NaN when it is not a plain number. It strips the grouping the UI shows.
export function parseNumber(path, raw) { return parseRule(NUM[path], raw); }

// parseRule and ruleProblem do the same for a rule that is not in the table:
// a bound the server sends with the page, a port, a price.
export function parseRule(rule, raw) {
  const s = String(trim(raw) ?? "").trim();
  if (s === "") return NaN;
  const grouped = GROUPED.test(s);
  const ok = rule && rule.float ? FLOAT.test(s) || grouped : WHOLE.test(s) || grouped;
  return ok ? Number(s.replace(/,/g, "")) : NaN;
}

// checkNumber answers null when the SERVER would accept the value, or a
// plain-words message when it would not. It judges only the number and its
// range; an empty value passes (inherit or required is the form's question).
export function checkNumber(path, raw) { return ruleProblem(NUM[path], raw); }

export function ruleProblem(rule, raw) {
  if (!rule) return null;
  const s = String(trim(raw) ?? "").trim();
  if (s === "") return null;
  const grouped = GROUPED.test(s);
  const numeric = rule.float ? FLOAT.test(s) || grouped : WHOLE.test(s) || grouped;
  if (!numeric) return rule.float ? "must be a number" : "must be a whole number";
  const v = Number(s.replace(/,/g, ""));
  if (v === 0 && rule.zeroOk) return null;
  const unit = rule.unit ? " " + rule.unit : "";
  if (rule.gt0) {
    if (v <= 0 || v > rule.max) return "must be greater than 0 and at most " + group(rule.max);
    return null;
  }
  if (v < rule.min || v > rule.max) {
    const range = group(rule.min) + " to " + group(rule.max);
    if (rule.zeroOk) return "must be 0, or " + range + unit;
    return "must be between " + range + unit;
  }
  return null;
}

// --- text rules (mirror internal/spec; the parity test proves neither drifts) ---
//
// Each is exported so other forms reuse the SAME check: a duration anywhere
// goes through isDuration and then its own range; a host anywhere goes through
// checkEgressHost. The per-path entry in TEXT below adds the field's range and
// its empty-is-optional rule.

// isDuration is a mirror of Go's time.ParseDuration: a signed sequence of
// decimal numbers each followed by a unit (ns, us/µs, ms, s, m, h), or the bare
// "0". It judges the FORMAT only ("30m", "1h30m", "1.5h"); a range is added by
// the caller. null means it parses.
export function isDuration(raw) {
  if (goDuration(String(trim(raw) ?? "")) === null) {
    return "must be a duration like 30m or 2h";
  }
  return null;
}

const DUR_UNITS = { ns: 1, us: 1e3, "µs": 1e3, "μs": 1e3, ms: 1e6, s: 1e9, m: 60e9, h: 3600e9 };
// goDuration returns the duration in nanoseconds, or null if it does not parse
// the way Go's ParseDuration does.
function goDuration(s) {
  let sign = 1;
  if (s[0] === "+" || s[0] === "-") { if (s[0] === "-") sign = -1; s = s.slice(1); }
  if (s === "0") return 0;
  if (s === "") return null;
  let ns = 0, saw = false;
  while (s.length) {
    let i = 0;
    while (i < s.length && s[i] >= "0" && s[i] <= "9") i++;
    const intStr = s.slice(0, i);
    s = s.slice(i);
    let digits = intStr;
    let num = intStr === "" ? 0 : Number(intStr);
    if (s[0] === ".") {
      s = s.slice(1);
      let j = 0;
      while (j < s.length && s[j] >= "0" && s[j] <= "9") j++;
      const frac = s.slice(0, j);
      s = s.slice(j);
      if (intStr === "" && frac === "") return null;
      digits += frac;
      num = Number((intStr || "0") + "." + (frac || "0"));
    }
    if (digits === "") return null; // a unit with no number ("h30m")
    let unit = null, ulen = 0;
    for (const u of Object.keys(DUR_UNITS)) {
      if (s.startsWith(u) && u.length > ulen) { unit = u; ulen = u.length; }
    }
    if (unit === null) return null; // missing or unknown unit ("30", "1d")
    s = s.slice(ulen);
    ns += num * DUR_UNITS[unit];
    saw = true;
  }
  return saw ? sign * ns : null;
}

// checkCron mirrors internal/cron: exactly five whitespace-separated fields
// (minute hour day-of-month month day-of-week), each a comma list of "*", a
// number, "a-b", "*/n" or "a-b/n", numbers within the field's range, no leading
// zeros, steps 1..max, ranges not backwards. It does not judge whether an
// expression can ever fire (the server also rejects those); a form wants the
// typo caught, not the calendar solved.
export function checkCron(raw) {
  const parts = String(trim(raw) ?? "").split(/\s+/).filter((x) => x !== "");
  const want = 'must be a 5-field cron expression in UTC, e.g. "0 2 * * *"';
  if (parts.length !== 5) return want + " (minute hour day-of-month month day-of-week)";
  const FIELDS = [["minute", 0, 59], ["hour", 0, 23], ["day of month", 1, 31], ["month", 1, 12], ["day of week", 0, 7]];
  for (let fi = 0; fi < 5; fi++) {
    const [name, min, max] = FIELDS[fi];
    for (const item of parts[fi].split(",")) {
      if (item === "") return name + ' field "' + parts[fi] + '" has an empty entry';
      let base = item, stepStr = null;
      const slash = item.indexOf("/");
      if (slash >= 0) { base = item.slice(0, slash); stepStr = item.slice(slash + 1); }
      if (stepStr !== null) {
        const st = cronNum(stepStr);
        if (st === null || st < 1 || st > max) return name + ' step "' + stepStr + '" must be between 1 and ' + max;
      }
      if (base === "*") continue;
      const dash = base.indexOf("-");
      if (dash >= 0) {
        const a = cronNum(base.slice(0, dash)), b = cronNum(base.slice(dash + 1));
        if (a === null || b === null) return name + ' "' + base + '" must be numbers between ' + min + " and " + max;
        if (a < min || a > max || b < min || b > max) return name + ' "' + base + '" must be between ' + min + " and " + max;
        if (a > b) return name + ' range "' + base + '" is backwards';
      } else {
        const a = cronNum(base);
        if (a === null || a < min || a > max) return name + ' "' + base + '" must be a number between ' + min + " and " + max;
      }
    }
  }
  return null;
}

// cronNum parses a cron number the way internal/cron does: digits only, no
// leading zeros ("07" is refused). null means not a plain number.
function cronNum(s) {
  if (!/^\d+$/.test(s)) return null;
  const n = Number(s);
  return String(n) === s ? n : null;
}

const HOST_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const PRIVATE_SUFFIX = [".localhost", ".local", ".internal", ".lan", ".home.arpa", ".corp", ".fritz.box"];

// normalizeHost is spec.NormalizeHost: trim, lowercase, drop one trailing dot.
// The server normalizes before it validates, so a form judges the normalized
// form and accepts "Example.COM." the way the server will.
export function normalizeHost(h) { return String(h).trim().toLowerCase().replace(/\.$/, ""); }

// isIP is a rough IPv4/IPv6 (or bracketed IPv6) test, matching the server's
// netip.ParseAddr guard well enough for the names a form sees.
function isIP(s) {
  const t = s.replace(/^\[/, "").replace(/\]$/, "");
  if (/^\d+\.\d+\.\d+\.\d+$/.test(t)) return true;
  return t.includes(":");
}

function checkHostName(name) {
  if (isIP(name)) return 'host "' + name + '" is an IP address, not a name';
  if (name.length === 0 || name.length > 253) return 'host "' + name + '" has an invalid length';
  const labels = name.split(".");
  if (labels.length < 2) return 'host "' + name + '" must be a fully qualified name';
  for (const l of labels) if (!HOST_LABEL.test(l)) return 'host "' + name + '" contains an invalid label "' + l + '"';
  return null;
}

function isPrivateName(name) {
  if (name === "localhost") return true;
  return PRIVATE_SUFFIX.some((s) => name.endsWith(s));
}

// checkEgressHost mirrors spec.ValidateEgressHost: normalize, no IP literal, a
// fully-qualified lowercase name (or a single leading "*." over at least two
// labels), and no private-by-convention name unless allowPrivate. null accepts.
export function checkEgressHost(raw, allowPrivate = false) {
  const host = normalizeHost(raw);
  if (isIP(host)) return "IP addresses are not allowed, use a host name";
  const wildcard = host.startsWith("*.");
  const name = wildcard ? host.slice(2) : host;
  const err = checkHostName(name);
  if (err) {
    if (wildcard && !name.includes(".")) return 'wildcard "' + host + '" is too broad, use e.g. "*.example.com"';
    return err;
  }
  if (!allowPrivate && isPrivateName(name)) {
    return 'host "' + host + '" looks internal; set network.allowPrivateNetworks to allow it';
  }
  return null;
}

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
// reservedEnvRe mirrors internal/spec: names the sandbox or runtime owns.
const RESERVED_ENV_RE = /^(PATH|HOME|USER|LOGNAME|SHELL|TERM|PWD|IFS|ENV|BASH_ENV|PROMPT_COMMAND|NODE_OPTIONS|PYTHONSTARTUP|PYTHONPATH|NO_PROXY|[A-Z]*_PROXY|LD_.*|DYLD_.*|ANTHROPIC_.*|CLAUDE_.*|HCC_.*|MAX_THINKING_TOKENS|DISABLE_.*)$/i;

// checkEnvName mirrors spec's secret/env variable-name rule.
export function checkEnvName(raw) {
  const s = String(raw);
  if (!ENV_NAME_RE.test(s)) return '"' + s + '" is not a variable name (letters, digits and _, not starting with a digit)';
  if (RESERVED_ENV_RE.test(s)) return s + " is used by the sandbox or the agent runtime; choose another name";
  return null;
}

const PACKAGE_RE = /^[a-z0-9][a-z0-9._+-]{0,127}(@[A-Za-z0-9._-]{1,64})?$/;

// checkPackageName mirrors the tools.install package-name rule.
export function checkPackageName(raw) {
  const s = String(raw);
  return PACKAGE_RE.test(s) ? null : '"' + s + '" is not a package name, optionally with @version';
}

// TEXT maps a spec path to a text rule (raw) => null | message. A list field is
// keyed by its base path (the "…egress[].host" element shares "…egress.host").
// Empty means "not set" for the optional fields (a schedule, a loop interval,
// an env name when a file is used instead, a tool list left out).
const HOUR = 3600e9;
export const TEXT = {
  "spec.trigger.schedule": (v) => (String(trim(v) ?? "") === "" ? null : checkCron(v)),
  "spec.trigger.loop.interval": (v) => {
    const s = String(trim(v) ?? "");
    if (s === "") return null;
    const ns = goDuration(s);
    if (ns === null) return "must be a duration like 30m or 2h";
    if (ns < 0 || ns > 168 * HOUR) return "must be between 0 and 168h";
    return null;
  },
  "spec.permissions.network.egress.host": (v) => (String(trim(v) ?? "") === "" ? null : checkEgressHost(v)),
  "spec.permissions.secrets.env": (v) => (String(trim(v) ?? "") === "" ? null : checkEnvName(v)),
  "spec.permissions.tools.install": (v) => (String(trim(v) ?? "") === "" ? null : checkPackageName(v)),
};

// check is the one entry the parity test and the forms use: it answers whether
// the SERVER would accept this value at this path - numeric or text. A list
// field's path is written "…egress[].host"; "[]" is dropped to find the rule.
// null means accept.
export function check(path, raw) {
  const base = path.replace(/\[\]/g, "");
  if (NUM[base]) return checkNumber(base, raw);
  const rule = TEXT[base];
  return rule ? rule(raw) : null;
}

// formCheck is what a form shows: the server's answer, plus a refusal of a
// typed 0 on the fields the server would quietly replace with its default. A
// person who types 0 into a cost means "no limit / nothing", and would be
// surprised to save $1.00; the field says so instead.
export function formCheck(path, raw) {
  const msg = checkNumber(path, raw);
  if (msg) return msg;
  const rule = NUM[path];
  if (rule && rule.zeroMeansDefault) {
    const s = String(trim(raw) ?? "").trim();
    if (s !== "" && parseNumber(path, s) === 0) {
      const shown = rule.float ? rule.dflt.toFixed(2) : group(rule.dflt);
      return "0 is not a limit here; leave it empty for the default (" + shown + ")";
    }
  }
  return null;
}
