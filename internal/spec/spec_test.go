package spec

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

// targetRe is the target grammar the parser accepts, as the fuzz sees it:
// any local runner, one named local runner, one ssh runner.
var targetRe = regexp.MustCompile(`^(local|local:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?|server:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)$`)

const minimal = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: hello
spec:
  runtime: claude-code
  prompt: Say hello.
`

// A turn limit caps the agent, not the model: 0 leaves it unlimited, and a
// limit outside 1..MaxTurns is refused rather than clamped, so a typo is a
// refusal and not a silently different run.
func TestParseBudgetMaxTurns(t *testing.T) {
	h, err := Parse([]byte(minimal + "  budget: {maxTurns: 12}\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h.Spec.Budget.MaxTurns != 12 {
		t.Errorf("MaxTurns = %d, want 12", h.Spec.Budget.MaxTurns)
	}
	// Nothing written means no limit, not a default the harness never asked for.
	h, err = Parse([]byte(minimal))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h.Spec.Budget.MaxTurns != 0 {
		t.Errorf("MaxTurns = %d, want 0 (no limit)", h.Spec.Budget.MaxTurns)
	}
	for _, bad := range []string{"-1", "1001"} {
		if _, err := Parse([]byte(minimal + "  budget: {maxTurns: " + bad + "}\n")); err == nil ||
			!strings.Contains(err.Error(), "spec.budget.maxTurns") {
			t.Errorf("maxTurns %s: error = %v, want one naming spec.budget.maxTurns", bad, err)
		}
	}
}

func TestParseMinimalAppliesSafeDefaults(t *testing.T) {
	h, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	s := h.Spec
	if s.Target != "local" {
		t.Errorf("Target = %q, want local", s.Target)
	}
	if s.Sandbox.Timeout.Duration != DefaultTimeout {
		t.Errorf("Timeout = %v, want %v", s.Sandbox.Timeout, DefaultTimeout)
	}
	if s.Budget.MaxCostUSD != DefaultMaxCostUSD || s.Budget.MaxTokens != DefaultMaxTokens {
		t.Errorf("Budget = %+v, want defaults", s.Budget)
	}
	// Deny by default: no permission may be granted implicitly.
	p := s.Permissions
	if len(p.Network.Egress) != 0 || p.Network.AllowPrivateNetworks ||
		len(p.Credentials) != 0 || len(p.Tools.Install) != 0 || p.Subagents.Max != 0 {
		t.Errorf("Permissions = %+v, want none", p)
	}
}

// TestParseAgentRuntimeDefaultsToAgentImage pins hcc-uw16: runtime
// claude-code with no image named runs the claude-code image, not the
// empty base one. A base VM finds no agent and the run ends without one,
// so the defaults - the single source, the UI names no image for the
// agent runtime - pair the runtime with an image that carries it.
func TestParseAgentRuntimeDefaultsToAgentImage(t *testing.T) {
	h, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h.Spec.Sandbox.Image != RuntimeClaudeCode {
		t.Errorf("image = %q, want the agent image %q", h.Spec.Sandbox.Image, RuntimeClaudeCode)
	}
	// The image written down stays as written, agent image or not.
	h2, err := Parse([]byte(minimal + "  sandbox: {image: claude-code}\n"))
	if err != nil {
		t.Fatalf("Parse with the image named: %v", err)
	}
	if h2.Spec.Sandbox.Image != RuntimeClaudeCode {
		t.Errorf("image = %q, want %q", h2.Spec.Sandbox.Image, RuntimeClaudeCode)
	}
	// A runtime that is not the agent carries no such promise: it keeps
	// the plain default.
	h3, err := Parse([]byte(strings.Replace(minimal, "runtime: claude-code", "runtime: plugin", 1)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h3.Spec.Sandbox.Image != DefaultImage {
		t.Errorf("image = %q, want the default %q", h3.Spec.Sandbox.Image, DefaultImage)
	}
}

func TestParseFull(t *testing.T) {
	doc := minimal + `
  target: server:homelab-01
  trigger:
    schedule: "0 2 * * *"
  sandbox:
    image: base-dev:1.0
    cpus: 2
    memoryMiB: 4096
    timeout: 2h
  permissions:
    network:
      egress:
        - host: GitLab.com.
        - host: "*.npmjs.org"
          ports: [443, 80]
    credentials: [gitlab-main]
    tools:
      install: [node@22, ripgrep]
    subagents:
      max: 2
  budget:
    maxCostUSD: 5
    maxTokens: 2000000
  approvals:
    requireFor: [git.push, delete.*]
