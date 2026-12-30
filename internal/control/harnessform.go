package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The harness form edits a harness as plain data (the YAML document as
// JSON); these two calls convert between that and YAML. The server stays
// the judge: the YAML is checked by spec.Parse and the policy engine,
// exactly as one typed by hand.

// maxFormDepth bounds the nesting of a form document (a harness is at
// most six levels deep).
const maxFormDepth = 12

// keyOrder puts a harness's keys in the order people read them; others
// follow alphabetically.
var keyOrder = []string{
	"apiVersion", "kind", "metadata", "spec",
	"name", "description",
	"runtime", "target", "prompt", "model", "trigger", "sandbox", "budget", "permissions", "approvals", "mcp", "a2a",
	"endpoint", "credential", "local", "contextWindow", "smallModel", "maxOutputTokens", "thinkingTokens",
	"schedule", "loop", "maxIterations", "interval",
	"image", "cpus", "memoryMiB", "diskMiB", "timeout",
	"maxCostUSD", "maxTokens",
	"network", "allowPrivateNetworks", "egress", "host", "ports", "credentials", "tools", "install", "subagents", "max",
	"requireFor", "servers", "agents", "url", "plugin",
}

func keyRank(k string) int {
	if i := slices.Index(keyOrder, k); i >= 0 {
		return i
	}
	return len(keyOrder)
}

// formDoc is a decoded harness for the form.
type formDoc struct {
	Doc any `json:"doc"`
}

// harnessDecode turns YAML into the form's data. YAML that is not a
// harness-shaped mapping is refused (the YAML tab says why).
func (s *Server) harnessDecode(w http.ResponseWriter, r *http.Request) {
	var b yamlBody
	if !readJSON(w, r, &b) {
		return
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(b.YAML), &doc); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the YAML cannot be read: %w", err))
		return
	}
	if doc == nil {
		doc = map[string]any{}
	}
	writeJSON(w, http.StatusOK, formDoc{Doc: doc})
}

type encodeRequest struct {
	Doc json.RawMessage `json:"doc"`
}

type encodeResult struct {
	YAML  string `json:"yaml"`
	Check Check  `json:"check"`
}

// harnessEncode turns the form's data into YAML and checks it.
func (s *Server) harnessEncode(w http.ResponseWriter, r *http.Request) {
	var req encodeRequest
	if !readJSON(w, r, &req) {
		return
	}
	out, err := encodeForm(req.Doc)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The check is the run's own: catalogue references resolved into their
	// entries, so a name-only reference is valid here as it is at the run.
	// The YAML itself stays as the form wrote it - the run resolves it.
	writeJSON(w, http.StatusOK, encodeResult{YAML: out, Check: s.checkDoc(out)})
}

// encodeForm returns the YAML of a form document: keys in reading order,
// empty values left out (a harness's defaults are its zero values), the
// prompt as a block.
func encodeForm(raw json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("invalid form data: %w", err)
	}
	if _, ok := v.(map[string]any); !ok {
		return "", errors.New("invalid form data: not an object")
	}
	n, err := formNode(v, 0)
	if err != nil {
		return "", err
	}
	if n == nil {
		n = &yaml.Node{Kind: yaml.MappingNode}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// formNode converts a JSON value; nil for an empty one.
func formNode(v any, depth int) (*yaml.Node, error) {
	if depth > maxFormDepth {
		return nil, errors.New("invalid form data: nested too deeply")
	}
	switch x := v.(type) {
	case nil:
		return nil, nil
	case bool:
		if !x {
			return nil, nil
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"}, nil
	case json.Number:
		if x == "0" {
			return nil, nil
		}
		tag := "!!int"
		if strings.ContainsAny(string(x), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: string(x)}, nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil, nil
		}
		n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: x}
		if strings.Contains(x, "\n") {
			n.Style = yaml.LiteralStyle
		}
		return n, nil
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range x {
			c, err := formNode(e, depth+1)
			if err != nil {
				return nil, err
			}
			if c != nil {
				n.Content = append(n.Content, c)
			}
		}
		if len(n.Content) == 0 {
			return nil, nil
		}
		// Short lists of plain values read best on one line.
		if len(n.Content) <= 8 && !slices.ContainsFunc(n.Content, func(c *yaml.Node) bool { return c.Kind != yaml.ScalarNode }) {
			n.Style = yaml.FlowStyle
		}
		return n, nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			if ra, rb := keyRank(a), keyRank(b); ra != rb {
				return ra - rb
			}
			return strings.Compare(a, b)
		})
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, k := range keys {
			c, err := formNode(x[k], depth+1)
			if err != nil {
				return nil, err
			}
			if c != nil {
				n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, c)
			}
		}
		if len(n.Content) == 0 {
			return nil, nil
		}
		return n, nil
	}
	return nil, fmt.Errorf("invalid form data: unexpected %T", v)
}

