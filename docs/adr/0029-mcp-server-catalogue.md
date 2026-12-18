# ADR-0029: MCP servers live in a catalogue; harnesses name them

- Status: accepted
- Date: 2026-12-18
- Amends: ADR-0014 (which listed the server kinds a harness may name)

## Context

ADR-0014 let a harness name a server three ways: a remote `url`, an
installed `mcp-server` plugin, and - added with the catalogue - a stdio
`command`. In practice the same server was written into every harness that
used it: the same url, the same arguments, and - worse - the same token,
because a pasted `mcpServers` block is where tokens hide and a harness is
where people paste. Every copy was a place the secret could be read, and
every edit had to be repeated. The web UI could only type a url, so the
kinds the standard format holds (`command`, `args`, `env`, `headers`) could
not be expressed at all.

## Decision

- **The catalogue holds the servers.** `<config dir>/mcp-servers.yaml`,
  beside the models and the credentials, kept with the same owner-only file
  mode and the same bound (`maxMCPCatalogue`, 1000 entries). Entries are
  keyed by name; a key is the name and a second copy of it inside the entry
  could only disagree, so saves write entries without their name key. Every
  entry passes the check the harness's own entries pass
  (`spec.ValidateMCPServer`), with the private-host rule relaxed: whether a
  host may be reached is the using harness's decision.
- **Harnesses name entries instead of defining them.** `spec.mcp.servers`
  entries are a name, and at most the tools they narrow it to. The Control
  Center resolves a name into its entry before the document is checked,
  saved for a schedule or submitted (`resolveMCP`), so the runner only ever
  sees inline definitions - one contract, one parser, as ADR-0014 requires.
  A name the catalogue does not hold is an error naming the server, and the
  resolved document keeps any tools the reference narrowed to.
- **A secret is a reference, never a literal.** An entry's `env` holds a
  plain non-secret value or `{secret: NAME}` to the credential store beside
  the file; an `Authorization`-style header holds `{credential: NAME}`,
  which the broker adds at the proxy. The import that reads a pasted
  `mcpServers` block moves every literal it finds into the store,
  write-only, and writes the reference in its place; no error echoes a
  value it moved or refused.
- **A URL carries only the endpoint.** Userinfo, a query, a fragment and a
  query parameter whose name looks like a credential's are refused at
  import and at validation, and the refusal never repeats the URL. A token
  in the URL path cannot be told from a legal path segment, so no check can
  refuse one: the rule is that a token lives in a credential or an env
  reference, and the note in `internal/spec` says so where the path is
  checked.
- **The kinds are the standard format's.** `type: stdio` (`command` and
  `args`), `type: http` (streamable, `url`), `type: sse` (`url`), and the
  plugin kind as before. Absent `type`, the standard format decides:
  command means stdio, url means http. SSE cannot be filtered (the relay
  sees the whole toolset), so a tool list or a gate naming an SSE server is
  a spec error.
- **Testing a server caches what it lists.** The probe that tests an entry
  caches its `tools/list` - which runner answered, when, with what version
  - inside the catalogue (`toolsCache`), bounded (1024 tools, 1 KiB per
  description, one failed test kept per entry). The picker and the rows
  show the cached count and the risk the entry adds; the cache is a figure
  on a page, never a permission.
- **The UI is the catalogue's face.** The MCP servers page lists entries
  with their kind, risk, who uses them and their cached tools; a server's
  page holds its definition, its tools and its last test; the harness form
  picks servers by name from a picker that filters by kind and risk and
  searches names and tool names, and says what picking a remote server
  granted (its host, under Internet and network) on the row itself.

## Consequences

- A harness that names a server is not self-contained: the catalogue
  travels with the config directory, not with the YAML. A missing entry
  fails the check naming the server, before anything runs.
- Resolving before checking means an edit to the catalogue changes what a
  saved harness checks as, which is the point: the grant is re-read where
  it is granted.
- Entries add risk like any other grant and are said in `hcc explain`; a
  tool list never raises the rating (ADR-0014), and neither does the cache.
- A stdio or package entry runs in a sandbox of its own and needs no egress
  of its own; what it must reach is the using harness's decision, like
  every other network grant.