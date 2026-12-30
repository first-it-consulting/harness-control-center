# Harness catalogue phase 2 (thinking budget) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The thinking budget actually caps Claude Code's thinking on local models, it has a default per harness in a Harnesses catalogue page, and an agent picks a harness and may override the budget.

**Architecture:** The guest `init` turns a thinking budget into the two variables proven to work (`CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking`, `MAX_THINKING_TOKENS=N`), only for non-Anthropic endpoints. The Control Center keeps `harnesses.yaml` (per-harness defaults) and resolves the effective budget into the spec it checks, explains and submits. A new SETUP page "Harnesses" edits the defaults and shows versions per runner (read-only; updating is phase 3). The agent form's "Sandbox image" becomes "Harness".

**Tech Stack:** POSIX sh (guest init), Go (control, policy), plain ES modules (web UI).

**Spec:** `docs/superpowers/specs/2026-12-20-harness-catalogue-design.md`; mockup https://claude.ai/artifact/LZpR8GQbj8Lr8x75YG2G3A (boards 1, 2 Settings tab, 3).

**Base:** branch `feat/harness-catalogue` from `feat/harness-versions` rebased locally onto `fix/blank-session` (c8e786f or later). Nothing is pushed until the user has tested the build locally and said to push.

## Global Constraints

- Proven lever (job-72e1b7dbaaa93cd3, CC 2.1.310; re-proved on 2.1.353 before this ships): `CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking` + `MAX_THINKING_TOKENS=N` makes Claude Code send `thinking:{type:"enabled",budget_tokens:N}`; mlx-serve logs `[think-bound] reasoning budget N reached`.
- Never apply the capability override for an Anthropic endpoint (host `api.anthropic.com`): newer Anthropic models reject `budget_tokens` with 400. There the budget only sets `MAX_THINKING_TOKENS` as today.
- Default budget for harness `claude-code`: **8000** tokens. `0` in the catalogue means "no cap: Claude Code decides".
- Bounds stay as `spec.MinThinkingTokens` (1024) .. `spec.MaxThinkingTokens` (262144), and below `maxOutputTokens` when that is set; a default that would break that bound for an agent is not applied to it (the agent then runs without a cap, and explain says so).
- Only the thinking budget ships as a setting. Effort and max turns are NOT added (not proven; design anti-goal).
- `CLAUDE_*` stays reserved in `spec.env`.
- UI: blue info box (bg `#17203a`, border `#2c3d6b`) for hints; row actions via the existing `rowMenu`, never big buttons in rows; `h()` only.
- Every UI task: `hack/smoke-web.mjs` green, real-app proof with a real Qwen4 run, `make check`, `GOOS=windows go vet ./...`, `golangci-lint cache clean && make lint` before reporting.

## Review Focus

1. Agent on an Anthropic model with a budget: no capability override exported (only `MAX_THINKING_TOKENS`) — pinned in Task 1 by a test on the init's decision and by explain text.
2. Agent with `maxOutputTokens: 4000` and the default 8000: the default is not applied (would exceed), explain says "no thinking cap"; no validation error at run time — Task 2.
3. `harnesses.yaml` missing, empty, malformed, unknown field, budget 500 or 999999: missing → built-in default 8000; malformed → page shows the error, runs use the built-in default and the CC log warns — Task 2.
4. An agent's own `spec.model.thinkingTokens` always wins over the catalogue default, including a value lower than the default — Task 2.
5. A schedule created before a catalogue change uses the budget resolved when it was added (the runner holds that spec); the Harnesses page says changes reach schedules when they are re-saved — Task 3 copy.

---

### Task 1: The guest makes the thinking budget real

