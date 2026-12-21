# ADR-0032: A harness update rebuilds the image through the one build path and swaps it when no job boots from it

- Status: accepted
- Date: 2026-12-21

## Context

The harness catalogue (ADR-0031) shows, per harness, the version each runner's
image carries and the newest release the npm registry names. A person reading
that page wants to act on it: update a runner to the newest release, or roll a
runner back to the image it carried before. The update replaces a program that
runs inside every sandbox, so the path to it is a security decision: who may
start it, what reaches the machine that builds, and what a running job sees
while the swap happens.

Two runners exist and they cannot update the same way. A Linux runner builds
its images as an admin user through `deploy/install-runner.sh`, whose only root
access is the one sudoers rule; a build as the runner user is not that rule. A
Mac runner runs unprivileged and builds its images in Docker
(`hack/vz/build-images.sh`, ADR-0016), a task the runner process may own.

## Decision

- **The update is an operator action, not an agent capability.** It starts from
  the Control Center by a person; agents' risk ratings and `hcc explain` are
  unchanged. The runner's event log carries who started it, when, from which
  version to which, and the result.
- **One build path.** Both routes call the build the repository already ships -
  `hack/vz/build-images.sh` on a Mac, `deploy/install-runner.sh` on Linux -
  with the version and the integrity as parameters. There is no second
  builder. That build fetches the tarball and verifies it against the pinned
  integrity: the single point where the tarball is checked.
- **No URL in the request.** The request carries the image, the version, the
  integrity and the action. The receiver builds the fetch URL itself from a
  fixed pattern (registry.npmjs.org, `@anthropic-ai/claude-code-<platform>`,
  the version), and the version and the integrity are validated as strictly as
  they can be - semver, and `sha512-` plus 86 base64 characters plus `==` -
  before they reach a shell. Free text never reaches a shell on any runner.
- **Linux updates go over ssh, through the install path.** The Control Center
  runs the runner's own `install-runner.sh` in stages: a build stage that
  rebuilds only the image asked for at the given version and integrity into
  `<image>.new`, then a hold - the runner's own swapping hold, over its API,
  so new jobs for the image queue while the swap waits - then the wait for the
  jobs that still boot from it, then a swap stage that moves the staged image
  into place with the old one as `<image>.prev`, then the release. The hold is
  released on every path, including a failed build and a timeout. The build
  runs before the hold, so running jobs are not blocked for the minutes it
  takes. All of it runs under the sudo rule the install already has; a host
  whose sudo asks for a password says so, in words, and never shows the exit
  code. A Mac runner updates over its runner API, unprivileged, in Docker, with
  the same hold, wait and swap.
- **The swap waits for the jobs it disturbs.** The build may run alongside
  running jobs; the swap happens only when no job boots from the image any
  more, and while it waits the update wears `waiting` with the count. New jobs
  for the image are held (queued) across the few milliseconds of the swap, so
  no job ever boots from a half-swapped directory.
- **The old image stays for one rollback.** The swap keeps it as `<image>.prev`;
  the rollback walks the same path in reverse. A rollback with nothing behind
  it is refused, not guessed.
- **The build script is the runner's own, and checked.** The runner executes
  `vz.buildScript`; the config validates it as absolute, owned by the runner's
  user and not world-writable, because the runner runs it. A runner without it
  says so instead of answering 501 silently: it was not installed from a
  checkout, and it updates with Update runner.
- **Docker missing is named.** A Mac build without Docker reports "Docker is
  not running; start Docker Desktop and try again", the person's way out, not
  the script's raw output.

## Consequences

- The update adds no agent capability and no new root access: the Linux route
  reuses the install's sudo rule, the Mac route runs unprivileged in Docker.
- The version a run used is recorded per run (ADR-0031), so the event log's
  "from X to Y" can always be checked against the runs.
- The update policy ("Ask me", "Always newest, when idle", "Stay on this
  version") is stored per harness; only "Ask me" acts today. The idle check
  starts in a later release, and the UI says so instead of pretending.