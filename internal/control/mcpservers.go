package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The MCP server catalogue: <config dir>/mcp-servers.yaml, kept like the
// models and the credentials beside it. An agent names a server in
// spec.mcp.servers; the Control Center resolves the name into the entry
// before the document is checked, saved for a schedule or submitted, so
// the runner only ever sees inline definitions - one contract, one parser.
// A literal secret never belongs here: an entry's env holds a reference
// ({secret: NAME}) or a plain non-secret value, and the literals an import
// moves out of a pasted block go to the credential store, write-only.

// maxMCPCatalogue bounds the catalogue, as MaxHarnesses bounds the library.
const maxMCPCatalogue = 1000

// mcpProbeTimeout bounds the round trip of one probe: the runner bounds
// its own probe (runner.DefaultProbeTimeout); this leaves room for the
// sandbox start and the answer coming back.
const mcpProbeTimeout = 90 * time.Second

// maxCachedToolBytes bounds one cached tool description: a description is
// a line of text on a page, not a payload.
const maxCachedToolBytes = 1024

const catalogueHeader = "# The Control Center's MCP server catalogue: what agents name in spec.mcp.servers.\n" +
	"# A secret is a reference ({secret: NAME}) to the credential store beside this file,\n" +
	"# never a literal written here.\n"

// mcpToolsCache is what a probe learned about a server's tools: which
// runner answered, when, with what version, and the tools it listed.
// The probe that writes it comes with testing a server; the catalogue
// keeps and shows it from here.
type mcpToolsCache struct {
	Runner  string         `yaml:"runner,omitempty" json:"runner,omitempty"`
	At      time.Time      `yaml:"at,omitempty" json:"at,omitempty"`
	Version string         `yaml:"version,omitempty" json:"version,omitempty"`
	Tools   []mcpToolEntry `yaml:"tools,omitempty" json:"tools,omitempty"`
}

// mcpToolEntry is one tool of a cached tools/list: its name and, as the
// probe neutralised it, its description.
type mcpToolEntry struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// mcpServersFile is the catalogue file.
type mcpServersFile struct {
	Servers    map[string]spec.MCPServer `yaml:"servers,omitempty"`
	ToolsCache map[string]mcpToolsCache  `yaml:"toolsCache,omitempty"`
	// TestFailed keeps the last failed test of each server: the list's
	// figures count them, and a server's page says when and why the last
	// probe came back empty-handed. Cleared by the next success and by a
	// new definition of the entry.
	TestFailed map[string]mcpTestFailure `yaml:"testFailed,omitempty"`
}

// mcpTestFailure is one failed test: when it ran, and the error the runner
// or the server gave. The message is the probe's own sentence and carries
// no secret - the probe never sees one.
type mcpTestFailure struct {
	At      time.Time `yaml:"at,omitempty" json:"at,omitempty"`
	Message string    `yaml:"message,omitempty" json:"message,omitempty"`
}

// mcpServerView is one catalogue entry as the API lists it: the entry
// itself - its JSON keys are the file's keys - who uses it, the risk it
// adds to a harness that uses it, and any cached tools.
type mcpServerView struct {
	spec.MCPServer
	UsedBy     []string        `json:"usedBy,omitempty"`
	Risk       string          `json:"risk"`
	RiskWhy    []string        `json:"riskWhy,omitempty"`
	ToolsCache *mcpToolsCache  `json:"toolsCache,omitempty"`
	TestFailed *mcpTestFailure `json:"testFailed,omitempty"`
}

func (s *Server) mcpPath() string {
	return filepath.Join(filepath.Dir(s.cfgPath), "mcp-servers.yaml")
}

