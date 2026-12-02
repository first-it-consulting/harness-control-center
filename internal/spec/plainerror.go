package spec

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// A harness file that is wrong used to answer with the YAML library's own
// words ("yaml: construct errors: line 10: cannot construct !!str `256k` into
// int"), which are written for people who write parsers. This file turns each
// of those refusals into a sentence that names the setting, what was wanted,
// what was found and where - and keeps the library's text on a second line for
// anyone reporting a bug.
//
// Nothing here changes what is refused: it only re-words a refusal the decoder
// already made. TestPlainWordsStillRefuseEverything is the guard, and the
// fuzz target FuzzParse covers the walking done here.
//
// The table is the list of every message a person can get from a malformed
// harness file, with the sentence shown instead. A message that is not in the
// table falls back to the last row, so a future change of wording in the
// library costs one sentence rather than the error itself.
//
//	what the library says                                    what a person reads
//	cannot construct !!str `X` into int                      <setting> (line N): must be a whole number, and "X" is not.
//	cannot construct !!str `X` into int64                    must be a whole number, and "X" is not.
//	cannot construct !!str `X` into float64                  must be a number, like 1.50, and "X" is not.
//	cannot construct !!str `X` into bool                     must be true or false, and "X" is neither.
//	cannot construct !!str `X` into []string                 must be a list, one item per line starting with "- ".
//	cannot construct !!seq into <type>                       must be settings written under it, not a list.
//	cannot construct !!map into <type>                       must be one value on a single line, not settings under it.
//	cannot construct !!str into spec.X                       must be settings written under it, not a single word.
//	mapping key "X" already defined at line M                "X" is given twice: here and on line M. A harness says each thing once.
//	field X not found in type spec.Y                         there is no setting called "X" under <path>. hcc explain lists them.
//	invalid duration "X": ...                                must be a duration like 30m or 2h, and "X" is not.
//	mapping values are not allowed in this context           a colon and a space in the middle of a value; quote the value.
//	found character that cannot start any token              a character that cannot start a value here, most often a tab; indent with spaces.
//	did not find expected ',' or ']'                         a list written in [ ] is not closed.
//	did not find expected ',' or '}'                         settings written in { } are not closed.
//	could not find expected ':'                              a setting's name with no colon after it.
//	found unexpected end of stream                           the file ends in the middle of something never closed.
//	unknown anchor 'X' referenced                            "*X" refers to an anchor that is not defined in this file.
//	cannot construct !!str `X` as a !!int                    "X" is tagged as a number but is not one.
//	anything else                                            the harness cannot be read here: <what the library said>

// plainRules is that table, in the order the rules are tried.
type plainRule struct {
	// re matches what the library put in the problem's Message.
	re *regexp.Regexp
	// say builds the sentence. hits holds the regex's groups and at says where
	// in the file the problem is, which may name less than the rule needs.
	say func(hits []string, at where) (path, msg string)
}

// plainHints adds a way forward for the settings people get wrong most often.
var plainHints = map[string]string{
	"contextWindow": `Write 256000, or leave it out to use the runtime's guess.`,
	"maxTokens":     `Write the number of tokens, like 200000.`,
	"memoryMiB":     `Write the size in mebibytes, like 2048.`,
}

