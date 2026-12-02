package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// plainCase is one malformed harness and the words a newcomer should read
// instead of the YAML library's own. want lists phrases that must all appear;
// the library's text is checked separately, because it is kept as a secondary
// line for bug reports and its wording has already changed once.
type plainCase struct {
	name string
	doc  string
	want []string
	// dontWant lists what must not appear on the plain first line.
	dontWant []string
}

func TestParseErrorsInPlainWords(t *testing.T) {
	cases := []plainCase{
		{
			name: "number wanted",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  model:
    name: m
    endpoint: https://a.example
    contextWindow: 256k
`,
			want: []string{
				`line 10`,
				`must be a whole number of tokens`,
				`"256k" is not`,
				`256000`,
			},
		},
		{
			name: "unknown setting",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    pretend: true
`,
			want: []string{
				`line 8`,
				`there is no setting called "pretend"`,
				`permissions`,
				`hcc explain`,
			},
		},
		{
			name: "unknown setting at the top",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec: {runtime: claude-code, prompt: hi}
bogus: 1
`,
			want: []string{`line 5`, `there is no setting called "bogus"`, `top level`},
		},
		{
			name: "said twice",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network: {egress: []}
    network: {egress: []}
`,
			want: []string{`line 9`, `"network" is given twice`, `line 8`},
		},
		{
			name: "colon in a sentence",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  description like this: note that: it breaks
`,
			want: []string{`line 7`, `colon`, `quotes`},
		},
		{
			name: "tab instead of spaces",
			doc:  "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n\truntime: claude-code\n",
			want: []string{`line 5`, `tab`, `spaces`},
		},
		{
			name: "list never closed",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo, tags: [a, b}
spec: {runtime: claude-code, prompt: hi}
`,
			want: []string{`line 3`, `[`, `closed`},
		},
		{
			name: "anchor that is not there",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec: {runtime: claude-code, prompt: hi}
extra: *missing
`,
			want: []string{`line 5`, `*missing`, `anchor`, `&`},
		},
		{
			name: "list wanted",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    credentials: omlx
`,
			want: []string{`line 8`, `must be a list`, `- omlx`},
		},
		{
			name: "duration wanted",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  sandbox:
    timeout: 30 minutes
`,
			want: []string{`line 8`, `must be a duration`, `30m`, `"30 minutes" is not`},
			// Go's own duration complaint is the library's words, not a
			// sentence, and it must stay off the first line.
			dontWant: []string{"time: unknown unit"},
		},
		{
			name: "settings wanted, list given",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network: [allow]
`,
			want: []string{`line 8`, `spec.permissions.network`, `must be settings`, `not a single list`},
		},
		{
			name: "true or false wanted",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network:
      allowPrivateNetworks: maybe
`,
			want: []string{`line 9`, `allowPrivateNetworks`, `must be true or false`, `maybe`},
		},
		{
			name: "a tag that does not fit",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  sandbox:
    cpus: !!int abc
`,
			want: []string{`"abc"`, `is not a number`},
		},
		{
			name: "egress given as a bare host",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network:
      egress: a.example.com
`,
			want:     []string{`line 9`, `must be a list`, `starting with "- "`},
			dontWant: []string{"must be settings"},
		},
		{
			name: "list wanted, settings given",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    credentials:
      omlx: true
`,
			want:     []string{`line 8`, `must be a list`},
			dontWant: []string{"one value on a single line"},
		},
		{
			name: "list of names, one name is a list",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    credentials:
      - [omlx]
`,
			want:     []string{`must be a list`, `starting with "- "`},
			dontWant: []string{"not a list."},
		},
		{
			name: "text wanted, list given",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: [claude-code]
  prompt: hi
`,
			want:     []string{`line 5`, `must be text`, `not a list`},
			dontWant: []string{"must be settings"},
		},
		{
			name: "whole number wanted, decimal given",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  model:
    name: m
    endpoint: https://a.example
    contextWindow: 1.5
`,
			want: []string{`line 10`, `must be a whole number of tokens`, `"1.5"`},
		},
		{
			name: "true or false wanted, number given",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec:
  runtime: claude-code
  prompt: hi
  permissions:
    network:
      allowPrivateNetworks: 1
`,
			want: []string{`line 9`, `must be true or false`, `"1"`},
		},
		{
			name: "whole spec is one word",
			doc: `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: demo}
spec: hello
`,
			want: []string{`line 4`, `must be settings`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatalf("Parse accepted a harness that must be refused: %+v", h)
			}
			got, _, _ := strings.Cut(err.Error(), "\n")
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("the message does not say %q:\n%s", want, got)
				}
			}
			// The sentence a newcomer reads comes first; the library's own
			// words only follow, for anyone reporting a bug.
			first, _, _ := strings.Cut(got, "\n")
			if strings.Contains(first, "yaml:") {
				t.Errorf("the first line still speaks the library's words: %s", first)
			}
			for _, no := range tc.dontWant {
				if strings.Contains(first, no) {
					t.Errorf("the first line still carries %q: %s", no, first)
				}
			}
		})
	}
}

