package spec

import (
	"strings"
	"testing"
	"time"
)

func TestSessionAbsent(t *testing.T) {
	h, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h.Spec.Session != nil {
		t.Errorf("Session = %+v, want nil (sessions are opt-in)", h.Spec.Session)
	}
}

func TestSessionDefaults(t *testing.T) {
	h, err := Parse([]byte(minimal + "  model:\n    name: claude-sonnet-5-5\n    endpoint: https://api.anthropic.com\n" +
		"  session: {}\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if h.Spec.Session == nil {
		t.Fatal("Session = nil, want a session")
	}
	if got := h.Spec.Session.IdleTimeout.Duration; got != 30*time.Minute {
		t.Errorf("IdleTimeout = %v, want %v", got, 30*time.Minute)
	}
}

func TestSessionInvalid(t *testing.T) {
	bad := map[string]struct {
		doc  string
		want string
	}{
		"short idle": {minimal + "  session:\n    idleTimeout: 30s\n", "spec.session.idleTimeout"},
		"long idle":  {minimal + "  session:\n    idleTimeout: 25h\n", "spec.session.idleTimeout"},
		"with loop": {minimal + "  trigger:\n    loop:\n      maxIterations: 5\n" +
			"  session: {}\n", "cannot be combined with trigger.loop"},
		"other runtime": {strings.Replace(minimal, "runtime: claude-code", "runtime: other-agent", 1) +
			"  session: {}\n", "needs runtime claude-code"},
		"no model":        {minimal + "  session: {}\n", "needs a model"},
		"unknown key":     {minimal + "  session:\n    idle: 5m\n", "field idle not found"},
		"negative idle":   {minimal + "  session:\n    idleTimeout: -5m\n", "spec.session.idleTimeout"},
		"unparsable idle": {minimal + "  session:\n    idleTimeout: soon\n", "invalid duration"},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Parse = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSessionValid(t *testing.T) {
	doc := minimal + `  model:
    name: claude-sonnet-5-5
    endpoint: https://api.anthropic.com
  session:
    idleTimeout: 45m
`
	h, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := h.Spec.Session.IdleTimeout.Duration; got != 45*time.Minute {
		t.Errorf("IdleTimeout = %v, want 45m", got)
	}
}
