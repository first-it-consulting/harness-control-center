package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/first-it-consulting/harness-control-center/internal/control"
)

// controlService builds the user's launchd agent; tests replace it.
var controlService = control.DefaultService

func cmdControl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "hcc control: expected serve, mcp, install or uninstall\n\n%s", usage)
		return exitUsage
	}
	switch args[0] {
	case "install", "uninstall":
		return controlServiceCmd(args, stdout, stderr)
	case "serve", "mcp":
	default:
		fmt.Fprintf(stderr, "hcc control: expected serve, mcp, install or uninstall\n\n%s", usage)
		return exitUsage
	}
	mcpMode := args[0] == "mcp"
	fs := flag.NewFlagSet("control "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:7878", "loopback address and port to serve the web UI on")
	remote := fs.String("remote", "", "also serve https on this IP and port for your other devices (see Settings > Reach from other devices)")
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
	// The link carries the secret that signs a browser in: it is printed
	// here only, never passed on a command line other users could see.
	fmt.Fprintf(stdout, "Harness Control Center is running. Open this link in your browser:\n\n  %s\n\n"+
		"Keep it to yourself: it signs you in. Settings and harnesses are in %s.\nPress Ctrl-C to stop.\n", srv.LoginURL(l), *dir)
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
	return exitOK
}
