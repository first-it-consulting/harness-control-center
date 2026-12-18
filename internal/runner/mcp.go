package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// MCP servers run as plugins (ADR-0014): a job's agent reaches each of
// its plugin servers at http://<its proxy>/hcc/v1/mcp/<server> (MCP's
// streamable HTTP transport, JSON responses only). The runner starts the
// plugin, in a sandbox of its own, on first use, holds tool calls its
// approval gates name, refuses every tool a harness's tool list does not
// name and filters that server's tools/list answer (the same rules the
// egress proxy enforces for remote servers), and relays everything else
// as is. The plugin stops with the job.

// MCPPlugins runs mcp-server plugins for jobs.
type MCPPlugins interface {
	// CheckMCP reports whether plugin is an installed mcp-server plugin.
	CheckMCP(plugin string) error
	// StartMCP starts plugin for a job; it runs until ctx ends.
	StartMCP(ctx context.Context, jobID, plugin string) (MCPConn, error)
	// StartInline starts p, the synthetic plugin spec.InlinePlugin built
	// for an inline stdio server: no store lookup, no bundle of files.
	StartInline(ctx context.Context, jobID string, p *spec.Plugin) (MCPConn, error)
}

// MCPConn is a connection to a running MCP server plugin.
type MCPConn interface {
	// Call sends a request and returns the server's response to it.
	Call(ctx context.Context, id string, msg []byte) ([]byte, error)
	// Send passes a notification (or a response) on.
	Send(msg []byte) error
}

// Limits of the relay.
const (
	maxMCPMessage  = 4 << 20
	mcpCallTimeout = 10 * time.Minute
)

// mcpAPI relays one job's plugin MCP servers.
type mcpAPI struct {
	r       *Runner
	job     *job                 // set under r.mu before the guest exists
	servers map[string]mcpTarget // server name → what serves it

	mu    sync.Mutex
	conns map[string]MCPConn
}

// mcpTarget is one of a job's MCP servers the relay serves: an installed
// plugin by name, or an inline stdio server as its synthetic plugin.
type mcpTarget struct {
	Plugin string
	Inline *spec.Plugin
}

// pluginServers returns h's MCP servers the relay serves: installed
// plugins and inline stdio servers, each as its synthetic plugin. An
// inline server InlinePlugin refuses was refused at submit (checkMCP);
// should one ever reach here it is left out, and the relay answers "no
// such MCP server" - fail closed.
func pluginServers(h *spec.Harness) map[string]mcpTarget {
	out := map[string]mcpTarget{}
	for _, s := range h.Spec.MCP.Servers {
		switch {
		case s.Plugin != "":
			out[s.Name] = mcpTarget{Plugin: s.Plugin}
		case s.Transport() == "stdio":
			if p, err := spec.InlinePlugin(s); err == nil {
				out[s.Name] = mcpTarget{Inline: p}
			}
		}
	}
	return out
}

func (a *mcpAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	name := strings.TrimPrefix(req.URL.Path, "/hcc/v1/mcp/")
	target, ok := a.servers[name]
	if !ok {
		http.Error(w, "no such MCP server", http.StatusNotFound)
		return
	}
	if req.Method != http.MethodPost {
		// No server-to-client stream: responses come with each request.
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "only POST", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxMCPMessage))
	if err != nil {
		http.Error(w, "message too large", http.StatusRequestEntityTooLarge)
		return
	}
	a.r.mu.Lock()
	j := a.job
	a.r.mu.Unlock()
	eng, err := policy.New(j.harness)
	if err != nil {
		writeRPC(w, mcp.ErrorResponse("", mcp.CodeNotApproved, err.Error()))
		return
	}
	limited := eng.MCPToolLimited(name)
	// A limited server's request is decided before anything touches the
	// plugin: a forbidden call is answered here and never written to the
	// server; a batch that holds one falls whole. The strict read also
	// catches duplicate keys (a second "name" could hide the forbidden
	// tool) and batches, which this relay (one message per request)
	// cannot relay to a plugin anyway: all are refused, fail closed. An
	// unlimited server's line keeps today's path (mcp.Parse and its
	// -32700) exactly as before.
	if limited {
		refuse, refused, rerr := mcp.Refusal(body, func(tool string) bool {
			return !eng.AllowsMCPTool(name, tool)
		})
		if rerr != nil {
			writeRPC(w, mcp.ErrorResponse("", mcp.CodeToolNotAllowed, "this request cannot be approved: "+rerr.Error()))
			return
		}
		if refused {
			writeRPC(w, rpcBody(refuse))
			return
		}
	}
	msg, err := mcp.Parse(body)
	if err != nil {
		writeRPC(w, mcp.ErrorResponse("", -32700, err.Error()))
		return
	}
	if msg.Method == "tools/call" {
		if resp := a.gate(req.Context(), j, name, msg, body); resp != nil {
			writeRPC(w, resp)
			return
		}
	}
	conn, err := a.conn(j, name, target)
	if err != nil {
		writeRPC(w, mcp.ErrorResponse(msg.ID, mcp.CodeUnavailable, "the MCP server could not start: "+err.Error()))
		return
	}
	if !msg.IsRequest() {
		if err := conn.Send(body); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), mcpCallTimeout)
	defer cancel()
	resp, err := conn.Call(ctx, msg.ID, body)
	if err != nil {
		writeRPC(w, mcp.ErrorResponse(msg.ID, mcp.CodeUnavailable, err.Error()))
		return
	}
	if limited {
		// Tools the agent may not call must not even be seen: the answer
		// is filtered, or refused as a JSON-RPC error when it cannot be
		// read - never a passthrough. FilterToolsList passes everything
		// that is not a tool list byte for byte.
		filtered, ferr := mcp.FilterToolsList(resp, "application/json", func(tool string) bool {
			return eng.AllowsMCPTool(name, tool)
		})
		if ferr != nil {
			writeRPC(w, mcp.ErrorResponse(msg.ID, mcp.CodeToolNotAllowed,
				"the tool list could not be checked against the harness: "+ferr.Error()))
			return
		}
		resp = filtered
	}
	writeRPC(w, resp)
}

