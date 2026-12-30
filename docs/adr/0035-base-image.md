# ADR-0035: A harness picks its base from a vetted set, and each base is its own image

- Status: proposed
- Date: 2026-12-22

## Context

Every sandbox boots from an image the runner names: `images:` in `runner.yaml`
maps a name to a kernel and a rootfs, and `spec.sandbox.image` picks one. Two
exist today, both an Alpine 3.24.3 minirootfs on the one pinned kernel
(6.18.59): `base`, which carries no agent and serves the test modes and the
local setup, and `claude-code`, which adds Claude Code and the tool catalog. A
name the runner does not carry is refused at admission
(`runner: unknown image`, `internal/runner/runner.go:470`), and the spec
refuses `runtime: claude-code` on `base`, because that image has nobody home
(`internal/spec/validate.go:84`).

Alpine is musl. That is fine for Claude Code, whose npm package ships a musl
build, and it is not fine for the harnesses after it: a Python agent whose
wheels are manylinux, a Node agent with a native module, an agent that needs
glibc's locale or NSS. The base should be selectable beyond Alpine: BusyBox,
Debian slim and Wolfi were the candidates discussed on 2026-12-21.

Three things are Alpine today, and each is a place a second base has to land:

- the tool catalog (ADR-0010, amended by ADR-0026 and ADR-0027) is apk -
  signed `.apk` files, an APKINDEX verified against keys pinned at install,
  `apk add --no-network` in the guest;
- both build paths extract an Alpine minirootfs and install `common.sh` and
  the init into it (`deploy/install-runner.sh`, `hack/vz/build-images.sh`);
- the guest library assumes Alpine's layout: `/etc/apk/keys`, musl's loader,
  `adduser -D`.

## Decision

- **A harness picks its base from a vetted set: `alpine` (the default),
  `debian`, `wolfi`, `busybox`.** The set is a fixed list in the code,
  not free text. A base outside it is refused where the harness is written,
  and a base whose image the runner does not carry is refused at admission by
  the rule that already exists.
- **The name stays named, never inferred, and one distribution per image.**
  The base resolves to an image name the runner must carry: the default base
  keeps the name it has today (`claude-code`), any other appends it
  (`claude-code-debian`). Nothing is renamed, so an existing runner, its
  images and its rollback keep working. There is no image that mixes package
  managers, and no "give me Python" that resolves to a rootfs behind the
  person's back.
- **The base is a property of the harness, and an agent may override it for
  itself alone** - the same shape ADR-0031 gave the thinking budget. The
  catalogue (`harnesses.yaml`) carries the default; the agent form offers the
  override; the stored file keeps only what a person changed.
- **The shape is a `base:` field on the harness, not a property of the image
  the picker happens to show.** Every mechanism that protects a rootfs keys on
  the image name - the runner's image list, the per-image harness manifest
  (ADR-0031), the hold and the `.new`/`.prev` swap and rollback of an update
  (ADR-0032), the per-image tool catalog. Deriving `<harness>-<base>` makes
  each combination one of those images, so all of it works unchanged and no
  new concept is added. A base as an image property would leave the harness
  saying nothing about what it needs and push the choice to the agent.
- **The guest contract is the whole boundary.** A new base implements
  `deploy/images/common.sh` - the mounts, the network setup, the task read,
  the console markers, the agent as uid 1000 - and nothing else about hcc
  changes. The kernel, the egress proxy, the credential broker, the policy
  engine and the results path are shared by every image and know nothing
  about which distribution is inside.
- **Claude Code's package is chosen by the base, from a fixed table.** The
  musl build is `@anthropic-ai/claude-code-linux-arm64-musl` and the glibc
  build is the unsuffixed `@anthropic-ai/claude-code-linux-arm64` - checked
  on 2.1.354 by reading each tarball's `PT_INTERP`: `/lib/ld-musl-aarch64.so.1`
  and `/lib/ld-linux-aarch64.so.1`. The build picks the token from the base;
  it is never a string a request carries. ADR-0032's rule holds: the receiver
  builds the URL from a fixed pattern, and the platform token comes from that
  table and nothing else.
- **The tool catalog follows the base.** `internal/tools` grows apt as a
  second backend, with the same rules as apk: the harness picks, pinned
  versions are refused when the mirror no longer offers them, the index is
  verified against keys pinned at install, and the guest's own package manager
  verifies each package before it installs. `busybox` has no package manager
  and therefore no catalog: a harness asking for `tools.install` on it is
  refused at admission, with the reason, not half-supported.
- **The base grants nothing.** It changes what is inside the box, not what the
  box may reach. No new permission, no new risk rating.

### The bases