`
	h, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	s := h.Spec
	if s.Sandbox.Timeout.Duration != 2*time.Hour {
		t.Errorf("Timeout = %v", s.Sandbox.Timeout)
	}
	if got := s.Permissions.Network.Egress[0]; got.Host != "gitlab.com" || len(got.Ports) != 1 || got.Ports[0] != 443 {
		t.Errorf("egress[0] = %+v, want normalized host with default port", got)
	}
	if len(s.Permissions.Network.Egress[1].Ports) != 2 {
		t.Errorf("egress[1] ports = %v", s.Permissions.Network.Egress[1].Ports)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name    string
		doc     string
		wantErr string
	}{
		{"empty", "", "empty document"},
		{"unknown field (typo must not be ignored)", minimal + "  permission: {}\n", "field permission not found"},
		{"multiple documents", minimal + "---\n" + minimal, "multiple documents"},
		{"wrong apiVersion", strings.Replace(minimal, "hcc/v1alpha1", "hcc/v9", 1), "apiVersion"},
		{"wrong kind", strings.Replace(minimal, "kind: Harness", "kind: Pod", 1), "kind"},
		{"bad name", strings.Replace(minimal, "name: hello", "name: Hello_World", 1), "metadata.name"},
		{"empty prompt", strings.Replace(minimal, "Say hello.", "'  '", 1), "spec.prompt"},
		{"bad target", minimal + "  target: cloud\n", "spec.target"},
		{"bad target kind", minimal + "  target: localx:p2\n", "spec.target"},
		{"empty local name", minimal + "  target: \"local:\"\n", "spec.target"},
		{"target with two names", minimal + "  target: local:p2:3\n", "spec.target"},
		{"schedule and loop", minimal + "  trigger: {schedule: '* * * * *', loop: {maxIterations: 1}}\n", "mutually exclusive"},
		{"bad cron", minimal + "  trigger: {schedule: 'every day'}\n", "cron"},
		{"cron out of range", minimal + "  trigger: {schedule: '61 * * * *'}\n", "minute"},
		{"cron never fires", minimal + "  trigger: {schedule: '0 0 31 2 *'}\n", "never fires"},
		{"loop interval too long", minimal + "  trigger: {loop: {maxIterations: 2, interval: 200h}}\n", "interval"},
		{"loop without limit", minimal + "  trigger: {loop: {}}\n", "maxIterations"},
		{"timeout too long", minimal + "  sandbox: {timeout: 48h}\n", "spec.sandbox.timeout"},
		{"negative timeout", minimal + "  sandbox: {timeout: -1m}\n", "spec.sandbox.timeout"},
		{"bad duration", minimal + "  sandbox: {timeout: forever}\n", "invalid duration"},
		{"image traversal", minimal + "  sandbox: {image: base/../../etc}\n", "spec.sandbox.image"},
		// hcc-uw16: the agent runtime on the image with no agent in it.
		{"agent runtime on the empty image", minimal + "  sandbox: {image: base}\n", "needs an image that carries an agent"},
		{"too many cpus", minimal + "  sandbox: {cpus: 999}\n", "spec.sandbox.cpus"},
		{"budget too high", minimal + "  budget: {maxCostUSD: 100000}\n", "maxCostUSD"},
		{"negative budget", minimal + "  budget: {maxCostUSD: -1}\n", "maxCostUSD"},
		{"NaN budget", minimal + "  budget: {maxCostUSD: .nan}\n", "maxCostUSD"},
		{"infinite budget", minimal + "  budget: {maxCostUSD: .inf}\n", "maxCostUSD"},
		{"bad port", minimal + "  permissions: {network: {egress: [{host: a.com, ports: [0]}]}}\n", "ports[0]"},
		{"duplicate credential", minimal + "  permissions: {credentials: [a, a]}\n", "duplicate"},
		{"bad tool", minimal + "  permissions: {tools: {install: ['rm -rf /']}}\n", "tools.install"},
		{"too many subagents", minimal + "  permissions: {subagents: {max: 100}}\n", "subagents.max"},
		{"bad approval", minimal + "  approvals: {requireFor: ['*']}\n", "requireFor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc))
			if err == nil {
				t.Fatalf("Parse succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// The three shapes a target wears are accepted: any local runner, one
// named local runner, one ssh runner.
func TestTargetGrammarAccepted(t *testing.T) {
	for _, target := range []string{"local", "local:p2", "server:homelab-01"} {
		if _, err := Parse([]byte(minimal + "  target: " + target + "\n")); err != nil {
			t.Errorf("target %q was refused: %v", target, err)
		}
	}
}

func TestParseReportsAllErrors(t *testing.T) {
	doc := minimal + "  target: nowhere\n  sandbox: {cpus: 99}\n"
	_, err := Parse([]byte(doc))
	var fe *FieldError
	if !errors.As(err, &fe) {
		t.Fatalf("want FieldError, got %v", err)
	}
	for _, want := range []string{"spec.target", "spec.sandbox.cpus"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestParseTooLarge(t *testing.T) {
	big := make([]byte, MaxDocumentBytes+1)
	if _, err := Parse(big); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}

func TestValidateEgressHost(t *testing.T) {
	tests := []struct {
		host         string
		allowPrivate bool
		ok           bool
	}{
		{"gitlab.com", false, true},
		{"registry.npmjs.org", false, true},
		{"*.npmjs.org", false, true},
		{"xn--bcher-kva.example", false, true},
		{"*", false, false},
		{"*.com", false, false},
		{"*.*.example.com", false, false},
		{"foo.*.example.com", false, false},
		{"localhost", false, false},
		{"com", false, false},
		{"GitLab.com", false, false}, // must be normalized first
		{"gitlab.com.", false, false},
		{"1.2.3.4", false, false},
		{"169.254.169.254", true, false}, // cloud metadata: IPs never allowed
		{"[::1]", true, false},
		{"::1", true, false},
		{"-bad.example.com", false, false},
		{"under_score.example.com", false, false},
		{"gitlab.lan", false, false},
		{"gitlab.lan", true, true},
		{"nas.home.arpa", false, false},
		{"svc.cluster.internal", false, false},
		{"printer.local", true, true},
		{"nas.fritz.box", false, false},
		{"nas.fritz.box", true, true},
		{"", false, false},
		{strings.Repeat("a.", 130) + "com", false, false},
	}
	for _, tt := range tests {
		err := ValidateEgressHost(tt.host, tt.allowPrivate)
		if (err == nil) != tt.ok {
			t.Errorf("ValidateEgressHost(%q, %v) = %v, want ok=%v", tt.host, tt.allowPrivate, err, tt.ok)
		}
	}
}

func TestDurationMarshalRoundTrip(t *testing.T) {
	d := Duration{90 * time.Minute}
	v, err := d.MarshalYAML()
	if err != nil || v != "1h30m0s" {
		t.Errorf("MarshalYAML = %v, %v", v, err)
	}
}

// FuzzParse checks that arbitrary input never panics and that anything
// accepted is bounded, whatever the input.
func FuzzParse(f *testing.F) {
	f.Add([]byte(minimal))
	f.Add([]byte(minimal + "  budget: {maxCostUSD: .nan}\n"))
	f.Add([]byte(minimal + "  permissions: {network: {egress: [{host: '*.a.com'}]}}\n"))
	f.Add([]byte(minimal + "  mcp: {servers: [{name: m, url: \"https://m.example.com/mcp\", tools: [a, B_1, x.y-z]}]}\n" +
		"  permissions: {network: {egress: [{host: m.example.com}]}}\n"))
	f.Add([]byte("a: &a [*a, *a, *a]"))
	f.Add([]byte(minimal + "  mcp: {servers: [{name: g, command: npx, args: [\"-y\", \"@scope/s@1.2.3\"], env: {T: {secret: pat}}}]}" + "\n"))
	f.Add([]byte(minimal + "  mcp: {servers: [{name: s, type: sse, url: \"https://m.example.com/mcp\", tools: [a]}]}\n"))
	f.Add([]byte(minimal + "  mcp: {servers: [{name: s, type: sse, url: \"https://m.example.com/mcp\"}], approvals: {requireFor: [mcp.s.x]}}\n"))
	f.Add([]byte(minimal + "  model: {name: m, endpoint: 'http://m.home:8000', local: true}\n"))
	f.Add([]byte(minimal + "  model: {name: m, endpoint: 'http://m.home:8000', local: notabool}\n"))
	f.Add([]byte(minimal + "  mcp: {servers: [{name: g, command: uvx, args: [\"--registry=https://x\", \"p==1.0.0\"], cwd: \"../x\", run: agent-sandbox}]}\n"))
	// The target grammar: a named local runner, a named server, and the
	// shapes that are not targets at all.
	f.Add([]byte(minimal + "  target: local:p2\n"))
	f.Add([]byte(minimal + "  target: server:homelab-01\n"))
	f.Add([]byte(minimal + "  target: \"local:\"\n"))
	f.Add([]byte(minimal + "  target: local:p2:3\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		h, err := Parse(data)
		if err != nil {
			return
		}
		s := h.Spec
		if !targetRe.MatchString(s.Target) {
			t.Fatalf("accepted target %q", s.Target)
		}
		if s.Sandbox.Timeout.Duration <= 0 || s.Sandbox.Timeout.Duration > MaxTimeout {
			t.Fatalf("accepted unbounded timeout %v", s.Sandbox.Timeout)
		}
		if !(s.Budget.MaxCostUSD > 0 && s.Budget.MaxCostUSD <= MaxCostUSD) || math.IsInf(s.Budget.MaxCostUSD, 0) {
			t.Fatalf("accepted unbounded cost %v", s.Budget.MaxCostUSD)
		}
		if s.Permissions.Subagents.Max > MaxSubagents {
			t.Fatalf("accepted %d subagents", s.Permissions.Subagents.Max)
		}
		for _, r := range s.Permissions.Network.Egress {
			if err := ValidateEgressHost(r.Host, s.Permissions.Network.AllowPrivateNetworks); err != nil {
				t.Fatalf("accepted invalid host %q: %v", r.Host, err)
			}
		}
	})
}

func TestValidateHostNameRejectsIPs(t *testing.T) {
	for _, h := range []string{"1.2.3.4", "127.0.0.1", "::1", "[::1]", "2001:db8::1"} {
		if ValidateHostName(h) == nil {
			t.Errorf("ValidateHostName(%q) accepted an IP address", h)
		}
	}
	for _, h := range []string{"a.example", "1.example", "x1.2.example"} {
		if err := ValidateHostName(h); err != nil {
			t.Errorf("ValidateHostName(%q) = %v", h, err)
		}
	}
}

// TestParseModelLocal pins the model's own-network declaration: it parses
// strictly like every other field - a misspelling or a non-bool is refused,
// and the flag reaches the spec when it is true (ADR-0028).
func TestParseModelLocal(t *testing.T) {
	h, err := Parse([]byte(minimal + "  model: {name: m, endpoint: 'http://m.home:8000', local: true}\n"))
	if err != nil {
		t.Fatalf("the declaration refused: %v", err)
	}
	if h.Spec.Model == nil || !h.Spec.Model.Local {
		t.Fatalf("the declaration did not reach the spec: %+v", h.Spec.Model)
	}
	for _, bad := range []string{
		"  model: {name: m, endpoint: 'http://m.home:8000', local: 3}\n",
		"  model: {name: m, endpoint: 'http://m.home:8000', locall: true}\n",
	} {
		if _, err := Parse([]byte(minimal + bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestModel(t *testing.T) {
	const with = minimal + `  model:
    name: Ornith-1.5-35B-A3B-MLX
    endpoint: http://LLM.example:4000
    credential: llm
    contextWindow: 262144
  permissions:
    credentials: [llm]
