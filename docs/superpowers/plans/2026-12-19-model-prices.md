# Model prices implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prices live on the Models page (manual override, provider-reported, free), resolve first-hit-wins, and the Control Center pushes the resolved table to every runner over the existing runnerd Pricing channel; enforcement stays on the runner (budget.Meter).

**Architecture:** `internal/control/prices.go` owns storage (models.yaml: `providers[].prices`, `providers[].free`), provider price fetching (LiteLLM `/model/info`, OpenRouter `/models` pricing, one extra call per listing, best-effort), the in-memory cache of the last provider prices, the first-hit-wins resolution, and the push to runners (reuse `settingsOverSSH`/`settingsHere` via a new `pushPrices`). Push hooks: after `providersPut`, and inside the 5-minute `heartbeat` after the Info fan-out (push only when the runner's current table differs; skip a busy runner, retry next beat). The web page renders the resolved cell and edits overrides through the existing whole-providers PUT; the runner page's price editor becomes a read-only note; the Models page's Prices tab goes away.

**Tech Stack:** Go (control, runnerd, budget), plain ES modules web UI, go:embed.

**Spec:** lead's task-6 message of 2026-12-19 (price sources, wording, safety bounds, fuzz, ADR, tests, shots).

## Global Constraints

- Price resolution per model id, first hit wins: manual override on the Models page > provider-reported (LiteLLM then OpenRouter, in connection order) > connection marked free > none.
- Wording, verbatim: override cell "$3 / $15 · set by you"; provider cell adds "· from LiteLLM" / "· from OpenRouter"; free cell "free"; none cell "no price · token budget only". Runner page note: "Prices are set on the Models page."
- Provider prices: validate finite, >= 0, < 1000 USD per 1M tokens, else ignore that price (never the listing). LiteLLM per-token values × 1e6. 404 or missing fields = no price. Prices never hide or reclassify a model.
- A price never changes what an agent may reach: no policy, explain or risk change.
- Pushed table: free models go as 0/0 so the runner's meter knows the cost (0, known) and "Spent today" stays known when every used model is free or priced.
- Runner-local prices the Control Center did not push are dropped (the apply replaces the whole pricing map).
- Conventional Commits; no secrets in logs or errors; tests with the code including denied and failure paths; fuzz target for the provider price parsing, added to `make fuzz`.

## Review Focus

- A provider answer with a hostile or absurd price (negative, NaN, 1e9, string, null) must be ignored without failing the listing.
- Two connections listing the same model id with different overrides: first connection in models.yaml order wins, deterministically.
- A push to a runner with jobs running must not restart it; the runner keeps its last table and gets the new one on a later beat.
- A runner whose yaml holds a manual price the resolved table lacks must lose it on the next push (the map is replaced, not merged).
- The popover save must not clobber hiddenModels or other providers' fields (whole-providers PUT round-trips the page's own state).
- Free + provider price on one connection: free loses to the provider price only if the provider reports one; an override always wins over both.

---

### Task 1: Go - storage, provider prices, resolution, push

**Files:**
- Create: `internal/control/prices.go`
- Modify: `internal/control/models.go` (Provider.Prices/Free fields + Validate; fetchModelsWith price fetch + ProviderModel price fields; providersPut push hook)
- Modify: `internal/control/server.go` (heartbeat push hook)
- Modify: `internal/control/settings.go` (pushPrices helper next to settingsOverSSH/settingsHere)
- Modify: `Makefile` (fuzz target)
- Test: `internal/control/prices_test.go` (new), `internal/control/models_test.go`, `internal/runnerd/settings_test.go` (replace-not-merge pin)

**Interfaces:**
- Produces: `Provider.Prices map[string]budget.Price` + `Provider.Free bool` (yaml `prices`, `free`); `ProviderModel.Price *budget.Price` + `ProviderModel.PriceSource string` ("litellm"/"openrouter"); `func resolvePrices(c *Catalog, cache map[string]map[string]budget.Price) map[string]ResolvedPrice` with `ResolvedPrice{Price *budget.Price, Free bool, Source string, Model string}`; `func (s *Server) pushPrices(ctx context.Context) `; `func FuzzProviderPrices(f *testing.F)` in prices.go.

- [ ] **Step 1: Write the failing tests** (prices_test.go: resolution order incl. override-wins and free-loses-to-provider; invalid provider prices dropped (negative, NaN, >= 1000, non-numeric, null); litellm /model/info shape parsed by top-level model_name and ×1e6; openrouter pricing.prompt/completion per-token strings parsed; 404/missing = no price and the listing still answers; two connections same id first-wins; push table replaces (runnerd settings_test: a yaml price absent from the pushed map is gone after ApplySettings).
- [ ] **Step 2: Run, verify fail.** `go test ./internal/control -run TestPrices -v`
- [ ] **Step 3: Implement** prices.go + the models.go/server.go/settings.go hooks above. Push: build the resolved table; per runner GET settings; skip when equal; skip when jobs run (log, retry next beat); else apply through the same path settingsSet uses.
- [ ] **Step 4: Run, verify pass.** `go test ./internal/control ./internal/runnerd -count=1`
- [ ] **Step 5: Fuzz.** Add `go test ./internal/control -run='^$' -fuzz='^FuzzProviderPrices$' -fuzztime=$(FUZZTIME)` to the Makefile fuzz target; run 30s.
- [ ] **Step 6: Commit** `feat: model prices resolved on the Models page and pushed to runners`

### Task 2: Web - the price cell, popover, Free switch, tab removal, runner note

**Files:**
- Modify: `internal/control/web/models.js` (drop the Prices tab + pricesTable + priceRows; priceCell renders the resolved kinds and opens the popover; dialog gains the Free switch under "Runs in my own network"; Spent-today sub wording)
- Modify: `internal/control/web/settings.js` (price editor rows replaced by the read-only note)
- Modify: `internal/control/web/style.css` (popover + note styles if needed)
- Test: `internal/control/webview_test.go` (models page: four price kinds, popover save/clear, Free switch, Prices tab gone; settings page: the note)

- [ ] **Step 1: Write the failing webview tests.**
- [ ] **Step 2: Run, verify fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run, verify pass.** `go test ./internal/control -run 'TestModels|TestSettings' -count=1`
- [ ] **Step 5: Commit** `feat(web): prices edited on the Models page, the runner page says where they live`

### Task 3: ADR + shots + gates

**Files:**
- Create: `docs/adr/0030-model-prices.md`
- Modify: `docs/adr/README.md` index if it lists ADRs (check)

- [ ] **Step 1: ADR** - decision (prices on the CC, pushed; first-hit-wins; free as 0/0; provider prices best-effort), consequences.
- [ ] **Step 2: Commit** `docs: ADR-0030 model prices`
- [ ] **Step 3: Shots** on a throwaway server (7901): Models tab with all four price kinds + popover open, dialog with the Free switch, runner page note. Look at each.
- [ ] **Step 4: Gates** (`make check` + `GOOS=windows go vet`), report to the lead. No push.