package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/mcp"
)

// Limits for a pasted block: it comes from somewhere else (a README, a
// client's config), so it is bounded before it is read.
const (
	// MaxImportBytes is the most a pasted block may weigh.
	MaxImportBytes = 256 * 1024
	// MaxImportServers is the most servers one block may carry. The
	// catalogue may hold more than one harness may use (MaxMCPServers).
	MaxImportServers = 200
)

// importNonAlnumRe matches a run of characters that cannot be in an hcc
// name or secret name; such a run folds to one '-'.
var importNonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

// jsonFaultOffset is the byte where the block stops being valid JSON.
// Valid JSON the strict reader refused - a key twice, a second value, too
// deep - has no faulty byte, and says 0.
func jsonFaultOffset(data []byte) int {
	var v any
	var syn *json.SyntaxError
	if errors.As(json.Unmarshal(data, &v), &syn) {
		return int(syn.Offset)
	}
	return 0
}

// importURLMsg checks a remote server's URL the way the validator does,
// in sentences that never quote it: the validator's parse error carries
// the whole URL and its path error the path, and a pasted URL is where
// tokens hide. It returns "" when the URL passes. The host name may be
// named in what comes back: it is a routing name, not a value.
func importURLMsg(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "url is not valid"
	}
	switch {
	case u.Scheme != "https":
		return "must be an https:// URL"
	case u.User != nil:
		return "put the password in a credential"
	case u.RawQuery != "" || u.Fragment != "" || u.Opaque != "":
		if importTokenQuery(u.RawQuery) {
			// The broker adds a credential as a header, never as a
			// query parameter - an https CONNECT proxy never sees the
			// query at all - so the parameter is refused, not moved.
			return "the query carries a token: put it in a credential (the runner adds it as a header), and drop the parameter"
		}
		return "must not contain credentials, a query or a fragment"
	case !urlPathRe.MatchString(u.EscapedPath()):
		return "url is not valid"
	}
	if err := ValidateEgressHost(NormalizeHost(u.Hostname()), false); err != nil {
		return err.Error()
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "port must be a number between 1 and 65535"
		}
	}
	return ""
}

// importTokenQuery says whether a URL query carries a parameter whose
// name looks like a credential's: key, token, secret, auth, password.
func importTokenQuery(query string) bool {
	values, _ := url.ParseQuery(query)
	for name := range values {
		l := strings.ToLower(name)
		if strings.Contains(l, "key") || strings.Contains(l, "token") ||
			strings.Contains(l, "secret") || strings.Contains(l, "auth") ||
			strings.Contains(l, "password") {
			return true
		}
	}
	return false
}

// ImportResult is what ImportMCPServers read from a pasted mcpServers
// block. Servers are ready to store; the literals the block carried are
// listed apart so the caller can move them into the write-only stores
// first - a literal never belongs in mcp-servers.yaml, a harness, a log
// or an API answer. Reused lists the references to names the store
// already holds: a block from somewhere else that reuses your secrets is
// a decision a person makes, not the importer. On any error the result
// is empty: a failed import stores nothing.
type ImportResult struct {
	Servers []MCPServer
	Secrets []ImportedSecret
	// Credentials are the literals of remote servers' headers, one per
	// server at most (a server carries one credential).
	Credentials []ImportedCredential
	// Reused are the references to secrets and credentials the store
	// already holds, apart from the names the block created.
	Reused []ImportedReuse
	// Notes say what the import did beyond copying: a renamed server, a
	// client-specific key it ignored. They name keys, never values.
	Notes []string
}

// ImportedReuse is one reference in a pasted block to a secret or
// credential the store already holds: Env is the environment variable of
// an env reference, Header the header of a credential reference, and the
// other is empty. Name is the store's name - a name, never a value.
type ImportedReuse struct {
	Server string `json:"server"`
	Env    string `json:"env,omitempty"`
	Header string `json:"header,omitempty"`
	Name   string `json:"name"`
}

// ImportedSecret is one literal environment value moved out of a pasted
// block: Name is the secret's new name, Value its literal. The caller
// stores Value write-only and must never log it.
type ImportedSecret struct {
	Name  string
	Value string
}

// ImportedCredential is one literal header value moved out of a pasted
// remote server: the caller stores Value write-only as the credential
// Name for Host, sent as Header. Port is the URL's port (443 when the
// URL does not name one), so a server on another port keeps its endpoint
// instead of silently getting the default. Never log Value.
type ImportedCredential struct {
	Name   string
	Host   string
	Port   int
	Header string
	Value  string
}

