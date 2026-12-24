package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/local"
	"github.com/first-it-consulting/harness-control-center/internal/plugins"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox/firecracker"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox/vz"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
	"github.com/first-it-consulting/harness-control-center/internal/version"
)

func cmdRunner(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "hcc runner: expected serve, stdio or settings\n\n%s", usage)
		return exitUsage
	}
	switch args[0] {
	case "serve":
		return cmdServe(args[1:], stderr)
	case "stdio":
		return cmdStdio(args[1:], stdin, stdout, stderr)
	case "settings":
		return cmdRunnerSettings(args[1:], stdin, stdout, stderr)
	case "pricing":
		return cmdRunnerPricing(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "hcc runner: unknown command %q\n", args[0])
		return exitUsage
	}
}

func cmdServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("runner serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "/etc/hcc/runner.yaml", "runner configuration file")
	if _, err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	if err := serve(*path, log); err != nil {
		log.Error("runner stopped", "err", err)
		return exitInvalid
	}
	return exitOK
}

// upgradeLocalConfig repairs the local Mac runner's files when a newer hcc
// starts over an older one (hcc-l8zw): a runner.yaml an older "hcc local
// up" wrote names only the catalog drive, and the pinned keys have no
// directory at all. The repair is idempotent, adds only what is missing
// and downloads nothing; the runner starts either way - a repair that
// fails leaves the image's own catalog working, so it is said, not fatal.
func upgradeLocalConfig(configPath string, log *slog.Logger) {
	if runtime.GOOS != "darwin" {
		return
	}
	l, err := local.DefaultLayout()
	if err != nil {
		return
	}
	upgradeLocal(l, configPath, log)
}

// upgradeLocal is upgradeLocalConfig's testable half: it repairs l's own
// files when configPath is the config this runner serves, and leaves any
// other config alone.
func upgradeLocal(l local.Layout, configPath string, log *slog.Logger) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return
	}
	want, err := filepath.Abs(l.Config())
	if err != nil || abs != want {
		return
	}
	changed, err := l.Upgrade()
	switch {
	case err != nil:
		log.Warn("the local runner's tool settings could not be repaired; only the image's own catalog is on offer and saving the tool deny list may fail", "err", err)
	case changed:
		log.Info("added the package mirror, Alpine keys and tool deny list path to the local runner's settings (they were missing from an older setup)")
	}
}