// loadMCPServers reads the catalogue. A file that is not valid - or holds
// an entry that is not a valid server - is an error naming the entry: the
// catalogue is strict, as every spec in hcc is, and resolution must never
// inline something the parser would refuse.
func (s *Server) loadMCPServers() (mcpServersFile, error) {
	// The maps start empty rather than nil: callers write into them, and
	// a catalogue that does not exist yet is an empty one.
	f := mcpServersFile{Servers: map[string]spec.MCPServer{}, ToolsCache: map[string]mcpToolsCache{}}
	data, err := os.ReadFile(s.mcpPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return f, nil // an empty file is an empty catalogue
		}
		// The file's own path rides along: the page's error card shows it
		// beside the parser's sentence and line, so the person knows which
		// file to open.
		return mcpServersFile{}, fmt.Errorf("the MCP server catalogue %s cannot be read: %w", s.mcpPath(), err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return mcpServersFile{}, errors.New("the MCP server catalogue holds one document")
	}
	for name, srv := range f.Servers {
		if srv.Name != "" && srv.Name != name {
			return mcpServersFile{}, fmt.Errorf("MCP server %s: its name does not match its key", name)
		}
		srv.Name = name
		if err := spec.ValidateMCPServer(srv); err != nil {
			return mcpServersFile{}, fmt.Errorf("MCP server %s: %w", name, err)
		}
		f.Servers[name] = srv
	}
	return f, nil
}

// saveMCPServers writes the catalogue atomically and owner-only. An entry
// is written without its name key: the map key is the name, and a second
// copy of it could only disagree.
func (s *Server) saveMCPServers(f mcpServersFile) error {
	out := make(map[string]any, 2)
	if len(f.Servers) > 0 {
		servers := make(map[string]map[string]any, len(f.Servers))
		for name, srv := range f.Servers {
			b, err := yaml.Marshal(srv)
			if err != nil {
				return err
			}
			var m map[string]any
			if err := yaml.Unmarshal(b, &m); err != nil {
				return err
			}
			delete(m, "name")
			servers[name] = m
		}
		out["servers"] = servers
	}
	if len(f.ToolsCache) > 0 {
		out["toolsCache"] = f.ToolsCache
	}
	if len(f.TestFailed) > 0 {
		out["testFailed"] = f.TestFailed
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.mcpPath(), append([]byte(catalogueHeader), data...))
}

// resolveMCP rewrites a harness document - or a bundle of them - so every
// name-only MCP server reference is replaced by its catalogue entry,
// keeping any tools the reference narrows it to. A document without
// references comes back byte for byte, and a document that is not valid
// YAML comes back untouched, so the parser's own error, in its own words,
// is what the person sees. The catalogue is read at most once per call.
func (s *Server) resolveMCP(doc []byte) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	var nodes []*yaml.Node
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return doc, nil
		}
		nodes = append(nodes, &n)
	}
	var catalogue map[string]spec.MCPServer
	loaded := false
	changed := false
	for _, n := range nodes {
		seq := mcpServersNode(n)
		if seq == nil {
			continue
		}
		for j, entry := range seq.Content {
			name, tools, ref, err := mcpReference(entry)
			if err != nil {
				return nil, err
			}
			if !ref {
				continue
			}
			if !loaded {
				f, err := s.loadMCPServers()
				if err != nil {
					return nil, err
				}
				catalogue, loaded = f.Servers, true
			}
			srv, ok := catalogue[name]
			if !ok {
				return nil, fmt.Errorf("MCP server %s is not in the catalogue", name)
			}
			srv.Name = name
			node, err := mcpServerNode(srv)
			if err != nil {
				return nil, err
			}
			if tools != nil {
				setMapValue(node, "tools", tools)
			}
			seq.Content[j] = node
			changed = true
		}
	}
	if !changed {
		return doc, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	for _, n := range nodes {
		if err := enc.Encode(n); err != nil {
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mcpEntryName is the name one MCP server entry wears, or "" for an entry
// that carries none: a reference's and an inline entry's alike.
func mcpEntryName(entry *yaml.Node) string {
	if entry == nil || entry.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(entry.Content); i += 2 {
		if entry.Content[i].Kind == yaml.ScalarNode && entry.Content[i].Value == "name" &&
			entry.Content[i+1].Kind == yaml.ScalarNode {
			return entry.Content[i+1].Value
		}
	}
	return ""
}

// mcpNames lists the names the document's MCP servers wear, in order: the
// name a reference or an inline entry carries, or "" for an entry that
// carries none. The check's errors name a server by these, so no raw spec
// path reaches the panel.
func mcpNames(doc []byte) []string {
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	var names []string
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return names
		}
		seq := mcpServersNode(&n)
		if seq == nil {
			continue
		}
		for _, entry := range seq.Content {
			names = append(names, mcpEntryName(entry))
		}
	}
	return names
}

// mapMCPPaths rewrites the check's errors so no raw spec path reaches the
// panel: spec.mcp.servers[i] becomes the server's name, and a field of it
// becomes the server's field. An entry that carries no name wears its
// position, so the sentence still says which server it is about.
func mapMCPPaths(names []string, c Check) Check {
	for i, name := range names {
		label := "MCP server " + name
		if name == "" {
			label = "MCP server #" + strconv.Itoa(i+1)
		}
		for j, e := range c.Errors {
			e = strings.ReplaceAll(e, fmt.Sprintf("spec.mcp.servers[%d].", i), label+"'s ")
			c.Errors[j] = strings.ReplaceAll(e, fmt.Sprintf("spec.mcp.servers[%d]", i), label)
		}
	}
	return c
}

// mcpServersNode finds spec.mcp.servers in one document, nil when the
// document has none.
func mcpServersNode(n *yaml.Node) *yaml.Node {
	root := n
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil
		}
		root = root.Content[0]
	}
	seq := mapValue(mapValue(mapValue(root, "spec"), "mcp"), "servers")
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	return seq
}