// importState collects what one ImportMCPServers call reads, as it
// reads it: the result so far, the store lookup the references are
// checked against, and which "server.KEY" claimed each secret name (two
// variables of different servers may fold alike).
type importState struct {
	res      ImportResult
	known    func(name string) bool
	secretBy map[string]string
}

// ImportMCPServers reads a pasted mcpServers block - the standard JSON
// format clients write, {"mcpServers": {…}} or a bare {…} map of servers
// - into hcc servers. A literal token is not hcc's: every env literal
// becomes a {secret: …} reference and every header literal a credential,
// with the literals listed in the result for the caller to store
// write-only. A reference - {"secret": NAME} or {"credential": NAME} -
// is checked against known, the store's own lookup: a name the store
// does not hold is refused, and one it does hold is listed in the
// result's Reused for the person to trust, because a block from
// somewhere else reusing your secrets is their decision, not the
// importer's. Keys the standard format does not know are client-specific
// (disabled, autoApprove, …): they are noted and dropped, never guessed
// at. The type a client spells "streamable-http" (or "streamableHttp")
// is read as http, with a note. Everything else a server cannot be is an
// error, and no error ever carries a value from the block.
func ImportMCPServers(data []byte, known func(name string) bool) (ImportResult, error) {
	if len(data) > MaxImportBytes {
		return ImportResult{}, fmt.Errorf("a pasted block is at most %d KiB", MaxImportBytes/1024)
	}
	// One value, no key twice in any case: the block must mean the same
	// to the importer as to whatever client wrote it (internal/mcp's
	// strict reader, as for gate inspection). The reader's own words can
	// quote the block - a byte of a syntax error, a key that appears
	// twice - and a pasted block can carry a token anywhere in it, so
	// the import says only where it stopped reading, never what it read.
	if err := mcp.StrictJSON(data); err != nil {
		if off := jsonFaultOffset(data); off > 0 {
			return ImportResult{}, fmt.Errorf("not valid JSON near byte %d", off)
		}
		return ImportResult{}, errors.New("not an mcpServers block: one value, and no key twice")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil || top == nil {
		return ImportResult{}, errors.New("an mcpServers block is a JSON object")
	}
	// The wrapped shape wins: a block with an "mcpServers" key carries
	// nothing else at the top level.
	serversRaw := top
	if block, ok := top["mcpServers"]; ok {
		for _, k := range slices.Sorted(maps.Keys(top)) {
			if k != "mcpServers" {
				return ImportResult{}, fmt.Errorf("unknown top-level key %q", k)
			}
		}
		// A fresh map: unmarshalling into top would merge, and the
		// "mcpServers" key would read as a server of its own.
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(block, &inner); err != nil || inner == nil {
			return ImportResult{}, errors.New("mcpServers must be an object of servers")
		}
		serversRaw = inner
	}
	if len(serversRaw) > MaxImportServers {
		return ImportResult{}, fmt.Errorf("a block carries at most %d servers", MaxImportServers)
	}

	// No lookup means no store to check against, and a reference to a
	// name nothing can vouch for is refused: deny by default.
	if known == nil {
		known = func(string) bool { return false }
	}
	st := importState{known: known, secretBy: map[string]string{}}
	var errs []error
	var servers []MCPServer
	byName := map[string]string{}
	// The block's key order is gone with the map; sorted names keep the
	// result (and its errors) the same every run.
	for _, original := range slices.Sorted(maps.Keys(serversRaw)) {
		name, err := normaliseServerName(original)
		if err != nil {
			errs = append(errs, &FieldError{Path: "mcpServers." + original, Msg: err.Error()})
			continue
		}
		if prev, ok := byName[name]; ok {
			errs = append(errs, &FieldError{
				Path: "mcpServers." + original,
				Msg:  fmt.Sprintf("%q and %q both import to %q", prev, original, name),
			})
			continue
		}
		byName[name] = original
		if name != original {
			st.res.Notes = append(st.res.Notes, fmt.Sprintf("%s: renamed to %q", original, name))
		}
		s, serrs := importServer(&st, original, name, serversRaw[original])
		errs = append(errs, serrs...)
		if len(serrs) > 0 {
			continue
		}
		// Task 1's validator, one server at a time, with the strictest
		// permissions: the import does not know the harness that will
		// use the server, and deny by default until it does.
		n := len(errs)
		// importServer checked a remote server's URL itself, in
		// sentences that never quote it; the validator's own URL errors
		// can quote it, and say nothing the check did not.
		remoteURL := s.URL != "" && (s.Transport() == "http" || s.Transport() == "sse")
		validateMCP(&MCP{Servers: []MCPServer{s}}, &Permissions{}, nil, func(path, format string, args ...any) {
			if remoteURL && strings.HasSuffix(path, ".url") {
				return
			}
			rest := strings.TrimPrefix(path, "spec.mcp.servers[0]")
			if rest == path {
				// Not a per-server path; the import bounds itself.
				rest = ""
			}
			rest = strings.TrimPrefix(rest, ".")
			if rest == "" {
				rest = "mcpServers." + original
			} else {
				rest = "mcpServers." + original + "." + rest
			}
			errs = append(errs, &FieldError{Path: rest, Msg: fmt.Sprintf(format, args...)})
		})
		if len(errs) == n {
			servers = append(servers, s)
		}
	}
	if len(errs) > 0 {
		return ImportResult{}, errors.Join(errs...)
	}
	slices.SortFunc(servers, func(a, b MCPServer) int { return strings.Compare(a.Name, b.Name) })
	st.res.Servers = servers
	slices.SortFunc(st.res.Secrets, func(a, b ImportedSecret) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(st.res.Credentials, func(a, b ImportedCredential) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(st.res.Reused, func(a, b ImportedReuse) int {
		if c := strings.Compare(a.Server, b.Server); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := strings.Compare(a.Env, b.Env); c != 0 {
			return c
		}
		return strings.Compare(a.Header, b.Header)
	})
	slices.Sort(st.res.Notes)
	return st.res, nil
}

// normaliseServerName is a pasted server's name in hcc's alphabet: the
// block's key lower-cased, runs of other characters folded to '-', the
// ends trimmed. A name with nothing left, or too long to be one, is an
// error rather than a surprise.
func normaliseServerName(name string) (string, error) {
	s := strings.Trim(importNonAlnumRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	switch {
	case s == "":
		return "", errors.New("a server name needs letters or digits")
	case len(s) > 63:
		return "", errors.New("a server name is at most 63 characters")
	}
	return s, nil
}

// importSecretName is the name a pasted env value's secret gets: the
// server's name and the lower-cased key in the store's alphabet
// (nameRe: 1-63 lowercase letters, digits or '-').
func importSecretName(server, key string) (string, error) {
	k := strings.Trim(importNonAlnumRe.ReplaceAllString(strings.ToLower(key), "-"), "-")
	if k == "" {
		return "", fmt.Errorf("environment variable %q has no letters or digits to import", key)
	}
	name := server + "-" + k
	if len(name) > 63 {
		return "", fmt.Errorf("the secret name for environment variable %q would be longer than 63 characters", key)
	}
	return name, nil
}

// importServer reads one pasted server object into an MCPServer, moving
// every literal env value and header into the state's stores. The known
// keys are the standard format's; anything else is client-specific and
// noted, never guessed at. Errors carry the block's own name, so the
// reader can find the server again.
func importServer(st *importState, original, name string, raw json.RawMessage) (MCPServer, []error) {
	var errs []error
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return MCPServer{}, []error{&FieldError{Path: "mcpServers." + original, Msg: "a server is a JSON object"}}
	}
	add := func(suffix, msg string) {
		errs = append(errs, &FieldError{Path: "mcpServers." + original + suffix, Msg: msg})
	}
	var s MCPServer
	s.Name = name
	known := map[string]bool{
		"type": true, "url": true, "command": true, "args": true,
		"env": true, "headers": true, "cwd": true,
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if !known[k] {
			st.res.Notes = append(st.res.Notes, fmt.Sprintf("%s: ignored %q", original, k))
		}
	}
	// The fixed sentences matter: a decode error from encoding/json
	// names types, not content, but the import says its own piece so no
	// library sentence ever reaches a log next to a token.
	for _, f := range []struct {
		key string
		dst any
		msg string
	}{
		{"type", &s.Type, "type must be a string"},
		{"url", &s.URL, "url must be a string"},
		{"command", &s.Command, "command must be a string"},
		{"cwd", &s.Cwd, "cwd must be a string"},
		{"args", &s.Args, "args must be a list of strings"},
	} {
		if raw, ok := obj[f.key]; ok {
			if err := json.Unmarshal(raw, f.dst); err != nil {
				add("."+f.key, f.msg)
			}
		}
	}
	// The standard format's synonym for streamable HTTP, as other clients
	// spell it: read as http, with a note. The harness spec itself stays
	// strict at stdio, http and sse; only the paste is forgiving.
	switch s.Type {
	case "streamable-http", "streamableHttp":
		st.res.Notes = append(st.res.Notes, fmt.Sprintf("%s: type %s is read as http", original, s.Type))
		s.Type = "http"
	}
	// A remote server's URL is checked here, in sentences that never
	// quote it: a pasted URL is exactly where a token hides (a query
	// parameter, userinfo, a path), and the validator's own words can
	// carry it - a parse error the whole URL, an "invalid path" the
	// path. The import's check stands in for all of the validator's URL
	// errors for such a server (ImportMCPServers drops those).
	if s.URL != "" {
		if t := s.Transport(); t == "http" || t == "sse" {
			if msg := importURLMsg(s.URL); msg != "" {
				add(".url", msg)
			}
		}
	}
	importEnv(st, add, &s, obj["env"])
	importHeaders(st, add, &s, obj["headers"])
	// An empty list written in the block is no list: keep the result
	// canonical, so what the import produced is what the catalogue
	// stores and reads back unchanged.
	if len(s.Args) == 0 {
		s.Args = nil
	}
	return s, errs
}

// importEnv moves every literal env value into the secret store's list
// and writes the reference; a {"secret": NAME} value is already a
// reference and passes through.
func importEnv(st *importState, add func(string, string), s *MCPServer, raw json.RawMessage) {
	if raw == nil {
		return
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil || env == nil {
		add(".env", `env must be an object of strings or {"secret": NAME}`)
		return
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		var v EnvValue
		if err := json.Unmarshal(env[k], &v); err != nil {
			add(".env."+k, `an env value is a plain string or {"secret": NAME}`)
			continue
		}
		if v.Secret != "" {
			// A reference to a name the store does not hold names a
			// secret that does not exist: refuse it, in words that
			// carry no value. One the store does hold is the person's
			// decision, so it is listed for them to trust.
			if !st.known(v.Secret) {
				add(".env."+k, fmt.Sprintf("no secret named %q", v.Secret))
				continue
			}
			st.res.Reused = append(st.res.Reused, ImportedReuse{Server: s.Name, Env: k, Name: v.Secret})
			if s.Env == nil {
				s.Env = map[string]EnvValue{}
			}
			s.Env[k] = v
			continue
		}
		sec, err := importSecretName(s.Name, k)
		if err != nil {
			add(".env."+k, err.Error())
			continue
		}
		if prev, ok := st.secretBy[sec]; ok {
			add(".env."+k, fmt.Sprintf("environment variables %s and %s.%s import to the same secret name %q", prev, s.Name, k, sec))
			continue
		}
		st.secretBy[sec] = s.Name + "." + k
		if s.Env == nil {
			s.Env = map[string]EnvValue{}
		}
		s.Env[k] = EnvValue{Secret: sec}
		st.res.Secrets = append(st.res.Secrets, ImportedSecret{Name: sec, Value: v.Value})
	}
}

// importHeaders moves a remote server's one header into the credential
// store's list; a {"credential": NAME} value is already a reference. A
// server carries one credential, so a second header is refused rather
// than silently dropped.
func importHeaders(st *importState, add func(string, string), s *MCPServer, raw json.RawMessage) {
	if raw == nil {
		return
	}
	switch s.Transport() {
	case "http", "sse":
	case "stdio", "plugin":
		add(".headers", "only remote servers (http, sse) can have headers")
		return
	default:
		// Neither remote nor local: the validator reports the missing
		// url or command, and the header has nowhere to go either way.
		return
	}
	var hdrs map[string]json.RawMessage
	if err := json.Unmarshal(raw, &hdrs); err != nil || hdrs == nil {
		add(".headers", `headers must be an object of strings or {"credential": NAME}`)
		return
	}
	keys := slices.Sorted(maps.Keys(hdrs))
	if len(keys) > 1 {
		add(".headers", "only one header per remote server can be imported; add the rest as credentials")
		return
	}
	if len(keys) == 0 {
		return
	}
	k := keys[0]
	var lit string
	if err := json.Unmarshal(hdrs[k], &lit); err == nil {
		host, port, _ := s.EndpointHostPort()
		s.Credential = s.Name
		st.res.Credentials = append(st.res.Credentials, ImportedCredential{Name: s.Name, Host: host, Port: port, Header: k, Value: lit})
		return
	}
	var ref map[string]string
	if err := json.Unmarshal(hdrs[k], &ref); err != nil || len(ref) != 1 {
		add(".headers."+k, `a header is a plain string or {"credential": NAME}`)
		return
	}
	v, ok := ref["credential"]
	if !ok || v == "" {
		add(".headers."+k, `a header {"credential": NAME} needs a name`)
		return
	}
	// As an env reference: a name the store does not hold is refused,
	// and one it does hold is listed for the person to trust.
	if !st.known(v) {
		add(".headers."+k, fmt.Sprintf("no credential named %q", v))
		return
	}
	st.res.Reused = append(st.res.Reused, ImportedReuse{Server: s.Name, Header: k, Name: v})
	s.Credential = v
}