func serve(configPath string, log *slog.Logger) error {
	// The runner itself never needs root; only the jailer does (via the
	// sandbox Host). Refusing root keeps that boundary real.
	if os.Geteuid() == 0 {
		return errors.New("refusing to run as root: run the runner as an unprivileged user")
	}
	upgradeLocalConfig(configPath, log)
	cfg, err := runnerd.LoadConfig(configPath)
	if err != nil {
		return err
	}
	if me, err := user.Current(); err != nil || me.Username != cfg.RunnerUser {
		return fmt.Errorf("must run as the configured runnerUser %q", cfg.RunnerUser)
	}
	if cfg.IsVZ() {
		// An update cut off in the middle of its swap must not leave a runner
		// without the image it had.
		for image := range cfg.Images {
			switch healed, err := local.HealHarnessImage(cfg.VZ.ImageRoot, image); {
			case err != nil:
				log.Warn("an image could not be put back after an interrupted update", "image", image, "err", err)
			case healed:
				log.Info("an interrupted update is undone: the image from before is back", "image", image)
			}
		}
	}
	if err := cfg.CheckFiles(); err != nil {
		return err
	}
	netCfg, err := cfg.NetworkConfig()
	if err != nil {
		return err
	}
	provider, recoverVMs, err := newProvider(cfg, netCfg)
	if err != nil {
		return err
	}
	images := make([]string, 0, len(cfg.Images))
	for name := range cfg.Images {
		images = append(images, name)
	}
	catalogs, err := cfg.Catalogs()
	if err != nil {
		return err
	}
	store := runnerd.NewFileStore(cfg.StateDir, log)
	toolCache, err := tools.Open(filepath.Join(cfg.StateDir, "tools-cache"))
	if err != nil {
		return err
	}
	// The update builder exists only where an update can run: a vz runner
	// with the repository's build script configured. Linux runners update
	// over ssh (the Control Center's install path), never over their API.
	var builder runner.HarnessBuilder
	var swapper runner.HarnessSwap
	// The builder reports its phases to the runner that exists a moment
	// later: updates start only once the daemon serves, so the pointer is
	// set before any build can run.
	var running *runner.Runner
	if cfg.IsVZ() && cfg.VZ.BuildScript != "" {
		builder = func(image, version, integrity string, rollback bool) ([]runner.HarnessVersion, string, error) {
			staging, entries, err := local.BuildHarnessImage(cfg.VZ.ImageRoot, cfg.VZ.BuildScript, image, version, integrity, rollback,
				func(phase string) {
					if running != nil {
						running.RecordUpdatePhase(image, phase)
					}
				}, log)
			return entries, staging, err
		}
		swapper = func(staging, image string) error {
			return local.SwapHarnessImage(cfg.VZ.ImageRoot, image, staging)
		}
	}
	// A base added while the runner runs (ADR-0035) is written into its
	// configuration first: what the provider boots now is there after a
	// restart too.
	var adder func(string) (*tools.Catalog, error)
	var remover func(string) (int64, error)
	if vzp, ok := provider.(*vz.Provider); ok && builder != nil {
		adder = func(image string) (*tools.Catalog, error) {
			program, _ := spec.SplitImage(image)
			like, ok := cfg.Images[program]
			if !ok {
				return nil, fmt.Errorf("there is no image %q to take the kernel from", program)
			}
			dir := filepath.Join(cfg.VZ.ImageRoot, image)
			img := runnerd.ImageConfig{Kernel: like.Kernel, RootFS: filepath.Join(dir, "rootfs.ext4")}
			var cat *tools.Catalog
			if f, err := os.Open(filepath.Join(dir, "tools.txt")); err == nil { //nolint:gosec // inside the configured image root
				cat, err = tools.Parse(f)
				_ = f.Close() // read-only
				if err != nil {
					return nil, err
				}
				img.Tools = &runnerd.ToolsConfig{Drive: filepath.Join(dir, "tools.ext4"), Packages: filepath.Join(dir, "tools.txt")}
			}
			vimg := vz.Image{Kernel: img.Kernel, RootFS: img.RootFS}
			if img.Tools != nil {
				vimg.Tools = img.Tools.Drive
			}
			if err := runnerd.ApplyImage(configPath, image, img); err != nil {
				return nil, fmt.Errorf("the image is built, but could not be added to the runner's configuration: %w", err)
			}
			return cat, vzp.AddImage(image, vimg)
		}
		remover = func(image string) (int64, error) {
			if err := runnerd.DropImage(configPath, image); err != nil {
				return 0, err
			}
			vzp.RemoveImage(image)
			return local.RemoveHarnessImage(cfg.VZ.ImageRoot, image)
		}
	}
	// Every runner that keeps images on disk answers which ones have a
	// previous image to roll back to: vz and Firecracker alike, both keep
	// <image>.prev beside the live one.
	prev := func(image string) (string, bool) {
		return local.PreviousHarnessVersion(cfg.ImageRoot(), image)
	}
	// Every runner that keeps images on disk also answers what it keeps
	// and frees one: the Versions page's older versions and their delete.
	kept := func(image string) ([]runner.KeptImage, error) {
		return local.KeptHarnessImages(cfg.ImageRoot(), image)
	}
	deleteKept := func(image, version string) (int64, error) {
		return local.DeleteKeptHarnessImage(cfg.ImageRoot(), image, version)
	}
	rcfg := runner.Config{
		Provider:            provider,
		Target:              cfg.Target,
		Images:              images,
		Tools:               catalogs,
		Harnesses:           cfg.Harnesses(log),
		HarnessRead:         cfg.ReadHarnesses,
		HarnessBuilder:      builder,
		HarnessSwap:         swapper,
		HarnessAdd:          adder,
		HarnessRemove:       remover,
		HarnessPrev:         prev,
		HarnessKept:         kept,
		HarnessDeleteKept:   deleteKept,
		UpdateEventsFile:    filepath.Join(cfg.StateDir, "update-events.jsonl"),
		ToolSources:         cfg.ToolSources(),
		ToolCache:           toolCache,
		ToolsDenyFile:       cfg.ToolsDenyFile,
		MaxConcurrent:       cfg.MaxConcurrent,
		Console:             runnerd.ConsoleFunc(cfg.StateDir, log),
		Pricing:             cfg.Pricing,
		Results:             runnerd.ResultsFunc(cfg.StateDir),
		ReadResults:         runnerd.OpenResultsFunc(cfg.StateDir),
		MaxDiskMiB:          cfg.MaxDiskMiB,
		Store:               store,
		SessionStore:        store,
		Recover:             recoverVMs,
		Log:                 log,
		ScheduleStore:       store,
		MinScheduleInterval: cfg.ScheduleInterval(),
		ContactTimeout:      cfg.ContactWait(),
		LastContact:         store.LoadContact(),
		SaveContact:         store.SaveContact,
		ApprovalTimeout:     cfg.ApprovalWait(),
	}
	if cfg.Network != nil {
		// The sandboxes' own links are never a valid destination.
		var blocked []netip.Prefix
		if netCfg != nil {
			blocked = []netip.Prefix{netCfg.Subnet}
		}
		rcfg.Egress = egressFactory(blocked, cfg.Credentials, log)
	}
	// Secrets for the agent and the plugins (ADR-0020) come from the same
	// store, read for every job and every plugin run; only those of kind
	// "secret" are ever handed out.
	var secretsFor func(*spec.Harness) (map[string]string, error)
	if cfg.Credentials != "" {
		store := cfg.Credentials
		secretsFor = func(h *spec.Harness) (map[string]string, error) {
			creds, err := credentials.Load(store)
			if err != nil {
				return nil, err
			}
			return credentials.ForAgent(creds, h)
		}
		rcfg.Secrets = secretsFor
	}
	// Plugins (ADR-0013): each run in a sandbox of its own, with its own
	// share of the VM identities. MCP server plugins run for jobs
	// (ADR-0014).
	pluginStore := plugins.NewStore(filepath.Join(cfg.StateDir, "plugins"))
	mgr := plugins.NewManager(plugins.Config{
		Store: pluginStore, Provider: provider, Egress: rcfg.Egress, Images: images, Tools: catalogs,
		Target: cfg.Target, MaxVMs: cfg.PluginVMs(), Console: runnerd.ConsoleFunc(cfg.StateDir, log), Log: log,
		Secrets: secretsFor,
	})
	if cfg.PluginVMs() > 0 {
		rcfg.MCP = mgr
	}
	r, err := runner.New(rcfg)
	running = r
	if err != nil {
		return err
	}

	// Every state change goes to the log, for journald and auditing.
	events, stop := r.Subscribe(1024)
	defer stop()
	go func() {
		for e := range events {
			log.Info("job", "job", e.JobID, "harness", e.Harness, "from", e.From, "to", e.To, "message", e.Message)
		}
	}()

	l, err := runnerd.Listen(cfg.Socket, cfg.SocketGroup)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go pruneJobs(ctx, r, store, cfg.Retention, log)

	pluginsDone := make(chan struct{})
	if cfg.PluginVMs() > 0 {
		go func() { mgr.Run(ctx, r); close(pluginsDone) }()
	} else {
		close(pluginsDone)
	}

	log.Info("runner started", "version", version.Version, "target", cfg.Target, "socket", cfg.Socket, "provider", provider.Name(),
		"maxConcurrent", cfg.MaxConcurrent, "maxPluginVMs", cfg.PluginVMs(), "network", cfg.Network != nil)
	srv := runnerd.NewServer(r, cfg.StateDir, log)
	srv.EnablePlugins(pluginStore, mgr)
	srv.EnableCredentials(cfg.Credentials)
	srv.EnableSettings(configPath, cfg)
	err = srv.Serve(ctx, l)
	<-pluginsDone
	log.Info("runner stopped; all jobs and plugins were stopped")
	return err
}

