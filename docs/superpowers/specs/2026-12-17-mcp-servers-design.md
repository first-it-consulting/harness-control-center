# MCP servers: one catalogue, the standard config format, safe by default

Status: done in #93 (dbea129).

- Date: 2026-12-17
- Status: approved
- Follows: ADR-0013 (plugins in sandboxes), ADR-0014 (MCP), ADR-0019 (credential store), ADR-0020 (secrets the agent reads)

## Intent

Agents should be able to use the MCP servers people actually use, configured
the way every MCP client documents them (the `mcpServers` block of Claude
Desktop, Claude Code and most server READMEs), without giving up hcc's bar:
deny by default, least privilege, every grant visible in `hcc explain`.

Today hcc knows two kinds: a remote server by https `url`, and an installed
`mcp-server` plugin (a stdio server in its own sandbox, installed with
`hcc plugin install` on the command line only). The most common kind, a
stdio server started from a package (`npx -y @scope/server`, `uvx pkg`) with
`command`/`args`/`env`, cannot be expressed. The web UI can only type a URL
per agent, and plugins cannot be chosen at all.

The person expects to collect many servers (50, 100 or more), so neither
the configuration nor the picking may assume a short list.

## Plugins and MCP servers: what is what

- An **MCP server** is something an agent *uses*: a set of tools spoken over
  the MCP protocol. It is a role, not a way of packaging code.
- A **plugin** (ADR-0013) is a way of *packaging and running own code* on a
  runner: a folder with `plugin.yaml` and files, installed with a checksum
  confirmation, run in a sandbox of its own with exactly the permissions of
  its manifest. A plugin has one of two types:
  - `notifier`: reacts to events of the runner (`job.ended`,
    `job.awaiting_approval`, `schedule.paused`), e.g. to send a message.
    No agent uses it; it extends hcc itself.
  - `mcp-server`: a stdio MCP server whose code ships in the plugin folder.
- So the two overlap only in `mcp-server` plugins. After this change:
  - **MCP servers** (the catalogue) are everything an agent can use, in
    three kinds by where the code comes from: *remote* (a URL), *package*
    (`npx`/`uvx`, fetched from its registry), *plugin* (own code installed on
    the runner).
  - **Plugins** stay the way to install own code on a runner; an
    `mcp-server` plugin shows up in the catalogue as an MCP server of kind
    *plugin*, a `notifier` plugin does not (it is not for agents).

## Goals

- Accept the standard MCP server configuration: stdio (`command`, `args`,
  `env`, `cwd`), streamable HTTP (`type: "http"`, `url`, `headers`) and SSE
  (`type: "sse"`, `url`, `headers`). Pasting an `mcpServers` JSON block
  from a README works.
- A central catalogue in the Control Center: define a server once, use it
  in many agents, see where it is used, its risk and its tools.
- Picking servers and tools scales to hundreds: search, filters, multi-select.
- Everything in the web UI (UI-first rule), including installing and
  removing plugins.
- Every server's grant shows in `hcc explain` and the risk rating.

## Non-goals

- Server-to-client requests (sampling, elicitation) stay unrelayed (ADR-0014).
- No container runtimes (`docker run …` servers) in a sandbox.
- No public registry/marketplace browsing in this round.

## Anti-goals (a failure even if it works)

- A token from `env` or `headers` reaching the agent's sandbox without being
  rated and explained as a secret the agent can read.
- A server fetching unpinned code at every run without the person being told.
- A runner opening a listening port.
- Two configuration paths that the runner interprets differently.

## Approaches considered

1. **Catalogue in the Control Center, standard format, resolved to one
   runner contract (chosen).** The Control Center keeps server definitions
   like it keeps models and credentials. An agent references them by name;
   when a job starts, the Control Center resolves the reference into a full
   inline definition, so the runner sees one shape only. Scales, matches how
   Models already work, one place to see risk and usage.
2. **Inline per agent only, in the standard format.** Simplest, no new page,
   but the same server is configured (and its token entered) in every agent,
   and nothing shows where a server is used. Fails the "100 servers" case.
