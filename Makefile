GO       ?= go
FUZZTIME ?= 30s

.PHONY: all handover handover-test build test cover fuzz lint vuln snapshot check clean e2e e2e-vz deploy-runner ui-snap

all: check build

# A checkout's version, as the Control Center's runner installer names it.
VERSION_PKG = github.com/first-it-consulting/harness-control-center/internal/version
VERSION_FLAGS = -X $(VERSION_PKG).Version=$$(git describe --tags --always --dirty) -X $(VERSION_PKG).Commit=$$(git rev-parse --short HEAD)

build:
	$(GO) build -trimpath -ldflags "$(VERSION_FLAGS)" -o bin/hcc ./cmd/hcc
ifeq ($(shell uname -s),Darwin)
	# Ad-hoc signature with the virtualization entitlement (ADR-0016).
	# A name of its own that stays: without one codesign makes a new one from
	# each build's bytes, and macOS then sees another program every time.
	codesign --force --sign - --identifier io.github.first-it-consulting.hcc --entitlements hack/vz/entitlements.plist bin/hcc
endif

test:
	$(GO) test -race ./...

cover:
	$(GO) test -race -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -1

fuzz:
	$(GO) test ./internal/spec -run='^$$' -fuzz='^FuzzParse$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/spec -run='^$$' -fuzz='^FuzzParseBundle$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/spec -run='^$$' -fuzz='^FuzzImportMCPServers$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/policy -run='^$$' -fuzz='^FuzzCheckEgress$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/policy -run='^$$' -fuzz='^FuzzModelLocalNeverChangesDecisions$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/results -run='^$$' -fuzz='^FuzzSanitize$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runnerd -run='^$$' -fuzz='^FuzzHarnessUpdateRequest$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/local -run='^$$' -fuzz='^FuzzKeptHarnessDir$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzActivityWire$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/cron -run='^$$' -fuzz='^FuzzNext$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzParse$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzEffectiveLines$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzRegistryPackument$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzSplitMembers$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzParseIndex$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzSignMember$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzVerifyIndexSignature$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/tools -run='^$$' -fuzz='^FuzzCheckPackageChecksum$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzPairRequest$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzProviderPrices$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzMCPRefsIn$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/mcp -run='^$$' -fuzz='^FuzzToolCalls$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/mcp -run='^$$' -fuzz='^FuzzStrictJSON$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/mcp -run='^$$' -fuzz='^FuzzFilterToolsList$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runner -run='^$$' -fuzz='^FuzzParseClaudeLine$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runner -run='^$$' -fuzz='^FuzzParseSession$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runner -run='^$$' -fuzz='^FuzzStreamWriter$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runnerd -run='^$$' -fuzz='^FuzzWithSettings$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/runnerd -run='^$$' -fuzz='^FuzzReadHarnessManifest$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzEncodeForm$$' -fuzztime=$(FUZZTIME)
	$(GO) test ./internal/control -run='^$$' -fuzz='^FuzzPreferences$$' -fuzztime=$(FUZZTIME)

lint:
	golangci-lint run

vuln:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

# Layout screenshots of the web UI at three widths, for a human to look at
# (not used in CI). Start the Control Center, then pass its login link:
#   bin/hcc control serve
#   make ui-snap LOGIN='http://127.0.0.1:7878/login?token=...' [PAGE='#/settings']
ui-snap:
	@test -n "$(LOGIN)" || { echo "usage: bin/hcc control serve, then make ui-snap LOGIN='http://127.0.0.1:7878/login?token=...' [PAGE='#/settings'] [WIDTHS='1770,976,400'] [OUT=/tmp/ui-snap]"; exit 2; }
	node hack/ui-snap.mjs --login '$(LOGIN)' --path '$(or $(PAGE),#/dashboard)' --widths '$(or $(WIDTHS),1770,976,400)' --out '$(or $(OUT),/tmp/ui-snap)'

