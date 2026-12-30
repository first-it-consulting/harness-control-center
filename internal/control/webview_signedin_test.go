package control

import "testing"

// The signed-in list starts with this browser, then the ones seen last; one
// without a time (kept by an older Control Center) ends it.
func TestSignedInOrder(t *testing.T) {
	runViewTest(t, `
const { signedInBlock } = await import(new URL("__SESSIONS_JS__"));
const el = signedInBlock({ h }, { current: "me", sessions: [
  { id: "old", browser: "Old" , lastSeen: "0001-01-01T00:00:00Z" },
  { id: "a", browser: "Morning", lastSeen: "2026-12-22T08:00:00+01:00" },
  { id: "me", browser: "Mine", lastSeen: "2026-12-20T08:00:00+01:00" },
  { id: "b", browser: "Evening", lastSeen: "2026-12-22T20:00:00+01:00" },
] }, () => {}, () => {});
const at = ["Mine", "Evening", "Morning", "Old"].map((n) => el.textContent.indexOf(n));
if (at.some((x, i) => x < 0 || (i > 0 && x < at[i - 1]))) throw new Error("order: " + at + " in " + el.textContent);
console.log("OK");
`, map[string]string{"SESSIONS_JS": "sessions.js"})
}