var plainRules = []plainRule{
	{ // "cannot construct !!str `256k` into int"
		re: regexp.MustCompile(`^cannot construct !!str ` + "`" + `([^` + "`" + `]*)` + "`" + ` into (int|int64|float64|bool|string|\[\]string)$`),
		say: func(m []string, at where) (string, string) {
			value, kind := m[1], m[2]
			switch kind {
			case "bool":
				return at.path(), `must be true or false, and "` + value + `" is neither.`
			case "float64":
				return at.path(), `must be a number, like 1.50, and "` + value + `" is not.`
			case "[]string":
				return at.path(), `must be a list, one item per line starting with "- " (for example "- ` + value + `"), and "` + value + `" is a single word.`
			case "string":
				return at.path(), `must be text, and "` + value + `" cannot be read as any.`
			default:
				what := "a whole number"
				if at.leaf() == "contextWindow" || at.leaf() == "maxTokens" {
					what = "a whole number of tokens"
				}
				msg := "must be " + what + `, and "` + value + `" is not.`
				if hint := plainHints[at.leaf()]; hint != "" {
					msg += " " + hint
				}
				return at.path(), msg
			}
		},
	},
	{ // "cannot construct !!seq into spec.Network" - the shape is wrong, not one word in it.
		re: regexp.MustCompile(`^cannot construct !!([a-z]+)(?: ` + "`" + `[^` + "`" + `]*` + "`" + `)? into (\S+)$`),
		say: func(m []string, at where) (string, string) {
			switch m[1] {
			case "seq":
				return at.path(), `must be settings written under it, not a list.`
			case "map":
				return at.path(), `must be one value on a single line, not settings written under it.`
			default:
				if strings.HasPrefix(m[2], "spec.") || strings.HasPrefix(m[2], "[]spec.") {
					return at.path(), `must be settings written under it, not a single ` + oneWord(m[1]) + `.`
				}
				return at.path(), `cannot be read as this harness needs it.`
			}
		},
	},
	{ // `mapping key "network" already defined at line 8`
		re: regexp.MustCompile(`^mapping key "([^"]*)" already defined at line (\d+)$`),
		say: func(m []string, at where) (string, string) {
			return at.pathOr(m[1]), quote(m[1]) + " is given twice: here and on line " + m[2] + ". A harness says each thing once."
		},
	},
	{ // "field pretend not found in type spec.Permissions"
		re: regexp.MustCompile(`^field (\S+) not found in type (\S+)$`),
		say: func(m []string, at where) (string, string) {
			name := at.leaf()
			if name == "" {
				name = m[1]
			}
			under := at.section()
			if under == "" {
				under = "at the top level"
			} else {
				under = "under " + under
			}
			return at.pathOr(name), `there is no setting called "` + name + `" ` + under +
				`. Run "hcc explain" to see the settings that exist, and check the spelling of "` + name + `".`
		},
	},
	{ // `invalid duration "30 minutes": time: ...` - our own Duration, still worth plain words.
		re: regexp.MustCompile(`^invalid duration "([^"]*)"`),
		say: func(m []string, at where) (string, string) {
			return at.path(), `must be a duration like 30m or 2h, and "` + m[1] + `" is not.`
		},
	},
	{ // "mapping values are not allowed in this context" - a colon inside a value.
		re: regexp.MustCompile(`^mapping values are not allowed in this context$`),
		say: func(_ []string, at where) (string, string) {
			return at.path(), `a colon and a space in the middle of a value: YAML reads that as a new setting. Put the whole value in quotes, like description: "note that: it breaks".`
		},
	},
	{ // "found character that cannot start any token" - nearly always a tab.
		re: regexp.MustCompile(`^found character that cannot start any token$`),
		say: func(_ []string, at where) (string, string) {
			return at.path(), `a character that cannot start a value here, most often a tab. Indent with spaces.`
		},
	},
	{ // "did not find expected ',' or ']'" - a flow list that was never closed.
		re: regexp.MustCompile(`^did not find expected ',' or '(\]|})'$`),
		say: func(m []string, at where) (string, string) {
			if m[1] == "}" {
				return at.path(), `settings written in { } are not closed: they need a } at the end.`
			}
			return at.path(), `a list written in [ ] is not closed: it needs a ] at the end.`
		},
	},
	{ // "could not find expected ':'"
		re: regexp.MustCompile(`^could not find expected ':'$`),
		say: func(_ []string, at where) (string, string) {
			return at.path(), `a setting's name with no colon after it, so its value has nowhere to belong.`
		},
	},
	{ // "found unexpected end of stream"
		re: regexp.MustCompile(`^found unexpected end of stream$`),
		say: func(_ []string, at where) (string, string) {
			return at.path(), `the file ends in the middle of something that was never closed - check the quotes and the brackets from here down.`
		},
	},
	{ // "unknown anchor 'nope' referenced"
		re: regexp.MustCompile(`^unknown anchor '(.+)' referenced$`),
		say: func(m []string, at where) (string, string) {
			return at.path(), `*` + m[1] + ` refers to an anchor that is not defined in this file. An anchor is written as &` + m[1] + ` in front of the value it stands for.`
		},
	},
	{ // "cannot construct !!str `abc` as a !!int" - a tag that does not fit the value.
		re: regexp.MustCompile(`^cannot construct !!str ` + "`" + `([^` + "`" + `]*)` + "`" + ` as a !!(\w+)$`),
		say: func(m []string, at where) (string, string) {
			return at.path(), `"` + m[1] + `" is tagged as ` + noun(m[2]) + ` but is not ` + noun(m[2]) + `.`
		},
	},
}

// plainParseError re-words a failed decode. Errors that are already ours (an
// empty document, two documents in one file, a document that is too big) and
// anything not shaped like the decoder's own problems are returned unchanged,
// so a change in the library costs a sentence and never a refusal.
func plainParseError(data []byte, err error) error {
	issues := loadIssues(err)
	if len(issues) == 0 {
		return err
	}
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil {
		root = yaml.Node{} // the file does not parse at all: no settings to name
	}
	errs := make([]error, 0, len(issues))
	for _, e := range issues {
		if e == nil {
			continue
		}
		at := locate(&root, e.Mark.Line, e.Mark.Column)
		path, msg := plainFallback(at, e.Message)
		for _, r := range plainRules {
			if m := r.re.FindStringSubmatch(strings.TrimSpace(e.Message)); m != nil {
				path, msg = r.say(m, at)
				break
			}
		}
		errs = append(errs, &FieldError{Path: path, Msg: msg, Detail: libraryText(e)})
	}
	if len(errs) == 0 {
		return err
	}
	return errors.Join(errs...)
}

func plainFallback(at where, message string) (string, string) {
	return at.path(), "the harness cannot be read here: " + strings.TrimSpace(message)
}

// libraryText keeps what the library said, for anyone reporting a bug.
func libraryText(e *yaml.LoadError) string {
	if e.Mark.Line > 0 {
		return fmt.Sprintf("yaml: line %d: %s", e.Mark.Line, e.Message)
	}
	return "yaml: " + e.Message
}

