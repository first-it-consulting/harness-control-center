package egress

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
)

// GateRequest describes a request that needs a human's approval. Path
// and Details come from the agent: whoever shows them must neutralize
// control characters.
type GateRequest struct {
	Actions []string
	Method  string
	Host    string
	Path    string
	// Details: for a git push, the ref updates.
	Details []string
}

// Gate decides on a request that needs approval; nil lets it through.
// It blocks until a decision (or ctx ends).
type Gate func(ctx context.Context, r GateRequest) error

const (
	maxGatePath     = 512
	maxPushCommands = 100
	maxPushPreamble = 64 << 10
)

// gatedTransport wraps every brokered request. It refuses all of them
// once the job's budget is exhausted, and holds those whose actions need
// approval until the Gate decides. The model endpoint is never gated (the budget
// covers it). Without a Gate, such requests are refused: fail closed.
type gatedTransport struct {
	base http.RoundTripper
	p    *Proxy
	host string
	port int
	// plain marks the plain-HTTP broker's gate: a path that cannot
	// carry an Upgrade, so the tunnel rule does not apply.
	plain bool
}

// tunnel reports whether this transport guards a CONNECT tunnel (where a
// bare Upgrade header could hide a whole protocol).
func (t *gatedTransport) tunnel() bool { return !t.plain }

func (t *gatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Once the budget is exhausted the job is being stopped: nothing
	// brokered goes out any more, whatever the host.
	if t.p.Meter != nil {
		if why := t.p.Meter.Exceeded(); why != "" {
			return plainResponse(req, http.StatusTooManyRequests, "budget exhausted: "+why), nil
		}
	}
	if t.host == t.p.ModelHost && t.port == t.p.ModelPort {
		return t.base.RoundTrip(req)
	}
	return t.gate(req)
}

// limitedEndpoint reports whether eps holds a tool-limited MCP server
// answering on path (its own path, by the request side's rule).
func (t *gatedTransport) limitedEndpoint(eps []gatedEndpoint, path string) bool {
	for _, ep := range eps {
		if ep.kind == kindMCP && t.p.Policy.MCPToolLimited(ep.Name) &&
			canonicalPath(ep.Path) == canonicalPath(path) {
			return true
		}
	}
	return false
}

