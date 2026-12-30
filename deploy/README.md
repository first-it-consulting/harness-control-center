# Deploying a runner

A runner is `hcc runner serve` on a Linux host with KVM, managed by
systemd. It listens only on a Unix socket (`/run/hcc/runner.sock`, owner
only); you reach it over ssh with `hcc --ssh <host>`.

From the web UI, add the server under **Runners**, then choose **Install Runner** on its card. The Control Center builds the Linux binaries, uploads this installer, fetches and verifies the pinned assets on the server, asks for the sudo password only if needed, and starts the service. This first UI installer needs the Control Center to be the `bin/hcc` of an hcc source checkout, or `HCC_SOURCE_DIR` set to one (never the working directory: that checkout's installer runs with sudo on the server), and Go to build the Linux binaries. It supports Linux x86_64 hosts. When the checkout's version (`git describe`) differs from the one a runner reports, its card offers **Update runner**: the same installer, keeping the runner's target and credentials (its `runner.yaml` is written anew). It refuses while jobs run or wait there, because restarting the service would end them. With a sudo password, `install-runner.sh` gets it from a helper (`deploy/sudo-askpass`) that reads it from the install shell's environment: sudo remembers a password per terminal, and the install has none.

The same installation from a checkout:

```sh
# 1. from your machine: build, install and (re)start the runner
#    (the installer fetches and verifies missing pinned assets on the host)
make deploy-runner HOST=<host> TARGET=server:<name>

# 2. run a harness whose spec.target is server:<name>
hcc run --ssh <host> my-harness.yaml
```

## What gets installed

| Path / account | Owner | Why |
|---|---|---|
| user `hcc-runner` | system user, no login, no password | Runs the daemon. Its only root access is one sudoers rule for `hcc-helper`. |
| group `hcc` | | May use the runner socket. The installing admin user is added; `hcc --ssh` works through it. |
| `/etc/sudoers.d/hcc-runner` | root, 0440 | `hcc-runner ALL=(root) NOPASSWD: /usr/local/lib/hcc/hcc-helper`, checked with `visudo -c` before install. |
| `/usr/local/lib/hcc/hcc-helper` | root, 0755 | The only code that runs as root: start, kill, remove a jail. It builds the jailer command from `/etc/hcc/runner.yaml` and re-validates every argument. |
| `/usr/local/bin/hcc`, `/usr/local/lib/hcc/{jailer,firecracker}` | root, 0755 | Whoever can modify these is root. The daemon and helper refuse to start otherwise. |
| `/usr/local/lib/hcc/images/` | root, read-only | The runner boots images but cannot change them. |
| `/etc/hcc/credentials.yaml`, `/etc/hcc/secrets/` | root:hcc-runner, 0640 / 0750 | The credential broker's store: readable by the runner, by nobody else; the runner cannot change it. |
| `/etc/hcc/runner.yaml` | root, 0644 | Neither the runner nor the caller can change what runs as root. |
| `/var/lib/hcc-jails/` | root, 0711 | The jail tree. hcc-helper builds every jail itself from the runner's staged files; the runner cannot list, add or swap anything there. |
| `/var/lib/hcc/` (state, staging) | hcc-runner, 0700 | Only the runner. It prepares each VM's files in `staging/<job>`. |
| `inet hcc_guard` (nftables), `hcc*` interfaces, 172.31.0.0/16 | root | Sandbox links and their guard (ADR-0004). The names and the subnet are reserved; change `network.subnet` in `/etc/hcc/runner.yaml` if it overlaps a real network. |
| `/run/hcc/runner.sock` | hcc-runner:hcc, 0660 in a 0750 dir | The runner and group `hcc`; nobody else. |

## Adding a credential

Secrets live on the runner host and never enter a sandbox; the egress
proxy adds them to requests for their hosts (ADR-0005).

The Control Center's **Credentials** page keeps your credentials and copies each one to a runner when a harness granted it starts there (ADR-0019), so you usually never do this by hand.
On the runner host itself, `hcc credentials` does the same; the
credential, secret included, is read as JSON on stdin:

```sh
sudo hcc credentials set <<<'{"name":"anthropic","hosts":["api.anthropic.com"],"header":"x-api-key","secret":"sk-ant-..."}'
sudo hcc credentials list
```

Or by hand:

```sh
# on the runner host
sudo install -o root -g hcc-runner -m 0640 /dev/stdin /etc/hcc/secrets/anthropic <<<"sk-ant-..."
sudoedit /etc/hcc/credentials.yaml
```

```yaml
# /etc/hcc/credentials.yaml (replace the "{}" placeholder)
anthropic:
  hosts: [api.anthropic.com]
  header: x-api-key
  secretFile: /etc/hcc/secrets/anthropic
```

A harness then grants it with `permissions.credentials: [anthropic]` and
must allow `api.anthropic.com` in its egress. Changes apply to the next
job.

A local inference server that speaks plain HTTP (e.g. oMLX, Ollama) needs
`scheme: http` and its `port`; the key then crosses your network
unencrypted:

```yaml
omlx:
  hosts: [llm.fritz.box]
  scheme: http
  port: 4000
  header: x-api-key
  secretFile: /etc/hcc/secrets/omlx
```

## Budgets and prices

Every job's model traffic is metered at the egress proxy; `hcc jobs`
shows the tokens used. `budget.maxTokens` always applies. `budget.maxCostUSD`
applies only to models the runner has a price for (USD per million
tokens) in `/etc/hcc/runner.yaml`:

```yaml
pricing:
  claude-sonnet-5-5: {input: 3, output: 15}
```

A job that reaches its budget is stopped and ends `over_budget`. At most
4 model requests run at once per job, so a limit can be overshot by at
most those. Metering fails closed: a model response whose usage cannot be
read (compressed, cut short without `max_tokens`, or missing) also stops
the job.

## Results

Every job gets a blank disk of `spec.sandbox.diskMiB` (default 4096,
at most `maxDiskMiB` in `/etc/hcc/runner.yaml`, default 8192). It is
sparse, but its full size is reserved on the jail filesystem while the
job runs. The `claude-code` image archives the agent's workspace onto it;
after a clean shutdown the runner re-packs that archive (plain files and
directories only) into `/var/lib/hcc/state/jobs/<id>/results.tar`.

```sh
hcc results <job> -o results.tar --ssh <host>
```

See ADR-0006 for what is kept and why.

## Schedules

A harness with `spec.trigger` becomes a schedule when you start it
(`hcc run`, or the web UI). The runner keeps it in
`/var/lib/hcc/state/schedules/` and starts its runs itself:

```sh
hcc schedules --ssh <host>
hcc schedule pause|resume|delete <schedule> --ssh <host>
```

Cron times are UTC. A schedule may not run more often than
`minScheduleInterval` in `/etc/hcc/runner.yaml` (default `15m`). Runs never
overlap, missed runs are not caught up, and the kill switch pauses every
schedule (resume each one afterwards). See ADR-0008.

If nobody uses the runner's socket (`hcc` or the Control Center, which
checks in every 5 minutes while it runs) for `contactTimeout` (default
`72h`; `off` to disable), every schedule pauses until resumed. See
ADR-0012.