// The form's choices that come from the Control Center itself: harness
// limits, so the form shows the same bounds the parser enforces.
type formLimits struct {
	MaxCPUs        int      `json:"maxCPUs"`
	MaxMemoryMiB   int      `json:"maxMemoryMiB"`
	MaxDiskMiB     int      `json:"maxDiskMiB"`
	MaxTimeout     string   `json:"maxTimeout"`
	MaxCostUSD     float64  `json:"maxCostUSD"`
	MaxTokens      int64    `json:"maxTokens"`
	MaxSubagents   int      `json:"maxSubagents"`
	MaxIterations  int      `json:"maxIterations"`
	ApprovalAction []string `json:"approvalActions"`
	Defaults       struct {
		Image      string  `json:"image"`
		CPUs       int     `json:"cpus"`
		MemoryMiB  int     `json:"memoryMiB"`
		DiskMiB    int     `json:"diskMiB"`
		Timeout    string  `json:"timeout"`
		MaxCostUSD float64 `json:"maxCostUSD"`
		MaxTokens  int64   `json:"maxTokens"`
	} `json:"defaults"`
}

func (s *Server) harnessLimits(w http.ResponseWriter, _ *http.Request) {
	l := formLimits{
		MaxCPUs: spec.MaxCPUs, MaxMemoryMiB: spec.MaxMemoryMiB, MaxDiskMiB: spec.MaxDiskMiB,
		MaxTimeout: spec.MaxTimeout.String(), MaxCostUSD: spec.MaxCostUSD, MaxTokens: spec.MaxTokens,
		MaxSubagents: spec.MaxSubagents, MaxIterations: spec.MaxLoopIteration,
		ApprovalAction: policy.ApprovalActions,
	}
	l.Defaults.Image, l.Defaults.CPUs, l.Defaults.MemoryMiB, l.Defaults.DiskMiB = spec.DefaultImage, spec.DefaultCPUs, spec.DefaultMemoryMiB, spec.DefaultDiskMiB
	l.Defaults.Timeout, l.Defaults.MaxCostUSD, l.Defaults.MaxTokens = spec.DefaultTimeout.String(), spec.DefaultMaxCostUSD, spec.DefaultMaxTokens
	writeJSON(w, http.StatusOK, l)
}

// --- the defaults view ---

// defaultsLine is one line of the effective YAML. Def says the line is
// there only because a default put it there: the person's own document
// does not hold that key.
type defaultsLine struct {
	Text string `json:"text"`
	Def  bool   `json:"def"`
}

type defaultsResult struct {
	Lines []defaultsLine `json:"lines"`
}

// harnessDefaults answers the YAML view's "Show defaults": the harness as
// it would run, every default filled in, each line marked when a default
// put it there. The defaults are the parser's own - spec.Parse applies
// them - so the page never re-implements what a default is. The lines
// joined with "\n" are the marshalled document verbatim.
func (s *Server) harnessDefaults(w http.ResponseWriter, r *http.Request) {
	var b yamlBody
	if !readJSON(w, r, &b) {
		return
	}
	// Catalogue references resolve first, as the check resolves them: a
	// name-only MCP entry is YAML a run accepts, and the effective view
	// shows what would run.
	resolved, err := s.resolveMCP([]byte(b.YAML))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	lines, err := effectiveLines(resolved)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, defaultsResult{Lines: lines})
}

// effectiveLines parses the document strictly, fills the defaults and
// marshals it back, marking every line whose key the document did not
// hold. A document that does not parse is refused whole: the view shows
// the effective spec, and there is no such thing for broken YAML.
func effectiveLines(doc []byte) ([]defaultsLine, error) {
	h, err := spec.Parse(doc)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(h); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	written := map[string]bool{}
	var node yaml.Node
	if err := yaml.Unmarshal(doc, &node); err != nil {
		return nil, err
	}
	collectKeyPaths(&node, "", written, 0)
	return markDefaults(buf.String(), written), nil
}

// collectKeyPaths records every key path the document holds, sequences
// numbered ("spec.mcp.servers[0].run"), so the effective text can tell a
// key the person wrote from one a default filled in. An alias leads to
// the node it names; the depth bound is a guard against a pathological
// document, not a limit a harness can reach.
func collectKeyPaths(n *yaml.Node, path string, out map[string]bool, depth int) {
	if depth > 64 || n == nil {
		return
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			collectKeyPaths(c, path, out, depth+1)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				continue
			}
			child := k.Value
			if path != "" {
				child = path + "." + child
			}
			out[child] = true
			collectKeyPaths(v, child, out, depth+1)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			child := fmt.Sprintf("%s[%d]", path, i)
			// A scalar item is its own path: "- 443" under "ports:" is
			// written when the item is written.
			if item.Kind == yaml.ScalarNode {
				out[child] = true
			}
			collectKeyPaths(item, child, out, depth+1)
		}
	case yaml.AliasNode:
		collectKeyPaths(n.Alias, path, out, depth+1)
	}
}