3. **Keep plugins as the only local kind, extend `url` with headers.**
   Smallest change, but every npx/uvx server would need a hand-written
   plugin manifest and archive. Not the standard format the person asked for.

## Design

### 1. The format

A catalogue entry is a standard `mcpServers` entry plus hcc's own keys
(always optional, always with safe defaults):

```yaml
# <config dir>/mcp-servers.yaml in the Control Center
servers:
  github:
    command: npx
    args: ["-y", "@modelcontextprotocol/server-github@2025.4.8"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: { secret: github-pat }   # never a literal
    # hcc keys
    run: own-sandbox            # own-sandbox (default) | agent-sandbox
    egress: [api.github.com]    # what the server itself may reach
    sandbox: { memoryMiB: 512 }
  jira:
    type: http
    url: https://jira.example.com/mcp
    headers:
      Authorization: { credential: jira-token }               # broker adds it
  notes:
    plugin: notes-mcp           # an installed plugin archive (ADR-0013)
```

- Literal secrets are refused in `env` and `headers`: a value is either a
  plain non-secret string or a reference (`{secret: …}` from the ADR-0020
  store, `{credential: …}` from the ADR-0019 credential store). Pasted JSON
  with literal tokens is imported by moving each value into the store
  (write-only, as today) and replacing it with a reference; the import
  screen says so.
- `type` absent with `command` set means stdio, as in the standard.
- Unknown keys are errors (strict parsing, as every spec in hcc).

### 2. The agent's side

```yaml
mcp:
  servers:
    - name: github                   # catalogue reference
      tools: [search_issues, get_issue]
    - name: scratch                  # inline, same fields as the catalogue
      command: uvx
      args: ["mcp-server-time==0.6.2"]
```

- `name` alone refers to the catalogue. Inline definitions stay allowed so a
  harness file is still self-contained for `hcc run --ssh` without a Control
  Center. The existing `url` and `plugin` forms stay valid unchanged.
- The Control Center resolves references before submitting a job; the runner
  only ever sees inline definitions (one contract, one parser,
  `internal/spec`). A reference to a missing server is a spec error.

### 3. Where a stdio server runs

- **own-sandbox (default):** a VM of its own per job, built exactly like a
  plugin run today (ADR-0013): its own egress proxy with its own `egress`
  allowlist, its own credential broker, started on first use, stopped with
  the job, relayed to the agent at `/hcc/v1/mcp/<name>` on the agent's
  proxy. The agent never sees the server's files, env or network. Costs a
  plugin VM slot (`maxPluginVMs`), as today.
- **agent-sandbox (opt-in):** Claude Code starts the server itself inside
  the agent's VM. Cheaper and simpler for harmless helpers, but the server's
  egress joins the agent's allowlist and its env is readable by the agent.
  Rated at least medium; with any secret in `env`, high (ADR-0020 applies).

Tool allowlists and approval gates are enforced only for own-sandbox servers
(the runner's relay, ADR-0014 path). Inside the agent's own VM nothing can
enforce them: the agent can start the server's program directly, around any
filter. So an agent-sandbox server with a tool list or a gate is a spec
error ("cannot be enforced in the agent's sandbox: run it in its own"), and
its explanation says the agent may call every tool it offers.

### 4. Packages (npx, uvx)

- Launchers supported in v1: `npx` (Node) and `uvx` (Python), plus any
  program from the image or the tool catalogue (ADR-0026).
- The package registry is added to the server's own egress only
  (`registry.npmjs.org`; `pypi.org` and `files.pythonhosted.org`), said in
  the explanation.
- Pinning: a version is required in the UI (`pkg@1.2.3`, `pkg==1.2.3`); an
  unpinned package is accepted only from YAML, warned about, and rated
  medium ("fetches whatever the newest version is at every run").
- Phase 2: the runner caches each pinned package and records its SHA-256 at
  first fetch; later runs verify it (trust on first use), so a republished
  version cannot change silently.

### 5. Secrets and credentials

- Remote (`http`/`sse`) headers: credentials only, added by the broker for
  the server's host; never in any VM. Unchanged rule of ADR-0019.
- stdio `env` secrets in own-sandbox: delivered to the server's VM only.
  The agent cannot read them; the server can send them where its own egress
  allows. Rated medium, explained per server.
- stdio `env` secrets in agent-sandbox: a secret the agent reads (ADR-0020):
  high, masked in the console.

### 6. Tools

- The catalogue page's "Test" connects to the server once (for stdio: a
  short own-sandbox run) and stores its `tools/list` (names, descriptions)
  with the server's version. The agent's tool picker is fed from it.