`
	h, err := Parse([]byte(with))
	if err != nil {
		t.Fatal(err)
	}
	if h.Spec.Model.ContextWindow != 262144 {
		t.Errorf("contextWindow = %d", h.Spec.Model.ContextWindow)
	}
	params := strings.Replace(with, "    contextWindow: 262144\n", "    contextWindow: 262144\n    smallModel: qwen3-4b\n    maxOutputTokens: 32000\n    thinkingTokens: 16000\n", 1)
	if h, err := Parse([]byte(params)); err != nil {
		t.Fatal(err)
	} else if m := h.Spec.Model; m.SmallModel != "qwen3-4b" || m.MaxOutputTokens != 32000 || m.ThinkingTokens != 16000 {
		t.Errorf("model = %+v", m)
	}
	scheme, host, port := h.Spec.Model.EndpointHostPort()
	if scheme != "http" || host != "llm.example" || port != 4000 {
		t.Errorf("EndpointHostPort = %s %s %d", scheme, host, port)
	}
	for endpoint, want := range map[string]int{"https://api.anthropic.com": 443, "http://a.example": 80, "https://a.example:8443/v1": 8443} {
		m := Model{Endpoint: endpoint}
		if _, _, port := m.EndpointHostPort(); port != want {
			t.Errorf("%s: port %d, want %d", endpoint, port, want)
		}
	}

	bad := map[string]struct{ model, want string }{
		"ftp":              {"{name: m, endpoint: 'ftp://a.example'}", "http:// or https://"},
		"ip literal":       {"{name: m, endpoint: 'http://10.10.20.140:4000'}", "IP addresses"},
		"userinfo":         {"{name: m, endpoint: 'https://u:p@a.example'}", "credentials, a query"},
		"query":            {"{name: m, endpoint: 'https://a.example/?k=1'}", "credentials, a query"},
		"bad path":         {"{name: m, endpoint: 'https://a.example/%0d%0a'}", "invalid path"},
		"internal name":    {"{name: m, endpoint: 'http://llm.lan:4000'}", "looks internal"},
		"bad port":         {"{name: m, endpoint: 'http://a.example:99999'}", "port"},
		"bad name":         {"{name: 'a b', endpoint: 'https://a.example'}", "model name"},
		"credential grant": {"{name: m, endpoint: 'https://a.example', credential: llm}", "not in permissions.credentials"},
		"small window":     {"{name: m, endpoint: 'https://a.example', contextWindow: 8191}", "contextWindow"},
		"large window":     {"{name: m, endpoint: 'https://a.example', contextWindow: 1000001}", "contextWindow"},
		"negative window":  {"{name: m, endpoint: 'https://a.example', contextWindow: -1}", "contextWindow"},
		"text window":      {"{name: m, endpoint: 'https://a.example', contextWindow: 256k}", "must be a whole number of tokens"},
		"bad small model":  {"{name: m, endpoint: 'https://a.example', smallModel: 'a; rm -rf /'}", "smallModel"},
		"few output":       {"{name: m, endpoint: 'https://a.example', maxOutputTokens: 1023}", "maxOutputTokens"},
		"much output":      {"{name: m, endpoint: 'https://a.example', maxOutputTokens: 262145}", "maxOutputTokens"},
		"few thinking":     {"{name: m, endpoint: 'https://a.example', thinkingTokens: 100}", "thinkingTokens"},
		"much thinking":    {"{name: m, endpoint: 'https://a.example', thinkingTokens: 262145}", "thinkingTokens"},
		"thinking >= out":  {"{name: m, endpoint: 'https://a.example', maxOutputTokens: 8192, thinkingTokens: 8192}", "less than maxOutputTokens"},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(minimal + "  model: " + tt.model + "\n"))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Parse = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSecrets(t *testing.T) {
	ok := minimal + `  permissions:
    secrets:
      - {name: db-password, env: PGPASSWORD}
      - {name: kubeconfig, file: .kube/config}
