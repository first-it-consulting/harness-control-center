# ADR-0031: The harness catalogue holds each harness's defaults, and the thinking budget is the harness's lever

- Status: accepted
- Date: 2026-12-21

## Context

A harness is the agent program that runs in the sandbox - claude-code today,
more later. Until now every setting a harness governs lived on each agent: the
thinking budget was typed per agent on the agent form, so two agents on the
same harness could disagree about how long the program thinks, and the version
of the program each runner's image carries was invisible, so a person could not
tell which harness a run had used.

The thinking budget is a property of the harness, not of the agent: it is the
knob the harness version honours (found by the 2026-12-20 effort tests on
Claude Code 2.1.353), and it changes cost and duration, never what an agent may
reach. But it is enforced inside the sandbox - the guest `init` exports the
knobs - so where the budget lives, and who may override it, is a policy
decision worth writing down.

## Decision

- **"Harness" means the agent program.** The word now names the program that
  runs in the sandbox, not the agent spec. The code's older use of "harness"
  for the agent spec is renamed to "agent" step by step in a later phase; file
  names, API paths and the YAML stay readable during the transition, so
  `/api/harnesses` (the agent library) is untouched while the new catalogue
  lives at `/api/harness-catalog`.
- **The catalogue is `harnesses.yaml`, next to `models.yaml`.** It holds, per
  harness, the defaults every agent of that harness starts from - the thinking
  budget today. The Control Center resolves the defaults into the spec it
  checks, explains and submits, so the runner and `hcc explain` see the
  effective values while the stored file keeps only what a person changed.
- **The thinking budget is the harness's lever, and an agent may override it
  for itself alone.** The Basics card's picker chooses the harness; the blue
  "From the harness" box shows the budget the harness gives, links to the
  harness page, and offers the one override (`spec.model.thinkingTokens`). An
  agent that sets its own value keeps it; the catalogue default applies only
  where the agent set none.
- **Anthropic's API is excluded from the capability override.** The guest
  exports `CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking` beside
  `MAX_THINKING_TOKENS` only for endpoints that are not Anthropic's: newer
  Anthropic models reject `budget_tokens` with a 400. At Anthropic - or with no
  endpoint, the runtime's own default - Claude Code thinks adaptively on its
  own and a fixed cap would change that for an agent nobody configured it for;
  an agent's own value still applies there.
- **A version is read, never guessed.** The image build writes a
  `harnesses.json` manifest into each image; the runner reads it at start and
  returns it in its info API, so the picker and the run pages name the harness
  and the version the image actually carries.
- **Supervision and subagents follow the same default.** A supervised member
  or subagent resolves the catalogue default into its own document as well:
  a helper shares its parent's effective budget. A member never runs uncapped
  while its supervisor is capped, nor capped while its supervisor is not.
- **The budget is cost and duration, not rights.** It appears in `hcc explain`
  as a plain line and moves no risk rating; `internal/policy` never reads it.

## Consequences

- Two agents on the same harness agree about how long the program thinks
  unless one deliberately overrides it, and the override says on its face what
  it falls back to.
- The catalogue file is the Control Center's own and the value the guest
  exports is a non-secret number, so no trust boundary changes and
  `docs/threat-model.md` is untouched.
- A malformed `harnesses.yaml` never stops a run: the run path falls back to
  the built-in default with a warning, and the Harnesses page shows the error.
- The rename to "agent" is still ahead. Until it lands, "harness" means the
  program on the pages and the spec in the code, and the two are told apart by
  context.