- Enforcement is unchanged: `policy.AllowsMCPTool`, filtered `tools/list`,
  refused calls (ADR-0014).

### 7. Risk and explanation (fits the four tiers of the risk-levels change)

| Server | Tier it adds |
|---|---|
| remote, named https host, no credential | low |
| remote with a credential for its host | low |
| own-sandbox stdio, no egress, no secret | safe |
| own-sandbox stdio, pinned packages / named egress | low |
| own-sandbox stdio, unpinned package or wildcard egress | medium |
| own-sandbox stdio with an env secret | medium |
| agent-sandbox stdio | medium |
| agent-sandbox stdio with an env secret | high |
| SSE (`type: sse`) | as remote; tool lists and gates refused |

`hcc explain` names every server, where it runs, what it may reach, which
secrets it holds and which tools the agent may call.

### 8. Web UI

- **Setup › MCP servers** (new, next to Models): table with search and
  filters (kind: local/remote/plugin, where it runs, risk, runner), columns
  Name, Kind, Where it runs, Risk, Tools, Used by. Row opens the server's
  page; ⋯ offers Edit, Test, Remove.
- **Add MCP server**: three ways - a form per transport, "Paste config"
  (an `mcpServers` JSON block, previewed with what it means before saving),
  and "Install plugin" (upload a plugin folder as a zip; the same checksum
  confirmation as `hcc plugin install`).
- **Server page**: tabs Overview (explanation, risk), Settings, Tools,
  Used by.
- **Agent Settings › MCP servers**: only the servers the agent uses, one row
  each (name, kind, risk, "3 of 14 tools", ⋯ Choose tools / Remove), and
  "+ Add MCP server": a ⌘K-style picker with search over names, descriptions
  and tool names, filters, multi-select ("Add 3"). Servers that cannot run
  on the agent's runner (missing plugin) are shown greyed with the reason.
  "Choose tools" is a searchable checklist with All/None.
- **Runner page**: the Plugins card becomes a line linking to the catalogue
  filtered to that runner.

## Phases

1. Format, catalogue file and API, Control Center resolution, own-sandbox
   stdio with npx/uvx, remote headers via credentials, risk/explain, the
   MCP servers page, the agent picker, paste-config import. ADR + threat
   model.
2. agent-sandbox placement, plugin upload in the
   web UI, package cache with SHA-256 pinning.

## Constraints

- `internal/policy` stays the single decision point; the relay, the proxy
  and the guest filter ask it.
- Strict parsing, fuzz targets for the new parser and the JSON import.
- Linux (Firecracker) and macOS (vz) behave the same; CI on three OSes.
- Existing harnesses with `url`/`plugin` keep working byte for byte.

## Left to the builder

- File layout of the catalogue and the API routes.
- How the "Test" run reports a failing server.
- Exact wording in the UI and in `hcc explain`.

## Decisions by the person (2026-12-17)

1. **agent-sandbox placement exists, as an opt-in** (phase 2), rated at
   least medium; own-sandbox stays the default. Tool lists and gates are
   refused there (they cannot be enforced inside the agent's VM).
2. **Both forms are allowed in harness files**: catalogue references by name
   and inline definitions (self-contained files for `hcc run --ssh`). The
   Control Center resolves references; the runner sees inline only.
3. **SSE is supported without tool lists and approval gates**: an SSE server
   with either is a spec error, and the explanation says the agent may call
   every tool it offers. Streamable HTTP keeps both.