`
	h, err := Parse([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if s := h.Spec.Permissions.Secrets; len(s) != 2 || s[0].Env != "PGPASSWORD" || s[1].File != ".kube/config" {
		t.Errorf("secrets = %+v", s)
	}
	for name, tt := range map[string]struct{ secret, want string }{
		"both":            {"{name: a, env: A, file: a}", "exactly one"},
		"neither":         {"{name: a}", "exactly one"},
		"bad name":        {"{name: 'A B', env: A}", "must name a secret"},
		"bad variable":    {"{name: a, env: '1A'}", "not a variable name"},
		"PATH":            {"{name: a, env: PATH}", "used by the sandbox"},
		"proxy":           {"{name: a, env: https_proxy}", "used by the sandbox"},
		"LD_PRELOAD":      {"{name: a, env: LD_PRELOAD}", "used by the sandbox"},
		"runtime key":     {"{name: a, env: ANTHROPIC_API_KEY}", "used by the sandbox"},
		"absolute file":   {"{name: a, file: /etc/passwd}", "plain path"},
		"dotdot":          {"{name: a, file: ../x}", "plain path"},
		"dot":             {"{name: a, file: a/./b}", "plain path"},
		"bashrc":          {"{name: a, file: .bashrc}", "as instructions"},
		"claude settings": {"{name: a, file: .claude/settings.json}", "as instructions"},
	} {
		_, err := Parse([]byte(minimal + "  permissions:\n    secrets: [" + tt.secret + "]\n"))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", name, err, tt.want)
		}
	}
	twice := minimal + "  permissions:\n    secrets: [{name: a, env: TOKEN}, {name: b, env: token}]\n"
	if _, err := Parse([]byte(twice)); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("same variable twice: %v", err)
	}
}

func TestEnv(t *testing.T) {
	h, err := Parse([]byte(minimal + "  env: {REGION: eu-central, DB_HOST: db.lan}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Spec.Env["DB_HOST"] != "db.lan" || len(h.Spec.Env) != 2 {
		t.Errorf("env = %v", h.Spec.Env)
	}
	for name, tt := range map[string]struct{ doc, want string }{
		"bad name":       {"  env: {'1A': x}\n", "not a variable name"},
		"reserved":       {"  env: {PATH: /tmp}\n", "used by the sandbox"},
		"proxy":          {"  env: {https_proxy: x}\n", "used by the sandbox"},
		"too long":       {"  env: {A: " + strings.Repeat("x", MaxEnvValueBytes+1) + "}\n", "at most"},
		"secret clashes": {"  env: {PGPASSWORD: x}\n  permissions:\n    secrets: [{name: db, env: PGPASSWORD}]\n", "a secret sets"},
	} {
		if _, err := Parse([]byte(minimal + tt.doc)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", name, err, tt.want)
		}
	}
}

// TestDurationJSON pins the JSON shape of a duration: the same string a
// harness file writes, and a number refused there and here, so an API
// reader never sees nanoseconds and a writer never writes them.
func TestDurationJSON(t *testing.T) {
	b, err := json.Marshal(Duration{Duration: 30 * time.Minute})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The same string MarshalYAML writes (time.Duration's own spelling).
	if string(b) != `"30m0s"` {
		t.Errorf("marshal = %s, want \"30m0s\"", b)
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"2h"`), &d); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if d.Duration != 2*time.Hour {
		t.Errorf("unmarshal = %v, want 2h", d.Duration)
	}
	if err := json.Unmarshal([]byte(`1800`), &d); err == nil {
		t.Error("a number was accepted; want an error")
	}
	if err := json.Unmarshal([]byte(`"soon"`), &d); err == nil {
		t.Error("an invalid string was accepted; want an error")
	}
}