// loadIssues returns every problem the decoder reported, whether it came as a
// list (settings that could not be built) or as a single problem (a file that
// never parsed).
func loadIssues(err error) []*yaml.LoadError {
	var list *yaml.LoadErrors
	if errors.As(err, &list) && len(list.Errors) > 0 {
		return list.Errors
	}
	var one *yaml.LoadError
	if errors.As(err, &one) {
		return []*yaml.LoadError{one}
	}
	return nil
}

// where is the place in the file a problem belongs to.
type where struct {
	// trail holds the settings that lead here, outermost first, without the
	// last one: {"spec", "model"}.
	trail []string
	// setting is the name of the setting itself, "" when the file could not be
	// read far enough to know it.
	setting string
	// mark is the line the decoder pointed at, 0 when it did not say.
	mark int
}

// leaf is the setting's own name, or "" when it is not known.
func (w where) leaf() string { return w.setting }

// section is the path this setting lives under ("spec.permissions"), or "" for
// the top of the file.
func (w where) section() string { return strings.Join(w.trail, ".") }

// path names the place to fix, the way it is written in the file: the whole
// setting and its line, or the line alone, or the file as a whole.
func (w where) path() string {
	full := w.section()
	switch {
	case w.setting != "" && full != "":
		full += "." + w.setting
	case w.setting != "":
		full = w.setting
	}
	if full != "" {
		if w.mark > 0 {
			return full + " (line " + strconv.Itoa(w.mark) + ")"
		}
		return full
	}
	if w.mark > 0 {
		return "line " + strconv.Itoa(w.mark)
	}
	return "the harness"
}

// pathOr is path, with a name to stand in when the file could not be read.
func (w where) pathOr(name string) string {
	if w.setting == "" && w.section() == "" && w.mark == 0 {
		return name
	}
	if w.setting == "" && w.section() == "" {
		return "line " + strconv.Itoa(w.mark)
	}
	return w.path()
}

// maxPlainDepth bounds the walk over a document a caller supplied. The decoder
// has already refused anything deeper than this, so a real harness is never
// cut short; the bound is here for hand-made input.
const maxPlainDepth = 128

// locate finds the setting the decoder meant. It points at a line, and in a
// block mapping the key and its value start on the line the author wrote them
// on, so the pair that begins there is the one to name. Where several lines
// share one (a flow mapping written on a single line), the innermost match
// wins, because that is the setting the author would point at.
func locate(root *yaml.Node, line, col int) where {
	if root == nil || line <= 0 {
		return where{mark: line}
	}
	if w, ok := walkPlain(root, nil, line, col, 0, true); ok {
		w.mark = line
		return w
	}
	w, _ := walkPlain(root, nil, line, col, 0, false)
	w.mark = line
	return w
}

func walkPlain(n *yaml.Node, trail []string, line, col, depth int, exact bool) (where, bool) {
	if n == nil || depth > maxPlainDepth {
		return where{}, false
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return walkPlain(n.Content[0], trail, line, col, depth+1, exact)
	}
	switch n.Kind {
	case yaml.MappingNode:
		var held where
		var found bool
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if at(k, line, col, exact) || at(v, line, col, exact) {
				// A block mapping's own node starts at its first key, so the
				// outer pair and the setting inside it can share a position.
				// The deeper match is the one the author wrote, and it wins by
				// being found on the way down.
				if !found {
					held, found = where{trail: trail, setting: k.Value}, true
				}
			}
			inner := append(append([]string{}, trail...), k.Value)
			if w, ok := walkPlain(v, inner, line, col, depth+1, exact); ok {
				return w, true
			}
		}
		return held, found
	case yaml.SequenceNode:
		var held where
		var found bool
		for _, item := range n.Content {
			if at(item, line, col, exact) {
				if !found {
					held, found = where{trail: trail}, true
				}
			}
			if w, ok := walkPlain(item, trail, line, col, depth+1, exact); ok {
				return w, true
			}
		}
		return held, found
	}
	return where{}, false
}

// at says whether a node is the one the decoder meant. With exact set, both
// the line and the column have to match; without it, the line is enough.
func at(n *yaml.Node, line, col int, exact bool) bool {
	if n == nil || n.Line != line {
		return false
	}
	return !exact || n.Column == col
}

// quote wraps a person's own words, so they read as a value and not as prose.
func quote(s string) string { return `"` + s + `"` }

// oneWord names a value that stands where settings belong.
func oneWord(tag string) string {
	switch tag {
	case "int", "int64", "float", "float64":
		return "number"
	case "bool":
		return "yes or no"
	case "null":
		return "nothing"
	default:
		return "word"
	}
}

// noun turns a YAML tag into a word a person knows.
func noun(tag string) string {
	switch tag {
	case "str", "binary":
		return "text"
	case "int", "int64", "float", "float64":
		return "a number"
	case "bool":
		return "true or false"
	case "seq":
		return "a list"
	case "map":
		return "settings written under it"
	case "null":
		return "nothing"
	default:
		return "a " + tag
	}
}