**Files:**
- Modify: `deploy/images/claude-code/init` (the block that exports `MAX_THINKING_TOKENS`, ~line 252)
- Test: a shell-level test if the repo has one for init; otherwise a Go test in `internal/runner` that asserts the task JSON carries `model.endpoint` and `model.thinkingTokens` (the guest's inputs), plus the real-VM proof below.

- [ ] **Step 1:** In `init`, when `$THINK` is set and the endpoint's host is not `api.anthropic.com`, also export `CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking`. Host from `$ENDPOINT` with shell parameter expansion only (no new tools in the image).
- [ ] **Step 2:** Rebuild the vz images into `tmp/qa-images` (never the default dir), point the throwaway runner at it.
- [ ] **Step 3: Real-VM proof:** write-me-poem with `spec.model.thinkingTokens: 2048`, 2 single runs: mlx-serve log shows `[think-bound] reasoning budget 2048`, job thinking ≤ ~2100, poem arrives, session view fine.
- [ ] **Step 4: Commit** `fix(guest): a thinking budget caps thinking on models outside Anthropic's API`

### Task 2: Harness catalogue file and resolution

**Files:**
- Create: `internal/control/harnesses.go`, `internal/control/harnesses_test.go`
- Modify: `internal/control/server.go` (the run/explain/schedule path that builds `doc` before `c.Submit` / `c.AddSchedule`, ~line 1450–1516), `internal/policy/explain.go` (~line 364 thinking line)

**Interfaces:**
- Produces: `type HarnessDefaults struct { Name string \`yaml:"name" json:"name"\`; ThinkingTokens *int \`yaml:"thinkingTokens,omitempty" json:"thinkingTokens,omitempty"\` }` and `type HarnessCatalog struct { Harnesses []HarnessDefaults \`yaml:"harnesses" json:"harnesses"\` }`, stored as `harnesses.yaml` next to `models.yaml` (`func (s *Server) harnessesPath() string`).
- Produces: `func (s *Server) loadHarnessCatalog() (HarnessCatalog, error)` — strict YAML (unknown fields error), missing file → built-in `{claude-code: 8000}`.
- Produces: `func resolveHarnessDefaults(h *spec.Harness, cat HarnessCatalog) (applied bool)` — sets `h.Spec.Model.ThinkingTokens` from the catalogue only when the agent has a model, its own value is 0, the default is > 0, and the default passes the spec bounds (incl. `< MaxOutputTokens`).
- Produces: `GET /api/harness-catalog` → `{harnesses: [{name, displayName, thinkingTokens, agents: <count>, versions: [{runner, image, version}]}]}`; `PUT /api/harness-catalog/{name}` → validates and writes the file atomically (same writer models.yaml uses). **Not** `/api/harnesses`: that path is the agent library (GET bare array used by app.js and harness-form.js; DELETE /api/harnesses/{name} deletes an agent) and stays untouched until the phase-4 rename.

- [ ] **Step 1: Failing tests** (`harnesses_test.go`):
  - `TestHarnessCatalogMissingFileUsesDefault`: no file → claude-code 8000.
  - `TestHarnessCatalogRejects` (table): unknown field, budget 500, budget 300000, duplicate name, unknown harness name → error.
  - `TestResolveAppliesDefault`: agent with local model, no budget → 8000, applied=true.
  - `TestResolveKeepsAgentValue`: agent budget 2048 → stays 2048.
  - `TestResolveSkipsWhenOverMaxOutput`: maxOutputTokens 4000 → not applied.
  - `TestResolveZeroMeansNoCap`: catalogue 0 → not applied.
  - `TestRunSubmitsResolvedBudget`: the doc a fake runner receives parses to thinkingTokens 8000.
  - `TestExplainShowsHarnessBudget`: explain text contains "up to 8,000 tokens per answer" and names the Claude Code harness as its source; with no cap it says Claude Code decides.
- [ ] **Step 2:** run → FAIL.
- [ ] **Step 3:** Implement; the resolved harness is what policy checks, explains and what is marshalled into `doc` (add a round-trip test `parse(marshal(h))` equals `h` for the fields touched). The library file on disk is never rewritten by resolution.
- [ ] **Step 4:** `go test -race ./internal/control ./internal/policy` → PASS.
- [ ] **Step 5: Commit** `feat(control): harnesses.yaml holds each harness's thinking budget default`

### Task 3: The Harnesses page

**Files:**
- Create: `internal/control/web/harnesses.js`
- Modify: `internal/control/web/router.js` (remove the `#/harnesses` → `#/agents` ALIAS and its redirect, ~lines 34 and 112, so the new page is reachable; keep `#/harness/<name>` legacy links redirecting to agents), `internal/control/web/shell.js` (nav item `{ id: "harnesses", label: "Harnesses", href: "#/harnesses", ico: … }` between Runners and Models), `remote_serve.go` (`appFiles += harnesses.js`), `style.css` (info box class if not present), `hack/smoke-web.mjs` (new routes)
- Test: `internal/control/webview_test.go`

- [ ] **Step 1: Failing webview tests:**
  - `TestHarnessesListShowsClaudeCode`: `#/harnesses` lists "Claude Code", versions "local · 2.1.x" from runner status, defaults "Thinking max 8,000", agents count.
  - `TestHarnessDetailSavesBudget`: `#/harnesses/claude-code` Settings tab, set 6000, Save → PUT body thinkingTokens 6000; value 500 shows the bound error and does not save.
  - `TestHarnessDetailVersionsReadOnly`: Versions tab lists runner/image/version; no update action yet (phase 3), a blue info box says how to update today.
  - Smoke routes `#/harnesses`, `#/harnesses/claude-code` both themes.
- [ ] **Step 2:** run → FAIL.
- [ ] **Step 3:** Implement per mockup boards 1 and 2 (list table; detail with Settings and Versions tabs; "What it may do" side card says the budget changes cost and duration, not rights; save bar "Changes apply to the next run of N agents. Schedules pick it up when re-saved."). Codex/pi/OpenCode rows are NOT shown (no fake "planned" rows in the product).
- [ ] **Step 4:** gates (smoke, check, lint, vet) green.
- [ ] **Step 5: Real-app proof:** set the default to 3000 on the page, run write-me-poem (no own budget) once: think-bound 3000 in the mlx-serve log, explain on the agent page names 3,000. Screenshots of list, detail, explain.
- [ ] **Step 6: Commit** `feat(web): a Harnesses page sets each harness's thinking budget`

### Task 4: The agent picks a harness

**Files:**
- Modify: `internal/control/web/harness-form.js` (Basics card: label "Sandbox image" → "Harness", options labelled with `harnessLabel(name, version)` from runner status; the Model card's "Thinking per answer" moves into a blue "From the harness" box under Basics showing the effective value and an override input bound to `spec.model.thinkingTokens`, placeholder "use harness (8,000)")
- Test: `internal/control/webview_test.go`, `internal/control/harnessform_test.go`

- [ ] **Step 1: Failing tests:**
  - `TestAgentFormHarnessPicker`: Basics shows "Harness" with "Claude Code 2.1.x"; no "Sandbox image" label left.
  - `TestAgentFormFromTheHarnessBox`: box shows "Thinking budget 8,000" and a link to `#/harnesses/claude-code`; typing 2048 in the override saves `spec.model.thinkingTokens: 2048`; clearing it removes the field.
  - `TestAgentFormAnthropicModelNote`: with an Anthropic model the box says the budget does not force a fixed budget there (adaptive stays).
- [ ] **Step 2:** run → FAIL. **Step 3:** implement. **Step 4:** gates green.
- [ ] **Step 5: Real-app proof:** override 2048 on write-me-poem, run once, think-bound 2048; screenshot the Basics card.
- [ ] **Step 6: Commit** `feat(web): an agent picks its harness and may override the thinking budget`

### Task 5: ADR and docs

- [ ] Write `docs/adr/00NN-harness-catalogue.md` (catalogue, naming "harness" = agent program, phased rename, the thinking lever and why Anthropic endpoints are excluded). Update `docs/threat-model.md` only if a new trust boundary appears (none expected: the file is the CC's own, the guest export is a non-secret number).
- [ ] **Commit** `docs: ADR for the harness catalogue`
