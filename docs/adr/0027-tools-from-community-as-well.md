# ADR-0027: On-demand tools come from community as well as main

- Status: accepted
- Date: 2026-12-06
- Amends: ADR-0026

## Context

ADR-0026 fetches on-demand packages from one repository: the image's own
Alpine release's `main`. `main` is the part of the release Alpine itself
builds, tests and ships. A great many tools an agent may want sit next to
it in `community`, which its own maintainers build with a lighter review:
in v3.24 `go` and `npm` are both in `community` and neither is in `main`.
Restricting on-demand tools to `main` therefore rules out much of what a
harness asks for, while the property that makes `main` worth trusting -
the review behind it - is not something a package's signature says
anything about.

## Decision

- **A mirror lists repositories.** `images.<name>.tools.mirror` names the
  https root the repositories hang under, `images.<name>.tools.repos`
  lists them in the order they are tried (`main`, then `community`, as
  `install-runner.sh` writes it) and `images.<name>.tools.arch` names the
  package directory's architecture, which is how the mirror lays them
  out. One host is pinned once: every repository is fetched from that
  root, so a second repository cannot quietly move the fetch to another
  host, and the https-only and no-userinfo rules apply to the root.
- **Each repository's index is verified on its own.** Every repository's
  `APKINDEX.tar.gz` is fetched and its own signature verified against the
  same pinned keys before anything is parsed, under the same caps. The
  runner's index cache holds one entry per repository, so a repository
  that stops answering does not take the others' package lists with it,
  and one whose signature fails is refused without touching the rest.
- **A package carries its repository.** A dependency may live in another
  repository than the package naming it - in v3.24 `npm` (`community`)
  depends on `nodejs` (`main`) and `go` (`community`) on `binutils`
  (`main`) - so the repository a package was found in travels with it and
  its file is fetched from that repository's directory. Nothing else in
  the trust chain changes: each file is still bound to the signed index
  that named it by that index's `C:` checksum, and `apk` in the guest
  still verifies each package's own signature at install time.
- **Lookup tries the repositories in order.** A name carried by more than
  one repository resolves to the first that has it, `main` before
  `community`, so adding a repository cannot silently change what a pick
  that already worked installs.
- **A repository that is down is not a failed run.** The runner offers
  what the repositories that did answer carry and reports the state of
  its repositories as a whole; the picker says when the listing is
  incomplete rather than presenting it as the whole answer.

## Consequences

- **Community is less reviewed than main, and the same keys sign both.**
  The release keys pinned at install (`/etc/apk/keys`) are the ones that
  sign `community` too, so a valid signature proves a package came from
  Alpine's infrastructure and says nothing about how much review stood
  behind it. A community maintainer, or a compromise of the community
  build path, is now a wider supply-chain surface than `main` alone was.
  Accepted: the user decided community tools are worth it. The controls
  that still apply are the ones ADR-0026 already lists - the signed
  index, the `C:` binding, `apk`'s own verification in the guest, the
  `HCC_TOOLS_DENY` deny list and the byte caps - and an operator who wants
  only `main` names only `main`.
- **The deny list gets its own name.** It was `HCC_TOOLS`, read from the
  environment or from `/etc/hcc/tools` - but that file is the image's tool
  catalog, written by `install-runner.sh`, so every tool the image offered
  was also denied and no harness could ask for one. It is now
  `HCC_TOOLS_DENY` / `/etc/hcc/tools-deny`, empty by default. The migration
  moves an old catalog file aside as `tools.pre-0027` with a note rather
  than carrying its names into the brake: an update must not start
  refusing the catalog it was installed with.
- The explanation and the risk rating name both repositories plainly:
  the policy sees a package name and cannot know which repository carries
  it, or even whether the pick is already in the image's catalog.
- The first run of a community tool pays its fetch and its
  cross-repository dependencies; later runs are cache hits.