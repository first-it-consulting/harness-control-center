# Harness catalogue — design

Date: 2026-12-20. Approved by the user from the mockup
https://claude.ai/artifact/LZpR8GQbj8Lr8x75YG2G3A ("mach das so").

## Why

The runner only provides the runtime environment (the VM image). The agent
program inside it (today always Claude Code 2.1.310) and its settings are
scattered: `spec.model.thinkingTokens` on the model card, the rest hard-coded
in the guest `init`. Overnight runs "thought endlessly" because Claude Code
sends adaptive thinking with effort `high` and hcc offers no working knob
(MAX_THINKING_TOKENS is ignored with adaptive thinking; CLAUDE_EFFORT is
ignored by 2.1.310). After Claude Code, hcc must run other harnesses (Codex,
pi, OpenCode, ...), so the settings need a home per harness, not one shared
schema bent to fit all.

## Goals

- A new SETUP menu item **Harnesses**, a catalogue like Models and MCP servers.
- Per harness: typed settings (Claude Code: effort, thinking budget, max
  turns, output per answer) as defaults for every agent using it.
- Each runner reports which harnesses (name + version) its images carry; the
  catalogue shows the version per runner and whether a newer release exists.
- The agent's Basics card picks a **Harness** (replacing "Sandbox image"),
  filtered to what the chosen runner has; it shows what comes from the harness
  and allows a per-agent override.
- Each run records the harness name and version it used; the run page shows it.
- Versions tab: newest release, update policy, per-runner update.
- The blue info box (bg `#17203a`, border `#2c3d6b`) is the style for hints.

## Non-goals (this design)

- A second harness implementation (Codex etc.): only the neutral shape.
- Free env variables for the agent runtime: `CLAUDE_*` stays reserved.

## Anti-goals

- A harness setting that changes rights without showing in `hcc explain`.
- A settings knob in the UI that the harness version in use ignores (the
  thinking-budget lesson): every knob is proven end to end on a real run
  before it ships.

## Decisions

- **Naming (user's choice, way 2):** "Harness" means the agent program. The
  code's current use of "harness" for the agent spec is renamed to "agent"
  step by step (own phase; file names, API paths and YAML stay readable during
  the transition).
- **Storage:** `harnesses.yaml` next to `models.yaml` in the Control Center
  dir holds per-harness defaults. The agent spec gains
  `runtime: {name: claude-code, <overrides>}`; only overrides are stored. The
  Control Center resolves defaults + overrides into the spec it sends, so the
  runner and `hcc explain` see the effective values. `spec.model.thinkingTokens`
  stays accepted as a deprecated alias that maps to the runtime's thinking
  budget.
- **Version reporting:** the image build writes a `harnesses.json` manifest
  into each image (`[{"name":"claude-code","version":"2.1.353"}]`); the runner
  reads it at start and returns it in its info API. No version is guessed.
- **Guest:** `init` maps the task's runtime settings to the knobs the harness
  version honours (found by the 2026-12-20 effort tests on CC 2.1.353).
- **Update:** a runner update rebuilds the image next to the old one, waits
  for running jobs (like runner updates do), keeps the old image for one
  rollback. Mac needs Docker for the build; Linux uses the deploy path.
- **Policy:** effort/budget/turns change cost and duration, not rights; they
  appear in `hcc explain` as plain lines, not in the risk rating.
- An ADR records the catalogue and the naming decision.

## Phases

1. Version manifest + runner info + run records harness version + version shown
   on the run and agent pages.
2. Catalogue page, `harnesses.yaml`, `spec.runtime`, Basics card picker,
   overrides, explain lines, guest mapping (only knobs proven to work).
3. Versions tab with per-runner update and update policy.
4. Internal rename harness → agent.

## Left to the builder

Exact API shapes, file layout of the new page, the migration test fixtures.
