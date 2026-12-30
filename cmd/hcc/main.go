// Command hcc is the Harness Control Center CLI.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/version"
)

// Exit codes.
const (
	exitOK      = 0
	exitInvalid = 1 // invalid input or a failed operation
	exitUsage   = 2 // the command line is wrong
	exitJob     = 3 // the job ran but did not succeed
)

const usage = `Usage: hcc <command> [arguments]

Harness files:
  validate <file>          check a harness file and report every problem
  explain <file>           describe in plain language what a harness may do

Jobs (on a local runner, or a remote one with --ssh HOST):
  run <file>               show what the harness may do, confirm, run it and follow it
  jobs                     list jobs
  logs <job>               print a job's console output
  results <job> -o <file>  save what a job handed back (a tar archive)
  approvals                requests waiting for your decision (approval gates)
  approve|deny <approval>  decide one
  schedules                list schedules (harnesses with a trigger; "run" adds them)
  schedule pause|resume|delete <schedule>
  cancel <job>             stop one job
  kill                     kill switch: stop all jobs and refuse new ones
  resume                   accept jobs again after kill

Plugins (each runs in a sandbox of its own on the runner):
  plugins                  list installed plugins and their last run
  plugin install <dir>     show what a plugin may do, confirm, install it
  plugin remove <name>
  plugin logs <name>       its last run's console output

Control Center:
  control serve [--listen 127.0.0.1:7878]   the web UI, on this computer only
  control mcp              a read-only MCP server on stdin/stdout, for your own assistant
  control install          keep it up on this Mac (starts at login; other systems: prints how)
  control uninstall        undo control install
  control open [--print]   open the running Control Center (the link stays in its 0600 file)

Runner:
  runner serve --config <file>   run the runner daemon
  runner stdio [--socket path]   relay stdin/stdout to the daemon (used over ssh)
  runner settings get|set [--config file] [--restart]
                                 show or change the runner's settings (set reads JSON on stdin)
  credentials list|set|remove [--config file]   edit the runner's credential store (as its owner,
                                 e.g. with sudo; set reads the credential as JSON on stdin)

Agents on this Mac (Apple Silicon):
  local up [--from dir]    set up and start the runner here: VM images, Claude Code, settings, background service
  local status             what is set up and whether the runner answers
  local down               stop the runner (it no longer starts at login)
  local images             the VM images this release downloads, with their checksums

  version                  print version information

Run "hcc <command> -h" for a command's flags.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "validate", "explain":
		return cmdCheck(cmd, rest, stdout, stderr)
	case "run":
		return cmdRun(rest, stdin, stdout, stderr)
	case "jobs", "logs", "cancel", "kill", "resume":
		return cmdJobs(cmd, rest, stdout, stderr)
	case "results":
		return cmdResults(rest, stdout, stderr)
	case "approvals", "approve", "deny":
		return cmdApprovals(cmd, rest, stdout, stderr)
	case "schedules", "schedule":
		return cmdSchedules(cmd, rest, stdout, stderr)
	case "plugins", "plugin":
		return cmdPlugins(cmd, rest, stdin, stdout, stderr)
	case "runner":
		return cmdRunner(rest, stdin, stdout, stderr)
	case "local":
		return cmdLocal(rest, stdout, stderr)
	case "credentials":
		return cmdCredentials(rest, stdin, stdout, stderr)
	case "control":
		return cmdControl(rest, stdin, stdout, stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, "hcc", version.String())
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "hcc: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}
}

func cmdCheck(cmd string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "hcc %s: expected exactly one file\n\n%s", cmd, usage)
		return exitUsage
	}
	_, e, err := load(args[0])
	if err != nil {
		loadInvalid(stderr, cmd, args[0], err)
		return exitInvalid
	}
	if cmd == "validate" {
		fmt.Fprintf(stdout, "%s is valid.\n", args[0])
		return exitOK
	}
	explain(stdout, e)
	return exitOK
}

// load reads and parses a harness file, returning its raw bytes too
// (they are what gets submitted, so the runner parses the same document).
func load(path string) ([]byte, *policy.Engine, error) {
	f, err := os.Open(path) //nolint:gosec // the user chooses which file to read
	if err != nil {
		return nil, nil, &readError{path: path, err: err}
	}
	defer f.Close()
	// Read one byte past the limit so spec.Parse can report oversize input.
	data, err := io.ReadAll(io.LimitReader(f, spec.MaxDocumentBytes+1))
	if err != nil {
		return nil, nil, &readError{path: path, err: err}
	}
	h, err := spec.Parse(data)
	if err == nil {
		e, err := policy.New(h)
		return data, e, err
	}
	// A supervisor file is a bundle: the supervisor first, then the agents
	// it watches (ADR-0023). validate, explain and run all take it: the
	// supervisor is what starts, its catalog is part of what it may do,
	// and run submits the file as it stands - the runner builds the
	// catalog from the very bytes a person just read.
	sup, agents, berr := spec.ParseBundle(data)
	if berr != nil {
		return nil, nil, err // the single-document error is the friendlier one
	}
	e, err := policy.New(sup)
	if err != nil {
		return nil, nil, err
	}
	return data, e.WithSupervised(agents), nil
}

func printInvalid(w io.Writer, path string, err error) {
	fmt.Fprintf(w, "%s is not valid:\n", path)
	for _, line := range splitErrors(err) {
		fmt.Fprintf(w, "  - %s\n", line)
	}
}

// readError is a harness file that could not be read at all - missing, or
// unreadable - which is not the same as a file that parsed to an invalid
// harness. The commands say cannot read for it, never "is not valid".
type readError struct {
	path string
	err  error
}

func (e *readError) Error() string { return e.err.Error() }
func (e *readError) Unwrap() error { return e.err }

// loadInvalid prints what went wrong with a harness file: a file that
// could not be read says cannot read; a file that parsed to an invalid
// harness lists every problem.
func loadInvalid(w io.Writer, cmd, path string, err error) {
	var re *readError
	if errors.As(err, &re) {
		fmt.Fprintf(w, "hcc %s: cannot read %s: %v\n", cmd, re.path, re.err)
		return
	}
	printInvalid(w, path, err)
}

func explain(w io.Writer, e *policy.Engine) {
	risk, why := e.Risk()
	fmt.Fprintf(w, "Risk: %s\n", risk)
	for _, r := range why {
		fmt.Fprintf(w, "  because it %s\n", r)
	}
	fmt.Fprintln(w)
	for _, line := range e.Explain() {
		fmt.Fprintf(w, "• %s\n", line)
	}
}

// splitErrors flattens errors.Join trees into one message per line.
func splitErrors(err error) []string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var out []string
		for _, e := range joined.Unwrap() {
			out = append(out, splitErrors(e)...)
		}
		return out
	}
	return []string{err.Error()}
}

// parseFlags parses flags anywhere among args (Go's flag package stops at
// the first positional argument) and returns the positional arguments.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}
