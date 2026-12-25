# ADR-0026: Tools are fetched on demand from a signed mirror

- Status: accepted
- Date: 2026-12-05
- Amends: ADR-0010
- Amended by: ADR-0027 (the mirror lists repositories, `community` as
  well as `main`; the rest of this ADR is unchanged)

## Context

ADR-0010 gives each image a static catalog: the packages the image offers
are fetched at runner install time, signed, and shipped in a read-only
drive that init mounts and installs from, offline. The catalog is only as
current as the last runner install, every offered package costs install
and boot time whether or not a job uses it, and a harness naming a package
outside the catalog is refused outright.

## Decision

- **The harness picks, pinned.** `spec.permissions.tools.install` keeps
  picking packages, by name or by `name@version`. A pinned version the
  mirror no longer offers is refused with a plain message; there is no
  silent upgrade. A pick without a version is resolved at run time: the
  runner takes the latest version the mirror's index carries when the job
  starts, records the resolved version on the job (the run shows it), and
  the explanation says "latest at run time" for it. The explanation shows
  the exact versions chosen.
- **What the image carries may stay.** The image is older than the mirror,
  and a newer file of a package it carries can conflict with parts of it
  the image also carries (`busybox` and `busybox-binsh` need the same
  version). apk then refuses the set and changes nothing; the guest tries
  once more without the files of packages the image has. The run names the
  version it really had ("from the image"), in the console and in the
  job's record. A pinned version never falls back: the run fails and says
  which version the image carries.
- **One mirror, pinned keys.** Each image names one https mirror in the
  runner config (`images.<name>.tools.mirror`) and a directory of public
  keys pinned at install time (`images.<name>.tools.keys`). The runner
  never speaks http and never follows a redirect to another host. The
  default mirror is `https://dl-cdn.alpinelinux.org`; the runner's
  Settings card will show and edit it (a follow-up, not this change), so
  the setting stays one the UI can change.
- **Verify before trusting.** The mirror's APKINDEX is fetched and its
  own signature verified against the pinned keys: the signature member
  sits first in the index's first gzip member and covers the raw bytes of
  the gzip members that follow it. Every `.apk` is bound to that signed
  index by the index's `C:` checksum - SHA-1 of the raw bytes of the
  package's control gzip member, carried as "Q1" plus base64 - checked
  before anything is written. A mismatch is refused and never cached.
  Each package's own signature and data hash are verified by `apk` in
  the guest at install time (the ADR-0010 init contract is unchanged);
  the runner does not re-implement apk's streaming signature scheme -
  the authoritative verifier stays apk. `C:` being SHA-1 is Alpine's
  design: accepted, and documented as such.
- **The cache is content-addressed.** Fetched files land in a runner-side
  cache keyed by checksum, written atomically with a lock per package; a
  corrupt or partial entry is detected on read and refetched. The
  install-time `tools.ext4` seeds the cache, so the defaults cost nothing
  at job time and an offline install keeps working. The cached index is
  refreshed at most every 6 hours (`tools.indexTTL`, configurable), so a
  stale cache cannot keep an old index forever.
- **Staging is per job.** A job whose tools are not all in the static
  catalog stages exactly the files it needs into a fresh read-only ext4
  (`mke2fs -d`), attached as the catalog device; init is unchanged. A
  runner without `mke2fs` refuses such a job with a plain message.
- **The admin's brake.** An optional deny list (the environment's
  `HCC_TOOLS_DENY`, else the file the runner's configuration names as
  `toolsDenyFile`, `/etc/hcc/tools-deny` by default), empty by default.
  It has its own name and its own file because it first shared
  both with the image's tool catalog, which made every built-in tool
  denied (ADR-0027). The file is read again for every job, so an admin
  can change it - from the Control Center's runner settings, which write
  it as root on a server or as the user on a Mac - without a restart.
  Its mode and owner are checked at start: a brake somebody else can
  write is not one. Deny wins over
  any pick and over any dependency the closure pulls in: a denied
  dependency refuses the whole job, naming it, because a job without a
  tool it asked for is not the job the user saw explained.
- **Bounded.** Byte caps per file, per job and for the whole cache, and a
  fetch timeout; each limit is tested.

## Consequences

- The runner host gains egress to the mirror at job time; the risk rating
  and the explanation say so.
- The first run of a tool pays the fetch; later runs are cache hits.
- The cache grows under the total cap; pruning is out of scope, the cap
  bounds it.
- Tools are as current as the mirror's index at fetch time; a pinned
  version refuses rather than drifts.
- Mac runners stage tools too (ADR-0016). The `vz` provider runs
  unprivileged, so there is no helper to hand the staged file to: the
  runner builds the job's `tools.ext4` itself with `mke2fs -d`, exactly as
  the Linux provider does, and attaches it read-only as the drive the guest
  contract already names. That needs `mke2fs` on the Mac, which macOS does
  not ship: Homebrew's keg-only `e2fsprogs` provides it, and the runner
  looks for it on `PATH` and then in its keg, refusing the job with a plain
  message that names `brew install e2fsprogs` when neither has it. A Go
  ext4 writer was the alternative and is still open; it would remove the
  dependency rather than replace it with one the user must install.
- The Mac's mirror configuration is this build's own, not the installer's:
  `internal/local` pins the Alpine release, the repositories and the
  `aarch64` architecture (the `vz` images are arm64, so the host
  architecture would name a directory of packages that cannot run in the
  VM), and carries the release's public keys in the binary, writing them
  into the local layout. Nothing is fetched to set them up.
