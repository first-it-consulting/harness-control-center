package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/control"
)

// controlService builds the user's launchd agent; tests replace it.
var controlService = control.DefaultService

// resolveDir turns the --dir flag into an absolute path. A relative --dir
// left every path below it relative too, and the credential store refuses a
// secretFile that is not a clean absolute path, so every new secret would be
// rejected; resolving once at startup keeps the whole tree absolute.
func resolveDir(dir string) (string, error) {
	if dir == "" {
		d, err := control.DefaultDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Abs(dir)
}

func cmdControl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "hcc control: expected serve, mcp, install or uninstall\n\n%s", usage)
		return exitUsage
	}
	switch args[0] {
	case "install", "uninstall":
		return controlServiceCmd(args, stdout, stderr)
	case "open":
		return controlOpenCmd(args, stdout, stderr)
	case "serve", "mcp":
	default:
		fmt.Fprintf(stderr, "hcc control: expected serve, mcp, install, uninstall or open\n\n%s", usage)
		return exitUsage
	}
	mcpMode := args[0] == "mcp"
	fs := flag.NewFlagSet("control "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:7878", "loopback address and port to serve the web UI on")
	remote := fs.String("remote", "", "also serve https on this IP and port for your other devices (see the Devices page)")
	dir := fs.String("dir", "", "directory for control.yaml and saved harnesses (default: <user config dir>/hcc)")
	if _, err := parseFlags(fs, args[1:]); err != nil {
		return exitUsage
	}
	d, err := resolveDir(*dir)
	if err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	*dir = d
	if err := os.MkdirAll(*dir, 0o700); err != nil { //nolint:gosec // the user's own directory
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	cfgPath, libDir := control.ConfigPaths(*dir)
	srv, err := control.NewServer(cfgPath, libDir, log)
	if err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	if mcpMode {
		// MCP over stdio: stdout carries the protocol, logs go to stderr.
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := srv.ServeMCP(ctx, stdin, stdout); err != nil && ctx.Err() == nil {
			fmt.Fprintln(stderr, "hcc control mcp:", err)
			return exitInvalid
		}
		return exitOK
	}
	l, err := control.ListenLoopback(*listen)
	if err != nil {
		if control.IsAddrInUse(err) {
			// The launchd agent and a terminal serve will meet on the
			// port. Whoever holds it serves; this one stands down with a
			// clean exit, which keeps launchd from restarting it in a
			// loop - see control.IsAddrInUse.
			fmt.Fprintf(stdout, "A Control Center is already running on %s: this one is standing down.\n", *listen)
			return exitOK
		}
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	if err := srv.StartRemote(*remote); err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	if pairURL, fp := srv.RemoteInfo(); pairURL != "" {
		fmt.Fprintf(stdout, "Other devices can pair at %s<code> over https.\nCA fingerprint: %s\n", pairURL, fp)
	}
	// The link carries the secret that signs a browser in. It goes to one
	// 0600 file in the config dir and nowhere else: not to stdout, which
	// launchd redirects into the log. "hcc control open" reads it back.
	if err := control.WriteLoginLink(*dir, srv.LoginURL(l)); err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	fmt.Fprintf(stdout, "Harness Control Center is running. Open it with:\n\n  hcc control open\n\n"+
		"Settings and harnesses are in %s.\nPress Ctrl-C to stop.\n", *dir)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := srv.Serve(ctx, l); err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	return exitOK
}

// controlServiceCmd is "hcc control install" and "hcc control uninstall":
// the Control Center starts at login and comes back when it crashes, so a
// paired phone finds it after a reboot. Where hcc cannot install a service
// it prints the real instructions instead of pretending.
func controlServiceCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("control "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "directory for control.yaml and saved harnesses (default: <user config dir>/hcc)")
	if _, err := parseFlags(fs, args[1:]); err != nil {
		return exitUsage
	}
	if *dir == "" {
		d, err := control.DefaultDir()
		if err != nil {
			fmt.Fprintln(stderr, "hcc control:", err)
			return exitInvalid
		}
		*dir = d
	}
	// The plist is read at login from /, so the agent needs the absolute
	// path, and its log lives in the dir: launchd does not create it.
	a, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	*dir = a
	if args[0] == "install" {
		if err := os.MkdirAll(*dir, 0o700); err != nil { //nolint:gosec // the user's own directory
			fmt.Fprintln(stderr, "hcc control:", err)
			return exitInvalid
		}
	}
	ctx := context.Background()
	if !control.SupportsService() {
		if args[0] == "uninstall" {
			fmt.Fprintln(stdout, "hcc control uninstall: hcc did not install a service on this system, so there is nothing to undo.")
		}
		fmt.Fprintf(stdout, "\n%s\n", control.ServiceInstructions(*dir))
		return exitOK
	}
	svc, err := controlService()
	if err != nil {
		fmt.Fprintln(stderr, "hcc control:", err)
		return exitInvalid
	}
	if args[0] == "uninstall" {
		if err := svc.Uninstall(ctx); err != nil {
			fmt.Fprintln(stderr, "hcc control uninstall:", err)
			return exitInvalid
		}
		fmt.Fprintln(stdout, "The Control Center will no longer start with this Mac. Stop it with Ctrl-C if it is running now.")
		return exitOK
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, "hcc control install:", err)
		return exitInvalid
	}
	if _, err := svc.Install(ctx, exe, *dir); err != nil {
		fmt.Fprintln(stderr, "hcc control install:", err)
		return exitInvalid
	}
	fmt.Fprintf(stdout, "The Control Center now starts with this Mac and comes back when it crashes.\nIts output goes to %s.\n", control.LogPath(*dir))
	fmt.Fprintln(stdout, "If \"hcc control serve\" is running in a terminal, stop it (Ctrl-C): the two cannot\nshare the port, and the installed one takes over at the next login - or run\n\"hcc control install\" again once the terminal one is stopped.")
	fmt.Fprintln(stdout, "And keep the Mac awake: System Settings > Energy saves the phone's view of it.")
	fmt.Fprintln(stdout, "Open it with: hcc control open")
	return exitOK
}

