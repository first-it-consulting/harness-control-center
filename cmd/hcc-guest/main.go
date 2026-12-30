// Command hcc-guest runs inside sandboxes (the claude-code image). It
// holds no secrets and has no more rights than the agent or plugin that
// runs it; the runner enforces everything.
//
//	hcc-guest plugin-shim -- COMMAND [ARGS]
//	    runs a stdio MCP server plugin and carries its lines to and from
//	    the runner through the sandbox's proxy (ADR-0014)
//	hcc-guest a2a list|card|send|get
//	    talks to the A2A agents of the job's harness (ADR-0015)
//	hcc-guest vsock-proxy 127.0.0.1:PORT VSOCK-PORT
//	    in a vz sandbox, carries the proxy address to the host (ADR-0016)
//	hcc-guest session -- COMMAND [ARGS]
//	    in a live session (ADR-0022), carries the conversation between
//	    Claude Code and the runner through the sandbox's proxy
//	hcc-guest tcp-forward CONFIG.json
//	    lets programs without proxy support reach the allowed hosts
//	    through the proxy (ADR-0021)
//	hcc-guest halt poweroff|reboot
//	    ends the VM, for an init whose distribution has no command for it
//	    (ADR-0035); only root may
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

const usage = `usage:
  hcc-guest plugin-shim -- COMMAND [ARGS]
  hcc-guest a2a list|card|send|get ...   (hcc-guest a2a for help)
  hcc-guest vsock-proxy 127.0.0.1:PORT VSOCK-PORT
  hcc-guest session -- COMMAND [ARGS]
  hcc-guest tcp-forward CONFIG.json
  hcc-guest halt poweroff|reboot
  hcc-guest supervise list|read|say|start|stop  (hcc-guest supervise for help)
`

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "plugin-shim":
		return pluginShim(args[1:], stderr)
	case "a2a":
		return cmdA2A(args[1:], stdin, stdout, stderr)
	case "vsock-proxy":
		return cmdVsockProxy(args[1:], stderr)
	case "session":
		return sessionRelay(args[1:], stdin, stdout, stderr)
	case "tcp-forward":
		return cmdTCPForward(args[1:], stderr)
	case "halt":
		return cmdHalt(args[1:], stderr)
	case "supervise":
		return cmdSupervise(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "hcc-guest: unknown command %q\n%s", args[0], usage)
		return 2
	}
}