// mapValue returns the value of key in a mapping node, nil when n is not
// a mapping or holds no such key.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Kind == yaml.ScalarNode && n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// mcpReference reads one entry of spec.mcp.servers. It reports the name
// when the entry is a catalogue reference: a name and nothing that makes
// a definition (url, plugin, command, type), optionally narrowed to tools.
// A definition is left for the parser, and so is a name the parser would
// refuse; anything else a name carries is refused here with its own words,
// because a reference that silently dropped a key would be worse.
func mcpReference(entry *yaml.Node) (name string, tools *yaml.Node, ref bool, err error) {
	if entry == nil || entry.Kind != yaml.MappingNode {
		return "", nil, false, nil
	}
	var nameNode *yaml.Node
	var others []string
	for i := 0; i+1 < len(entry.Content); i += 2 {
		k, v := entry.Content[i], entry.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			continue
		}
		switch k.Value {
		case "name":
			nameNode = v
		case "url", "plugin", "command", "type":
			return "", nil, false, nil // a definition, however it is written
		case "tools":
			tools = v
		default:
			others = append(others, k.Value)
		}
	}
	if nameNode == nil || nameNode.Kind != yaml.ScalarNode {
		return "", nil, false, nil
	}
	name = nameNode.Value
	if !nameRe.MatchString(name) {
		return "", nil, false, nil // the parser refuses the name in its own words
	}
	if len(others) > 0 {
		return "", nil, false, fmt.Errorf("the reference to MCP server %s may only narrow its tools, not set %s", name, strings.Join(others, ", "))
	}
	return name, tools, true, nil
}

// mcpServerNode is one server definition as a node, for splicing into a
// document.
func mcpServerNode(srv spec.MCPServer) (*yaml.Node, error) {
	b, err := yaml.Marshal(srv)
	if err != nil {
		return nil, err
	}
	var n yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&n); err != nil {
		return nil, err
	}
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return nil, errors.New("the server definition is empty")
		}
		return n.Content[0], nil
	}
	return &n, nil
}

// setMapValue replaces the value of key in a mapping node, or appends the
// pair when the key is not there.
func setMapValue(n *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Kind == yaml.ScalarNode && n.Content[i].Value == key {
			n.Content[i+1] = val
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

// mcpRefsIn names the MCP servers a raw document references by name,
// without parsing it: an entry that no longer parses is exactly who must
// hear about a deletion, and the scan works on what is on disk.
func mcpRefsIn(doc []byte) map[string]bool {
	out := map[string]bool{}
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			break // broken YAML: what it references cannot be named
		}
		seq := mcpServersNode(&n)
		if seq == nil {
			continue
		}
		for _, entry := range seq.Content {
			name, _, ref, err := mcpReference(entry)
			if err != nil || !ref {
				continue
			}
			out[name] = true
		}
	}
	return out
}

