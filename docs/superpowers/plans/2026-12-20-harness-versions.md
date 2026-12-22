# Harness versions (catalogue phase 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every image says which harness and version it carries, the runner reports it, each job records it, and the UI shows it on the run, the agent and the runner pages.

**Architecture:** The image build writes `harnesses.json` next to the image's `rootfs.ext4`. `runnerd` reads it at start (strict, bounded, validated) into `runner.Config.Harnesses`; `runner.Status` returns it per image, and `Submit` copies the entry for the job's `spec.runtime` onto `Job.RuntimeVersion`. The web UI reads both fields; it never guesses a version.

**Tech Stack:** Go (runner, runnerd), POSIX sh (image builds), plain ES modules (web UI, `h()` helper).

**Spec:** `docs/superpowers/specs/2026-12-20-harness-catalogue-design.md`; mockup https://claude.ai/artifact/LZpR8GQbj8Lr8x75YG2G3A

## Global Constraints

- Naming: in user-facing text "Harness" means the agent program (Claude Code). In code, `spec.runtime` already holds the harness name (`spec.RuntimeClaudeCode = "claude-code"`); do not add new code that calls the agent spec a "harness" in UI text.
- Display name map lives in one place in the web UI: `claude-code` → `Claude Code`; unknown names show as given (through the normal text path, never HTML).
- No version is ever guessed: no manifest → the field is absent and the UI shows nothing (not "unknown 0.0").
- Manifest file: `harnesses.json`, at most 4096 bytes, JSON array of `{"name": string, "version": string}`, unknown fields are an error; name matches `^[a-z0-9][a-z0-9-]{0,39}$`, version matches `^[0-9A-Za-z][0-9A-Za-z.+-]{0,39}$`, at most 8 entries, no duplicate names.
- A bad manifest is logged as a warning and treated as absent; it never stops the runner.
- Tests run on Linux, macOS and Windows (CI); `make check` and `GOOS=windows go vet ./...` locally before handing over.
- Info boxes use the blue style (bg `#17203a`, border `#2c3d6b`) where a hint is shown.

## Review Focus

1. An image without `harnesses.json` (every image built before this change, the `base` image): runner starts, Status has no entry for it, UI shows no version — pinned in Task 2 and Task 4.
2. A manifest that is oversized, malformed, has unknown fields or a hostile name/version (`<script>`, 200 chars, control bytes): ignored with a warning — pinned in Task 2 (table test) and a fuzz target.
3. A job restored after a runner restart keeps the version it ran with, even if the image was updated since — pinned in Task 3.
4. A job whose `spec.runtime` names a harness the image's manifest does not list: no version recorded, job still runs — pinned in Task 3.
5. The agent page for an agent that has never run: shows the version its runner's image carries now, labelled from the runner, not from a run — pinned in Task 4.

---

### Task 1: Image builds write `harnesses.json`

**Files:**
- Modify: `hack/vz/build-in-container.sh` (claude-code section, after `chroot $t /usr/local/bin/claude --version`)
- Modify: `deploy/install-runner.sh` (claude-code image section, next to the `rootfs.ext4` install)
- Test: `hack/vz/build-in-container.sh` has no unit test; verification is the build output below.

- [ ] **Step 1:** In `build-in-container.sh`, when `$CC_VERSION` is set, write `/out/claude-code/harnesses.json` as `[{"name":"claude-code","version":"$CC_VERSION"}]` (one line, mode 0644); when unset, remove a stale one. Include the manifest in what `finish` chowns.
- [ ] **Step 2:** In `install-runner.sh`, install the same file to `$IMAGES/claude-code/harnesses.json` (root:root, 0644) next to `rootfs.ext4`.
- [ ] **Step 3: Verify** (needs Docker; ask the lead before running if Docker is down): `hack/vz/build-images.sh <wt>/tmp/qa-images` then `cat <wt>/tmp/qa-images/claude-code/harnesses.json` → `[{"name":"claude-code","version":"2.1.353"}]`.
- [ ] **Step 4: Commit** `build: images carry a harnesses.json naming the harness and its version`

### Task 2: runnerd reads the manifest; runner reports it

**Files:**
- Create: `internal/runnerd/harnesses.go`, `internal/runnerd/harnesses_test.go`, `internal/runnerd/harnesses_fuzz_test.go`
- Modify: `internal/runner/job.go` (Status), `internal/runner/runner.go` (Config, Status()), `cmd/hcc/runner.go` (wiring), `Makefile` (fuzz list)

**Interfaces:**
- Produces: `type runner.HarnessVersion struct { Name string \`json:"name"\`; Version string \`json:"version"\` }`
- Produces: `runner.Config.Harnesses map[string][]runner.HarnessVersion` (image name → entries)
- Produces: `runner.Status.Harnesses map[string][]runner.HarnessVersion \`json:"harnesses,omitempty"\``
- Produces: `func runnerd.ReadHarnessManifest(rootfs string) ([]runner.HarnessVersion, error)` — reads `filepath.Join(filepath.Dir(rootfs), "harnesses.json")`; missing file → `nil, nil`.
- Produces: `func (c *Config) Harnesses(log *slog.Logger) map[string][]runner.HarnessVersion` — calls the reader per image, logs and skips errors.