## Approvals

Harnesses with `spec.approvals.requireFor` hold matching requests at the
egress proxy until someone decides:

```sh
hcc approvals --ssh <host>
hcc approve|deny <approval> --ssh <host>
```

The web UI shows them on every page. Unanswered requests are refused
after `approvalTimeout` in `/etc/hcc/runner.yaml` (default `30m`). See
ADR-0009.

## Tools

`install-runner.sh` gives the `claude-code` image a catalog of tools that
harnesses may ask for in `spec.permissions.tools.install`. Choose them with
`HCC_TOOLS` (Alpine package names; `""` for none) when installing:

```sh
HCC_TOOLS="python3 py3-pip nodejs npm make gcc musl-dev curl go" ./install-runner.sh ...
```

A harness may also ask for a package the catalog does not carry; the
runner then fetches it, and its dependencies, from the pinned Alpine
mirror — `main` first, then `community` — and verifies the mirror's signed
index before it uses anything (ADR-0026, ADR-0027). The Control Center's
runner page lists what each image offers and what the mirror can answer.

Packages and their dependencies are fetched once, as signed Alpine
packages, test-installed offline, and installed into each VM before its
agent starts. The catalog list is kept in `/etc/hcc/tools`, so later
updates keep it; change it with an update carrying `HCC_TOOLS`.

Separately, `HCC_TOOLS_DENY` names packages no harness may ask for,
however the catalog or the mirror offers them. It is empty by default and
is kept in `/etc/hcc/tools-deny`; a denied name refuses the whole job
before the VM boots. An entry denies by name whatever its version is, so
`jq@1.8.2-r0` refuses every grant of `jq`.

The brake is sticky on purpose: unsetting the variable does not lift it,
because a safety brake should not disappear by accident on the next
update. A deny list already on the host is kept. To clear it, set the
variable to nothing explicitly:

```sh
HCC_TOOLS_DENY="" ./install-runner.sh ...
```

