package runner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Testing an MCP server (the catalogue's "test" button) runs only here,
// on the runner, in the server's own sandbox: the Control Center holds
// definitions, never servers. A probe starts the server the way a job
// would - a plugin VM for a stdio or plugin server, an egress proxy whose
// allowlist holds the server's host and port and nothing else for a remote
// one - asks it to introduce itself and list its tools, and stops it
// again. A probe is no job: it holds a sandbox slot while it runs and
// gives the slot back when its context ends.

// DefaultProbeTimeout bounds one probe: a server that never answers costs
// the caller this long, not forever.
const DefaultProbeTimeout = 60 * time.Second

// MaxProbeTools bounds what a probe reads: a server offering more tools
// than this is refused, as a tools/list the relay filters is.
const MaxProbeTools = mcp.MaxTools

// probeMaxBody bounds one answer a remote server sends: a tools/list of
// MaxProbeTools tools stays far below it.
const probeMaxBody = 8 << 20

// The MCP handshake a probe performs, as the requests it sends: the same
// ones a job's client sends.
const (
	probeInitRequest  = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"hcc-probe","version":"1.0"}}}`
	probeInitDone     = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	probeToolsRequest = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
)

// ProbeTool is one tool of a probed server's tools/list.
type ProbeTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ProbeServerInfo is what a server said about itself in its initialize
// answer.
type ProbeServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ProbeAnswer is what a probe learned: the server's tools and its idea of
// its own name and version.
type ProbeAnswer struct {
	Tools      []ProbeTool     `json:"tools"`
	ServerInfo ProbeServerInfo `json:"serverInfo"`
}

// ProbeMCPServer tests one server definition: it starts the server, asks
// for its tool list and stops it again. The answer is what the catalogue
// keeps as a server's cached tools.
func (r *Runner) ProbeMCPServer(ctx context.Context, s spec.MCPServer) (ProbeAnswer, error) {
	limit := r.cfg.ProbeTimeout
	if limit <= 0 {
		limit = DefaultProbeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	switch {
	case s.Plugin != "":
		return r.probePluginServer(ctx, s)
	case s.Transport() == "stdio":
		return r.probeStdioServer(ctx, s)
	case s.Transport() == "http":
		return r.probeRemoteServer(ctx, s)
	default:
		return ProbeAnswer{}, fmt.Errorf("an %s MCP server cannot be probed", s.Transport())
	}
}

func (r *Runner) probeStdioServer(ctx context.Context, s spec.MCPServer) (ProbeAnswer, error) {
	if r.cfg.MCP == nil {
		return ProbeAnswer{}, errors.New("this runner cannot run MCP servers")
	}
	p, err := spec.InlinePlugin(s)
	if err != nil {
		return ProbeAnswer{}, err
	}
	conn, err := r.cfg.MCP.StartInline(ctx, probeJobID(s), p)
	if err != nil {
		return ProbeAnswer{}, err
	}
	return handshake(ctx, conn)
}

func (r *Runner) probePluginServer(ctx context.Context, s spec.MCPServer) (ProbeAnswer, error) {
	if r.cfg.MCP == nil {
		return ProbeAnswer{}, errors.New("this runner cannot run MCP servers")
	}
	if err := r.cfg.MCP.CheckMCP(s.Plugin); err != nil {
		return ProbeAnswer{}, err
	}
	conn, err := r.cfg.MCP.StartMCP(ctx, probeJobID(s), s.Plugin)
	if err != nil {
		return ProbeAnswer{}, err
	}
	return handshake(ctx, conn)
}

// probeJobID names the probe in the plugin manager's log: a probe is no
// job, but it holds a slot like one, and the log should say which server
// it was for.
func probeJobID(s spec.MCPServer) string {
	const prefix = "mcp-probe-"
	if len(prefix)+len(s.Name) > 63 {
		return "mcp-probe"
	}
	return prefix + s.Name
}

// handshake asks a running server to introduce itself and list its tools.
func handshake(ctx context.Context, conn MCPConn) (ProbeAnswer, error) {
	resp, err := conn.Call(ctx, "1", []byte(probeInitRequest))
	if err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not answer initialize: %w", err)
	}
	info, err := serverInfo(resp)
	if err != nil {
		return ProbeAnswer{}, err
	}
	if err := conn.Send([]byte(probeInitDone)); err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not take the initialized notification: %w", err)
	}
	resp, err = conn.Call(ctx, "2", []byte(probeToolsRequest))
	if err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not answer tools/list: %w", err)
	}
	tools, err := toolList(resp)
	if err != nil {
		return ProbeAnswer{}, err
	}
	return ProbeAnswer{Tools: tools, ServerInfo: info}, nil
}

// probeRemoteServer asks a remote server over an egress proxy whose
// allowlist holds the server's own host and port and nothing else: a
// probe is no job, and it gets no wider a view than the one server. The
// URL is https (the spec refuses anything else), so the proxy tunnels TLS
// to the server as it does for a job.
func (r *Runner) probeRemoteServer(ctx context.Context, s spec.MCPServer) (ProbeAnswer, error) {
	if r.cfg.Egress == nil {
		return ProbeAnswer{}, errors.New("this runner cannot test remote MCP servers")
	}
	host, port, _ := s.EndpointHostPort()
	if host == "" {
		return ProbeAnswer{}, errors.New("the server's url cannot be read")
	}
	h, err := spec.Parse([]byte(probeHarnessYAML(host, port, s.Credential)))
	if err != nil {
		return ProbeAnswer{}, err
	}
	proxy, err := r.cfg.Egress(EgressJob{Harness: h, JobID: probeJobID(s)})
	if err != nil {
		return ProbeAnswer{}, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ProbeAnswer{}, err
	}
	// The proxy's Serve returns when its context ends and every tunnel is
	// closed; cancel first, then wait, so neither outlives the probe.
	proxyCtx, cancelProxy := context.WithCancel(ctx)
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = proxy.Serve(proxyCtx, l)
	}()
	defer func() {
		cancelProxy()
		<-serveDone
	}()
	client := &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyURL(&url.URL{Scheme: "http", Host: l.Addr().String()}),
		TLSHandshakeTimeout: 15 * time.Second,
		TLSClientConfig:     probeTLSConfig(proxy),
	}}
	return remoteHandshake(ctx, client, s.URL, s.Credential)
}

// probeTLSConfig trusts the job's own CA alongside the system roots: a
// brokered host - one the proxy adds a credential to - is answered with a
// certificate the job's CA signs, and the probe's client has to trust it
// to read the answer. A proxy that brokers nothing hands out no CA, and
// the system roots are all there is. The CA is this proxy's own, created
// for this probe and never persisted (its key exists only in the runner's
// memory), so trusting it grants nothing beyond the probe.
func probeTLSConfig(proxy sandbox.Proxy) *tls.Config {
	cp, ok := proxy.(interface{ CAPEM() []byte })
	if !ok {
		return nil
	}
	pem := cp.CAPEM()
	if len(pem) == 0 {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(pem)
	return &tls.Config{RootCAs: pool}
}

// probeHarnessYAML is the harness a probe's egress proxy is built from:
// one rule, the server's own host and port, and nothing else - plus the
// server's credential, granted as a run grants it, so the broker adds its
// header to the probe's requests exactly as it does in a job. Private
// hosts are allowed as in the catalogue's own validation (a server may
// live on the LAN): the allowlist - this one host - is the boundary, and
// the probe grants an agent nothing.
func probeHarnessYAML(host string, port int, credential string) string {
	granted := ""
	if credential != "" {
		granted = fmt.Sprintf("    credentials: [%q]\n", credential)
	}
	return fmt.Sprintf(`apiVersion: %s