// gate is the gate itself, shared by the CONNECT broker's transport and
// the plain-HTTP broker's (which sets plain).
func (t *gatedTransport) gate(req *http.Request) (*http.Response, error) {
	// An upgraded connection (e.g. WebSocket) would carry requests no
	// gate and no tool list sees: none while anything is inspected (a
	// tool allowlist makes every job inspected). A job without gates
	// and without a tool list keeps its upgrades, as before; the plain
	// path never sees an Upgrade (it is stripped as hop-by-hop), so the
	// tunnel flag is belt-and-braces there.
	if t.p.Inspect && t.tunnel() && req.Header.Get("Upgrade") != "" {
		return plainResponse(req, http.StatusForbidden, "connection upgrades are not allowed for a job with approval gates or an MCP tool allowlist"), nil
	}
	actions := policy.HTTPActions(req.Method, req.URL.Path)
	var details []string
	// On a host with a gated MCP server or A2A agent, every request with a
	// body is read, whatever its path or method: a server might answer
	// on paths or in forms the endpoint's URL does not name (A2A also has
	// a REST binding). Without a body, only reading (GET, HEAD) passes.
	eps := t.p.gatedEndpoints(t.host, t.port)
	// Streamable HTTP lets a client open GET <endpoint> as a long-lived
	// SSE stream for server-initiated messages. Such a stream cannot be
	// filtered whole (it has no end to read to), so a limited server
	// declines it the way the spec says a server that does not offer a
	// stream does: 405, and clients fall back to POST-only. HEAD is a
	// stream's sibling and refused alike.
	if len(eps) > 0 && (req.Method == http.MethodGet || req.Method == http.MethodHead) && t.limitedEndpoint(eps, req.URL.Path) {
		t.p.Log.Warn("egress: MCP stream refused", "job", t.p.JobID, "host", t.host, "method", req.Method, "path", req.URL.Path)
		return plainResponse(req, http.StatusMethodNotAllowed, "this MCP server does not offer a stream for a job with a tool allowlist"), nil
	}
	if len(eps) > 0 && !hasBody(req) && req.Method != http.MethodGet && req.Method != http.MethodHead {
		t.p.Log.Warn("egress: bodyless request to a gated MCP or A2A host refused", "job", t.p.JobID, "host", t.host, "method", req.Method, "path", req.URL.Path)
		return plainResponse(req, http.StatusForbidden, "this request cannot be approved: on this host only JSON-RPC messages, and GET or HEAD, can be inspected"), nil
	}
	if len(eps) > 0 && hasBody(req) {
		ep, err := pickEndpoint(eps, req.URL.Path)
		ce := req.Header.Get("Content-Encoding")
		var refuse [][]byte // JSON-RPC answers for a refused tool call
		switch {
		case err != nil:
		case ce != "" && !strings.EqualFold(ce, "identity"):
			err = fmt.Errorf("its body is encoded (%s)", ce)
		case ep.kind == kindMCP:
			req, actions, details, refuse, err = t.inspectMCP(req, ep.Endpoint, actions)
		default:
			req, actions, details, err = t.inspectA2A(req, ep.Endpoint, actions, details)
		}
		// A limited server's refusal (a message that cannot be read) is
		// answered as MCP must: a JSON-RPC error the agent's client can
		// read. A gated server without a tool list keeps the gate's
		// HTTP refusal, as before.
		mcpLimited := ep.kind == kindMCP && t.p.Policy.MCPToolLimited(ep.Name)
		if err != nil {
			t.p.Log.Warn("egress: request to a gated MCP or A2A host refused", "job", t.p.JobID, "host", t.host, "path", req.URL.Path, "err", err)
			if mcpLimited {
				// A limited server's message that cannot be read is a
				// refusal the agent must be able to read as MCP: an
				// HTTP status a proxy may swallow is not enough.
				return rpcResponses(req, [][]byte{mcp.ErrorResponse("", mcp.CodeToolNotAllowed,
					"this request cannot be approved: "+sanitizeReason(err.Error()))}), nil
			}
			return plainResponse(req, http.StatusForbidden, "this request cannot be approved: "+err.Error()), nil
		}
		if len(refuse) > 0 {
			// A tool the harness does not name: answered to the agent,
			// the server is not contacted.
			t.p.Log.Warn("egress: MCP tool refused by the harness's tool list", "job", t.p.JobID, "host", t.host, "path", req.URL.Path)
			return rpcResponses(req, refuse), nil
		}
	}
	if !t.p.Policy.RequiresApprovalAny(actions) {
		return t.base.RoundTrip(req)
	}
	uri := req.URL.RequestURI()
	if len(uri) > maxGatePath { // never ask about what cannot be shown in full
		return plainResponse(req, http.StatusForbidden, fmt.Sprintf("this request cannot be approved: its path is longer than %d bytes", maxGatePath)), nil
	}
	gr := GateRequest{Actions: actions, Method: req.Method, Host: t.host, Path: uri, Details: details}
	if req.Body != nil && req.Body != http.NoBody && strings.HasSuffix(req.URL.Path, "/git-receive-pack") {
		cmds, rest, err := pushCommands(req.Body)
		if err != nil {
			// Never ask about a push that cannot be shown in full.
			_ = req.Body.Close()
			t.p.Log.Warn("egress: push refused", "job", t.p.JobID, "host", t.host, "path", gr.Path, "err", err)
			return plainResponse(req, http.StatusForbidden, "this push cannot be approved: "+err.Error()), nil
		}
		req = req.Clone(req.Context())
		req.Body = rest
		gr.Details = cmds
	}
	if t.p.Gate == nil {
		return plainResponse(req, http.StatusForbidden, "this action needs approval, and no one can approve it on this runner"), nil
	}
	t.p.Log.Info("egress: waiting for approval", "job", t.p.JobID, "host", t.host, "method", req.Method, "path", gr.Path, "actions", actions)
	if err := t.p.Gate(req.Context(), gr); err != nil {
		t.p.Log.Warn("egress: not approved", "job", t.p.JobID, "host", t.host, "method", req.Method, "path", gr.Path, "err", err)
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return plainResponse(req, http.StatusForbidden, "not approved: "+err.Error()), nil
	}
	t.p.Log.Info("egress: approved", "job", t.p.JobID, "host", t.host, "method", req.Method, "path", gr.Path)
	return t.base.RoundTrip(req)
}

