# MCP servers: only the tools a harness names

Status: implemented in #68 (fc1f35b).

- Date: 2026-12-03
- Status: approved by the user ("passt, schreib es")
- Extends ADR-0014 (MCP)

## Why

The user wants agents to triage Gmail: read, set labels, mark as read, write
drafts; never send, never delete, never archive. MCP servers in the user's
setup run in their Kubernetes cluster ("mcp-server werden bei uns ja generell
im k8s cluster installiert"), reached like claude-memory over https with a
bearer token; the Google OAuth token stays in the cluster. hcc can already
use such a server (`spec.mcp.servers[].url`, egress allowlist, broker
credential), but it lets the agent call every tool the server offers. A
server that can send or delete is then only as safe as its prompt.
Approval gates are no answer: the user does not want to approve every call
("kann ich nicht immer alles freigeben").

## Goal

A harness names, per MCP server, the tools its agent may call. hcc enforces
it outside the agent: any other tool call is refused before it reaches the
server, and the agent does not even see the other tools.

## Non-goals

- No OAuth credential type in hcc (the OAuth token lives with the MCP
  server in the cluster). The Gmail MCP server itself is homelab work,
  planned separately.
- No argument-level rules (e.g. "remove only the UNREAD label"): that
  belongs in the MCP server's own tool design.

## Approaches

1. **Enforce in hcc where calls already pass (picked).** Remote servers:
   the egress proxy already reads MCP request bodies strictly for approval
   gates (`internal/egress/gate.go`, `internal/mcp`). Plugin servers: the
   runner already relays and parses the JSON-RPC (`internal/runner/mcp.go`).
   The allowlist reuses both.
2. Approval gates only (`requireFor: mcp.gmail.send_message`): asks a
   person each time instead of forbidding; rejected (user wants autonomy).
3. Trust the MCP server's own configuration: moves the safety boundary out
   of hcc, against "hcc is the single enforcement point"; rejected.

## Design

Spec:

```yaml
mcp:
  servers:
    - name: gmail
      url: https://gmail-mcp.internal.alphasix.de/mcp
      tools: [search_threads, get_thread, list_labels, add_label, mark_read, create_draft]
```

- `tools` is optional. Omitted: every tool, as today (backward compatible),
  and `hcc explain` says so plainly: "may call every tool of gmail". Present:
  1..100 names, each `^[A-Za-z0-9_.-]{1,64}$`, unique after lower-casing,
  compared case-insensitively (gate actions already lower-case tool names).
  An empty list is a spec error ("leave the MCP server out instead").
- **Calls:** a `tools/call` whose `params.name` is not in the list gets a
  JSON-RPC error (code -32601-like, message "tool <name> is not allowed for
  this agent (harness lists: ...)") and never reaches the server. A batch
  holding one forbidden call is refused whole. A body that cannot be read
  strictly is refused (as gates do today: fail closed).
- **Listing:** a `tools/list` result is filtered to the allowed tools, for
  `application/json` and `text/event-stream` responses; a response the
  proxy cannot parse while a list is set is replaced by a JSON-RPC error
  (fail closed), never passed through.
- **Remote servers:** a `tools` list switches on inspection for that
  endpoint exactly as an MCP gate does (per-job CA, TLS inspection), with
  the same path rules (`pickEndpoint`).
- **Plugin servers:** the runner's relay enforces the same rules.
- **Gates:** `approvals.requireFor` may name only tools in the list for a
  server that has one (`mcp.gmail.send_message` with send not listed is a
  spec error: "gmail does not allow send_message, so there is nothing to
  approve").
- **Policy:** `internal/policy` owns the decision (`AllowsMCPTool(server,
  tool) bool`), egress and runner ask it. Explain line: "Can call only these
  tools of the MCP server gmail: search_threads, get_thread, ..."; risk: a
  server without a list keeps today's rating; a list never raises risk.
- **UI:** harness form, MCP server row: field "Allowed tools" (comma
  separated or chips), hover "Only these tools can be called; the agent does
  not see the others. Leave empty to allow every tool of this server."
  Explain panel shows the line above.
- **Supervisors:** unchanged (they may not have MCP servers at all).
- **Docs:** ADR-0014 updated (new section "Tool allowlist"),
  `docs/threat-model.md` row ("MCP server offers dangerous tools":
  mitigated by the allowlist, enforced in proxy and runner), an example
  harness `examples/mcp-tools.yaml`.

## Left to the builder

Exact error texts beyond the ones above, internal function shapes, how the
SSE filter is structured.