// newProvider builds the configured sandbox provider and the function
// that cleans up after a previous runner process's sandboxes. Its
// directories are the runner's own.
func newProvider(cfg *runnerd.Config, netCfg *firecracker.NetworkConfig) (sandbox.Provider, func(context.Context, []string) error, error) {
	if cfg.IsVZ() {
		for _, d := range []string{cfg.StateDir, cfg.VZ.StagingDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return nil, nil, err
			}
		}
		images := map[string]vz.Image{}
		for name, img := range cfg.Images {
			i := vz.Image{Kernel: img.Kernel, RootFS: img.RootFS}
			if img.Tools != nil {
				i.Tools = img.Tools.Drive
			}
			images[name] = i
		}
		p, err := vz.New(vz.Config{StagingBase: cfg.VZ.StagingDir, Images: images, Slots: cfg.VMSlots(), ProxyPort: cfg.ProxyPort()})
		if err != nil {
			return nil, nil, err
		}
		return p, p.Recover, nil
	}
	// The jail tree (chrootBase) is root's; only these are the runner's.
	for _, d := range []string{cfg.StateDir, cfg.Firecracker.StagingDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, nil, err
		}
	}
	p, err := firecracker.New(firecracker.Config{
		StagingBase: cfg.Firecracker.StagingDir,
		// One UID/GID per concurrently running VM (jobs and plugins):
		// uid..uid+maxConcurrent+maxPluginVMs-1.
		Identities: cfg.VMSlots(),
		Host:       firecracker.NewHelperHost(cfg.Firecracker.Helper),
	})
	if err != nil {
		return nil, nil, err
	}
	return p, func(ctx context.Context, ids []string) error { return p.Recover(ctx, ids, netCfg != nil) }, nil
}

