# Claude Code: the knobs it honours

Reference, not an ADR: what the agent program in the `claude-code` image
actually reads, so a setting hcc offers is one the program acts on.

Two sources, both checked 2026-12-22:

- **The program.** `@anthropic-ai/claude-code-linux-arm64-musl@2.1.354`
  (shasum `0c11890b685b8666ff5b9e213f6a95b289900c6b`), the version the images
  carry. Method: the strings in the bundle. It is a linux/musl binary, so it
  was not run here; every 2.1.354 claim below is a string in it. Two
  behaviours are marked *2.1.351* because they came from the host's own CLI,
  which answers a bad value the same way.
- **Anthropic's docs.** The *Effort* page at
  `platform.claude.com/docs/en/build-with-claude/effort`, fetched 2026-12-22.

Where the two disagree, both are quoted below and neither is resolved here.

## Effort

How hard the program reasons per answer. Three ways in, one on the wire:

| way | name |
|---|---|
| environment | `CLAUDE_CODE_EFFORT_LEVEL` |
| command line | `--effort <level>` |
| settings file | `effortLevel` |
| the request | `output_config.effort` in the messages body |

- **Values:** `low`, `medium`, `high`, `xhigh`, `max`. *2.1.351* prints them
  verbatim on a bad value: `Valid values: low, medium, high, xhigh, max.`
  2.1.354 carries `effort.xhigh.name` and `xhigh_effort`, and its embedded API
  notes name `xhigh` and `max`. The docs page lists the same five.
- **A bad value does not fail.** *2.1.351* warns
  `Unknown --effort value '<x>' (set by CLAUDE_CODE_EFFORT_LEVEL)` and carries
  on with the default. hcc's own validation is therefore the strict one; the
  program would silently downgrade.
- **Precedence.** The bundle says an environment variable or an `effortLevel`
  in the settings "still takes precedence, as it does over any picker
  default", and that a per-model `maxEffort` clamps anything above it, "on
  every provider including Bedrock, Vertex and Foundry". A model may cap the
  level hcc asks for; hcc cannot see that cap.
- **A thinking budget is a per-model question, not an effort-level one.**
  Anthropic's docs treat the two as independent; the program's own embedded
  notes say the newer models refuse a budget outright, at every effort.
  Neither ties a refusal to `xhigh` or `max`, so hcc refuses nothing on that
  pairing.

## Turns

- `--max-turns <turns>` bounds the agent loop; the run ends with
  `the run reached its --max-turns limit`.
- *2.1.351* accepts it and validates the argument:
  `option '--max-turns <turns>' argument 'bogus' is invalid. must be a number`.
- **It is hidden from `claude --help`** - the flag is not listed there. A
  person reading the help will not find it, so the UI has to explain it.
- The result subtype is `error_max_turns`, beside `error_during_execution`,
  `error_max_budget_usd` and `success`.

- Every run prints `--output-format stream-json --verbose`, so a run stopped
  at the limit still shows what it did. With `text` it printed nothing but
  `Error: Reached max turns (N)`, which images built before still do: the
  runner and the page read both.

## Bases

- Two npm packages carry the program: `claude-code-linux-<arch>-musl` for
  Alpine and `claude-code-linux-<arch>`, linked against glibc, for Wolfi
  (`spec.sandbox.base: wolfi`, ADR-0035). They have the same version and
  different checksums.
- *2.1.353*: both start with the same init and give the same stream-json. The
  image is called `claude-code-wolfi` and is built on a runner when its owner
  adds it (Harnesses, Claude Code, Versions).

## What hcc sets today

`deploy/images/common.sh` and `deploy/images/claude-code/init`:

| setting | when |
|---|---|
| `MAX_THINKING_TOKENS` | whenever the job carries a thinking budget |
| `CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking` | only outside `api.anthropic.com` |
| `CLAUDE_CODE_EFFORT_LEVEL` | whenever the harness names an effort |
| `CLAUDE_CODE_MAX_CONTEXT_TOKENS` | when the model's window is known |
| `CLAUDE_CODE_MAX_OUTPUT_TOKENS` | when the job carries an output cap |

At Anthropic's API the guest therefore sets `MAX_THINKING_TOKENS` and nothing
else about thinking: no capability override, and no `budget_tokens` of hcc's
own - the cap is a variable the program reads, and what it makes of it there
is the program's business. The capability override is the part gated on
Anthropic's API, not the budget. The Control Centre applies the *harness
default* budget only to endpoints that are not Anthropic's
(`internal/control/harnesses.go`), but an agent's own
`spec.model.thinkingTokens` travels to every endpoint.

## Not verified

- **Anthropic's API.** Nothing about it here was checked against a call: no
  test credential exists and the user's must not be used. hcc runs local
  models.
- Whether a local model honours `output_config.effort` at all, and what
  Claude Code does with `MAX_THINKING_TOKENS` on one.
- Whether Claude Code puts the level on the wire at all for an endpoint that
  is not Anthropic's. The guest sets `CLAUDE_CODE_EFFORT_LEVEL` and the agent
  prints it back, which is verified; what the program then sends in the
  messages body was not observed, because the egress proxy logs no request
  bodies. The UI hint therefore states only the verified half.
