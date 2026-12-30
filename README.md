# Harness Control Center

> [!WARNING]
> **Alpha software - not for production.** Expect breaking changes: the
> harness format, the web UI and the runner protocol can change between
> versions, and your data or settings may need to be redone when you
> upgrade. If something breaks or misbehaves, please
> [open an issue](https://github.com/first-it-consulting/harness-control-center/issues).

Run AI agents on your own machines, safely, without being an expert.

"Harness Control Center" is a working codename.

You describe a task in plain words. The Control Center turns it into a
**harness**: the task plus exactly what the agent may do, where it runs,
when it runs, and how much it may spend. A **runner** on your computer or
on your own server starts the agent in a sandbox and stops it when a limit is hit.
You watch every agent, its logs and its spending in one place.

## What works today

The harness spec, policy engine, Firecracker sandbox, runner daemon, CLI,
egress proxy, credential broker and the Claude Code runtime work: an agent
runs in a confined microVM, reaches exactly the hosts its harness allows,
and uses credentials it never sees, within a token budget enforced at the
proxy. Its files come back as a sanitized archive. Harnesses can run on a
schedule or in a loop, and ask a human before chosen actions (approval
gates). The web UI (`hcc control serve`) manages harnesses, schedules,
runners and jobs.

Not done yet:

- **The MCP servers catalogue.** Standard MCP server definitions (stdio
  commands with secrets in the environment, SSE, per-server egress) are
  still being built; today a harness names remote servers by URL and
  installed plugins only.
- **Plugins install in the UI.** The runner page lists installed plugins,
  but there is no install button yet.

## Safety model, in one paragraph

Every agent starts with **nothing**: no network, no credentials, no helpers,
30 minutes, $1. Everything beyond that is granted explicitly, shown to you in
plain language before it starts, and enforced outside the agent's reach.
Secrets never enter the sandbox. A helper agent can only ever get a subset of its
parent's permissions. One agent may watch over others as a *supervisor*: it
reads and talks to exactly the agents handed to it at start, holds no secrets
and no tools, and a person can take its approving away at any click. Read the
[threat model](docs/threat-model.md).

## Try the spec today

```sh
git clone https://github.com/first-it-consulting/harness-control-center
cd harness-control-center
go run ./cmd/hcc explain examples/nightly-dependency-bump.yaml
```

```
Risk: low
  because it can connect to 2 named hosts
  because it can act with your credentials
  because it may make the runner fetch packages from its mirror, which may be Alpine's community repository, reviewed less closely than main
  because it runs again and again without anyone watching

• Runs the claude-code agent on server homelab-01.
• Stops after 2h per run, or once its model has used 2,000,000 tokens (or cost $5.00, for models the runner has a price for).
• When it finishes, it can hand back up to 4,096 MiB of files (plain files and folders only; nothing else is kept).
• Starts automatically on the cron schedule "0 2 * * *" (times in UTC), without anyone watching, until you pause or delete the schedule. A run is skipped while the previous one is still going. Every run has the limits above. If nobody contacts its runner for a while (72 hours unless the runner is set otherwise), the schedule pauses.
• Can connect only to: gitlab.com, registry.npmjs.org.
• Can act as you using: gitlab-my-team. The agent never sees these secrets.
• Gets these tools installed before it starts: nodejs, npm. They come from the runner's image catalog, or the runner fetches them from its pinned Alpine mirror and checks them against that mirror's signed index. Either way apk inside the sandbox verifies each package's own signature before it installs it. The agent cannot install system packages itself; what it can download is limited by its network access.
• Cannot start other agents.
• Asks you before: git.push, http.delete. To catch these, every connection it makes is inspected (only HTTPS works then). While it waits, the job pauses but its time limit keeps running; if nobody decides in time (30 minutes by default), the action is refused.
```

## Run agents on your Mac

On an Apple Silicon Mac, agents run locally in VMs of Apple's own
Virtualization framework: no server, no root rights, and the agent's VM
has no network device at all (see [ADR-0016](docs/adr/0016-macos-sandbox.md)).
In the Control Center (`hcc control serve`), click **Set up this Mac** on
the dashboard. It shows each step as it runs. Or use one command:

```sh
hcc local up       # VM images, Claude Code, settings, and the runner as a background service
hcc local status   # what is set up, and whether the runner answers
hcc local down     # stop it (it no longer starts at login)
```

`hcc local up` downloads this release's VM images and checks each one
against the checksums built into `hcc`. Claude Code isn't part of our
release, so it is fetched from npm and checked against a pinned integrity
value. A short VM adds it to the image. The runner then runs as you, in
the background, and the Control Center lists it as `local`. Running the
command again only fetches what changed.

Developers can build the images themselves (Go and Docker):
`hack/vz/build-images.sh`, then `make build` (which signs `bin/hcc` to use
the Virtualization framework) and `bin/hcc local up`.

Harnesses for this runner use `target: local`. A model server on the same
Mac (oMLX, Ollama, LM Studio) is reachable as the harness's model endpoint
with `allowPrivateNetworks: true`, at the Mac's network name, not
`localhost`.

## Run it on your own server

With a Linux server that has KVM (a Proxmox VM with nested virtualization
works), see [deploy/README.md](deploy/README.md). Then:

```sh
hcc run --ssh my-server hello.yaml   # explain, confirm, run, follow; Ctrl-C stops the job
hcc jobs --ssh my-server             # list jobs
hcc logs --ssh my-server <job>       # console output
hcc kill --ssh my-server             # kill switch: stop everything, refuse new jobs
hcc resume --ssh my-server
```

The runner listens on no network port. `--ssh` uses your own ssh
configuration and host keys.

## Use the web UI

```sh
hcc control serve
```

Run `hcc control serve`, or install it with `hcc control install`, and
open it with `hcc control open` - the login link lives in one 0600 file
in the config dir, never in a log. The first thing the link asks for is
a password (twice, at least 12 characters): from then on you sign in
with it, and tick "Stay signed in for 30 days" to survive a restart.
The link stays the escape hatch - forget the password, open the link,
choose a new one; a local program cannot claim the Control Center,
because only a link session may set the first password. Add your server under
**Runners** (its ssh host); if it has no runner yet, its card offers
**Install Runner**, and **Update runner** when a newer version is
available. Write or paste a harness under **Harnesses**,
read what it may do, and start it. **Jobs** shows every run with its
console, usage and artifacts; **Stop everything** is the kill switch for all
runners. **Log out** ends this browser; **Settings > Sign-in** changes
the password and signs every browser out at once (your paired devices
stay). The UI listens on this computer only; see
[ADR-0007](docs/adr/0007-control-center-web-ui.md) and
[ADR-0025](docs/adr/0025-password-sign-in.md).

## Use it from your phone

Turn on **Settings > Reach from other devices** (your own network or
VPN - never port-forwarded), pick a code, and open the pairing page on
the phone - by QR or by typing the address. The phone shows the
conversations, consoles and approvals of the runs on your runners: you
can answer an approval, talk to a live session, start a saved harness,
and stop everything - but settings, harnesses and pairing stay on the
computer, so a lost phone cannot widen what anything may do. Add it to
the home screen and it opens like an app. `hcc control install` (or the
"Always within reach" switch) starts the Control Center at login so the
phone finds it after a reboot - and keep the Mac awake. See
[ADR-0024](docs/adr/0024-remote-access.md).

## Documentation

- [Vision](docs/vision.md): what this is and who it is for
- [Architecture](docs/architecture.md): Control Center, runner, sandbox, plugins
- [Threat model](docs/threat-model.md): what we defend against, and how
- [Decision records](docs/adr/): why things are the way they are

## Verifying releases

Every release is signed keylessly with [Sigstore](https://www.sigstore.dev/)
and carries an SBOM and SLSA build provenance.

```sh
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/first-it-consulting/harness-control-center/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
gh attestation verify hcc_*.tar.gz --repo first-it-consulting/harness-control-center
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues privately as
described in [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE)
