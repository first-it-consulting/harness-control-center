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
export function parseNumber(path, raw) {
  const rule = NUM[path];
  const s = String(trim(raw) ?? "").trim();
  if (s === "") return NaN;
  const grouped = GROUPED.test(s);
  const ok = rule && rule.float ? FLOAT.test(s) || grouped : WHOLE.test(s) || grouped;
  return ok ? Number(s.replace(/,/g, "")) : NaN;
}

// checkNumber answers null when the SERVER would accept the value, or a
// plain-words message when it would not. It judges only the number and its
// range; an empty value passes (inherit or required is the form's question).
export function checkNumber(path, raw) {
  const rule = NUM[path];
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