# End-to-end tests with real VMs on a host installed with deploy-runner,
# e.g. make e2e E2E_HOST=hcc-dev: as hcc-runner, through hcc-helper, with
# the installed image. The daemon is stopped meanwhile (it would share VM
# identities).
e2e:
	@test -n "$(E2E_HOST)" || { echo "set E2E_HOST"; exit 1; }
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) test -c -tags e2e -o bin/fc-e2e.test ./internal/sandbox/firecracker
	scp $(SSH_OPTS) -q bin/fc-e2e.test $(E2E_HOST):fc-e2e.test
	ssh $(SSH_OPTS) $(E2E_HOST) 'set -u; t=$$(mktemp -d /var/tmp/hcc-e2e.XXXXXX); chmod 0755 $$t; install -m 0755 fc-e2e.test $$t/; rm -f fc-e2e.test; \
		sudo systemctl stop hcc-runner; \
		cd $$t && sudo -u hcc-runner HCC_E2E_CONFIG=/etc/hcc/runner.yaml ./fc-e2e.test -test.run E2E -test.v -test.timeout 20m; rc=$$?; \
		cd / && rm -rf $$t; sudo systemctl start hcc-runner; exit $$rc'

# End-to-end tests of the vz provider on this Mac (ADR-0016), with real
# VMs from the images hack/vz/build-images.sh built.
VZ_IMAGES ?= $(HOME)/Library/Application Support/hcc/local/images
e2e-vz:
	HCC_VZ_IMAGES="$(VZ_IMAGES)" $(GO) test -tags vz_e2e -exec $(CURDIR)/hack/vz/codesign-exec.sh -count=1 -v -timeout 10m ./internal/sandbox/vz

# Install or upgrade the runner daemon on a Linux/KVM host, e.g.
# make deploy-runner HOST=hcc-dev TARGET=server:hcc-dev
# E2E_ASSETS: Firecracker, kernel and rootfs fetched on the host by
# hack/firecracker-poc/run.sh.
E2E_HOST   ?=
E2E_ASSETS ?= ~/.cache/hcc-poc
# ConnectTimeout makes ssh connect without blocking: on some Macs a plain
# blocking connect to a LAN host name fails ("Undefined error: 0").
SSH_OPTS ?= -o ConnectTimeout=15
HOST       ?= $(E2E_HOST)
TARGET     ?=
deploy-runner:
	@test -n "$(HOST)" -a -n "$(TARGET)" || { echo "set HOST and TARGET"; exit 1; }
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath \
		-ldflags "-s -w $(VERSION_FLAGS)" \
		-o bin/hcc-linux-amd64 ./cmd/hcc
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o bin/hcc-helper-linux-amd64 ./cmd/hcc-helper
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/hcc-guest-linux-amd64 ./cmd/hcc-guest
	ssh $(SSH_OPTS) $(HOST) 'rm -rf hcc-install && mkdir -m 0700 hcc-install'
	scp $(SSH_OPTS) -q -r bin/hcc-linux-amd64 bin/hcc-helper-linux-amd64 bin/hcc-guest-linux-amd64 deploy/install-runner.sh deploy/hcc-runner.service deploy/images $(HOST):hcc-install/
	ssh $(SSH_OPTS) $(HOST) 'cd hcc-install && ./install-runner.sh ./hcc-linux-amd64 ./hcc-helper-linux-amd64 ./hcc-guest-linux-amd64 $(E2E_ASSETS) $(TARGET); rc=$$?; cd && rm -rf hcc-install; exit $$rc'

snapshot:
	goreleaser release --snapshot --clean

# Everything CI checks, runnable locally before pushing.
check: lint test vuln

clean:
	rm -rf bin dist coverage.out

# The handover check: drives the real app end to end (config tmp/handover.yaml).
handover:
	node hack/handover/handover.mjs

# Prove the handover write guard refuses the dangerous routes (no browser, no app).
handover-test:
	node hack/handover/guard_test.mjs