// TestParseModelEffort: the effort levels are the fixed set Claude Code
// names (low, medium, high, xhigh, max), and a value outside it is refused
// here rather than left to whatever the agent does with a level it does not
// know.
func TestParseModelEffort(t *testing.T) {
	for _, level := range EffortLevels {
		doc := minimal + "  model: {name: m, endpoint: 'https://api.example', effort: " + level + "}\n"
		h, err := Parse([]byte(doc))
		if err != nil {
			t.Fatalf("Parse(%s): %v", level, err)
		}
		if h.Spec.Model.Effort != level {
			t.Errorf("effort = %q, want %q", h.Spec.Model.Effort, level)
		}
	}
	// Nothing written means the model decides.
	h, err := Parse([]byte(minimal + "  model: {name: m, endpoint: 'https://api.example'}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Spec.Model.Effort != "" {
		t.Errorf("effort = %q, want none", h.Spec.Model.Effort)
	}
	for _, bad := range []string{"x-high", "HIGH", "ultra", "none", "high "} {
		if _, err := Parse([]byte(minimal + "  model: {name: m, endpoint: 'https://api.example', effort: '" + bad + "'}\n")); err == nil ||
			!strings.Contains(err.Error(), "spec.model.effort") {
			t.Errorf("effort %q: error = %v, want one naming spec.model.effort", bad, err)
		}
	}
}
