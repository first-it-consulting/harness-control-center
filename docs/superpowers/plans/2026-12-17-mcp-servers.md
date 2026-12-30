# MCP servers (phase 1) Implementation Plan

Status: done in #93 (dbea129).

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Agents use MCP servers in the standard `mcpServers` format (stdio from a pinned package, streamable HTTP, SSE, or a plugin), picked from a catalogue in the Control Center, with every grant explained and rated.

**Architecture:** `internal/spec` learns the standard fields on `MCPServer` and a JSON import. The Control Center keeps a catalogue (`mcp-servers.yaml`) and resolves `name`-only references into inline definitions before any check or submit, so the runner sees one shape. On the runner, an inline stdio server becomes a synthetic `mcp-server` plugin (no files) and runs through the existing ADR-0013/0014 machinery (own VM, own proxy, relay at `/hcc/v1/mcp/<name>`).

**Tech Stack:** Go (stdlib, existing packages), plain ES modules in `internal/control/web` (no build step, `h()` only), POSIX sh guest init.

**Spec:** `docs/superpowers/specs/2026-12-17-mcp-servers-design.md`

**Prerequisite:** start from `main` after the UI redesign and `feat/risk-levels` (four tiers `RiskSafe..RiskHigh`, explicit tier rules) are merged. Branch `feat/mcp-servers`, worktree `tmp/wt-mcp-servers`.

## Global Constraints

