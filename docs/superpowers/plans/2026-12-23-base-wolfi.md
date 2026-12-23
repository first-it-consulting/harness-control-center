# ADR-0035 phase 1: the Wolfi base - implementation plan

**Goal.** A harness, or one agent, can run on Wolfi (glibc) instead of Alpine
(musl). Alpine stays the default; nothing existing changes its image or file.

**Spec:** `docs/adr/0035-base-image.md`. Spike done on 2026-12-23: a Wolfi
rootfs with the glibc Claude Code 2.1.353 boots under vz with today's init and
passes a plain run, a turn-limit run and a run with artifacts.

## What the spike settled

- Wolfi has no minirootfs; the tree is made with `apk --root … --initdb`
  against `https://packages.wolfi.dev/os` and the pinned
  `wolfi-signing.rsa.pub`
  (sha256 `f0031424cf46f7db780ce63a45f0fd6aa6f85f601e6bb3b7a91fe3d4d5b7d2cc`).
- Wolfi's busybox lacks what the guest library uses. Packages for it:
  `iproute2 netcat-openbsd wget mount umount`. `poweroff`/`reboot` exist
  nowhere: `hcc-guest halt` (done).
- The index is signed `RSA256`; `internal/tools/verify.go` reads that already.
- Wolfi keeps every version it ever published in one index and names major
  versions apart (`python-3.13`, `nodejs-24`); `python3`, `nodejs`, `gcc` are
  *provided* names with several providers.

## Rules for every task

- The base list is fixed in code: `alpine`, `wolfi` (debian and busybox are
  refused as "not available yet", not as unknown).
- An image name is derived in ONE function and nowhere else.
- Files written before stay byte for byte as they are: `alpine` is never
  written out.
- No new permission and no new risk line; `hcc explain` names the base.

## Tasks

1. **spec** - `Sandbox.Base string` (`base,omitempty`), `spec.Bases`,
   `spec.ImageFor(image, base) string` (`claude-code` + `wolfi` →
   `claude-code-wolfi`; `alpine` or empty → unchanged) and
   `Sandbox.ImageName()`. Refused: an unknown base; a base with an image that
   carries no agent. Tests: table for both; the examples stay valid.
2. **runner** - every place that reads `Sandbox.Image` to pick an image uses
   `ImageName()` (admission, tools, harness version, holds, jobsUsingImage,
   subagents). Refusal names runner and base: "this runner has no Wolfi image
   for Claude Code; add it on the Harnesses page". Test: the derived image is
   booted; a runner without it refuses.
3. **explain** - "… in the claude-code-wolfi image (Wolfi, glibc)".
4. **build** - `hack/vz/build-images.sh` with `HCC_UPDATE_IMAGE=claude-code-wolfi`
   builds the tree above; the glibc tarball by a fixed table; the catalog from
   Wolfi with its own names; its own apk cache directory (the pools must not
   mix). `inputs.sh` gets the second integrity. A test keeps the key's pin in
   Go and shell the same.
5. **tools** - phase 1 offers the image's own catalog (the same nine tools as
   on Alpine, under the same names; the build lets a package that *provides* a
   name stand for it). The image names no mirror, so anything else is refused
   with the runner's existing sentence. Fetching on demand comes after it and
   needs three things the index code lacks: the highest of several versions of
   one name (Wolfi keeps them all), providers for `so:`/`cmd:` dependencies
   (nearly all of Wolfi's), and the list of what the image holds already.
6. **adding it** - the runner's update call accepts an image it does not have
   yet if the name is one the table knows, and writes it into `runner.yaml`
   after a good build. Control Center: `platformPackage(pkg, arch, base)`.
   Versions tab: "Add the glibc base (Wolfi)…" in a runner's row menu, with the
   progress the update shows today. Linux runners: `install-runner.sh` the same;
   until then the menu says that it needs a Mac runner.
7. **choosing it** - Base picker in the agent form; only bases a runner carries;
   the line under it says what the choice means. Saved only when it is not the
   default. The harness-wide default (`base:` in harnesses.yaml, ADR-0035) is a
   step of its own after this: it moves every agent at once, also to runners
   that have no such image, and needs its own way of saying so.
8. **proof** - threat model row, docs, handover steps `run-wolfi` and
   `base-add`, the full script.

## Review focus

- A schedule or a supervisor's member on Wolfi when its runner loses the image.
- Updating `claude-code` must not touch `claude-code-wolfi`, and both versions
  show apart.
- An agent moved between runners, one of which has no Wolfi.
- Tools named for Alpine (`musl-dev`) on Wolfi: refused with the name, not
  half installed.
