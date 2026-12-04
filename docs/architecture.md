# Architecture

## Components

```
 ┌──────────── your computer ─────────────┐        ┌──────── server (or local VM) ────────┐
 │                                        │        │                                      │
 │  Control Center (hcc control)          │  SSH   │  Runner (hcc runner, unprivileged)   │
 │  ┌──────────┐  ┌─────────────────────┐ │ tunnel │  ┌──────────┐  ┌──────────────────┐  │
 │  │ Web UI   │──│ API · harness store │─┼────────┼─▶│ scheduler│  │ event/log buffer │  │
 │  └──────────┘  │ secrets vault       │ │  HTTP  │  └────┬─────┘  └──────────────────┘  │
 │                └─────────────────────┘ │  JSON  │       │ policy engine (one per run) │
 └────────────────────────────────────────┘        │  ┌────▼──────────────────────────┐   │
                                                   │  │ privileged helper (tiny)      │   │
                                                   │  │ tap devices · jailer · nft    │   │
                                                   │  └────┬──────────────────────────┘   │
                                                   │  ┌────▼──────────┐   ┌────────────┐  │
                                                   │  │ microVM       │──▶│ egress     │──┼─▶ allowlisted
                                                   │  │ agent runtime │   │ proxy +    │  │   hosts only
                                                   │  │ (no secrets)  │   │ cred broker│  │
                                                   │  └───────────────┘   └────────────┘  │
                                                   └──────────────────────────────────────┘
```

- **Control Center**: the Go backend and the web UI, shipped as one binary
  (`hcc`). It stores harnesses and secrets, installs and upgrades runners,
  and shows queues, logs and costs. It is **not needed at runtime**: runners
  keep working while your laptop sleeps.
- **Runner**: the same binary in runner mode, running as an unprivileged
  user. It owns scheduling, sandbox lifecycle, budgets, the kill switch, and
  buffering of events and logs until the Control Center reconnects.
- **Privileged helper**: the only component with elevated rights. It has a
  minimal, audited API: create or destroy a jailed microVM, its tap device
  and its firewall rules. Nothing else.
- **Sandbox**: one microVM per agent run (see
  [ADR-0001](adr/0001-sandbox-isolation.md)). Its only route out is the
  egress proxy.
- **Egress proxy and credential broker**: these enforce the allowlist
  (by name, then again by resolved IP), and add credentials to outbound
  requests. The agent never holds a secret.
- **Policy engine** (`internal/policy`): the single implementation of
  "is this allowed?", used by every enforcement point.

## Harness lifecycle

```
queued → provisioning → running ⇄ awaiting_approval → succeeded | failed | cancelled | timed_out | over_budget
                              ⇄ waiting
```

`awaiting_approval`: a request is held by an approval gate (ADR-0009).
`waiting`: a live session finished its turn and waits for a message; its VM
and its runner slot stay in place (ADR-0022).

## Plugins

Plugins run on runners, each run in a sandbox of its own with exactly the
permissions of its manifest (see [ADR-0013](adr/0013-plugins-in-sandboxes.md)).
Types: `notifier` (runner events, as JSON lines on stdin) and `mcp-server`
(a stdio MCP server agents can use, ADR-0014). Sandbox providers, agent runtimes and
transports are still part of the core.

## Repository layout

| Path | Purpose |
|---|---|
| `cmd/hcc` | the single binary |
| `internal/spec` | harness spec: types, defaults, strict parsing, validation |
| `internal/policy` | permission decisions, risk rating, plain-language explanation |
| `internal/sandbox` | provider-neutral sandbox interface and validated run spec |
| `internal/sandbox/firecracker` | Firecracker provider: jailer, cgroup v2 limits, kill switch, cleanup |
| `internal/sandbox/vz` | macOS provider with Apple's Virtualization framework: one VM per run, no network device, the proxy on vsock (ADR-0016) |
| `internal/runner` | job queue and state machine, concurrency limit, per-job cancel, kill switch, event stream, schedules and loops (ADR-0008), subagents and their API (ADR-0011), live sessions: their state, log, message inbox and the API the guest talks to (ADR-0022) |
| `internal/cron` | 5-field cron expressions in UTC |
| `internal/helper`, `cmd/hcc-helper` | the only root-side code: start, kill, remove a jail, network links, copy out a jail's disk; validates every argument |
| `internal/budget` | per-job token and cost meter |
| `internal/plugins` | plugin bundles and store, running plugins in their own sandboxes, notifier events (ADR-0013) |
| `internal/mcp` | reads MCP (JSON-RPC) messages: tool calls for approval gates, relaying plugin servers (ADR-0014) |
| `cmd/hcc-guest` | runs inside sandboxes: the MCP plugin shim and the A2A client |
| `internal/tools` | an image's tool catalog: which signed packages a harness may get installed (ADR-0010) |
| `internal/results` | re-packs a guest's results archive into a safe one (ADR-0006) |
| `internal/egress` | per-VM HTTPS (CONNECT) egress proxy enforcing the harness's network policy (ADR-0004); credential broker with a per-job CA (ADR-0005) |
| `internal/credentials` | the broker's store: secrets bound to hosts and headers |
| `internal/control` | Control Center: loopback web UI (embedded, no dependencies) and JSON API, runner list, harness library (ADR-0007) |
| `internal/safetext` | shows agent-written text without letting it drive a terminal or disguise itself |
| `internal/runnerd` | runner daemon: HTTP API on an owner-only Unix socket (jobs, schedules, approvals, a session's events and messages), client (Unix socket or ssh), size-capped console logs, job store and results |
| `deploy/` | systemd unit and install script for runners |
| `hack/firecracker-poc` | standalone proof of concept and e2e test assets |
| `examples/` | example harnesses (tested to stay valid) |
| `docs/` | vision, architecture, threat model, ADRs |
