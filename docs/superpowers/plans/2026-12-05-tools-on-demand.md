# Tools on demand Implementation Plan

Status: done in #76 (6895e3e), #78 (08bbc5a), #79 (1fa3b15), #80 (61acbb3) and #86 (e3d55e6).

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task (the supervisor's standing rule forbids subagents, so native execution is the only method). Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A harness may name any Alpine package it needs; the runner fetches the missing package files from one configured signed Alpine mirror, verifies the index and every file against keys pinned at install time, caches them content-addressed, and stages them into a per-job read-only catalog device, so the guest's init contract (offline `apk add --no-network`, re-verify, unmount) does not change at all.

**Architecture:** The static catalog (ADR-0010: `tools.ext4` + `packages.txt`, built at runner install) becomes the seed of a runner-side cache. `internal/tools` grows a fetch/verify/cache layer: the mirror's APKINDEX is fetched and its signature verified against the pinned release keys; a minimal index parser resolves a package and its dependencies against the image's installed set; each `.apk` is downloaded, checked against the index's `C:` checksum and its own signature, and stored content-addressed in the cache. The runner resolves a harness's grants against catalog ∪ cache, fetching what is missing (unless the admin deny list refuses it, the package itself or anything the closure pulls in), and stages exactly the needed files into a fresh per-job ext4 built with `mke2fs -d`. The task JSON's `.tools.files` / `.tools.packages` shape is unchanged, so `deploy/images/common.sh`'s `hcc_tools` is untouched and the guest's apk still re-verifies every signature.

**Tech Stack:** Go (stdlib only: `crypto/rsa`, `archive/tar`, `compress/gzip`, `encoding/hex`), bash for the install scripts, plain ES modules for the web UI, node for the view tests.

**Spec:** bean `hcc-7ewn` (approved 2026-12-05, plus the supervisor's review changes of 2026-12-05), quoted in Global Constraints; amends ADR-0010 (`docs/adr/0010-tools.md`).

## Global Constraints

- The harness picks: `spec.permissions.tools.install` entries are `name` or `name@version` (spec.ValidPackage), unchanged. A harness naming `name@version` gets exactly that version: if the mirror no longer offers it, the job is refused with a plain message - never a silent upgrade. An unpinned name is resolved at run time to the latest version the index carries when the job starts; the resolved version is recorded on the job (the run shows it) and the explain says "latest at run time" for it. The explain output shows the exact versions chosen.
- The runner fetches the picked `.apk` plus the dependencies the image lacks, from ONE configured https mirror (`runner.yaml`, default `https://dl-cdn.alpinelinux.org`; the Settings card will show and edit it as a follow-up), never over http and never following a redirect to another host; verifies the APKINDEX's own signature against the keys pinned at install time, then every fetched `.apk` against the index's `C:` checksum AND its own signature; a mismatch is refused and never cached. The cached index is refreshed at most every 6 hours (`tools.indexTTL`, configurable). The VM's `apk add --no-network` re-verifies every signature in the guest - that stays, and the ADR says so.
- Fetch caps, each with its own test: bytes per file, bytes per job, total cache bytes, and a timeout.
- The cache writes atomically (tmp + rename), locks per package, and is content-addressed by checksum; a corrupt or partial entry is detected on read and refetched.
- `HCC_TOOLS` becomes an optional admin deny list, read by the runner at start (environment, else the file `/etc/hcc/tools`). Deny wins over any pick - and over any dependency the closure pulls in: a denied dependency refuses the whole job with a message naming it, because a job without a tool it asked for is not the job the user saw explained. `tools.ext4` seeds the cache (its files are extracted into the cache directory at install time).
- The runner gains egress to the mirror at job time: this adds a risk reason and an explain line (`internal/policy`).
- Fuzz targets, added to `make fuzz`: the APKINDEX parser and `VerifyAPK`.
- A new ADR (0026) amends ADR-0010 and is written FIRST (task 0), reviewed before any code; `docs/threat-model.md` is updated in the same commit.
- Harness page: search plus chips picker, tool sets as a picking aid (e.g. "Go dev"). Runner page: no tool maintenance; it shows the cache.
- No new module dependencies: stdlib only. Signature verification supports RSA PKCS#1 v1.5 over SHA-256; a key of another type is refused with a clear error, never guessed.
- Deny by default and tests with the code (including the denied and failure paths) per CONTRIBUTING.md.
- Conventional Commits; one commit per task; the gate (`golangci-lint cache clean` + `make check`) after each; no push.

## Review Focus

- A tampered or foreign-signed index or `.apk` must never reach a job or the cache: the index's signature and each file's `C:` checksum and signature are checked before anything is written, and a tampered fixture test pins it (Task 1, Task 2).
- A dependency closure must not pull a package the image already has, nor a version the mirror does not carry, nor a denied name: the closure subtracts the image's installed set, takes exact name-version pairs from the index, and refuses the job when any name in it is denied (Task 2, Task 3).
- A fetch must be bounded and honest: per-file, per-job and total-cache caps and a timeout, one https mirror, no cross-host redirects - each limit has a test (Task 2).
- A denied tool must not slip through the web picker's free-text add: the server re-checks the deny list at job start, and the picker shows denied names as refused (Task 3, Task 6).
- A runner without `mke2fs` (a Mac) cannot stage on demand: the job fails with a sentence saying so, never silently without the tool (Task 3).

---

### Task 0: ADR 0026 and the threat model (before any code)

**Files:**
- Create: `docs/adr/0026-tools-on-demand.md`
- Modify: `docs/threat-model.md`

**Interfaces:**
- Consumes: nothing; amends `docs/adr/0010-tools.md`.
- Produces: the decision on record, reviewed by the supervisor before Task 1.

- [ ] **Step 1: Write the ADR**

Status accepted, date 2026-12-05, "Amends: ADR-0010". Context: the static catalog is only as current as the last runner install and every offered package costs boot time. Decision: the harness picks any valid package, pinned by name or name@version with no silent upgrade; the runner fetches from one configured https mirror, verifies the index signature and each file's checksum and signature against keys pinned at install time, caches content-addressed with atomic writes and per-package locks, and stages per job read-only; the guest's `apk add --no-network` re-verifies and stays; `HCC_TOOLS` becomes the admin deny list, deny winning over picks and over closure dependencies; the runner gains host egress to the mirror at job time. Consequences: first run of a tool costs a fetch; the cache grows under a total cap; a runner without `mke2fs` cannot stage on demand; a denied dependency refuses the job.

- [ ] **Step 2: Update the threat model in the same commit**

Add rows: the runner host now reaches one configured https mirror at job time (URL from install-time config, keys pinned on disk, no cross-host redirects); a compromised mirror or cache cannot inject code because checksums and signatures are checked before caching and apk re-verifies in the guest; the agent stays unprivileged and network-less beyond its allowlist; the deny list is the admin's brake over picks and dependencies.

- [ ] **Step 3: Gate and commit**

Run: `golangci-lint cache clean && make check` (docs-only, but the gate runs anyway)
Commit: `docs: ADR 0026, tools on demand, and the threat model`
Report the hash; the supervisor reviews before Task 1.

### Task 1: Signature verification in internal/tools

**Files:**
- Create: `internal/tools/verify.go`
- Create: `internal/tools/verify_test.go`
- Create: `internal/tools/fuzz_test.go`
- Modify: `Makefile` (fuzz target list)

**Interfaces:**
- Consumes: nothing (first code task).
- Produces: `func VerifyAPK(r io.Reader, keys []rsa.PublicKey) error` — reads a gzip'd APK, verifies the first `.SIGN.RSA*` member's PKCS#1 v1.5 SHA-256 signature over the decompressed tar stream prefix up to that member's header, and returns nil when it holds. `func LoadKeys(dir string) ([]rsa.PublicKey, error)` — reads PEM public keys from a directory. `ErrNoKey`, `ErrTampered`, `ErrKeyType` sentinel errors.

- [ ] **Step 1: Write the failing test**

`verify_test.go` builds a fixture in the test: an RSA-2048 key, a two-member tar (one file, then a `.SIGN.RSAtest` member holding the PKCS#1 v1.5 SHA-256 signature over the tar bytes before the signature member's header), gzipped. Cases: the fixture verifies; flipping one byte of the signed file yields `ErrTampered`; a key not in `keys` yields `ErrNoKey`; a fixture signed with a `.SIGN.ed448x` member yields `ErrKeyType`. Plus a round trip through `LoadKeys` on a temp dir with one PEM key.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/tools -run TestVerifyAPK -v`
Expected: FAIL, `VerifyAPK undefined`.

- [ ] **Step 3: Implement verify.go**

Stream-decode the gzip into a bounded buffer (`MaxAPKBytes = 64 << 20`, over which an error returns), walk it with `archive/tar`, tracking the byte offset of each member (`512 + round(size, 512)`); on the first `.SIGN.RSA*` member read its payload and verify over `data[0:offset]`. `LoadKeys` parses PEM blocks with `x509.ParsePKIXPublicKey`, erroring on non-RSA keys per `ErrKeyType`.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/tools -run TestVerifyAPK -v`
Expected: PASS.

- [ ] **Step 5: Add the fuzz target and run it**

`fuzz_test.go`: `func FuzzVerifyAPK(f *testing.F)` — feeds arbitrary bytes plus a fixed test key; must not panic. Add `internal/tools` to the Makefile's fuzz target list the way the other targets are listed.
Run: `go test ./internal/tools -run FuzzVerifyAPK -fuzz FuzzVerifyAPK -fuzztime=10s`
Expected: no crashes.

- [ ] **Step 6: Gate and commit**

`feat(tools): verify a package's signature against pinned keys`

### Task 2: Index, fetch and cache in internal/tools

**Files:**
- Create: `internal/tools/fetch.go`
- Create: `internal/tools/cache.go`
- Create: `internal/tools/fetch_test.go`
- Create: `internal/tools/cache_test.go`
- Modify: `internal/tools/fuzz_test.go` (the index parser fuzz target)

**Interfaces:**
- Consumes: `VerifyAPK`, `LoadKeys` (Task 1); the catalog's grant grammar (`name`, `name@version`).
- Produces: `type Mirror struct { Base string }` (https only; `NewMirror` refuses http and any redirect to another host); `func (m Mirror) Index(ctx, keys []rsa.PublicKey) (*Index, error)` — fetches `APKINDEX.tar.gz`, verifies the index's own signature with `VerifyAPK`'s machinery, parses it; `type Index struct` with `func (ix *Index) Lookup(name, version string) (Package, bool)` (an unpinned name takes the index's version; a pinned name the mirror does not carry is not found) and `func (ix *Index) Closure(name, version string, have map[string]bool) ([]Package, error)` (exact name-version pairs, dependencies included, minus `have`); `type Cache struct` over a directory with `func Open(dir string) (*Cache, error)`, `func (c *Cache) Get(checksum string) (files []string, ok bool)` (a corrupt or partial entry reports not-ok so the caller refetches), `func (c *Cache) Add(pkg Package, files map[string][]byte) error` (content-addressed by checksum, tmp + rename, a lock per package), `func (c *Cache) Seed(files map[string][]byte) error`, `func (c *Cache) Stats() (packages, files, bytes int)`; `func Fetch(ctx, m Mirror, ix *Index, cache *Cache, name, version string, keys []rsa.PublicKey, opts FetchOpts) ([]string, error)` with `FetchOpts{PerFile, PerJob, TotalCache int64; Timeout time.Duration}` — each limit returns its own error.

- [ ] **Step 1: Write the failing tests**

`fetch_test.go` serves a fixture over `httptest`: a signed `APKINDEX.tar.gz` (members `P:`, `V:`, `C:` checksum, `D:` deps for three packages, one depending on another) and two fixture APKs (one good, one tampered). Cases: `Index.Closure` returns the dependency plus the package and subtracts `have`; a pinned version the index lacks is not found; `Fetch` stores verified files content-addressed and returns their names; a tampered fixture yields `ErrTampered` and nothing in the cache; a bad index signature refuses; an http mirror or a cross-host redirect is refused by `NewMirror`/fetch; `PerFile`, `PerJob` and `TotalCache` exceeded each yield their own error.
`cache_test.go`: `Open` on an empty dir; `Add` then `Get` round trip; `Stats`; `Seed` then `Get`; a half-written manifest never reads back; a truncated content file reports not-ok.
`fuzz_test.go`: `FuzzParseIndex` over arbitrary bytes, no panic.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/tools -run 'TestIndex|TestFetch|TestCache|TestMirror' -v`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement fetch.go and cache.go**

The index parser reads `APKINDEX.tar.gz` from `m.Base`, extracts the `APKINDEX` member, verifies its signature against `keys`, and parses `P:`/`V:`/`C:`/`D:` into packages (deps split on commas). `Closure` walks dependencies depth-first, skipping names in `have`, taking exact versions from the index. Files are downloaded from `m.Base`, checked against the index's `C:` checksum and verified with `VerifyAPK` before anything is written, and stored as `<dir>/by-checksum/<checksum>/<file>` with a tmp + rename under a per-package lock; the manifest (`<dir>/manifest.txt`, packages.txt grammar) is rewritten after each package. `Fetch` caps each file at `opts.PerFile`, the job at `opts.PerJob` and the cache at `opts.TotalCache` (defaults 64 MiB, 512 MiB, 4 GiB) and wraps everything in `opts.Timeout`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/tools -v`
Expected: PASS (whole package, including Task 1's).

- [ ] **Step 5: Gate and commit**

`feat(tools): fetch, verify and cache packages from a signed mirror`

### Task 3: The runner resolves, fetches, stages and denies

**Files:**
- Modify: `internal/runner/runner.go` (resolveTools at :393 and the job build that attaches the catalog)
- Modify: `internal/runnerd/config.go` (`ToolsConfig` gains `Mirror string` and `Keys string`)
- Modify: `internal/runnerd/config.go` Catalogs() (also opens the cache and the deny list)
- Create: `internal/runner/stage.go` (per-job ext4 staging)
- Create: `internal/runner/stage_test.go`
- Modify: `internal/runner/runner_test.go`

**Interfaces:**
- Consumes: `tools.Fetch`, `tools.Cache`, `tools.Mirror`, `tools.VerifyAPK` (Tasks 1-2).
- Produces: `type toolResolve struct { pkgs, files []string; staged bool }` and `func (r *Runner) resolveTools(h *spec.Harness) (toolResolve, error)` — `staged` says the files must be staged per job (something was fetched) rather than read from the prebuilt drive; `type stage struct{ img string }` with `func stageTools(files []string, cache *tools.Cache) (*stage, error)` and `func (s *stage) dev() string` / `func (s *stage) close()`; `func (r *Runner) denyList() map[string]bool` reading `HCC_TOOLS` from the environment else `/etc/hcc/tools`.

- [ ] **Step 1: Write the failing tests**

`stage_test.go`: `stageTools` with a fake cache and a fixture file list produces an ext4 image whose listing (skipped when `mke2fs` is absent, with `t.Skip`) contains the files, and `close` removes it; without `mke2fs` and with files needing staging it returns the error sentence "this runner cannot stage tools on demand: mke2fs is not installed".
`runner_test.go`: resolveTools with an injected fetcher (a `toolFetcher` interface field on Runner, defaulted to the real one) — a grant missing from the static catalog is fetched and its files returned; a denied grant (deny list contains the name) errors "tool %s is refused by this runner's admin"; a denied name inside the closure refuses the whole job naming it; a pinned version the mirror lacks errors with the plain no-upgrade message; a grant missing with no mirror configured errors as today ("is not offered by this runner's image"); a grant present statically needs no fetch (the fetcher counts calls).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/runner -run 'TestStage|TestResolveTools' -v`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement**

`resolveTools`: resolve grants against the static catalog first; for each grant the catalog does not offer, check the deny list, then require `cfg.Tools[image].Mirror` and `Keys`, load the keys, open the cache, `Index` + `Closure` + `Fetch` — and refuse the job when any name the closure pulls in is denied, naming it. An unpinned grant takes the index's version and the resolved `name@version` is recorded on the job so the run shows it. Set `staged` when anything was fetched. The job build: when `staged`, copy the needed files from the cache into a fresh temp dir and build the ext4 with `mke2fs -t ext4 -d <dir> <img>` sized to the files' total plus 1 MiB, and attach `stage.dev()` where today it attaches the prebuilt drive, with `stage.close()` when the job ends; when not `staged`, keep today's prebuilt drive untouched (no behaviour change). The task JSON keeps `.tools.files` (the needed names) and `.tools.packages`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/runner ./internal/runnerd -v`
Expected: PASS.

- [ ] **Step 5: Gate and commit**

`feat(runner): fetch missing tools on demand and stage them per job`

### Task 4: Install scripts seed the cache and pin the keys

**Files:**
- Modify: `deploy/install-runner.sh`
- Modify: `hack/vz/build-in-container.sh`
- Modify: `hack/vz/build-images.sh` (passes the new config fields through)

**Interfaces:**
- Consumes: `tools.Cache.Seed`'s manifest grammar (packages.txt lines).
- Produces: at install time, as root: `tools.ext4` built from a fixed default list (the current `HCC_TOOLS` default string, no longer overridable); its files extracted into the runner's cache directory; the image's installed package set written to `<cachedir>/image-packages.txt`; the mirror's signing keys copied to `<keysdir>/`; `runner.yaml`'s `images.<name>.tools` gaining `mirror:` and `keys:`.

- [ ] **Step 1: Change install-runner.sh**

Drop the `HCC_TOOLS` read (lines 25-28) and build from `DEFAULT_TOOLS` (the current default string moved into the script); after building `tools.ext4`, mount it read-only, copy the `.apk` files into the cache dir, write the manifest and `image-packages.txt` (from the test-install's package db), copy the release keys; write `mirror:` and `keys:` into the generated `runner.yaml`. Same for the vz image build in `hack/vz/build-in-container.sh`, with the cache dir under the local layout's state dir (`internal/local/layout.go`'s home).

- [ ] **Step 2: Verify by hand on hcc-dev**

Run: `make deploy-runner HOST=hcc-dev TARGET=server:hcc-dev` then on hcc-dev: `ls /var/lib/hcc/tools-cache | head` shows seeded packages and `image-packages.txt`; `grep -A4 "tools:" /etc/hcc/runner.yaml` shows `mirror:` and `keys:`.
Expected: the cache holds the default packages' files; the config names the mirror and keys.

- [ ] **Step 3: Gate and commit**

`build(runner): seed the tool cache and pin the mirror keys at install`

### Task 5: Policy says the runner fetches, and rates it

**Files:**
- Modify: `internal/policy/explain.go` (the tools line at :236 and `Risk()` at :46)
- Modify: `internal/policy/explain_test.go`

**Interfaces:**
- Consumes: `spec.permissions.tools.install`.
- Produces: the explain line gains, when `Tools.Install` is non-empty, the exact versions as chosen ("go@1.25.4-r0", not "go") - and an unpinned pick reads "go (latest at run time)" - plus: " The runner fetches and verifies any it does not have yet, from the image's own signed mirror, before the agent starts; the agent itself installs nothing."; `Risk()` gains the reason "fetches packages from the network before the agent starts" (medium, like the other network-fetching grants).

- [ ] **Step 1: Write the failing test**

`explain_test.go`: a harness with `tools.install: [go@1.25.4-r0]` explains the fetch sentence and names `go@1.25.4-r0` exactly; a harness with `tools.install: [go]` says "latest at run time"; its risk reasons contain the new line; a harness without tools does not.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/policy -run TestExplain -v`
Expected: FAIL on the missing sentence.

- [ ] **Step 3: Implement and pass**

Add the sentence and the risk reason; run `go test ./internal/policy -v` → PASS.

- [ ] **Step 4: Gate and commit**

`feat(policy): tools on demand are explained and rated`

### Task 6: The harness page picker

**Files:**
- Create: `internal/control/web/toolsets.js`
- Modify: `internal/control/web/harness-form.js` (the `tools(ed)` section at :898)
- Modify: `internal/control/remote_serve.go` (appFiles gains `/toolsets.js`)
- Modify: `internal/control/webview_test.go` (the node test lives here)

**Interfaces:**
- Consumes: `r.status.tools[image]` (offered names), the chosen grants, the runner's deny list (passed in as names).
- Produces: `TOOL_SETS` (array of `{ name, tools }`: "Go dev" = go, gcc, musl-dev, make; "Python" = python3, py3-pip; "Node" = nodejs, npm; "Basics" = curl, make, git) and `filterTools(offered, sets, query, denied)` returning the matching names plus which are denied; the picker: a search box, the chosen tools as removable chips, the matching names as checkboxes (denied ones disabled and marked refused), the sets as one-click chips, and a free-text "add name" input validated by the same grammar the server checks (`^[a-z0-9][a-z0-9._+-]{0,127}$`, optional `@version`).

- [ ] **Step 1: Write the failing node test**

In `webview_test.go`, `TestToolPicker`: import toolsets.js; `filterTools` with a query matches by substring; a set expands to its tools; a denied name is listed as refused.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/control -run TestToolPicker -v`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement toolsets.js and rewire tools(ed)**

Replace the checkbox list with the picker; keep `put(ed.doc, "spec.permissions.tools.install", next)`; the free-text add appends the validated name; the "Need another tool? Add it on the runner's page" help line is replaced by "The runner fetches and verifies anything its image does not have yet."

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/control -run TestToolPicker -v` → PASS.

- [ ] **Step 5: Gate and commit**

`feat(web): the harness page picks tools by search, chips and sets`

### Task 7: The runner page shows the cache, no maintenance

**Files:**
- Create: `internal/control/web/runnertools.js`
- Modify: `internal/control/web/app.js` (runnerView's tools card at :1090/:1150; remove `changeTools` and the install dialog's tools parameter at :1214/:1269/:1283)
- Modify: `internal/control/install.go` (drop `checkTools` and the tools parameter of `start`)
- Modify: `internal/control/webview_test.go`

**Interfaces:**
- Consumes: runner status' new `toolsCache` field (`{packages, files, bytes}`; added to the runnerd status JSON in `internal/runnerd` and passed through the Control Center).
- Produces: `toolsCard(ui, r, st)` in runnertools.js: the cache summary ("N packages, M files, X MiB cached"), the offered list per image, and the sentence "The runner fetches and verifies tools it does not have yet, from the image's own signed mirror."; no buttons.

- [ ] **Step 1: Write the failing node test**

`TestRunnerToolsCard`: `toolsCard` renders the cache numbers and no button whose text is "Change the tools"; with no cache it says the cache is empty.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/control -run TestRunnerToolsCard -v`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement and remove the maintenance path**

Add the runnerd status field and the card module; delete `changeTools`, the tools parameter of `installRunner`/`start`, and `checkTools`; app.js wires `toolsCard` into runnerView.
Run: `go test ./internal/control -run TestRunnerToolsCard -v` → PASS; `go test ./internal/control ./internal/runnerd -v` → PASS.

- [ ] **Step 4: Gate and commit**

`feat(web): the runner page shows the tool cache instead of maintaining tools`

### Task 8: End-to-end on a real runner

**Files:**
- Modify: `e2e/` (the build-tagged e2e suite; add one harness case and one denial case)

**Interfaces:**
- Consumes: everything above on hcc-dev.
- Produces: an e2e case whose harness asks for a package outside the default catalog (say `jq`) and asserts the job's console shows it installed and running; a denial case whose admin deny list refuses a tool the harness asks for and asserts the job fails with the admin sentence.

- [ ] **Step 1: Add the cases and run them**

Run: `make e2e E2E_HOST=hcc-dev`
Expected: both new cases pass with the rest of the suite.

- [ ] **Step 2: Gate and commit**

`test(e2e): tools on demand install, and the admin deny list refuses`