package egress

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
)

// filterToolsList hides the tools a harness's tool list does not name
// from a limited MCP server's answer, so the agent does not even see
// them. An answer that cannot be filtered (a body too big to read, a
// form FilterToolsList does not know) is replaced by a JSON-RPC error
// for the server: fail closed, never a passthrough of tools the agent
// may not call. The request side refused every unreadable message and
// every forbidden tool before forwarding, so an answer reaching here
// was earned by a checked request. MCP's bodyless answers pass: 204 (no
// body by protocol) and an answer whose bytes are none (202 Accepted) -
// the decision is by bytes, not by a status or a content-type header
// that a server may set on a body that does carry one.
func (b *broker) filterToolsList(resp *http.Response) {
	ep, ok := b.p.mcpEndpoint(b.host, b.port, resp.Request)
	if !b.p.filterAnswer(ep, ok) || !filterResponse(resp) || resp.StatusCode == http.StatusNoContent {
		return
	}
	body, why, err := readAnswer(resp)
	if err != nil || why != "" {
		b.p.Log.Warn("egress: MCP tool list refused: "+why, "job", b.p.JobID, "host", b.host)
		b.replaceWithRPCError(resp, why)
		return
	}
	if len(body) == 0 {
		return // MCP's accepted-without-body answers (202): nothing to filter
	}
	allow := func(tool string) bool { return b.p.Policy.AllowsMCPTool(ep.Name, tool) }
	filtered, err := mcp.FilterToolsList(body, resp.Header.Get("Content-Type"), allow)
	if err != nil {
		b.p.Log.Warn("egress: MCP tool list refused: it could not be filtered", "job", b.p.JobID, "host", b.host, "err", err)
		b.replaceWithRPCError(resp, err.Error())
		return
	}
	setAnswer(resp, filtered)
}

// filterPlainToolsList is the plain-HTTP broker's response side: the
// answer is written to the guest right after it, so a limited server's
// answer is filtered (or refused) in place first. On error the caller
// must send nothing of the answer; it is refused. host and port are the
// brokered target (the request's own URL may carry the host without the
// port).
func filterPlainToolsList(p *Proxy, host string, port int, req *http.Request, resp *http.Response) error {
	ep, ok := p.mcpEndpoint(host, port, req)
	if !p.filterAnswer(ep, ok) || !filterResponse(resp) || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	body, why, err := readAnswer(resp)
	if err != nil || why != "" {
		return errors.New("the tool list answer " + why)
	}
	if len(body) == 0 {
		return nil // MCP's accepted-without-body answers (202): nothing to filter
	}
	allow := func(tool string) bool { return p.Policy.AllowsMCPTool(ep.Name, tool) }
	filtered, err := mcp.FilterToolsList(body, resp.Header.Get("Content-Type"), allow)
	if err != nil {
		return errors.New("the tool list could not be checked against the harness: " + sanitizeReason(err.Error()))
	}
	setAnswer(resp, filtered)
	return nil
}

// filterAnswer reports whether this answer must be filtered before a
// byte reaches the agent: a limited MCP server's answer, on the
// endpoint's own path (the request side refuses that server's requests
// on any other path). The rule reads no body: transports consume the
// request's body before any response hook runs.
func (p *Proxy) filterAnswer(ep Endpoint, ok bool) bool {
	if !ok || !p.ToolListLimited() {
		return false
	}
	return p.Policy.MCPToolLimited(ep.Name)
}

// filterResponse reports whether a response is a limited server's answer
// that was really sent upstream: the refusals the gate itself answered
// (any status that is not 2xx) are not the server's and pass untouched.
func filterResponse(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// readAnswer reads a whole answer (at most maxMCPBody), closing its
// body. A non-empty why says why the answer must not pass.
func readAnswer(resp *http.Response) ([]byte, string, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPBody+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, "could not be read", err
	}
	if len(body) > maxMCPBody {
		return nil, fmt.Sprintf("is larger than %d bytes", maxMCPBody), nil
	}
	return body, "", nil
}

// setAnswer replaces the answer with filtered bytes.
func setAnswer(resp *http.Response, filtered []byte) {
	resp.Body = io.NopCloser(bytes.NewReader(filtered))
	resp.ContentLength = int64(len(filtered))
	resp.Header.Set("Content-Length", fmt.Sprint(len(filtered)))
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Transfer-Encoding")
}

// mcpEndpoint finds the MCP server this request is for, on host:port,
// with the request side's path rules. A limited server answers only on
// its endpoint's own path (the request side refuses any other), so an
// answer on another path is never taken for that server's.
func (p *Proxy) mcpEndpoint(host string, port int, req *http.Request) (Endpoint, bool) {
	eps := p.gatedEndpoints(host, port)
	var mcpEps []gatedEndpoint
	for _, ep := range eps {
		if ep.kind == kindMCP {
			mcpEps = append(mcpEps, ep)
		}
	}
	if len(mcpEps) == 0 {
		return Endpoint{}, false
	}
	ep, err := pickEndpoint(mcpEps, req.URL.Path)
	if err != nil {
		return Endpoint{}, false
	}
	if p.Policy.MCPToolLimited(ep.Name) && canonicalPath(ep.Path) != canonicalPath(req.URL.Path) {
		return Endpoint{}, false
	}
	return ep.Endpoint, true
}

// replaceWithRPCError turns the response into a JSON-RPC error, so the
// agent's MCP client reads a refusal where a tool list it may not have
// would have arrived.
func (b *broker) replaceWithRPCError(resp *http.Response, why string) {
	body := mcp.ErrorResponse("", mcp.CodeToolNotAllowed,
		"the tool list could not be checked against the harness: "+sanitizeReason(why))
	body = append(body, '\n')
	resp.StatusCode = http.StatusOK
	resp.Status = "200 OK"
	resp.Header = http.Header{
		"Content-Type":   {"application/json"},
		"Content-Length": {fmt.Sprint(len(body))},
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
}

// sanitizeReason keeps a parse error readable without letting control
// characters or an over-long server text through.
func sanitizeReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