| base | libc | package manager, trust path | tool catalog | distribution, approx | buys | costs |
|---|---|---|---|---|---|---|
| `alpine` (default) | musl | apk; APKINDEX signed, keys pinned at install (`/etc/apk/keys`) | yes, today's | ~15 MB | nothing new; what every runner has | the musl wheel and native-module gap |
| `debian` | glibc | apt; signed `Release`/`InRelease` against a keyring installed at build time | yes, new apt backend | ~80 MB, built from `debian:<release>-slim` | manylinux wheels, native modules, glibc locale and NSS | a second package manager to verify, a larger surface, Debian security updates to track |
| `wolfi` | glibc | apk, as Alpine; the repository `packages.wolfi.dev/os`, its `wolfi-signing.rsa.pub` pinned at install like the Alpine keys | yes, apk backend reused, new mirror and keys | ~35 MB | glibc with the package manager hcc already verifies: manylinux wheels and native modules without a second backend; fast CVE fixes | Chainguard's release cadence and keys become a trust dependency; a rolling release, so a pinned version leaves the index sooner than Debian's |
| `busybox` | none (static) | none | no - `tools.install` refused at admission | ~5 MB | the smallest surface there is, and the fastest boot | no tools at all; anything an agent needs must be baked in |

The size column is the distribution unpacked and nothing else. The image a
harness boots adds the agent, its runtime and the tools it installs, and that
dwarfs the base: Claude Code's unpacked package alone is 341 MB (musl) and
350 MB (glibc). The base is a compatibility choice far more than a size one.

### What a person sees

The agent form gains a **Base** picker beside the harness picker. It lists
only the bases whose image the runner carries for that harness, defaults to
the harness's own, and the blue box under it says what the choice means:

> **Debian (glibc).** Runs on the `claude-code-debian` image on hcc-dev. For
> agents that need glibc - manylinux wheels, native modules. Tools come from
> Debian's signed repository.

`hcc explain` names it in the line it already spends on the image
(`internal/policy/explain.go:352`):

> Runs the claude-code agent on hcc-dev, in the claude-code-debian image
> (Debian, glibc).

A harness whose base the runner does not carry is refused where it is written,
with the runner's name in the message, and the explanation never shows a base
as if it were available.

## Consequences

- An agent that needs glibc has somewhere to run, and a person can see which
  base a run used from the harness, the form, the run and `hcc explain`.
- Each base is a rootfs to build, keep current and verify. That is the cost,
  and it is why the phases below ship one base at a time rather than a matrix.
- `internal/tools` grows a second backend in phase 2 and stays apk-only until
  then; the busybox base is the one case where a harness is refused for asking
  for tools, and the refusal names the reason.
- The catalogue page grows a row per (harness, image) pair, which is what it
  already renders per runner and image, and an update or a rollback keys on
  that image exactly as it does today.
- **The threat model changes with phase 1, not with this ADR.** A wider
  in-sandbox surface - a second package source and its keys, glibc's own
  attack surface - goes into `docs/threat-model.md` in the same commit that
  ships `wolfi`, as the rules require. Nothing ships now, so nothing is
  written there now.

## Phases

**Wolfi proves its packages another way than Alpine.** An Alpine package
carries a signature of its own. A Wolfi package has none (read on 2026-12-23:
`go-1.27-1.27.5-r0.apk` begins with `.PKGINFO`): Wolfi signs its index, and the
index holds every package's checksum. The Alpine path - hand the guest's `apk`
a bare file - would need `--allow-untrusted` there, and that is refused. The
tool drive of a Wolfi image is therefore a repository: the signed index lies
beside the files, `apk` in the guest checks the index against the pinned key
and each package against the index. The rule "the guest's own package manager
verifies each package before it installs" holds on both.

An earlier draft called Wolfi musl and put Debian first for that reason. It is
not: its index (`packages.wolfi.dev/os/aarch64`, read on 2026-12-23) carries
`glibc` and no `musl` at all. Wolfi therefore answers the glibc need without a
second package backend, and goes first.

Each phase is its own pull request with green CI and a real-VM run on both
providers (`make e2e-vz` on a Mac, `make e2e` on a Linux/KVM runner), because
the guest contract is shared and only a real boot proves it.

1. **`wolfi` for `claude-code`** - the glibc case that started this, at the
   lowest price: the apk backend is reused against Chainguard's repository and
   keys, and the build takes the glibc Claude Code package. The `base:` field,
   the picker and the threat-model line come with it.
2. **`debian`** - for what Wolfi does not package, and for people who know
   it. The apt backend in `internal/tools`, a second package manager to verify.
3. **`busybox`** - the smallest surface, no catalog, and the refusal that
   goes with it.