- Phase 1 only: own-sandbox stdio, remote http/sse, plugin. `run: agent-sandbox` is parsed and refused with "runs in the agent's sandbox: not available yet" (phase 2).
- Strict parsing: unknown keys are errors, in YAML and in the JSON import.
- No literal secret in `env` or `headers`: values are plain strings (non-secret) or references `{secret: NAME}` (env) / a `credential: NAME` (remote). The import moves literals into the stores.
- `type` absent + `command` set = stdio; `type` is one of `stdio`, `http`, `sse`.
- Launchers in v1: `npx` and `uvx`, plus any program of the image or tool catalogue. Registry egress is added to the server's own sandbox only: `registry.npmjs.org` (npx); `pypi.org`, `files.pythonhosted.org` (uvx).
- Pinned = npx `pkg@X.Y.Z` (exact semver, no range/tag), uvx `pkg==X.Y.Z`. The UI requires a pin; YAML accepts unpinned with a warning and medium risk.
- SSE servers: a tool list or an approval gate naming them is a spec error ("SSE cannot be filtered: drop the tool list or use streamable HTTP").
- Existing `url`/`plugin` harnesses keep working byte for byte (tests against today's behavior stay green unchanged).
- `internal/policy` is the only decision point; relay/proxy ask it.
- No `innerHTML`; CSP unchanged; phone 390x844 and both themes for every new page.
- ADR number: the next free one after risk-levels (expected ADR-0029). Threat model updated in the same commit as the ADR.
- Local gates before the single push: `golangci-lint cache clean`, `make check`, `make fuzz FUZZTIME=10s`, `GOOS=windows go vet ./...`, `make e2e-vz` (init is touched), plus `make e2e E2E_HOST=hcc-dev` after `make deploy-runner`.

## Review Focus

1. A pasted README block with a literal token (`"GITHUB_TOKEN": "ghp_…"`) must never be stored in `mcp-servers.yaml`, a harness, a log or an API answer: it lands write-only in the secret store and the entry holds `{secret: …}` (test in Task 2 and Task 6).
2. A catalogue entry renamed or deleted while agents and schedules reference it: check/submit fail with "MCP server <n> is not in the catalogue", the Agents list shows the agent as invalid; deleting asks first and names the agents using it (Task 6, Task 8).
3. `args` that smuggle a second package or a flag (`["-y", "evil@1.0.0", "@scope/server@1.2.3"]`, `--registry=https://evil`) must not count as pinned or slip the registry: only the first non-flag argument is the package, any `--registry`/`--index-url`/`--extra-index-url` flag is a spec error (Task 1).
4. A tool list on an inline stdio server is enforced exactly like on a plugin server (refused call never reaches the server) — it runs through the same relay (Task 4).
5. A schedule created before the catalogue entry changed keeps the definition it was confirmed with (the resolved document is what is stored), and the UI says the agent's catalogue entry is newer (Task 6).

---

### Task 1: The standard fields in `spec.MCPServer`

**Files:**
- Modify: `internal/spec/spec.go` (`MCPServer`, ~l.139)
- Modify: `internal/spec/validate.go` (`validateMCP`, ~l.339), `internal/spec/defaults.go`
- Create: `internal/spec/mcppackage.go`
- Test: `internal/spec/mcp_test.go`

**Interfaces:**
- Produces:
  - `MCPServer` fields (YAML names): `name`, `type` (`Type string`), `url`, `plugin`, `command string`, `args []string`, `env map[string]EnvValue`, `cwd string`, `run string` (`own-sandbox`|`agent-sandbox`, default `own-sandbox`), `egress []string`, `sandbox *PluginSandbox`, `credential string`, `tools []string`.
  - `type EnvValue struct { Value string; Secret string }` with custom YAML/JSON unmarshal: a scalar is `Value`, a map `{secret: NAME}` is `Secret`; anything else is an error.
  - `func (s MCPServer) Transport() string` → `"stdio"|"http"|"sse"|"plugin"`.
  - `type MCPPackage struct { Launcher, Name, Version string; Pinned bool }`; `func (s MCPServer) Package() (MCPPackage, bool)`.
  - `func (s MCPServer) RegistryHosts() []string`.

- [ ] **Step 1: Write the failing tests** — table test `TestMCPServerStandardFields` with these cases and exact errors:
  - stdio `command: npx, args: ["-y","@modelcontextprotocol/server-github@2025.4.8"]` → valid, `Transport()=="stdio"`, `Package()=={npx, @modelcontextprotocol/server-github, 2025.4.8, true}`, `RegistryHosts()==["registry.npmjs.org"]`.
  - `uvx mcp-server-time==0.6.2` → pinned; `uvx mcp-server-time` → valid, `Pinned:false`.
  - `npx -y pkg@latest`, `pkg@^1.2.0`, `pkg@1` → `Pinned:false`.
  - `args: ["-y","evil@1.0.0","@scope/s@1.2.3"]` → `Package().Name=="evil"` (first non-flag), and a second package-looking arg is fine (it is an argument to the first).
  - `--registry=https://x`, `--index-url`, `--extra-index-url` anywhere in args → error `spec.mcp.servers[0].args: may not choose a package registry`.
  - more than one of `url`/`plugin`/`command` → error `exactly one of url, plugin or command`.
  - `type: http` without `url`, `type: stdio` with `url` → errors naming the field.
  - `env: {TOKEN: "ghp_x"}` → valid as plain value (the import, not the parser, catches literals; the parser cannot know).
  - `env: {TOKEN: {secret: github-pat}}` → `Secret=="github-pat"`; `{secret: ""}` and `{other: x}` → errors.
  - `run: agent-sandbox` → error `runs in the agent's sandbox: not available yet`.
  - `type: sse` with `tools` → error `SSE cannot be filtered: drop the tool list or use streamable HTTP`; an approval `requireFor: [mcp.<sse>.x]` → same sentence at `spec.approvals`.
  - `egress: ["10.0.0.1"]` → error (host names only, same rule as `permissions.network.egress`).
  - `credential` set on a stdio server → error `credential is for remote servers; a stdio server gets secrets in env`.
  - Existing fixtures under `internal/spec/testdata` and `examples/` parse unchanged.
- [ ] **Step 2: Run** `go test ./internal/spec -run TestMCPServerStandardFields -v` — FAIL (unknown fields).
- [ ] **Step 3: Implement** the fields, `EnvValue`, `Transport`, `Package`, `RegistryHosts` and the validation. Bounds: `args` ≤ 64 items, each ≤ 1024 bytes; `env` ≤ 64 keys matching `^[A-Z_][A-Z0-9_]{0,63}$`; `egress` ≤ 32 hosts; `cwd` relative, no `..`.
- [ ] **Step 4: Run** `go test ./internal/spec/... -v` — PASS, and `go test ./internal/spec -run='^$' -fuzz='^FuzzParse$' -fuzztime=30s` with new seeds (the stdio, sse and secret-env cases) — no crash.
- [ ] **Step 5: Commit** `feat(spec): MCP servers take the standard stdio, http and sse fields`

### Task 2: Importing an `mcpServers` JSON block

**Files:**
- Create: `internal/spec/mcpimport.go`
- Test: `internal/spec/mcpimport_test.go`; add `FuzzImportMCPServers` to `Makefile` `fuzz:`

**Interfaces:**
- Consumes: Task 1 types.
- Produces: `func ImportMCPServers(data []byte) (ImportResult, error)` with
  `type ImportResult struct { Servers []MCPServer; Secrets []ImportedSecret; Credentials []ImportedCredential; Notes []string }`,
  `type ImportedSecret struct { Name, Value string }` (Value is the literal; caller stores it and must not log it),
  `type ImportedCredential struct { Name, Host, Header, Value string }`.

- [ ] **Step 1: Failing tests** `TestImportMCPServers`:
  - Accepts `{"mcpServers":{…}}` and a bare `{…}` map of servers.
  - Every `env` value becomes `{secret: <server>-<lowercased key>}` with the literal in `Secrets` — the result's `Servers` (marshalled to YAML) must not contain the literal (assert `!strings.Contains(yaml, literal)`).
  - `headers` on http/sse become one `ImportedCredential{Name: <server>, Host: <url host>, Header: <key>, Value: <literal>}` per header and `credential: <server>` on the server; more than one header → error `only one header per remote server can be imported; add the rest as credentials`.
  - Unknown keys per server (e.g. `"disabled": true`, `"autoApprove"`) → `Notes` entry `<server>: ignored "<key>"` rather than an error (README blocks carry client-specific keys); unknown top-level keys → error.
  - Server names that are not valid hcc names are normalised (`My Server` → `my-server`) with a note; collisions → error.
  - Error messages never contain a value (assert on a block with a token in a bad place).
- [ ] **Step 2: Run** `go test ./internal/spec -run TestImportMCPServers -v` — FAIL.
- [ ] **Step 3: Implement** with `encoding/json` `Decoder.DisallowUnknownFields` on the top level, a duplicate-key check (reuse `internal/mcp` strict reader if it fits, else `json.Decoder.Token` walk), max input 256 KiB, max 200 servers; validate each result with Task 1's validator.
- [ ] **Step 4: Run** tests and `go test ./internal/spec -run='^$' -fuzz='^FuzzImportMCPServers$' -fuzztime=30s` (property: no panic; no `ImportedSecret.Value` appears in any returned server or error).
- [ ] **Step 5: Commit** `feat(spec): import an mcpServers block, moving its tokens into the stores`

### Task 3: Explanation and risk per server

**Files:**
- Modify: `internal/policy/explain.go`, `internal/policy/mcptools.go`
- Test: `internal/policy/mcp_risk_test.go`

**Interfaces:**
- Consumes: Task 1; the tier helpers from `feat/risk-levels` (one rule = one tier + reason).
- Produces: explanation lines per server; tier rules below.

- [ ] **Step 1: Failing table test** `TestMCPServerRisk` (expected tier, expected reason substring):
  - remote http, named host, no credential → low, `can use the MCP server jira at jira.example.com`.
  - remote with `credential` → low, `with your credential jira (added by the runner; the agent never sees it)`.
  - stdio own-sandbox, program from the image, no egress, no secret → safe, `runs the MCP server notes in a sandbox of its own, with no network`.
  - stdio pinned npx, no other egress → low, `fetches @scope/server 1.2.3 from registry.npmjs.org at every run`.
  - stdio unpinned → medium, `fetches the newest version of … at every run (not pinned)`.
  - stdio with `{secret: …}` env → medium, `holds your secret github-pat; it could send it to api.github.com` (lists its egress).
  - stdio with wildcard egress → medium.
  - sse → low (as remote) plus said-only line `the agent may call every tool it offers (SSE cannot be filtered)`.
  - An agent's overall tier is the highest of its own rules and its servers'.
- [ ] **Step 2: Run** `go test ./internal/policy -run TestMCPServerRisk -v` — FAIL.
- [ ] **Step 3: Implement** in the tier-rule style of risk-levels; `hcc explain` prints one block per server (where it runs, what it may reach, secrets it holds, tools).
- [ ] **Step 4: Run** `go test ./internal/policy/... -v` and `make fuzz` target `FuzzCheckEgress` — PASS.
- [ ] **Step 5: Commit** `feat(policy): explain and rate every MCP server an agent uses`

### Task 4: Inline stdio servers run as synthetic plugins on the runner

**Files:**
- Create: `internal/spec/mcpplugin.go` (`InlinePlugin`)
- Modify: `internal/runner/mcp.go` (`MCPPlugins`, `pluginServers`), `internal/runner/runner.go` (`checkMCP` ~l.404, task MCP ~l.1532), `internal/plugins/mcp.go` (`StartMCP`)
- Test: `internal/spec/mcpplugin_test.go`, `internal/runner/mcp_test.go`, `internal/plugins/mcp_test.go`

**Interfaces:**
- Produces:
  - `func InlinePlugin(s MCPServer) (*Plugin, error)` → `Plugin{Kind: Plugin, Metadata{Name: "inline-"+s.Name, Version: "0"}, Spec{Type: PluginMCPServer, Command: append([]string{s.Command}, s.Args...), Sandbox: *s.Sandbox or defaults, Permissions{Network.Egress: s.egress + RegistryHosts(), Secrets: env secrets as Secret{Name, Env}, Tools.Install: launcher packages (npx → "nodejs","npm"; uvx → "uv"; any other command that is a tool-catalogue package, e.g. "python3", → that package)}}}` plus plain env values passed as `Spec.Env` (add `Env map[string]string` to `PluginSpec`, validated like harness env).
  - `MCPPlugins` gains `StartInline(ctx context.Context, jobID string, p *spec.Plugin) (MCPConn, error)`; `Manager.StartInline` = `StartMCP` with an empty bundle and no store lookup.
  - `pluginServers` returns `map[string]mcpTarget` with `type mcpTarget struct { Plugin string; Inline *spec.Plugin }`.
- [ ] **Step 1: Failing tests**:
  - `TestInlinePlugin`: the github example → Command `["npx","-y","@modelcontextprotocol/server-github@2025.4.8"]`, egress `["api.github.com","registry.npmjs.org"]`, `Secrets==[{github-pat, GITHUB_PERSONAL_ACCESS_TOKEN}]`, `Tools.Install` contains `nodejs`; the plugin passes `ParsePlugin`'s validation.
  - `TestRelayInlineServer` (runner, fake `MCPPlugins`): a job naming an inline server → `StartInline` called once on first use with that plugin; tool-limited inline server refuses a forbidden `tools/call` before `StartInline` (same `-32003` as plugins); `tools/list` filtered.
  - `TestTaskMCPInline`: task JSON marks inline servers `Local: true` and carries `Type` (`"http"`/`"sse"` for remote) — add `Type string \`json:"type,omitempty"\`` to `TaskMCP`.
  - `TestCheckMCPInline`: the runner's submit check accepts inline servers without a store lookup, and refuses one whose launcher is not available on that runner's image/catalogue with `MCP server github needs nodejs, which runner <t> cannot install`.
- [ ] **Step 2: Run** `go test ./internal/spec ./internal/runner ./internal/plugins -run 'Inline' -v` — FAIL.
- [ ] **Step 3: Implement.** Secrets for the synthetic plugin go through the plugin VM's own broker exactly as a harness's `permissions.secrets` (ADR-0020), never into the agent's task.
- [ ] **Step 4: Run** `go test -race ./internal/...` — PASS.
- [ ] **Step 5: Commit** `feat(runner): stdio MCP servers run in sandboxes of their own`

### Task 5: Guest config for http, sse and inline servers

**Files:**
- Modify: `deploy/images/claude-code/init` (~l.113-117)
- Test: `internal/sandbox/vz` e2e (`make e2e-vz`), `test/e2e` (hcc-dev)

- [ ] **Step 1: Failing e2e** `TestE2EMCPInlineStdio` (vz and firecracker): a harness with an inline stdio server `command: python3, args: ["-c", <the notes-mcp server.py source from examples/plugins/notes-mcp, read by the test>]`, no egress → the agent lists the server's tools and calls `add_note`; plus `TestE2EMCPSSE` against a local fake SSE server reached through the proxy (allowlisted test host).
- [ ] **Step 2: Run** `make e2e-vz` — FAIL (init writes `type: "http"` for everything).
- [ ] **Step 3: Implement** in init: `type` = `.type // "http"` for remote, `"http"` for local (relay); no other change.
- [ ] **Step 4: Run** `make e2e-vz`, then `make deploy-runner HOST=hcc-dev TARGET=server:hcc-dev && make e2e E2E_HOST=hcc-dev` — PASS.
- [ ] **Step 5: Commit** `feat(images): the guest configures sse and inline MCP servers`

### Task 6: The catalogue in the Control Center

**Files:**
- Create: `internal/control/mcpservers.go`, `internal/control/mcpservers_test.go`
- Modify: `internal/control/server.go` (routes ~l.247; `checkDoc` ~l.1218; start path ~l.1350-1390; schedule creation), `internal/control/credstore.go` (secret store write for imports)

**Interfaces:**
- Consumes: Task 1, Task 2.
- Produces:
  - File `<config dir>/mcp-servers.yaml`: `servers: {<name>: <MCPServer without name>}`, `0600`, written atomically.
  - `func (s *Server) resolveMCP(h *spec.Harness, doc string) (string, *spec.Harness, error)` — replaces every name-only server with the catalogue entry (keeping the agent's `tools`), returns the rewritten YAML; error `MCP server <n> is not in the catalogue`.
  - Routes: `GET /api/mcp-servers` (list with `usedBy []string`, `risk`, `tools` cache), `PUT /api/mcp-servers/{name}`, `DELETE /api/mcp-servers/{name}` (409 with `usedBy` unless `?force=1`), `POST /api/mcp-servers/import` (body `{json}` → preview; `{json, confirm:true}` → stores secrets/credentials then servers).
- [ ] **Step 1: Failing tests**:
  - `TestMCPCatalogueCRUD`: put/list/delete; delete of a used server → 409 naming the agents.
  - `TestResolveMCP`: name-only → inline with the agent's `tools` kept; inline and `url`/`plugin` entries untouched; unknown → the error above.
  - `checkDoc`, start and schedule creation all use the resolved document (assert the runner fake receives inline YAML; the confirm dialog's explanation includes the server block).
  - `TestImportStoresSecretsWriteOnly`: import a block with a literal token → secret store has it, `mcp-servers.yaml`, the API answer, and the server log (captured `slog`) do not contain it.
  - Secrets/credentials referenced by resolved servers are copied to the runner by the existing `copyCredentials` path (names collected from resolved servers too).
- [ ] **Step 2: Run** `go test ./internal/control -run 'MCPCatalogue|ResolveMCP|ImportStores' -v` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/control/...` — PASS.
- [ ] **Step 5: Commit** `feat(control): a catalogue of MCP servers that agents name`

### Task 7: Testing a server and caching its tools

**Files:**
- Modify: `internal/runnerd` (new `POST /v1/mcp/probe`), `internal/runner` (probe = start inline/plugin server without a job, `initialize` + `tools/list`, stop; 60 s limit), `internal/control/mcpservers.go` (`POST /api/mcp-servers/{name}/test?runner=<r>`)
- Test: `internal/runnerd/probe_test.go`, `internal/control/mcpservers_test.go`

**Interfaces:**
- Produces: probe answer `{tools: [{name, description}], serverInfo: {name, version}}`; stored in the catalogue as `toolsCache: {runner, at, version, tools}` (descriptions neutralised with `internal/safetext`, each ≤ 1 KiB, ≤ 1024 tools).
- [ ] **Step 1: Failing tests**: probe of a fake stdio server returns its tools; a server that never answers → error after the limit, VM slot released; remote http probe goes through an egress proxy with the server's host only; descriptions with ANSI/bidi are neutralised.
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** `go test -race ./internal/runnerd/... ./internal/control/...` — PASS.
- [ ] **Step 5: Commit** `feat(runner): test an MCP server and list its tools`

### Task 8: The MCP servers page

**Files:**
- Create: `internal/control/web/mcp-servers.js`
- Modify: `internal/control/web/app.js` (route `#/mcp-servers`, `#/mcp-server/<name>/<tab>`), sidebar (Setup, after Models), `router.js` crumbs, `style.css` (only if components lack something), `hack/smoke-web.mjs` (seed one server, assert route), web view tests

- [ ] **Step 1: Failing view tests** `TestWebMCPServersList`: table columns Name, Kind (Remote / Package / Plugin), Where it runs, Risk (four-tier chip), Tools ("14" or "—"), Used by; search over name/description/tool names; filters Kind, Risk, Runner; row opens the server page; ⋯ Edit / Test / Remove (Remove confirms and names the agents); empty state "No MCP servers yet." with "+ Add MCP server".
- [ ] **Step 2: Failing view tests** `TestWebMCPServerAdd`: "+ Add MCP server" offers three ways: Form (fields by transport; package field requires a pinned version, message `Add a version, e.g. @modelcontextprotocol/server-github@2025.4.8`), Paste config (preview lists servers, the secrets that will be stored write-only, ignored keys, then "Add N servers"), Install plugin (lists installed `mcp-server` plugins of each runner; upload is phase 2, note says `hcc plugin install` meanwhile).
- [ ] **Step 3: Failing view tests** `TestWebMCPServerPage`: crumb `Setup › MCP servers › <name>`, tabs Overview (explanation, risk) · Settings (form/YAML switch + save bar as the agent page) · Tools (cached list, "Test on <runner>" button, last tested) · Used by.
- [ ] **Step 4: Implement**, then run `go test ./internal/control -run TestWeb -v` and `node hack/smoke-web.mjs` — PASS, zero console errors.
- [ ] **Step 5: Shots** desktop + phone, both themes: list, add (each way), server page tabs. **Commit** `feat(web): the MCP servers page`

### Task 9: Picking servers and tools on the agent

**Files:**
- Modify: `internal/control/web/harness-form.js` (`advanced()` MCP rows ~l.1519), agent Settings tab
- Test: web view tests, smoke

- [ ] **Step 1: Failing view tests** `TestWebAgentMCPPicker`:
  - The agent's MCP section lists only its servers: name, kind, risk chip, "3 of 14 tools" / "all tools", ⋯ Choose tools / Remove.
  - "+ Add MCP server" opens a dialog: search (name, description, tool names), filters Kind/Risk, multi-select with Space and click, footer "Add N"; servers already used are marked; plugin servers missing on the agent's runner are disabled with `not installed on <runner>`.
  - "Choose tools": searchable checklist with All/None; all checked = no `tools` key; SSE servers show `SSE cannot be filtered` and no checklist.
  - Adding a server writes `{name: <n>}` (reference); a YAML with inline servers still shows them (kind "inline", editable only in YAML).
- [ ] **Step 2: Implement**, run tests + smoke — PASS. **Step 3: Shots** desktop + phone, both themes (list, dialog with 120 seeded servers, tool checklist). **Commit** `feat(web): agents pick MCP servers and tools from the catalogue`

### Task 10: ADR, threat model, examples, docs

**Files:**
- Create: `docs/adr/00NN-mcp-server-catalogue.md` (next free number), `examples/mcp-stdio.yaml` (pinned npx server with a secret env), `examples/mcp-catalogue.yaml` (name-only reference)
- Modify: `docs/threat-model.md` (package fetch per run, secrets in a server's sandbox, catalogue file, import), `deploy/README.md` MCP section, `docs/adr/0014-mcp.md` (Amended-by line)

- [ ] **Step 1:** Write the ADR (context, decision as in the spec, consequences: VM slot per stdio server, registry egress, TOFU cache in phase 2, SSE limits, agent-sandbox deferred).
- [ ] **Step 2:** `go test ./... -run TestExamples` — the new examples are valid (catalogue example via a test catalogue fixture).
- [ ] **Step 3:** Run all gates from Global Constraints; record outputs in the PR body.
- [ ] **Step 4: Commit** `docs: ADR for the MCP server catalogue and the threat model`
