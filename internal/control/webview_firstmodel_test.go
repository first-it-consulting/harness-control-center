package control

import "testing"

// The front page offers a model an agent can work with: the one last used,
// else one that is not for speech, pictures or search.
func TestFirstModel(t *testing.T) {
	runViewTest(t, `
const { firstModel, freeName } = await import(new URL("__HOME_JS__"));
const list = ["LiquidAI/LFM3-Audio-2B", "mlx/bge-small-en", "Runpod/FLUX.2-klein", "qwen/Qwen4-35B", "google/gemma-4"];
const eq = (got, want) => { if (got !== want) throw new Error("got " + got + ", want " + want); };
eq(firstModel(list, []), "qwen/Qwen4-35B");
eq(firstModel(list, [{ model: "qwen/Qwen4-35B", created: "2026-12-01T00:00:00Z" }, { model: "google/gemma-4", created: "2026-12-02T00:00:00Z" }]), "google/gemma-4");
eq(firstModel(list, [{ model: "gone/model", created: "2026-12-02T00:00:00Z" }]), "qwen/Qwen4-35B");
eq(firstModel(["only/whisper"], []), "only/whisper");
eq(firstModel([], []), "");
eq(freeName("poem", new Set(["other"])), "poem");
eq(freeName("poem", new Set(["poem", "poem-2"])), "poem-3");
const long = "a".repeat(63);
const next = freeName(long, new Set([long]));
if (next.length > 63 || !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(next)) throw new Error("not a name: " + next);
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
}
