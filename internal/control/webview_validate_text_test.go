package control

import "testing"

// TestValidationTextRules pins the shared text rules in validate.js directly.
// The Go<->JS parity test (TestValidationParity) covers what the server rejects
// with a FieldError at the field's own path; it cannot cover a malformed
// duration, which the server refuses as a decode error that names no path. So
// the format logic - isDuration, checkCron, checkEgressHost, checkEnvName,
// checkPackageName and the check() router - is checked here in node.
func TestValidationTextRules(t *testing.T) {
	runViewTest(t, `
const V = await import(new URL("__VALIDATE_JS__"));
const bad = (m) => { if (m === null) throw new Error("expected a message"); };
const good = (m, what) => { if (m !== null) throw new Error(what + " should be accepted, said: " + m); };

// isDuration: the FORMAT only (a range is added per field elsewhere).
good(V.isDuration("30m"), "30m"); good(V.isDuration("1h30m"), "1h30m");
good(V.isDuration("1.5h"), "1.5h"); good(V.isDuration("0"), "0");
good(V.isDuration("100ms"), "100ms");
bad(V.isDuration("30")); bad(V.isDuration("1d")); bad(V.isDuration("abc"));
bad(V.isDuration("1h30")); bad(V.isDuration(""));

// checkCron: five fields, numbers in range, no leading zeros, ranges/steps ok.
good(V.checkCron("0 2 * * *"), "0 2 * * *");
good(V.checkCron("*/5 * * * *"), "*/5 * * * *");
good(V.checkCron("30 4-8 * * 1-5"), "30 4-8 * * 1-5");
bad(V.checkCron("0 2 * *")); bad(V.checkCron("07 2 * * *"));
bad(V.checkCron("60 2 * * *")); bad(V.checkCron("0 2 * * 8"));
bad(V.checkCron("30-10 2 * * *")); bad(V.checkCron("0 2 * * MON"));

// checkEgressHost: normalized first, no IP, fully qualified, wildcard ok, no
// private-by-convention name by default.
good(V.checkEgressHost("api.example.com"), "api.example.com");
good(V.checkEgressHost("Example.COM."), "Example.COM. (normalized)");
good(V.checkEgressHost("*.example.com"), "*.example.com");
bad(V.checkEgressHost("127.0.0.1")); bad(V.checkEgressHost("::1"));
bad(V.checkEgressHost("example")); bad(V.checkEgressHost("*.com"));
bad(V.checkEgressHost("foo.local")); bad(V.checkEgressHost("-bad.example.com"));
// allowPrivate lets an internal name through.
good(V.checkEgressHost("foo.local", true), "foo.local with allowPrivate");

// checkEnvName: a plain identifier, but not a name the sandbox owns.
good(V.checkEnvName("MY_VAR"), "MY_VAR"); good(V.checkEnvName("_x"), "_x");
bad(V.checkEnvName("9BAD")); bad(V.checkEnvName("HCC_SECRET")); bad(V.checkEnvName("PATH"));

// checkPackageName: lowercase name, optional @version.
good(V.checkPackageName("curl"), "curl"); good(V.checkPackageName("node@18.19.0"), "node@18.19.0");
bad(V.checkPackageName("Curl")); bad(V.checkPackageName("curl@"));

// check() routes by path, and a list element's "[]" is dropped to find the rule.
good(V.check("spec.trigger.schedule", "0 2 * * *"), "check schedule");
bad(V.check("spec.permissions.network.egress[].host", "1.2.3.4"));
bad(V.check("spec.permissions.tools.install[]", "Curl"));
console.log("OK");
`, map[string]string{"VALIDATE_JS": "validate.js"})
}