// rpcBody joins refusal answers (one message, or a batch when there are
// several), so no waiting client hangs.
func rpcBody(errs [][]byte) []byte {
	if len(errs) == 1 {
		return errs[0]
	}
	var b []byte
	b = append(b, '[')
	for i, e := range errs {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, e...)
	}
	return append(b, ']')
}

// gate holds a tool call its job's approval gates name until a person
// decides. It returns the response for a refused call, nil to go on.
func (a *mcpAPI) gate(ctx context.Context, j *job, server string, msg mcp.Message, body []byte) []byte {
	calls, err := mcp.ToolCalls(body)
	if err != nil || len(calls) != 1 {
		return mcp.ErrorResponse(msg.ID, -32602, "a tool call the runner cannot read")
	}
	c := calls[0]
	action := policy.MCPAction(server, c.Tool)
	eng, err := policy.New(j.harness)
	if err != nil {
		return mcp.ErrorResponse(msg.ID, mcp.CodeNotApproved, err.Error())
	}
	if !eng.RequiresApproval(action) {
		return nil
	}
	d, err := mcp.DescribeToolCall(c)
	if err != nil {
		return mcp.ErrorResponse(msg.ID, mcp.CodeNotApproved, "this tool call cannot be approved: "+err.Error())
	}
	err = a.r.awaitApproval(ctx, j, ApprovalRequest{
		Actions: []string{action}, Method: "MCP", Host: server, Path: "/" + c.Tool, Details: []string{server + ": " + d},
	})
	if err != nil {
		return mcp.ErrorResponse(msg.ID, mcp.CodeNotApproved, "not approved: "+err.Error())
	}
	return nil
}

// conn returns the connection to a server, starting what serves it on
// first use: the installed plugin, or the inline server's synthetic
// plugin. A failed start is retried on the next message.
func (a *mcpAPI) conn(j *job, name string, target mcpTarget) (MCPConn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.conns[name]; ok {
		return c, nil
	}
	if a.r.cfg.MCP == nil {
		return nil, errors.New("this runner cannot run MCP plugins")
	}
	var (
		c   MCPConn
		err error
	)
	what := target.Plugin
	if target.Inline != nil {
		what = target.Inline.Metadata.Name
		c, err = a.r.cfg.MCP.StartInline(j.ctx, j.ID, target.Inline)
	} else {
		c, err = a.r.cfg.MCP.StartMCP(j.ctx, j.ID, target.Plugin)
	}
	if err != nil {
		return nil, err
	}
	if a.conns == nil {
		a.conns = map[string]MCPConn{}
	}
	a.conns[name] = c
	a.r.cfg.Log.Info("MCP server started", "job", safetext.LogField(j.ID), "server", safetext.LogField(name), "plugin", safetext.LogField(what))
	return c, nil
}

func writeRPC(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b) //nolint:gosec // JSON-RPC for the agent's MCP client, not a page
}

// checkMCP rejects a harness whose MCP servers this runner cannot run: an
// installed plugin the store does not have, or an inline stdio server
// whose program or launcher the image's catalog does not offer.
func (r *Runner) checkMCP(h *spec.Harness) error {
	var errs []error
	for _, s := range h.Spec.MCP.Servers {
		switch {
		case s.Plugin != "":
			if r.cfg.MCP == nil {
				errs = append(errs, fmt.Errorf("MCP server %s: this runner cannot run MCP plugins", s.Name))
				continue
			}
			if err := r.cfg.MCP.CheckMCP(s.Plugin); err != nil {
				errs = append(errs, fmt.Errorf("MCP server %s: %w", s.Name, err))
			}
		case s.Transport() == "stdio":
			if r.cfg.MCP == nil {
				errs = append(errs, fmt.Errorf("MCP server %s: this runner cannot run MCP plugins", s.Name))
				continue
			}
			p, err := spec.InlinePlugin(s)
			if err != nil {
				errs = append(errs, fmt.Errorf("MCP server %s: %w", s.Name, err))
				continue
			}
			if err := r.checkInlineMCP(s.Name, p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}

// checkInlineMCP reports whether the runner's image offers everything an
// inline server's sandbox needs: its packages from the image's tool
// catalog, the way the plugin manager resolves them at start. The store is
// not consulted - an inline server is not an installed plugin.
func (r *Runner) checkInlineMCP(name string, p *spec.Plugin) error {
	img := p.Spec.Sandbox.Image
	if !slices.Contains(r.cfg.Images, img) {
		return fmt.Errorf("MCP server %s: unknown image %q", name, img)
	}
	cat := r.cfg.Tools[img]
	offered := map[string]bool{}
	for _, pkg := range cat.Packages() {
		n, _, _ := strings.Cut(pkg, "@")
		offered[n] = true
	}
	for _, g := range p.Spec.Permissions.Tools.Install {
		pkg, _, _ := strings.Cut(g, "@")
		if !offered[pkg] {
			return fmt.Errorf("MCP server %s needs %s, which runner %s cannot install", name, pkg, r.cfg.Target)
		}
	}
	return nil
}