// TestParseErrorsKeepTheLibraryText is the bug-report half of the deal: the
// sentence a newcomer reads is not what they paste into an issue.
func TestParseErrorsKeepTheLibraryText(t *testing.T) {
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  model: {name: m, endpoint: 'https://a.example', contextWindow: 256k}\n"
	_, err := Parse([]byte(doc))
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	if !strings.Contains(err.Error(), "cannot construct") {
		t.Errorf("the library's text is gone from:\n%s", err)
	}
}

// TestPlainWordsStillRefuseEverything is the deny-by-default half: re-wording
// a refusal must never relax one, so every document here stays refused.
func TestPlainWordsStillRefuseEverything(t *testing.T) {
	docs := []string{
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, model: {name: m, endpoint: 'https://a.example', contextWindow: 256k}}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, permissions: {pretend: true}}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, sandbox: {timeout: 30 minutes}}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo, tags: [a, b}\nspec: {runtime: claude-code, prompt: hi}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi}\n---\nspec: {}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, sandbox: {cpus: !!int abc}}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, permissions: {network: {allowPrivateNetworks: maybe}}}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec: {runtime: claude-code, prompt: hi, permissions: {credentials: omlx}}\n",
	}
	for i, doc := range docs {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("document %d was accepted:\n%s", i+1, doc)
		}
	}
}

// TestPlainWordsDoNotTouchAValidHarness guards the happy path.
func TestPlainWordsDoNotTouchAValidHarness(t *testing.T) {
	doc := `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: demo
spec:
  runtime: claude-code
  prompt: hi
  model:
    name: m
    endpoint: https://a.example
    contextWindow: 200000
  permissions:
    credentials: [anthropic]
    network:
      allowPrivateNetworks: false
      egress:
        - host: a.example
          ports: [443]
`
	h, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse = %v, want a parsed harness", err)
	}
	if h.Spec.Model.ContextWindow != 200000 {
		t.Errorf("ContextWindow = %d, want 200000", h.Spec.Model.ContextWindow)
	}
}

// TestPlainWordsNameTheSentenceNotTheLibrary is the location half of the
// ticket: the line number a person reads must be in the sentence, not only in
// the library's line kept under it.
func TestPlainWordsNameTheSentenceNotTheLibrary(t *testing.T) {
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  model: {name: m, endpoint: 'https://a.example', contextWindow: 256k}\n"
	_, err := Parse([]byte(doc))
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("Parse = %T, want joined problems", err)
	}
	var fe *FieldError
	for _, e := range joined.Unwrap() {
		var f *FieldError
		if errors.As(e, &f) && strings.Contains(f.Msg, "whole number") {
			fe = f
		}
	}
	if fe == nil {
		t.Fatalf("no problem about a whole number in: %v", err)
	}
	if !strings.HasPrefix(fe.Path, "spec.model.contextWindow (line 7)") {
		t.Errorf("Path = %q, want the setting and its line", fe.Path)
	}
	if !strings.Contains(fe.Msg, "must be a whole number") {
		t.Errorf("Msg = %q", fe.Msg)
	}
	if !strings.Contains(fe.Detail, "cannot construct") {
		t.Errorf("Detail = %q, want the library's own words", fe.Detail)
	}
	if strings.Contains(fe.Msg, "yaml:") || strings.Contains(fe.Path, "yaml:") {
		t.Errorf("the sentence carries library words: %s", fe)
	}
}

