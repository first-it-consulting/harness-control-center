# ADR-0002: Out-of-process plugins over gRPC

- Status: superseded by [ADR-0013](0013-plugins-in-sandboxes.md)
- Date: 2026-10-25

## Context

Sandboxes, agent runtimes, transports, credential providers, protocols
(MCP, A2A) and notifiers must be pluggable. Some plugins need host access
(sandbox providers). Community plugins must not be able to compromise the core.

## Decision

- Use [hashicorp/go-plugin](https://github.com/hashicorp/go-plugin): each
  plugin is a separate process, speaking a versioned gRPC interface over a
  local socket. A crashing or malicious plugin cannot read the core's
  memory or crash it.
- Each plugin ships a **manifest** declaring the capabilities it needs
  (filesystem paths, network, privileged helper calls). The user approves it
  in plain language at install time, and the core enforces it.
- Official plugins are signed in the same way as releases. Unsigned plugins
  require an explicit "I trust this" step.
- Interfaces live in `pkg/plugin/...` as protobuf, versioned
  independently of the core.

## Alternatives considered

- **Go `plugin` package**: in-process, fragile (exact toolchain match), no isolation. Rejected.
- **WASM (wazero)**: strong capability-based sandboxing, but cannot drive
  host virtualization. Kept as a future option for untrusted, pure-logic
  plugins (for example policy extensions).

## Update (2026-12-04)

The gRPC interface was never implemented: hashicorp/go-plugin never
entered `go.mod`. ADR-0013 superseded this ADR before any code existed,
and plugins became sandboxes of their own. (The runner API named in
ADR-0003 likewise shipped as HTTP/JSON; see its update note.)

## Consequences

Plugins are easy to write in any gRPC language. The cost is
serialization overhead (negligible at our call rates) and the need to
manage plugin process lifecycles.
