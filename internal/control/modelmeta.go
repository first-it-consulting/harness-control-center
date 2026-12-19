package control

import (
	"slices"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// Model metadata as a hint. A /v1/models list entry may carry its own
// "capabilities" array (mlx-serve answers ["chat","tool_use"] for chat
// models, ["image"], ["transcription"] … for the rest). The Control
// Center reads that word from the list it already fetched - it never
// makes an extra metadata call - and the UI shows it as a quiet chip
// beside the model's name.
//
// It is a hint and nothing more: every model the provider lists is
// shown and offered, and the person decides which ones the pickers
// offer with the switch in the Models list. The raw capabilities never
// leave the Control Center; only the one safe word (kindHint) does.

// saysChat reports whether a capabilities list names a chat/completion
// model. An empty list says nothing; the caller treats it as unknown.
func saysChat(caps []string) bool {
	return slices.ContainsFunc(caps, func(c string) bool {
		return strings.EqualFold(c, "chat") || strings.EqualFold(c, "completion")
	})
}

// capsReason names, in one lower-case word, what a capabilities list
// says a model is (image, transcription, embeddings …) - the first of
// its words that is not chat or completion. "" when it has none.
func capsReason(caps []string) string {
	for _, c := range caps {
		if !strings.EqualFold(c, "chat") && !strings.EqualFold(c, "completion") {
			return c
		}
	}
	return ""
}

// serverWord makes one word the server chose into something safe to
// show: lower-case, control sequences shown as text (safetext), and
// nothing a browser could read as markup survives (the word is the
// server's, not ours; the UI builds text nodes, but the answer is
// JSON a caller could embed elsewhere). "" stays "".
func serverWord(s string) string {
	if s == "" {
		return ""
	}
	return safetext.Line(strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', '&', '"', '\'', '`', '=':
			return -1
		}
		return r
	}, strings.ToLower(s)))
}

// kindHint is the server's own word for what a model is, from a list
// entry's "capabilities" array: "" when the entry says nothing, or
// says the model is a chat/completion model. The word is made safe.
func kindHint(caps []string) string {
	if len(caps) == 0 || saysChat(caps) {
		return ""
	}
	return serverWord(capsReason(caps))
}