// TestPlainWordsCapAHeapOfProblems: a file with thousands of problems is not a
// file anyone reads a thousand sentences of, and naming every one of them would
// cost a walk over the file per problem while the editor re-checks on typing.
func TestPlainWordsCapAHeapOfProblems(t *testing.T) {
	var b strings.Builder
	b.WriteString("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  permissions:\n    credentials:\n")
	const n = 4000
	for i := range n {
		fmt.Fprintf(&b, "      - {%d: %d}\n", i, i)
	}
	start := time.Now()
	_, err := Parse([]byte(b.String()))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("Parse = %T, want joined problems", err)
	}
	list := joined.Unwrap()
	if len(list) > plainMaxIssues+1 {
		t.Errorf("%d problems reported, want at most %d", len(list), plainMaxIssues+1)
	}
	last := list[len(list)-1].Error()
	if !strings.Contains(last, "more problem") {
		t.Errorf("the count of the rest is missing: %q", last)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Parse took %s for a file with %d problems", elapsed, n)
	}
}

// TestPlainWordsSurviveOddBytes covers what a person can paste into a file:
// bytes that are not text must not end up in a sentence or in a JSON response.
func TestPlainWordsSurviveOddBytes(t *testing.T) {
	docs := []string{
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  model: {name: m, endpoint: 'https://a.example', contextWindow: \xff\xfe256k}\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  sandbox: \xff\xfe\n",
		"apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  permissions: {network: {allowPrivateNetworks: \xff}}\n",
	}
	for i, doc := range docs {
		_, err := Parse([]byte(doc))
		if err == nil {
			t.Fatalf("document %d was accepted", i+1)
		}
		if !utf8.ValidString(err.Error()) {
			t.Errorf("document %d: the message is not valid text: %q", i+1, err)
		}
		if _, err := json.Marshal(map[string]string{"error": err.Error()}); err != nil {
			t.Errorf("document %d: the message cannot be sent as JSON: %v", i+1, err)
		}
	}
}

// TestPlainWordsQuoteWhatWasTyped covers a value that holds a quote: the
// sentence must show what the author wrote, not Go's escaping of it.
func TestPlainWordsQuoteWhatWasTyped(t *testing.T) {
	doc := "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: demo}\nspec:\n  runtime: claude-code\n  prompt: hi\n  sandbox:\n    timeout: 30\"m\n"
	_, err := Parse([]byte(doc))
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if !strings.Contains(first, `30"m`) || strings.Contains(first, `\\"`) {
		t.Errorf("the sentence misquotes what was typed: %s", first)
	}
}

// TestPlainWordsDoNotStutter is the shape of a message with nothing to name.
func TestPlainWordsDoNotStutter(t *testing.T) {
	_, err := Parse([]byte("apiVersion: hcc/v1alpha1\nspec: \xff\xfe\n"))
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	if strings.Contains(err.Error(), "the harness: the harness") {
		t.Errorf("the message repeats itself: %s", err)
	}
}

// TestPlainWordsKeepTheLibrarysContext keeps the second line worth reading: the
// library sometimes says what it was doing when it gave up.
func TestPlainWordsKeepTheLibrarysContext(t *testing.T) {
	_, err := Parse([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nspec:\n\tx: 1\n"))
	if err == nil {
		t.Fatal("Parse accepted a harness that must be refused")
	}
	if !strings.Contains(err.Error(), "while scanning") {
		t.Errorf("the library's context was dropped: %s", err)
	}
}