// frame is one open level of the marshalled text: the indent of the line
// that opened it, the key path it owns, and what it holds - "p" a key
// whose body has not been seen yet, "m" a mapping, "s" a sequence.
type frame struct {
	indent int
	path   string
	kind   byte
	count  int
}

// yamlKeyRE matches a "key:" or "key: value" line. The keys a harness
// marshals to are plain words; a wrapped scalar never holds ": ", so a
// continuation line cannot match.
var yamlKeyRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*):(?: |$)`)

// markDefaults walks the marshalled YAML and marks each line whose key the
// person's document did not hold. It walks the text, not the node tree,
// so the lines it marks are the lines the page shows - block scalars,
// wrapped scalars and sequences included.
func markDefaults(text string, written map[string]bool) []defaultsLine {
	lines := strings.Split(text, "\n")
	out := make([]defaultsLine, 0, len(lines))
	// The root: every key of the document hangs below it.
	stack := []frame{{indent: -1, kind: 'm'}}
	// A block scalar ("key: |") swallows the lines below it until one
	// comes back out to its own indent or less.
	inBlock, blockIndent := false, -1
	prevDef := false
	for _, line := range lines {
		if inBlock {
			if line == "" {
				out = append(out, defaultsLine{Text: line, Def: prevDef})
				continue
			}
			ind := indentOf(line)
			if blockIndent < 0 {
				blockIndent = ind
			}
			if ind >= blockIndent {
				out = append(out, defaultsLine{Text: line, Def: prevDef})
				continue
			}
			inBlock, blockIndent = false, -1
		}
		trimmed := strings.TrimLeft(line, " ")
		ind := len(line) - len(trimmed)
		if trimmed == "" {
			out = append(out, defaultsLine{Text: line, Def: false})
			continue
		}
		for len(stack) > 1 && stack[len(stack)-1].indent >= ind {
			stack = stack[:len(stack)-1]
		}
		// A sequence item: "- host: x" carries its first key two columns
		// past the dash, and the item itself is numbered.
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			top := &stack[len(stack)-1]
			if top.kind == 'p' {
				top.kind = 's'
			}
			if top.kind != 's' {
				// Not a shape the marshaller produces; keep the line and
				// move on rather than guess.
				out = append(out, defaultsLine{Text: line, Def: prevDef})
				prevDef = false
				continue
			}
			top.count++
			item := fmt.Sprintf("%s[%d]", top.path, top.count-1)
			trimmed = strings.TrimLeft(strings.TrimPrefix(trimmed, "- "), " ")
			ind += 2
			if trimmed == "" {
				def := !written[item]
				out = append(out, defaultsLine{Text: line, Def: def})
				prevDef = def
				continue
			}
			if m := yamlKeyRE.FindStringSubmatch(trimmed); m != nil {
				path := item + "." + m[1]
				def := !written[path]
				out = append(out, defaultsLine{Text: line, Def: def})
				prevDef = def
				openBody(&stack, ind, path, trimmed[len(m[0]):], &inBlock, &blockIndent)
				continue
			}
			def := !written[item]
			out = append(out, defaultsLine{Text: line, Def: def})
			prevDef = def
			continue
		}
		m := yamlKeyRE.FindStringSubmatch(trimmed)
		if m == nil {
			// A wrapped scalar's continuation: it wears the line above it.
			out = append(out, defaultsLine{Text: line, Def: prevDef})
			continue
		}
		top := &stack[len(stack)-1]
		path := m[1]
		if top.kind == 's' {
			path = fmt.Sprintf("%s[%d].%s", top.path, top.count-1, m[1])
		} else if top.path != "" {
			path = top.path + "." + m[1]
		}
		def := !written[path]
		out = append(out, defaultsLine{Text: line, Def: def})
		prevDef = def
		openBody(&stack, ind, path, trimmed[len(m[0]):], &inBlock, &blockIndent)
	}
	return out
}

// openBody records what follows a "key:" line: a block scalar swallows the
// lines below it, a bare key opens a body that the next line resolves,
// and an inline value opens nothing. rest is the text after the colon.
func openBody(stack *[]frame, ind int, path, rest string, inBlock *bool, blockIndent *int) {
	rest = strings.TrimSpace(rest)
	switch {
	case rest == "":
		*stack = append(*stack, frame{indent: ind, path: path, kind: 'p'})
	case rest[0] == '|' || rest[0] == '>':
		// The block's own indent is not known until its first line.
		*inBlock, *blockIndent = true, -1
	}
}

// indentOf counts the spaces a line opens with.
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}
