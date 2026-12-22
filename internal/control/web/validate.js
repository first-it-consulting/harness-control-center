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

// Grouped like the UI shows token counts: 1000000 -> "1,000,000".
export function group(n) {
  return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

// A pasted value often carries spaces around it. Trim it where it is shown,
// not only in the saved file, so the field reads as what will be stored.
export function trim(v) {
  return typeof v === "string" ? v.trim() : v;
}

// NUM maps a spec path to its numeric rule. zeroOk means a value of 0 is
// accepted on its own (inherit, or "no limit"), so the accepted set is
// {0} union the rest; otherwise 0 is out. A range rule takes min and max and
// accepts [min, max]; a gt0 rule (a cost) accepts any value above 0 up to max,
// with no fixed floor. float marks a value that may carry a fraction.
export const NUM = {
  "spec.model.contextWindow": { min: 8192, max: 1000000, zeroOk: true, unit: "tokens" },
  "spec.model.maxOutputTokens": { min: 1024, max: 262144, zeroOk: true, unit: "tokens" },
  "spec.model.thinkingTokens": { min: 1024, max: 262144, zeroOk: true, unit: "tokens" },
  "spec.budget.maxTokens": { min: 1, max: 1000000000, zeroOk: true },
  "spec.budget.maxCostUSD": { gt0: true, max: 1000, zeroOk: true, float: true },
  "spec.budget.maxTurns": { min: 1, max: 1000, zeroOk: true },
  // cpus, memoryMiB, diskMiB, maxStarts and maxPerDay are default-filled on
  // the server, so a 0 (or a blank) means "use the default", not "zero" - the
  // accepted set is {0} union the range, exactly as checkNumber treats zeroOk.
  "spec.sandbox.cpus": { min: 1, max: 16, zeroOk: true },
  "spec.sandbox.memoryMiB": { min: 128, max: 65536, zeroOk: true },
  "spec.sandbox.diskMiB": { min: 256, max: 262144, zeroOk: true },
  "spec.permissions.subagents.max": { min: 0, max: 16 },
  "spec.supervise.maxStarts": { min: 1, max: 50, zeroOk: true },
  "spec.supervise.approve.maxPerDay": { min: 1, max: 500, zeroOk: true },
  "spec.trigger.loop.maxIterations": { min: 1, max: 1000 },
};

// checkNumber answers null when the value is fine, or a plain-words message
// naming the accepted set when it is not. It does not judge an empty value:
// "blank" means inherit or required, which is a per-field question the form
// asks, not a range question - so an empty string passes and the form decides.
export function checkNumber(path, raw) {
  const rule = NUM[path];
  if (!rule) return null;
  const s = trim(raw);
  if (s === "" || s === null || s === undefined) return null;
  const v = Number(s);
  if (!Number.isFinite(v)) return "must be a number";
  if (!rule.float && !Number.isInteger(v)) return "must be a whole number";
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
