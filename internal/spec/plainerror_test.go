package spec

import (
	"strings"
	"testing"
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
			want: []string{`line 8`, `spec.permissions.network`, `must be settings`, `not a list`},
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
			got := err.Error()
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