From the Control Center's runner page, the same list is set in the runner's
Settings card ("Blocked tools"). There it is written to the
file the runner's configuration names as `toolsDenyFile` - `/etc/hcc/
tools-deny` by default, and inside the layout's own directory for the Mac's
runner, where nothing runs as root. The runner reads that file again for
every job, so the list applies without a restart; saving the settings
restarts the runner for the other settings' sake. Clearing the list there
empties the file, which the variable above cannot do.

See ADR-0026.

## Subagents

A harness with `spec.permissions.subagents.max` may start helper agents,
each an ordinary job in its own VM with at most its parent's permissions
and the parent's budget and approval gates (ADR-0011). Inside the
`claude-code` image the agent uses `hcc-subagent`:

```sh
echo "write the tests" | hcc-subagent start --egress registry.npmjs.org --timeout 10m
hcc-subagent wait <id>; hcc-subagent results <id> out.tar
```

Helpers need a free slot (`maxConcurrent`), queue ahead of other jobs and
stop when their parent ends. `hcc jobs` shows who started each job.

## Plugins

Plugins run on the runner, each run in a VM of its own with exactly the
permissions of its manifest (ADR-0013). Install one from its directory:

```sh
hcc plugin install examples/plugins/webhook --ssh <host>   # shows what it may do, asks
hcc plugins --ssh <host>
hcc plugin logs webhook --ssh <host>
hcc plugin remove webhook --ssh <host>
```

At most `maxPluginVMs` (default 2) plugin VMs run at once, on VM identities
of their own (`uid` up to `uid+maxConcurrent+maxPluginVMs-1`).

## MCP

Harnesses list MCP servers in `spec.mcp.servers`: remote ones by `url`
(their host must be in the egress allowlist) or installed `mcp-server`
plugins by `plugin`:

```sh
hcc plugin install examples/plugins/notes-mcp --ssh <host>
```

Servers can also live in the Control Center's catalogue
(`<config dir>/mcp-servers.yaml`, edited on the MCP servers page): a
harness then names an entry by its key, and the run resolves the name into
the entry before the document is checked or submitted. A stdio server the
harness owns is `command` and `args`; a secret is a reference
(`{secret: NAME}`), never a literal written in a harness or in the
catalogue. See `examples/mcp-catalogue.yaml` and `examples/mcp-stdio.yaml`.
See ADR-0014 and ADR-0029.

Tool calls can need approval: `approvals: {requireFor: [mcp.notes.delete_note]}`.
For your own assistant, `hcc control mcp` is a read-only MCP server (stdio)
over everything the Control Center sees. See ADR-0014.

## A2A

Harnesses list the A2A agents they may talk to in `spec.a2a.agents` (name
and https URL, whose host must be in the egress allowlist). Inside the
`claude-code` image the agent uses `hcc-guest a2a`; sending can need
approval: `approvals: {requireFor: [a2a.reviewer.send]}`. See ADR-0015 and
`examples/a2a-review.yaml`.

## Job history

Each job is kept in `/var/lib/hcc/state/jobs/<id>/` (owner-only): its
record `job.json` (saved on every state change), console log and
results. History survives restarts. A job that was not finished when
the runner stopped is marked `failed` on the next start, and whatever its
sandbox left behind is cleaned up first: a crashed runner can leave VMs
running (the jailer moves them out of the service's cgroup), so the
runner kills their cgroups, removes their jails and staging, and deletes
the sandbox links.

Finished jobs are pruned hourly, by count and by age:

```yaml
retention:
  maxJobs: 1000   # default
  maxAge: 720h    # default (30 days)
```

The daemon's own log goes to journald, which rotates it.

## Runner settings

The Control Center's **Settings** button on a runner's card changes how
many jobs and plugin VMs run at once, the largest job disk, how long
finished jobs are kept, how long approvals wait, when schedules pause,
how often they may run, and model prices (ADR-0018). Saving restarts the
runner, so it waits until no job runs there. From a shell:

```sh
hcc runner settings get --config /etc/hcc/runner.yaml
hcc runner settings get --config /etc/hcc/runner.yaml | jq '.maxConcurrent = 3' |
  sudo hcc runner settings set --config /etc/hcc/runner.yaml --restart
```

The UI and this command allow at most as many jobs and plugin VMs at
once as the host has CPUs, and never `contactTimeout: off`. Editing
`runner.yaml` as root allows anything the file accepts. An update keeps
these settings.

## Images

| Image | Contents | Use |
|---|---|---|
| `base` | Alpine minirootfs | tests (boot, stop, network guard) |
| `claude-code` | Alpine, Claude Code (native musl build, pinned version and sha512), bash, git, jq, ripgrep; a tool catalog | `runtime: claude-code` harnesses with `sandbox.image: claude-code` |

Claude Code runs as the unprivileged user `agent` with its home and
workspace in memory, and prints its result between `HCC-RESULT-BEGIN` and
`HCC-RESULT-END exit=<status>` (a non-zero status fails the job). Its
workspace is handed back as the job's results.

## Testing an installation

```sh
make e2e E2E_HOST=<host>   # real VMs, as hcc-runner, through hcc-helper
```

It stops the daemon while it runs (they would share VM identities) and
starts it again afterwards.

## Current limitations

- The systemd unit cannot use `NoNewPrivileges` or `ProtectSystem=strict`,
  because sudo needs setuid. Replacing sudo with a socket-activated root
  service would allow that.
- The `base` image boots and shuts down; no agent runtime runs in it yet.
  It does set up its network (eth0, `HTTPS_PROXY`) when the harness grants
  egress.
- Only HTTPS (CONNECT) leaves a sandbox.
- Credential hosts that echo request headers would show the secret to the
  agent; only configure real APIs.
- A job's token usage is saved with its state changes, so a job that was
  running when the runner crashed shows the usage it had when it
  started.
