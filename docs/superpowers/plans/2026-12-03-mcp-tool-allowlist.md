# MCP tool allowlist Implementation Plan

Status: done in #68 (fc1f35b).

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use `- [ ]`.

**Goal:** A harness names per MCP server the tools its agent may call; the proxy (remote) and the runner (plugin) refuse every other call and hide other tools from `tools/list`.

**Architecture:** Policy decides (`internal/policy`), egress (`internal/egress/gate.go`) and runner relay (`internal/runner/mcp.go`) ask it. Reuses the strict JSON-RPC parsing of `internal/mcp` and the inspection path of approval gates.

**Tech Stack:** Go, plain ES modules.

**Spec:** `docs/superpowers/specs/2026-12-03-mcp-tool-allowlist-design.md` (commit it in this PR).

## Global Constraints

- Deny by default where a list is set; fail closed on anything unreadable.
- `tools` omitted keeps today's behaviour; existing `examples/` stay valid.
- Every refusal path tested; fuzz targets added to `make fuzz`.
- `make check` after `golangci-lint cache clean`; Linux/macOS/Windows.
- One branch `feat/mcp-tool-allowlist` off main (after the UI-fix PR is merged), one PR "feat: MCP servers expose only the tools a harness names", squash merge, author `HW <712975+first-it-consulting@users.noreply.github.com>`.
- ADR-0014 section, threat-model row, example harness in the same PR.
- Real-VM check on hcc-dev before merge (see Task 4).

## Review Focus

1. Tool name in different case (`Send_Message` vs list `send_message`): refused/allowed consistently with the list, case-insensitive.
2. JSON-RPC batch `[allowed, forbidden]`: whole batch refused, server sees nothing.
3. `tools/list` answered as SSE with several events, one of them the result: only the result is filtered, other events pass unchanged.
4. Duplicate keys / `"name"` twice in params: refused by StrictJSON, not "first wins".
5. A server without `tools` and no gates: no inspection is switched on (no CA cost), behaviour unchanged.

---

### Task 1: spec and policy

**Files:** `internal/spec/spec.go`, `internal/spec/validate.go`, `internal/policy/approvals.go`, `internal/policy/explain.go`, create `internal/policy/mcptools.go`, tests beside each.

**Produces:** `spec.MCPServer.Tools []string`; `func (e *Engine) MCPToolLimited(server string) bool`; `func (e *Engine) AllowsMCPTool(server, tool string) bool` (true when the server has no list; case-insensitive).

- [ ] Tests: empty list -> error "leave the MCP server out instead"; bad name, duplicate (case-folded), >100 -> errors; `requireFor: [mcp.gmail.send_message]` with gmail listing no send_message -> error naming both; `mcp.gmail.*` stays valid.
- [ ] Explain: with list -> "Can call only these tools of the MCP server gmail: a, b, c."; without -> existing line plus "(every tool it offers)". Risk unchanged in both cases (test).
- [ ] `FuzzMCPToolName` not needed (regex); extend `FuzzParse` corpus with a tools list.
- [ ] Commit "feat(spec): MCP servers can name the tools an agent may call".

### Task 2: remote servers in the egress proxy

**Files:** `internal/egress/mcp.go`, `internal/egress/gate.go`, `internal/egress/egress.go` (inspection switch), `internal/mcp/mcp.go` (create `FilterToolsList(body []byte, contentType string, allow func(string) bool) ([]byte, error)`), tests, `Makefile` fuzz list.

- [ ] Endpoints with a tool list are inspected even without MCP gates (extend `gatedEndpoints` condition: gates OR `MCPToolLimited(ep.Name)`); proxy needs the per-job CA in that case (same rule that sets `Inspect` for gates; find where the runner decides `Inspect`/CA and add the condition).
- [ ] Request side: every `tools/call` in the body (`mcp.ToolCalls`) checked with `AllowsMCPTool`; any forbidden -> JSON-RPC error response(s) to the agent, upstream not contacted. Test with a fake upstream that counts requests (must be 0).
- [ ] Response side: for requests containing `tools/list`, filter the response with `FilterToolsList` for `application/json` and `text/event-stream`; other content types or parse errors -> JSON-RPC error, not passthrough. Tests for Review Focus 3 and an unparseable body.
- [ ] `FuzzFilterToolsList` in `make fuzz`.
- [ ] Commit "feat(egress): refuse MCP tools a harness does not name".

### Task 3: plugin servers in the runner

**Files:** `internal/runner/mcp.go`, test.

- [ ] Same request and `tools/list` rules in the relay (plugin responses are JSON lines over stdio: filter the result message). Tests: forbidden call never reaches the fake plugin; list filtered.
- [ ] Commit "feat(runner): plugin MCP servers offer only the named tools".

### Task 4: UI, docs, real check

**Files:** `internal/control/web/harness-form.js` (MCP row field "Allowed tools"), `webview_test.go`, `docs/adr/0014-mcp.md`, `docs/threat-model.md`, create `examples/mcp-tools.yaml`.

- [ ] Form field with hover text from the design; round-trips to YAML; node test.
- [ ] ADR-0014 section "Tool allowlist", threat-model row, example harness (validated by the examples test).
- [ ] Real check on hcc-dev: a harness with claude-memory (`https://memory-mcp.example/mcp`, credential via broker, `allowPrivateNetworks`, model mlx-server) and `tools: [search_memory]`; prompt asks the agent to list its tools and to call `add_memory`. Evidence in the bean: the agent sees only search_memory, the add_memory call is refused with the hcc error, a search works. No memory written (check with the lead).
- [ ] Commit "docs: the MCP tool allowlist"; PR; squash merge with BEGIN_COMMIT_OVERRIDE listing the four subjects.