- [ ] **Step 1: Write the failing tests** in `harnesses_test.go`:
  - `TestReadHarnessManifestValid`: file `[{"name":"claude-code","version":"2.1.353"}]` → one entry, equal values.
  - `TestReadHarnessManifestMissing`: no file → `nil, nil`.
  - `TestReadHarnessManifestRejects` (table): `{}` (not array), unknown field `"x":1`, name `"Claude Code"`, name `"<b>"`, version `"2.1.353\n"`, version 41 chars, 9 entries, duplicate name, 4097 bytes → each returns an error.
  - In `internal/runner`: `TestStatusReportsHarnesses`: Config with `Harnesses: {"claude-code": {{"claude-code","2.1.353"}}}` → `Status().Harnesses["claude-code"][0].Version == "2.1.353"`.
- [ ] **Step 2:** `go test ./internal/runnerd ./internal/runner -run 'Harness' -v` → FAIL (undefined).
- [ ] **Step 3:** Implement: decoder with `DisallowUnknownFields`, `io.LimitReader(f, 4097)` and size check, regexes from Global Constraints. `Status()` copies the map (no aliasing). Wire `Harnesses: cfg.Harnesses(log)` in `cmd/hcc/runner.go` next to `Tools: catalogs`.
- [ ] **Step 4:** Add `FuzzReadHarnessManifest` (bytes → write temp file → call; must not panic; any accepted entry matches both regexes) and add it to `make fuzz`.
- [ ] **Step 5:** `go test -race ./internal/runnerd ./internal/runner` → PASS; `go test ./internal/runnerd -run='^$' -fuzz=FuzzReadHarnessManifest -fuzztime=30s` → no failure.
- [ ] **Step 6: Commit** `feat(runner): report which harness and version each image carries`

### Task 3: Each job records its harness version

**Files:**
- Modify: `internal/runner/job.go` (Job), `internal/runner/runner.go` (`Submit`), tests in `internal/runner/runner_test.go`, `internal/runnerd/store_test.go` (restore)

**Interfaces:**
- Consumes: `runner.Config.Harnesses` (Task 2)
- Produces: `Job.RuntimeVersion *HarnessVersion \`json:"runtime,omitempty"\``

- [ ] **Step 1: Write the failing tests:**
  - `TestSubmitRecordsRuntimeVersion`: image `claude-code` with manifest entry `claude-code 2.1.353`, spec runtime `claude-code` → job's `RuntimeVersion` = `{claude-code, 2.1.353}`.
  - `TestSubmitWithoutManifestRecordsNothing`: no entry → `RuntimeVersion == nil`, job queued normally.
  - `TestSubmitRuntimeNotInManifest`: manifest lists only `other` → `nil`, job queued.
  - `TestRestoredJobKeepsRuntimeVersion` (store round trip): a saved job with `2.1.310`, runner now configured with `2.1.353` → restored job still says `2.1.310`.
- [ ] **Step 2:** run them → FAIL.
- [ ] **Step 3:** In `Submit`, look up `r.cfg.Harnesses[h.Spec.Sandbox.Image]` for the entry whose `Name == h.Spec.Runtime`; store a copy on the job at creation. Nothing else reads it.
- [ ] **Step 4:** `go test -race ./internal/runner ./internal/runnerd` → PASS.
- [ ] **Step 5: Commit** `feat(runner): every job records the harness version it ran with`

### Task 4: The UI shows the harness and version

**Files:**
- Modify: `internal/control/web/format.js` (display name), `internal/control/web/agent.js` (header line near line 851 "runs on"), `internal/control/web/runners.js` (runner page, images section), the run page header (where a single run's runner is shown in `agent.js`/`session.js`)
- Test: the existing webview tests for these pages (`internal/control/*_test.go` that load the pages with a fake runner)

**Interfaces:**
- Consumes: `job.runtime` `{name, version}` and `status.harnesses[image]` (Tasks 2–3)
- Produces: `export function harnessLabel(name, version)` in `format.js` → `"Claude Code 2.1.353"`; name without a known display name → the name as given; no version → the name alone; no name → `""`.

- [ ] **Step 1: Write the failing tests:**
  - Unit (JS test file or Go webview test, whichever the repo uses for `format.js`): `harnessLabel("claude-code","2.1.353") === "Claude Code 2.1.353"`, `harnessLabel("x-y","1") === "x-y 1"`, `harnessLabel("claude-code") === "Claude Code"`, `harnessLabel() === ""`.
  - Webview: agent header with a job carrying `runtime: {claude-code, 2.1.353}` shows the text `Claude Code 2.1.353` after "runs on local".
  - Webview: agent never run, runner status `harnesses: {"claude-code": [...2.1.353]}`, agent image `claude-code` → header shows `Claude Code 2.1.353`.
  - Webview: runner without `harnesses` in status → header shows no harness text and no "undefined".
  - Webview: runner page lists each image with its harness label.
- [ ] **Step 2:** run them → FAIL.
- [ ] **Step 3:** Implement with `h()` only. The header part is `· Claude Code 2.1.353` after the runner name; the run's own version wins over the runner's current one.
- [ ] **Step 4:** `make check` and `GOOS=windows go vet ./...` → green.
- [ ] **Step 5: Real-app check (mandatory before reporting):** rebuild into `tmp/qa-u/hcc`, run the throwaway runner with the images from `tmp/qa-images`, start `write-me-poem` once on CC `:7898` with Qwen4, and screenshot: agent header, run page, runner page. Report the screenshots and the job's `runtime` field from `/v1/jobs/<id>`.
- [ ] **Step 6: Commit** `feat(web): the run, agent and runner pages show the harness and its version`