kind: %s
metadata: {name: mcp-probe}
spec:
  runtime: claude-code
  prompt: probe
  permissions:
%s    network:
      allowPrivateNetworks: true
      egress: [{host: %q, ports: [%d]}]
`, spec.APIVersion, spec.Kind, granted, host, port)
}

// remoteHandshake performs the MCP handshake over streamable HTTP: the
// initialize answer, the initialized notification, the tool list. A
// session id the server hands out on initialize goes back on every later
// request, as the protocol requires; a server that hands out none needs
// none. credential names what the probe's broker added to its requests,
// so a refusal to authenticate can say what to check.
func remoteHandshake(ctx context.Context, client *http.Client, endpoint, credential string) (ProbeAnswer, error) {
	resp, err := remotePost(ctx, client, endpoint, probeInitRequest, "")
	if err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not answer initialize: %w", err)
	}
	body, err := readAnswer(resp, "1", credential)
	if err != nil {
		return ProbeAnswer{}, err
	}
	info, err := serverInfo(body)
	if err != nil {
		return ProbeAnswer{}, err
	}
	session := resp.Header.Get("Mcp-Session-Id")

	resp, err = remotePost(ctx, client, endpoint, probeInitDone, session)
	if err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not take the initialized notification: %w", err)
	}
	if err := drainAnswer(resp); err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server refused the initialized notification: %w", err)
	}

	resp, err = remotePost(ctx, client, endpoint, probeToolsRequest, session)
	if err != nil {
		return ProbeAnswer{}, fmt.Errorf("the server did not answer tools/list: %w", err)
	}
	body, err = readAnswer(resp, "2", credential)
	if err != nil {
		return ProbeAnswer{}, err
	}
	tools, err := toolList(body)
	if err != nil {
		return ProbeAnswer{}, err
	}
	return ProbeAnswer{Tools: tools, ServerInfo: info}, nil
}

func remotePost(ctx context.Context, client *http.Client, endpoint, body, session string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	// Not a request forgery: the endpoint is the operator's own server -
	// the URL of a catalogue definition, https and all, the spec refusing
	// anything else - and the only client reaching here in production is
	// the probe's, built in probeRemoteServer with its transport pointed
	// at a per-probe egress proxy whose allowlist holds that server's host
	// and port and nothing else, resolved and checked as for a job. The
	// request cannot be aimed anywhere else. The tests call
	// remoteHandshake with a local test server and no proxy.
	return client.Do(req)
}

// readAnswer reads one request's answer: the status must be a success,
// the body bounded, and the JSON-RPC response the one to id. A refusal to
// authenticate names the credential the probe sent, so the person knows
// what to check; without one there is nothing to name.
func readAnswer(resp *http.Response, id, credential string) ([]byte, error) {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && credential != "" {
			return nil, fmt.Errorf("the server answered HTTP %d; the probe used credential %q for it", resp.StatusCode, credential)
		}
		return nil, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, probeMaxBody))
	if err != nil {
		return nil, fmt.Errorf("the server's answer cannot be read: %w", err)
	}
	out, err := mcp.ResponseJSON(body, resp.Header.Get("Content-Type"), id)
	if err != nil {
		return nil, fmt.Errorf("the server's answer to the request cannot be read: %w", err)
	}
	return out, nil
}

// drainAnswer closes a notification's answer: a refusal (any status
// above 2xx) is the server's, and reported as such.
func drainAnswer(resp *http.Response) error {
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, probeMaxBody))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// rpcResult reads the result of a JSON-RPC answer, refusing an error
// answer: what a server refused with is the server's own words, bounded
// here so a long one cannot flood the catalogue's error.
func rpcResult(resp []byte) (json.RawMessage, error) {
	if err := mcp.StrictJSON(resp); err != nil {
		return nil, errors.New("the server answered something that is not strict JSON")
	}
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		Result  json.RawMessage `json:"result"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp, &m); err != nil {
		return nil, errors.New("the server answered something that is not a JSON-RPC message")
	}
	if m.JSONRPC != "2.0" {
		return nil, errors.New("the server's answer is not JSON-RPC 2.0")
	}
	if m.Error != nil {
		msg := m.Error.Message
		if len(msg) > mcp.MaxDetails {
			msg = msg[:mcp.MaxDetails]
		}
		return nil, fmt.Errorf("the server refused: %s", msg)
	}
	if len(m.Result) == 0 {
		return nil, errors.New("the server's answer holds no result")
	}
	return m.Result, nil
}

// serverInfo reads what a server said about itself. A server that says
// nothing about its name and version is odd, not broken: the probe keeps
// its tools and reports the empty info.
func serverInfo(resp []byte) (ProbeServerInfo, error) {
	result, err := rpcResult(resp)
	if err != nil {
		return ProbeServerInfo{}, err
	}
	var r struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return ProbeServerInfo{}, errors.New("the server's initialize answer cannot be read")
	}
	return ProbeServerInfo{Name: r.ServerInfo.Name, Version: r.ServerInfo.Version}, nil
}

// toolList reads a tools/list answer: the server's tools, or the refusal.
func toolList(resp []byte) ([]ProbeTool, error) {
	result, err := rpcResult(resp)
	if err != nil {
		return nil, err
	}
	var r struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return nil, errors.New("the server's tools/list answer cannot be read")
	}
	if len(r.Tools) > MaxProbeTools {
		return nil, fmt.Errorf("the server offers %d tools; at most %d are kept", len(r.Tools), MaxProbeTools)
	}
	out := make([]ProbeTool, 0, len(r.Tools))
	for _, t := range r.Tools {
		out = append(out, ProbeTool{Name: t.Name, Description: t.Description})
	}
	return out, nil
}