// pushCommands reads the ref updates at the start of a git-receive-pack
// request (pkt-lines up to the first flush) and returns them, with a body
// that still yields every byte. It fails unless it read them all.
func pushCommands(body io.ReadCloser) ([]string, io.ReadCloser, error) {
	var consumed bytes.Buffer
	br := bufio.NewReader(io.LimitReader(body, maxPushPreamble))
	r := io.TeeReader(br, &consumed)
	var cmds []string
	var err error
	for {
		if len(cmds) == maxPushCommands {
			err = fmt.Errorf("it updates more than %d refs", maxPushCommands)
			break
		}
		var hdr [4]byte
		if _, err = io.ReadFull(r, hdr[:]); err != nil {
			err = fmt.Errorf("its ref updates end early or exceed %d bytes", maxPushPreamble)
			break
		}
		n, perr := strconv.ParseUint(string(hdr[:]), 16, 16)
		if perr != nil {
			err = fmt.Errorf("bad pkt-line length %q", hdr[:])
			break
		}
		if n == 0 { // flush: the commands are over
			break
		}
		if n < 4 {
			err = fmt.Errorf("bad pkt-line length %d", n)
			break
		}
		line := make([]byte, n-4)
		if _, err = io.ReadFull(r, line); err != nil {
			err = fmt.Errorf("its ref updates end early or exceed %d bytes", maxPushPreamble)
			break
		}
		cmd, derr := describeRefUpdate(line)
		if derr != nil {
			err = derr
			break
		}
		cmds = append(cmds, cmd)
	}
	// What bufio read ahead (but we did not consume) goes back too.
	ahead, _ := br.Peek(br.Buffered())
	consumed.Write(ahead)
	rest := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(consumed.Bytes()), body), body}
	return cmds, rest, err
}

// maxRefName bounds a ref name shown for approval.
const maxRefName = 256

// describeRefUpdate turns "old new ref\0caps" into "ref: old → new". It
// fails for anything it cannot show in full.
func describeRefUpdate(line []byte) (string, error) {
	if i := bytes.IndexByte(line, 0); i >= 0 {
		line = line[:i]
	}
	f := strings.Fields(string(line))
	if len(f) != 3 || len(f[0]) != 40 && len(f[0]) != 64 || len(f[1]) != len(f[0]) {
		return "", errors.New("it contains a ref update that is not in the expected form")
	}
	old, nw, ref := f[0], f[1], f[2]
	if len(ref) > maxRefName {
		return "", fmt.Errorf("it updates a ref whose name is longer than %d bytes", maxRefName)
	}
	switch {
	case strings.Trim(nw, "0") == "":
		return ref + ": delete (was " + short(old) + ")", nil
	case strings.Trim(old, "0") == "":
		return ref + ": create at " + short(nw), nil
	default:
		return ref + ": " + short(old) + " → " + short(nw), nil
	}
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// inspectMCP reads a request to an MCP server. It adds the actions of
// its tool calls (mcp.<server>.<tool>), each described in full, and
// refuses every tools/call of a tool the harness's tool list does not
// name: those answers (refuse) go to the agent and the request never
// reaches the server.
func (t *gatedTransport) inspectMCP(req *http.Request, ep Endpoint, actions []string) (*http.Request, []string, []string, [][]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return req, actions, nil, nil, nil
	}
	body, err := readMCPBody(req.Body)
	if err != nil {
		return req, nil, nil, nil, err
	}
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	limited := t.p.Policy.MCPToolLimited(ep.Name)
	// A server may answer on paths its endpoint URL does not name; the
	// response side filters only the endpoint's own path, so a limited
	// server's request on any other path is refused here rather than
	// forwarded unfiltered.
	if limited && canonicalPath(ep.Path) != canonicalPath(req.URL.Path) {
		return req, nil, nil, nil, errors.New("its path does not name the MCP server on this host, whose tools are limited")
	}
	// A limited server's answer is filtered whole (see filterToolsList),
	// whatever its request asked; the flag is the only thing the
	// response side still has once the transport consumed the body. It
	// travels on the base request's context (the plain path builds its
	// outbound request from the original, before this transport runs).
	// The tool list decides calls even without a gate on them; the call
	// details are only needed where a gate can ask about them.
	refuse, refused, err := mcp.Refusal(body, func(tool string) bool {
		return limited && !t.p.Policy.AllowsMCPTool(ep.Name, tool)
	})
	if err != nil {
		return req, nil, nil, nil, err
	}
	if refused {
		return req, nil, nil, refuse, nil
	}
	calls, err := mcp.ToolCalls(body)
	if err != nil {
		return req, nil, nil, nil, err
	}
	var details []string
	for _, c := range calls {
		d, err := mcp.DescribeToolCall(c)
		if err != nil {
			return req, nil, nil, nil, err
		}
		actions = append(actions, policy.MCPAction(ep.Name, c.Tool))
		details = append(details, ep.Name+": "+d)
	}
	return req, actions, details, nil, nil
}

// rpcResponses answers the agent with JSON-RPC errors (one message, or
// a batch when there are several), so its MCP client reads a refusal
// and not an HTTP status.
func rpcResponses(req *http.Request, errs [][]byte) *http.Response {
	body := bytes.Join(errs, []byte(","))
	if len(errs) > 1 {
		body = append(append([]byte{'['}, body...), ']')
	}
	body = append(body, '\n')
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK",
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}
