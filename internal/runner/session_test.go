package runner

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionLogMasks(t *testing.T) {
	l := newSessionLog([]string{"s3cr3t-token"})
	l.append(SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "the key is s3cr3t-token now"})
	got := l.since(0)
	if len(got) != 1 {
		t.Fatalf("got %d events, want 1", len(got))
	}
	if strings.Contains(got[0].Text, "s3cr3t-token") {
		t.Errorf("secret reached the session log: %q", got[0].Text)
	}
	if !strings.Contains(got[0].Text, Masked) {
		t.Errorf("secret was not replaced by %q: %q", Masked, got[0].Text)
	}
}

// A secret given as a multi-line file (a kubeconfig) is masked per line
// and per token-like word, exactly as in the console.
func TestSessionLogMasksFileSecret(t *testing.T) {
	l := newSessionLog([]string{"apiVersion: v1\nusers:\n- token: abcdef0123456789abcdef\n"})
	l.append(SessionEvent{Kind: EventToolResult, Author: AuthorAgent, Text: "read kubeconfig: abcdef0123456789abcdef"})
	if got := l.since(0)[0].Text; strings.Contains(got, "abcdef0123456789abcdef") {
		t.Errorf("file secret reached the session log: %q", got)
	}
}

func TestSessionLogSince(t *testing.T) {
	l := newSessionLog(nil)
	l.append(SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "one"},
		SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "two"},
		SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "three"})
	all := l.since(0)
	if len(all) != 3 {
		t.Fatalf("since(0) = %d events, want 3", len(all))
	}
	for i, e := range all {
		if e.Seq != int64(i+1) {
			t.Errorf("event %d has seq %d, seq must start at 1 and increase", i, e.Seq)
		}
		if e.At.IsZero() {
			t.Errorf("event %d has no timestamp", i)
		}
	}
	tail := l.since(2)
	if len(tail) != 1 || tail[0].Seq != 3 || tail[0].Text != "three" {
		t.Errorf("since(2) = %+v, want the event with seq 3", tail)
	}
	// The caller may keep the slice: it must not see later appends.
	l.append(SessionEvent{Kind: EventText, Author: AuthorUser, Text: "four"})
	if len(all) != 3 {
		t.Errorf("since(0) result changed under the caller: %d events", len(all))
	}
}

func TestSessionLogCap(t *testing.T) {
	l := newSessionLog(nil)
	big := strings.Repeat("x", 1<<20) // 1 MiB per event
	for i := 0; i < 12; i++ {
		l.append(SessionEvent{Kind: EventText, Author: AuthorAgent, Text: big})
	}
	events := l.since(0)
	var stored int
	notices := 0
	for _, e := range events {
		stored += len(e.Text)
		if e.Kind == EventNotice {
			notices++
			if e.Author != AuthorSystem || !strings.Contains(e.Text, "output truncated") {
				t.Errorf("truncation notice = %+v", e)
			}
		}
	}
	if stored > MaxSessionBytes {
		t.Errorf("stored %d bytes of event text, the cap is %d", stored, MaxSessionBytes)
	}
	if notices != 1 {
		t.Errorf("got %d truncation notices, want exactly 1 (%d events)", notices, len(events))
	}
	// Once full, later events are dropped rather than pushing the notice
	// around: the count must not move.
	before := len(events)
	l.append(SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "after full"})
	if after := l.since(0); len(after) != before {
		t.Errorf("appending to a full log stored %d more events", len(after)-before)
	}
	for _, e := range l.since(0) {
		if e.Text == "after full" {
			t.Error("a full log must drop new events, not evict old ones")
		}
	}
}

func TestSessionLogNoSecrets(t *testing.T) {
	l := newSessionLog(nil)
	l.append(SessionEvent{Kind: EventText, Author: AuthorAgent, Text: "plain"})
	if got := l.since(0)[0].Text; got != "plain" {
		t.Errorf("text changed without secrets: %q", got)
	}
}

// The 2 KiB cut must not become a way for a secret to escape: cutting the
// tail off a secret leaves its head, and the mask then finds nothing to
// replace. The console, which masks whole lines before anything is cut,
// shows *** - the session log has to do the same.
func TestSessionSecretAtTheCutIsMasked(t *testing.T) {
	secret := "tok-" + strings.Repeat("x", 4000)
	l := newSessionLog([]string{secret})
	line := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"cmd":"` +
		strings.Repeat("a", 1900) + secret + `"}}]}}`)
	evs, err := ParseClaudeLine(line)
	if err != nil {
		t.Fatalf("ParseClaudeLine: %v", err)
	}
	l.append(evs...)
	got := l.since(0)[0].Text
	if strings.Contains(got, secret[:60]) {
		t.Errorf("the head of the secret was stored unmasked: %q", got[:100])
	}
	if !strings.Contains(got, Masked) {
		t.Errorf("nothing was masked where the secret was: %q", got[:100])
	}
}

// What the agent said is the conversation, not a tool's payload: it is
// shown whole. (Memory is bounded by the batch and log caps.)
func TestSessionAgentTextIsNotCut(t *testing.T) {
	l := newSessionLog(nil)
	text := strings.Repeat("word ", 1000) // 5000 bytes
	line, err := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{"content": []any{
			map[string]any{"type": "text", "text": text},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	evs, err := ParseClaudeLine(line)
	if err != nil {
		t.Fatalf("ParseClaudeLine: %v", err)
	}
	l.append(evs...)
	if got := l.since(0)[0].Text; got != text {
		t.Errorf("the agent's answer was cut: %d bytes stored of %d", len(got), len(text))
	}
}