// mcpUsedByMap names, per catalogue server, the library harnesses that
// reference it. Every file is scanned as written: an entry that no longer
// parses is exactly who must hear about a deletion.
func (s *Server) mcpUsedByMap() map[string][]string {
	out := map[string][]string{}
	files, err := os.ReadDir(s.lib.dir)
	if err != nil {
		return out
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".yaml")
		if !ok || !f.Type().IsRegular() || !nameRe.MatchString(name) {
			continue
		}
		data, err := s.lib.Get(name)
		if err != nil {
			continue
		}
		for ref := range mcpRefsIn(data) {
			out[ref] = append(out[ref], name)
		}
	}
	for _, users := range out {
		slices.Sort(users)
	}
	return out
}

// --- the catalogue's API ---

// mcpServersList answers GET /api/mcp-servers: every entry with who uses
// it, the risk it adds, and any cached tools.
func (s *Server) mcpServersList(w http.ResponseWriter, _ *http.Request) {
	s.mcpMu.Lock()
	f, err := s.loadMCPServers()
	s.mcpMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	used := s.mcpUsedByMap()
	out := []mcpServerView{}
	for _, name := range slices.Sorted(maps.Keys(f.Servers)) {
		srv := f.Servers[name]
		risk, why := policy.RateMCPServer(srv)
		v := mcpServerView{MCPServer: srv, UsedBy: used[name], Risk: risk.String(), RiskWhy: why}
		if c, ok := f.ToolsCache[name]; ok {
			v.ToolsCache = &c
		}
		if tf, ok := f.TestFailed[name]; ok {
			v.TestFailed = &tf
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out})
}

// mcpServerGet answers GET /api/mcp-servers/{name}: one entry as the
// list shows it, or a 404. What an entry holds is a reference or a plain
// value - a literal secret never gets here, the store keeps it.
func (s *Server) mcpServerGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.mcpMu.Lock()
	f, err := s.loadMCPServers()
	s.mcpMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	srv, ok := f.Servers[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no MCP server called " + name})
		return
	}
	risk, why := policy.RateMCPServer(srv)
	v := mcpServerView{MCPServer: srv, UsedBy: s.mcpUsedByMap()[name], Risk: risk.String(), RiskWhy: why}
	if c, ok := f.ToolsCache[name]; ok {
		v.ToolsCache = &c
	}
	if tf, ok := f.TestFailed[name]; ok {
		v.TestFailed = &tf
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": v})
}

// mcpServerPut saves one catalogue entry, {"yaml": <the entry>}. The
// entry is checked as a harness's server is checked, with no harness
// around it: whether it may be reached is the using harness's business,
// checked when a reference is resolved.
func (s *Server) mcpServerPut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var b yamlBody
	if !readJSON(w, r, &b) {
		return
	}
	srv, err := parseMCPServerYAML(b.YAML)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if srv.Name != "" && srv.Name != name {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the server is named %q, not %q: the path names it", name, srv.Name))
		return
	}
	srv.Name = name
	if err := spec.ValidateMCPServer(srv); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	f, err := s.loadMCPServers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if _, ok := f.Servers[name]; !ok && len(f.Servers) >= maxMCPCatalogue {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the catalogue holds at most %d servers", maxMCPCatalogue))
		return
	}
	f.Servers[name] = srv
	// The definition changed: whatever a probe learned about it is stale,
	// and so is the last failure of the definition that is gone.
	delete(f.ToolsCache, name)
	delete(f.TestFailed, name)
	if err := s.saveMCPServers(f); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("mcp server saved", "server", name)
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

// parseMCPServerYAML decodes one catalogue entry strictly: unknown keys
// are errors, and one entry per save.
func parseMCPServerYAML(doc string) (spec.MCPServer, error) {
	var srv spec.MCPServer
	dec := yaml.NewDecoder(strings.NewReader(doc))
	dec.KnownFields(true)
	if err := dec.Decode(&srv); err != nil {
		if errors.Is(err, io.EOF) {
			return srv, errors.New("an MCP server is a YAML mapping")
		}
		return srv, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return srv, errors.New("one server per save")
	}
	return srv, nil
}