// pruneJobs enforces the retention limits now and then every hour.
func pruneJobs(ctx context.Context, r *runner.Runner, store *runnerd.FileStore, ret runnerd.Retention, log *slog.Logger) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		jobs := r.Prune(ret.MaxJobs, ret.Age())
		orphans := store.PruneOrphans(ret.Age(), time.Now())
		if len(jobs)+len(orphans) > 0 {
			log.Info("pruned old jobs", "jobs", len(jobs), "orphans", len(orphans))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// egressFactory builds each networked job's proxy from that job's own
// harness. Blocked addresses are never a valid destination. Granted
// credentials are loaded fresh for every job and get a CA of their own.
// The model endpoint is always brokered, so the job's budget can be
// metered and enforced there.
//
// With approval gates, every allowed host is brokered (inspected), so
// that no request bypasses a gate.
func egressFactory(blocked []netip.Prefix, credsPath string, log *slog.Logger) func(runner.EgressJob) (sandbox.Proxy, error) {
	return func(ej runner.EgressJob) (sandbox.Proxy, error) {
		h, jobID := ej.Harness, ej.JobID
		engine, err := policy.New(h)
		if err != nil {
			return nil, err
		}
		p := &egress.Proxy{
			Policy:       engine,
			AllowPrivate: h.Spec.Permissions.Network.AllowPrivateNetworks,
			Blocked:      blocked,
			JobID:        jobID,
			Log:          log,
			Meter:        ej.Meter,
			Local:        ej.Local,
			Activity:     ej.Activity,
		}
		for _, s := range h.Spec.MCP.Servers {
			if s.URL != "" {
				host, port, path := s.EndpointHostPort()
				p.MCP = append(p.MCP, egress.Endpoint{Name: s.Name, Host: host, Port: port, Path: path})
			}
		}
		for _, a := range h.Spec.A2A.Agents {
			host, port, path := a.EndpointHostPort()
			p.A2A = append(p.A2A, egress.Endpoint{Name: a.Name, Host: host, Port: port, Path: path})
		}
		byHost := map[string]credentials.Credential{}
		allowed := func(host string, port int) bool { return engine.CheckEgress(host, port).Allowed }
		// The store is read when the harness grants credentials or a remote
		// MCP server names one: the Control Center copies a server's
		// credential with the harness (it is a grant like any other), so it
		// is on the runner and the broker must add it to the server's
		// requests - which nothing did until now.
		needStore := len(h.Spec.Permissions.Credentials) > 0
		for _, s := range h.Spec.MCP.Servers {
			if s.URL != "" && s.Credential != "" {
				needStore = true
			}
		}
		var store map[string]credentials.Credential
		if needStore {
			if credsPath == "" {
				return nil, errors.New("this runner has no credentials configured")
			}
			var err error
			store, err = credentials.Load(credsPath)
			if err != nil {
				return nil, err
			}
			if len(h.Spec.Permissions.Credentials) > 0 {
				if byHost, err = credentials.ForHarness(store, h, allowed); err != nil {
					return nil, err
				}
			}
		}
		if err := brokerMCPCreds(byHost, store, h.Spec.MCP.Servers, allowed); err != nil {
			return nil, err
		}
		if m := h.Spec.Model; m != nil {
			if err := brokerModel(byHost, m); err != nil {
				return nil, err
			}
			_, p.ModelHost, p.ModelPort = m.EndpointHostPort()
			if p.ModelHost == "" || p.ModelPort < 1 || p.ModelPort > 65535 {
				return nil, fmt.Errorf("model endpoint %q has no host and port", m.Endpoint)
			}
		}
		var hosts, tlsHosts []string
		for host, c := range byHost {
			hosts = append(hosts, host)
			if c.Scheme == "https" {
				tlsHosts = append(tlsHosts, host)
			}
		}
		// Gates need to see every request; a tool allowlist needs to see
		// every MCP call and tool list. Both switch inspection on (the
		// same CA rule); only gates get a decider.
		inspect := len(h.Spec.Approvals.RequireFor) > 0 || p.ToolListLimited()
		if inspect {
			p.Inspect = true
			for _, r := range h.Spec.Permissions.Network.Egress {
				if host := spec.NormalizeHost(r.Host); !slices.Contains(tlsHosts, host) {
					tlsHosts = append(tlsHosts, host)
				}
			}
		}
		if len(h.Spec.Approvals.RequireFor) > 0 {
			p.Gate = func(ctx context.Context, g egress.GateRequest) error {
				return ej.Approve(ctx, runner.ApprovalRequest{Actions: g.Actions, Method: g.Method, Host: g.Host, Path: g.Path, Details: g.Details})
			}
		}
		if len(tlsHosts) > 0 { // plain-http hosts need no CA
			if p.CA, err = egress.NewCA(tlsHosts, time.Now()); err != nil {
				return nil, err
			}
		}
		p.Credentials = byHost
		log.Info("egress prepared", "job", jobID, "credentials", h.Spec.Permissions.Credentials, "brokered", hosts)
		return p, nil
	}
}

// brokerModel makes sure the model endpoint is brokered: with its
// credential if it names one (which must be for exactly that endpoint),
// otherwise without any (metering only). A plain-http endpoint always
// needs a credential: only the operator can allow plain HTTP.
func brokerModel(byHost map[string]credentials.Credential, m *spec.Model) error {
	scheme, host, port := m.EndpointHostPort()
	c, ok := byHost[host]
	switch {
	case ok && (c.Scheme != scheme || c.Port != port):
		return fmt.Errorf("model endpoint %s://%s:%d does not match its host's credential %q (%s://%s:%d)", scheme, host, port, c.Name, c.Scheme, host, c.Port)
	case ok && m.Credential != "" && c.Name != m.Credential:
		return fmt.Errorf("model endpoint %s is covered by credential %q, not %q", host, c.Name, m.Credential)
	case ok:
		return nil
	case m.Credential != "":
		return fmt.Errorf("credential %q is not for the model endpoint %s", m.Credential, host)
	case scheme == "http":
		return fmt.Errorf("the model server %s is reached over http, and that needs a key the runner adds: give its connection a key on the Models page (any word will do if the server asks for none)", host)
	}
	byHost[host] = credentials.Credential{Name: "model", Hosts: []string{host}, Scheme: scheme, Port: port}
	return nil
}

// brokerMCPCreds makes sure each remote MCP server's named credential is
// brokered for exactly that server's host and port. The Control Center
// copies a server's credential with the harness, so it is on the runner, but
// the egress proxy's list was built only from permissions.credentials: the
// server's requests went out unauthenticated. A credential that is a secret,
// that is not for this endpoint, or whose host the harness may not reach is
// a refusal, never a silent skip. An https host joins the CA's list with the
// rest, so its certificate is the broker's and the request is seen.
func brokerMCPCreds(byHost map[string]credentials.Credential, store map[string]credentials.Credential, servers []spec.MCPServer, allowed func(host string, port int) bool) error {
	var errs []error
	for _, s := range servers {
		if s.URL == "" || s.Credential == "" {
			continue
		}
		u, err := url.Parse(s.URL)
		if err != nil {
			errs = append(errs, fmt.Errorf("MCP server %q has an unreadable url", s.Name))
			continue
		}
		scheme := u.Scheme
		host, port, _ := s.EndpointHostPort()
		c, ok := store[s.Credential]
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("credential %q named by MCP server %q does not exist on this runner", s.Credential, s.Name))
			continue
		case c.Kind == credentials.KindSecret:
			errs = append(errs, fmt.Errorf("%q named by MCP server %q is a secret for the agent: the broker never adds it", s.Credential, s.Name))
			continue
		}
		if prev, dup := byHost[host]; dup {
			// Already brokered: fine when it is this very credential for
			// this very endpoint, a refusal when it is another one.
			if prev.Name == s.Credential && prev.Scheme == scheme && prev.Port == port {
				continue
			}
			errs = append(errs, fmt.Errorf("MCP server %q is for %s://%s:%d, but that host is already covered by credential %q", s.Name, scheme, host, port, prev.Name))
			continue
		}
		if !allowed(host, port) {
			errs = append(errs, fmt.Errorf("MCP server %q is for %s, which the harness may not reach on port %d", s.Name, host, port))
			continue
		}
		if !slices.Contains(c.Hosts, host) || c.Scheme != scheme || c.Port != port {
			errs = append(errs, fmt.Errorf("credential %q named by MCP server %q is not for %s://%s:%d", s.Credential, s.Name, scheme, host, port))
			continue
		}
		byHost[host] = c
	}
	return errors.Join(errs...)
}

func cmdStdio(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runner stdio", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socket := fs.String("socket", runnerd.DefaultSocket, "runner socket")
	if _, err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	if err := runnerd.Relay(context.Background(), *socket, stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "hcc runner stdio:", err)
		return exitInvalid
	}
	return exitOK
}
