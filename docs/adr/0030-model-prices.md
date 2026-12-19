# ADR-0030: A model's price is resolved on the Models page and pushed to the runners

- Status: accepted
- Date: 2026-12-19

## Context

A harness's cost budget (`maxCostUSD`) is enforced by the runner's token
meter, and the meter can only count what a model costs. Before this ADR the
price lived on the runner's own settings page, typed per model there, and
the runner's listing of models knew nothing of it: a price set on the
Control Center's models never reached the runner, and a runner's price never
appeared beside the model it belonged to. A price that lives away from the
model is a price nobody sees while choosing one.

A price is accounting, not policy: it changes what a budget counts, never
what an agent may reach. But it arrives from the network (a provider's
listing), it is stored in two places (the Control Center's `models.yaml`
and the runner's config), and it must survive a runner that is busy - a
price edit may never restart a runner mid-job.

## Decision

- **The price belongs to the model, on its connection.** `models.yaml`
  carries, per connection, a `prices` map (model id to input and output USD
  per million tokens) and a `free` mark. The Models page shows the price in
  a column of the model rows; clicking the cell opens an inline editor (the
  two numbers, Save, and Clear when the price is the person's own). The
  runner page's price editor is gone: its card is a read-only note that
  prices are set on the Models page.
- **First hit wins, in one order.** The person's override on the connection;
  then what the provider reports - LiteLLM's `GET /model/info`
  (`input_cost_per_token`/`output_cost_per_token`, times one million) and
  OpenRouter's `/models` (`pricing.prompt`/`pricing.completion`), read
  beside the listing the page already fetches, one call per listing, prices
  only; then the connection marked free ("Free - runs on my own hardware"
  in the edit dialog). A model with none of the three wears "no price ·
  token budget only". A provider's report never hides or reclassifies a
  model, and a listing that answers no prices is simply no prices.
- **A reported price is untrusted input.** It must be finite, at least
  zero, and under 1000 USD per million tokens, or it is ignored and never
  cached. The runner refuses a pushed table the same way again (its own
  bound, 10000 USD per million tokens, at most 64 priced models). A fuzz
  target covers the parsers.
- **The Control Center resolves and pushes; the runner enforces.** The
  resolved table goes to every runner over the runner's own API
  (`PUT /v1/pricing` on its Unix socket, or `hcc runner pricing set` over
  the ssh path), on every change, on every runner connect, and on each
  heartbeat - and only when the table differs from what the runner already
  wears, so an unchanged heartbeat beat is a true no-op: no write, no
  reload. A runner that does not answer keeps the table it has.
- **A price change never restarts a runner.** The privileged side writes
  the table into the config - the CLI over ssh, running as the file's
  owner, or the Control Center for the runner on its own computer, the
  same split as a settings change - and the daemon only swaps the live
  table under a lock; the runner reads the live table when it builds a
  job's meter. A hardened runner's daemon cannot write its own root-owned
  config at all (systemd `ProtectSystem` keeps /etc read-only for it), so
  the file write must not live in the daemon. A job already running keeps
  the price it started with, because the meter holds its own price. The
  table replaces the runner's whole pricing map: a price the Control Center
  did not push is dropped, so the two never disagree about a model.
- **A Control Center that knows no price pushes nothing.** With no
  override, no free mark and no reported price, it holds no knowledge, and
  a push of an empty table would wipe prices a runner holds from elsewhere;
  so it pushes nothing at all.
- **Free means zero, and zero stays known.** A free connection's models are
  pushed as 0/0, not absent: the meter still knows the cost, so "Spent
  today" counts them as $0 instead of losing the figure. A cost budget is
  enforced only for models with a price; for the others only the token
  budget applies, and the UI says so.

## Consequences

- The runner's settings page no longer edits prices; saving another setting
  still carries the table the runner wears, so a save cannot drop it.
- A price edit is visible on every runner within one heartbeat at the
  latest, without a restart and without disturbing running jobs.
- The provider's reported price is a figure on a page and in a budget; it
  grants nothing. `internal/policy` never reads a price, and no risk rating
  moves with one.
- The pushed table is bounded on both sides, so a buggy or hostile listing
  cannot inflate a budget figure into an absurd one, and a runner's config
  cannot grow without bound from pushes.