// mcpServerDelete removes one entry. A server an agent still names is
// refused (409, naming the agents) unless ?force=1 says the person knows:
// the agents turn invalid in their lists, which is where they will see it.
func (s *Server) mcpServerDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	f, err := s.loadMCPServers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if _, ok := f.Servers[name]; !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no MCP server called " + name})
		return
	}
	if r.URL.Query().Get("force") != "1" {
		if used := s.mcpUsedByMap()[name]; len(used) > 0 {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":  fmt.Sprintf("MCP server %s is used by %d saved agent(s)", name, len(used)),
				"usedBy": used,
			})
			return
		}
	}
	delete(f.Servers, name)
	delete(f.ToolsCache, name)
	if err := s.saveMCPServers(f); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("mcp server deleted", "server", name)
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

// mcpTestBody is the optional body of POST /api/mcp-servers/{name}/test:
// the sudo password for a runner over ssh whose sudo asks for it, after a
// first attempt answered 403 needPassword. Like every password in a body,
// it is cleared once read and never logged.
type mcpTestBody struct {
	SudoPassword *string `json:"sudoPassword,omitempty"`
}

// mcpServerTest answers POST /api/mcp-servers/{name}/test?runner=<r>:
// the entry goes to that runner as it stands, the runner starts it in its
// own sandbox, asks for its tools and stops it again - the probe runs
// only there, never here, which holds definitions, not servers. What the
// runner answered is cached in the catalogue, neutralised and bounded: a
// server writes what it likes, and the catalogue shows what a person can
// read safely.
func (s *Server) mcpServerTest(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	runnerName := r.URL.Query().Get("runner")
	if runnerName == "" {
		writeError(w, http.StatusBadRequest, errors.New("which runner? add ?runner=<name>"))
		return
	}
	// The body is optional and carries the sudo password for a runner over
	// ssh whose sudo asks for it: the page asks after a first attempt
	// answers 403 needPassword, and retries with the password here. It is
	// read by hand rather than with readJSON, which would refuse the
	// missing Content-Type of the calls that carry no body at all.
	var pw []byte
	if r.Header.Get("Content-Type") != "" {
		var b mcpTestBody
		if !readJSON(w, r, &b) {
			return
		}
		if b.SudoPassword != nil {
			pw = []byte(*b.SudoPassword)
			*b.SudoPassword = ""
			defer clear(pw)
		}
	}
	s.mcpMu.Lock()
	f, err := s.loadMCPServers()
	s.mcpMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	srv, ok := f.Servers[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no MCP server called " + name})
		return
	}
	c, err := s.client(runnerName)
	if err != nil {
		s.recordMCPTestFailure(name, err)
		writeError(w, statusFor(err), err)
		return
	}
	// The probe needs what the server needs: its credential and the
	// secrets its env names. They go to the runner first, exactly as a
	// run's do (ADR-0019): only those names, only to that runner,
	// recorded in the copies store like a run. A name the Control Center
	// does not hold is a refusal before anything is sent - the probe
	// would only come back with the server's own 401, and the person
	// deserves the reason.
	type granted struct{ name, kind string }
	var names []granted
	if srv.Credential != "" {
		names = append(names, granted{srv.Credential, "credential"})
	}
	for _, k := range slices.Sorted(maps.Keys(srv.Env)) {
		if ev := srv.Env[k]; ev.Secret != "" {
			names = append(names, granted{ev.Secret, "secret"})
		}
	}
	if len(names) > 0 {
		for _, g := range names {
			_, _, held, err := s.storedCredential(g.name)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if !held {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": fmt.Sprintf("%s %q is not in the Control Center", g.kind, g.name),
				})
				return
			}
		}
		cctx, ccancel := context.WithTimeout(r.Context(), adminTimeout)
		list := make([]string, len(names))
		for i, g := range names {
			list[i] = g.name
		}
		err = s.copyCredentials(cctx, runnerName, list, pw, false)
		ccancel()
		if err != nil {
			// A sudo question is not a failure: the page asks for the
			// password and tries again. Everything else is a failed
			// test, and the figures count it.
			if !errors.Is(err, runnerd.ErrSudoPassword) && !errors.Is(err, runnerd.ErrSudoRefused) {
				s.recordMCPTestFailure(name, err)
			}
			writeCopyResult(w, err, nil)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), mcpProbeTimeout)
	defer cancel()
	ans, err := c.Probe(ctx, srv)
	if err != nil {
		s.recordMCPTestFailure(name, err)
		writeError(w, statusFor(err), err)
		return
	}
	// The runner bounds what it reads; a runner of another version is
	// held to the same bound here, so the catalogue never grows past it.
	if len(ans.Tools) > runner.MaxProbeTools {
		err = fmt.Errorf("the server offered more than %d tools", runner.MaxProbeTools)
		s.recordMCPTestFailure(name, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	tools := cachedTools(ans.Tools)
	s.mcpMu.Lock()
	// The probe took a while: reload, so a save that landed meanwhile is
	// not overwritten. The answer describes the entry as it stood when the
	// probe started: if the entry changed or went away meanwhile, the
	// answer is not cached - a stale tools list under a new definition is
	// a lie the page would tell.
	f, err = s.loadMCPServers()
	var cached *mcpToolsCache
	if err == nil {
		now, ok := f.Servers[name]
		switch {
		case !ok:
			err = errNotFound("no MCP server called " + name)
		case !reflect.DeepEqual(now, srv):
			err = errMCPServerChanged
		default:
			c := mcpToolsCache{Runner: runnerName, At: time.Now().UTC(), Version: ans.ServerInfo.Version, Tools: tools}
			f.ToolsCache[name] = c
			// The probe answered: the last failure of this definition is
			// over, whatever it was.
			delete(f.TestFailed, name)
			if err = s.saveMCPServers(f); err == nil {
				cached = &c
			}
		}
	}
	s.mcpMu.Unlock()
	if err != nil {
		if errors.Is(err, errMCPServerChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeError(w, statusFor(err), err)
		return
	}
	s.log.Info("mcp server tested", "server", safetext.LogField(name), "runner", safetext.LogField(runnerName), "tools", len(tools))
	risk, why := policy.RateMCPServer(srv)
	v := mcpServerView{MCPServer: srv, UsedBy: s.mcpUsedByMap()[name], Risk: risk.String(), RiskWhy: why, ToolsCache: cached}
	writeJSON(w, http.StatusOK, map[string]any{"server": v})
}

// recordMCPTestFailure keeps the last failed test of one server beside
// its entry: the list's figures count the failures, and the server's page
// says when and why the last probe came back empty-handed. A failure the
// catalogue cannot hold (a catalogue that cannot be read, an entry that
// is gone) is not recorded - there is nothing to record it against.
func (s *Server) recordMCPTestFailure(name string, err error) {
	if err == nil {
		return
	}
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	f, lerr := s.loadMCPServers()
	if lerr != nil {
		return
	}
	if _, ok := f.Servers[name]; !ok {
		return
	}
	if f.TestFailed == nil {
		f.TestFailed = map[string]mcpTestFailure{}
	}
	f.TestFailed[name] = mcpTestFailure{At: time.Now().UTC(), Message: err.Error()}
	if serr := s.saveMCPServers(f); serr != nil {
		s.log.Warn("mcp test failure not recorded", "server", name, "error", serr)
	}
}

// errMCPServerChanged is a probe's answer meeting a definition that
// changed while the probe ran: the answer is not cached, and the person
// is told to test again.
var errMCPServerChanged = errors.New("the server changed while it was being tested; test it again")

// cachedTools is what a probe's answer keeps: each name and description
// neutralised - a server writes what it likes, and the catalogue shows
// what a person can read safely - and each description bounded.
func cachedTools(tools []runner.ProbeTool) []mcpToolEntry {
	out := make([]mcpToolEntry, 0, len(tools))
	for _, t := range tools {
		out = append(out, mcpToolEntry{
			Name:        safetext.Line(t.Name),
			Description: truncateCached(safetext.Line(t.Description), maxCachedToolBytes),
		})
	}
	return out
}

// truncateCached cuts s to at most n bytes, at a rune boundary: a cached
// description is cut, never mangled.
func truncateCached(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// mcpImportBody is POST /api/mcp-servers/import: a pasted mcpServers
// block, the confirmation that stores the literals it carries, and the
// trust a block that reuses names the store already holds is saved with.
type mcpImportBody struct {
	JSON    string `json:"json"`
	Confirm bool   `json:"confirm"`
	Trust   bool   `json:"trust,omitempty"`
}

// mcpServersImport reads a pasted mcpServers block. Without confirm it
// previews: the servers, the names of the secrets and credentials the
// literals would move to, and the import's notes - never a value. With
// confirm it stores those literals write-only first, then the servers:
// a literal never belongs in the catalogue, a log or an answer.
func (s *Server) mcpServersImport(w http.ResponseWriter, r *http.Request) {
	var b mcpImportBody
	if !readJSON(w, r, &b) {
		return
	}
	// The store's names, so a reference in the block is checked against
	// the store that would serve it: a name it does not hold is refused
	// by the import, and one it does hold comes back in Reused for the
	// person to trust.
	names, err := s.mcpStoreNames()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	res, err := spec.ImportMCPServers([]byte(b.JSON), func(name string) bool { return names[name] })
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	srvNames := make([]string, 0, len(res.Servers))
	for _, srv := range res.Servers {
		srvNames = append(srvNames, srv.Name)
	}
	secretNames := make([]string, 0, len(res.Secrets))
	for _, sec := range res.Secrets {
		secretNames = append(secretNames, sec.Name)
	}
	credNames := make([]string, 0, len(res.Credentials))
	for _, c := range res.Credentials {
		credNames = append(credNames, c.Name)
	}
	if !b.Confirm {
		writeJSON(w, http.StatusOK, map[string]any{
			"servers":     mcpPreviewViews(res.Servers),
			"secrets":     secretNames,
			"credentials": credNames,
			"reused":      res.Reused,
			"notes":       res.Notes,
		})
		return
	}
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	f, err := s.loadMCPServers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var clashes []string
	for _, name := range srvNames {
		if _, ok := f.Servers[name]; ok {
			clashes = append(clashes, name)
		}
	}
	if len(clashes) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "the catalogue already holds " + strings.Join(clashes, ", "),
			"exists": clashes,
		})
		return
	}
	if len(f.Servers)+len(res.Servers) > maxMCPCatalogue {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the catalogue holds at most %d servers", maxMCPCatalogue))
		return
	}
	// A block that reuses names the store already holds is saved only
	// with the trust the dialog asked for: the block came from somewhere
	// else, and handing your secrets to a server it names is a person's
	// decision, not the importer's.
	if len(res.Reused) > 0 && !b.Trust {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the block reuses %d secret or credential names you already have; tick \"I trust this block\" to save it", len(res.Reused)))
		return
	}
	// storeImported takes credMu under mcpMu: the only nesting there is.
	if err := s.storeImported(res); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	for _, srv := range res.Servers {
		f.Servers[srv.Name] = srv
	}
	if err := s.saveMCPServers(f); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("mcp servers imported", "servers", len(res.Servers), "secrets", len(res.Secrets), "credentials", len(res.Credentials))
	writeJSON(w, http.StatusOK, map[string]any{
		"servers":     srvNames,
		"secrets":     secretNames,
		"credentials": credNames,
	})
}

// mcpPreviewViews rates the servers an import read, for its preview.
func mcpPreviewViews(servers []spec.MCPServer) []mcpServerView {
	out := make([]mcpServerView, 0, len(servers))
	for _, srv := range servers {
		risk, why := policy.RateMCPServer(srv)
		out = append(out, mcpServerView{MCPServer: srv, Risk: risk.String(), RiskWhy: why})
	}
	return out
}
