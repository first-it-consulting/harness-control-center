package control

import "testing"

// TestValidateNumberFormat pins the client's number policy, which is stricter
// than the server on purpose: a form asks for a plain count, so "1e3", "+5",
// "0x10" and a mis-grouped "8,00" are refused even though a YAML reader might
// turn some of them into a number. It also pins parseNumber (the value the form
// saves) and formCheck's refusal of a typed 0 on the fields the server would
// replace with its default.
func TestValidateNumberFormat(t *testing.T) {
	runViewTest(t, `
const { checkNumber, formCheck, parseNumber } = await import(new URL("__VALIDATE_JS__"));
const bad = (p, s) => { if (checkNumber(p, s) === null) throw new Error(p + " accepted " + JSON.stringify(s)); };
const good = (p, s) => { const m = checkNumber(p, s); if (m !== null) throw new Error(p + " refused " + JSON.stringify(s) + ": " + m); };
const cw = "spec.model.contextWindow";
// not plain numbers
for (const s of ["1e3", "0x10", "+5", "abc", "e", "8,00", "1.5", "-1"]) bad(cw, s);
// plain numbers, and grouped ones the way the range is shown
good(cw, "8,192"); good(cw, "1,000,000"); good(cw, "0");
// a fraction is a number for a cost, but not for a token count
good("spec.budget.maxCostUSD", "1.5"); bad(cw, "1.5");
// parseNumber: the value the form saves, grouping stripped; NaN when not plain
if (parseNumber(cw, "8,000") !== 8000) throw new Error("parseNumber grouped wrong");
for (const s of ["+5", "1e3", "0x10", "abc", ""]) { if (!Number.isNaN(parseNumber(cw, s))) throw new Error("parseNumber took " + JSON.stringify(s)); }
// formCheck refuses a typed 0 where the server would substitute its default,
// while checkNumber (the server's own answer) still accepts it.
if (checkNumber("spec.budget.maxCostUSD", "0") !== null) throw new Error("server must accept a 0 cost (it defaults)");
if (formCheck("spec.budget.maxCostUSD", "0") === null) throw new Error("form must refuse a 0 cost");
if (formCheck("spec.sandbox.cpus", "0") === null) throw new Error("form must refuse 0 cpus");
// 0 is a real value for these, so the form leaves it alone.
if (formCheck(cw, "0") !== null) throw new Error("form must allow a 0 context window (inherit)");
if (formCheck("spec.budget.maxTurns", "0") !== null) throw new Error("form must allow 0 turns (no limit)");
console.log("OK");
`, map[string]string{"VALIDATE_JS": "validate.js"})
}