// openBrowser and linkAlive are seams for tests.
var (
	openBrowser = defaultOpenBrowser
	linkAlive   = defaultLinkAlive
)

func defaultOpenBrowser(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", u).Run() //nolint:gosec // fixed program, our own URL argument
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Run() //nolint:gosec // fixed program, our own URL argument
	default:
		return exec.Command("xdg-open", u).Run() //nolint:gosec // fixed program, our own URL argument
	}
}

// linkTimeout is how long a Control Center may take to answer before it
// counts as stopped.
const linkTimeout = 20 * time.Second

// defaultLinkAlive asks the address the link names: a leftover file from
// a stopped Control Center must not open a dead page.
func defaultLinkAlive(u string) bool {
	// A stopped one refuses at once. A busy one can take seconds to answer,
	// and must not be reported as stopped.
	c := &http.Client{Timeout: linkTimeout}
	resp, err := c.Get(u)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// controlOpenCmd is "hcc control open": the way to reach a Control
// Center you cannot see the terminal of - the installed one, or someone
// else's terminal. --print prints the link instead of opening a browser.
func controlOpenCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("control open", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "directory for control.yaml and saved harnesses (default: <user config dir>/hcc)")
	printLink := fs.Bool("print", false, "print the link instead of opening a browser")
	if _, err := parseFlags(fs, args[1:]); err != nil {
		return exitUsage
	}
	if *dir == "" {
		d, err := control.DefaultDir()
		if err != nil {
			fmt.Fprintln(stderr, "hcc control:", err)
			return exitInvalid
		}
		*dir = d
	}
	b, err := os.ReadFile(control.LoginLinkPath(*dir))
	if err != nil || !linkAlive(string(b)) {
		fmt.Fprintf(stderr, "hcc control open: the Control Center is not running from %s; start one with \"hcc control serve\" or install it with \"hcc control install\".\n", *dir)
		return exitInvalid
	}
	u := string(b)
	if *printLink {
		fmt.Fprintln(stdout, u)
		return exitOK
	}
	if err := openBrowser(u); err != nil {
		fmt.Fprintf(stderr, "hcc control open: no browser could be started (%v); the link is:\n  %s\n", err, u)
		return exitInvalid
	}
	return exitOK
}
