package spec

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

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
// harness file, with the sentence shown instead. The type a setting wants
// decides the sentence; what the file held only decides how the found value is
// named ("text", "a list", "settings written under it"). A message that is not
// in this table falls back to the last row, so a future change of wording in
// the library costs one sentence rather than the error itself. Every row was
// read from the real output of `hcc validate`, not written from the code.
//
//	what the library says                          what a person reads
//	cannot construct !!X `V` into int              <setting> (line N): must be a whole number, and "V" is not.
//	   - for a setting that counts tokens          must be a whole number of tokens, and "V" is not. Write 256000, or leave it out to use the runtime's guess.
//	cannot construct !!X `V` into int64            must be a whole number of tokens, and "V" is not.
//	cannot construct !!X `V` into float64          must be a number, like 1.50, and "V" is not.
//	cannot construct !!X `V` into bool             must be true or false, and "V" is neither.
//	cannot construct !!X into bool                 must be true or false, not <what was found>.
//	cannot construct !!X into string               must be text on a single line, not <what was found>.
//	cannot construct !!X into []T                  must be a list of names, one item per line starting with "- ", not <found>.
//	   - when the library named the value          must be a list of names, one item per line starting with "- " (for example "- omlx"), and "omlx" is <found>.
//	cannot construct !!seq into an item of []T      must be a list of names, one item per line starting with "- ", and one of its items is a list.
//	cannot construct !!X into spec.T               must be settings written under it, not a single word|number|list.
//	cannot construct !!X into <other>              cannot be read as this harness needs it.
//	cannot construct !!str `V` as a !!int          "V" is tagged as a number but is not a number.
//	mapping key "X" already defined at line M      "X" is given twice: here and on line M. A harness says each thing once.
//	field X not found in type spec.Y               there is no setting called "X" under spec.Y|at the top level. Run "hcc explain" to see the settings that exist.
//	invalid duration "V": ...                      must be a duration like 30m or 2h, and "V" is not.
//	mapping values are not allowed in this context a colon and a space in the middle of a value: quote the whole value.
//	found character that cannot start any token    a character that cannot start a value here, most often a tab. Indent with spaces.
//	did not find expected ',' or ']'               a list written in [ ] is not closed: it needs a ] at the end.
//	did not find expected ',' or '}'               settings written in { } are not closed: they need a } at the end.
//	could not find expected ':'                    a setting's name with no colon after it, so its value has nowhere to belong.
//	found unexpected end of stream                 the file ends in the middle of something that was never closed.
//	unknown anchor 'X' referenced                  *X refers to an anchor that is not defined in this file. An anchor is written as &X.
//	anything else                                  the harness: cannot be read here: <what the library said>
//
// Two things are left out of the sentence on purpose: a value the library
// shortened to its first bytes ("api.exa...") is not quoted back as if it were
// what the author typed, and bytes that are not text are shown as "?" so the
// sentence survives a terminal and a JSON response. The library's own line, kept
// under each sentence, still says exactly what it saw.
//
// A file with more problems than plainMaxIssues reports the first
// plainMaxIssues and says how many more there are: a document with thousands of
// them is not a document anyone reads a thousand sentences of, and naming a
// setting in each one would cost a walk over the whole file for every problem.

// plainMaxIssues caps how many re-worded problems one check returns.
const plainMaxIssues = 25

// plainRule re-words one kind of decoder problem.
type plainRule struct {
	// re matches what the library put in the problem's Message.
	re *regexp.Regexp
	// names is about a setting the author wrote (a key), rather than about a
	// value, and decides which node the position in the file refers to.
	names bool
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

// tokenFields are the settings whose whole numbers count tokens, which is worth
// saying because that is the unit a person has to think in.
var tokenFields = map[string]bool{"contextWindow": true, "maxTokens": true, "maxOutputTokens": true, "thinkingTokens": true}

// bt is a backtick. The library quotes the offending value in backticks, so the
// patterns that read it back have to hold one without ending a raw string.
const bt = "`"

var (
	// reConstruct matches "cannot construct !!<tag> `<value>` into <type>", with
	// the value optional (the library leaves it out for whole collections).
	reConstruct = regexp.MustCompile("^cannot construct !!([a-z]+)(?: " + bt + "([^" + bt + "]*)" + bt + ")? into (\\S+)$")
	// reTagValue matches "cannot construct !!str `<value>` as a !!<tag>".
	reTagValue = regexp.MustCompile("^cannot construct !!str " + bt + "([^" + bt + "]*)" + bt + " as a !!(\\w+)$")
)

var plainRules = []plainRule{
	{
		// "cannot construct !!str `256k` into int", "cannot construct !!seq into
		// string", "cannot construct !!map into []string", ... The wanted type
		// decides the sentence: a person who wrote `egress: a.example.com` needs
		// "this is a list", not "this needs settings under it".
		re: reConstruct,
		say: func(m []string, at where) (string, string) {
			return at.path(), wanted(m[3], m[1], m[2], at)
		},
	},
	{ // `mapping key "network" already defined at line 8`
		re:    regexp.MustCompile(`^mapping key "([^"]*)" already defined at line (\d+)$`),
		names: true,
		say: func(m []string, at where) (string, string) {
			return at.pathOr(m[1]), quote(m[1]) + " is given twice: here and on line " + m[2] + ". A harness says each thing once."
		},
	},
	{ // "field pretend not found in type spec.Permissions"
		re:    regexp.MustCompile(`^field (\S+) not found in type (\S+)$`),
		names: true,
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
		re: regexp.MustCompile(`^invalid duration ("(?:[^"\\]|\\.)*")`),
		say: func(m []string, at where) (string, string) {
			value, bad := strconv.Unquote(m[1])
			if bad != nil {
				value = strings.Trim(m[1], `"`+"`")
			}
			return at.path(), `must be a duration like 30m or 2h, and ` + quote(plain(value)) + ` is not.`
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
		re: regexp.MustCompile(`^unknown anchor '([^']*)' referenced$`),
		say: func(m []string, at where) (string, string) {
			return at.path(), `*` + m[1] + ` refers to an anchor that is not defined in this file. An anchor is written as &` + m[1] + ` in front of the value it stands for.`
		},
	},
	{ // "cannot construct !!str `abc` as a !!int" - a tag that does not fit the value.
		re: reTagValue,
		say: func(m []string, at where) (string, string) {
			return at.path(), quote(m[1]) + " is tagged as " + noun(m[2]) + " but is not " + noun(m[2]) + "."
		},
	},
}

// wanted says, in a person's words, what the setting needs and what the file
// held instead. want is the type the decoder was building, got is the YAML tag
// it found, and value is that value when the library named one.
func wanted(want, got, value string, at where) string {
	value = plain(value)
	// The library shortens a long value to its first bytes plus "...", which is
	// not what the author wrote, so it is not worth quoting back at them.
	if strings.HasSuffix(value, "...") {
		value = ""
	}
	found := foundWords(got)
	// A problem inside a list item names the list it belongs to, so the sentence
	// has to talk about that list rather than about one value.
	if at.setting == "" && len(at.trail) > 0 && !strings.HasPrefix(want, "spec.") && !strings.HasPrefix(want, "[]") {
		return `must be a list of ` + listNoun(want) + `, one item per line starting with "- ", and one of its items is ` + found + "."
	}
	switch {
	case strings.HasPrefix(want, "[]"):
		lead := `must be a list of ` + listNoun(want[2:])
		if got == "seq" {
			// A list of the wrong things: the item is the problem, not the list.
			return lead + `, one item per line starting with "- ", and one of its items is ` + found + "."
		}
		if value != "" {
			return lead + `, one item per line starting with "- " (for example "- ` + value + `"), and ` + quote(value) + ` is ` + found + "."
		}
		return lead + `, one item per line starting with "- ", not ` + found + "."
	case want == "string":
		return `must be text on a single line, not ` + found + "."
	case want == "bool":
		if value == "" {
			return `must be true or false, not ` + found + "."
		}
		return `must be true or false, and ` + quote(value) + ` is neither.`
	case want == "int" || want == "int64":
		what := "a whole number"
		if tokenFields[at.leaf()] {
			what = "a whole number of tokens"
		}
		if value == "" {
			return "must be " + what + ", not " + found + "."
		}
		msg := "must be " + what + ", and " + quote(value) + " is not."
		if hint := plainHints[at.leaf()]; hint != "" {
			msg += " " + hint
		}
		return msg
	case want == "float" || want == "float64":
		if value == "" {
			return "must be a number, like 1.50, not " + found + "."
		}
		return `must be a number, like 1.50, and ` + quote(value) + ` is not.`
	case strings.HasPrefix(want, "spec.") || strings.HasPrefix(want, "[]spec."):
		return `must be settings written under it, not a single ` + oneWord(got) + "."
	}
	return `cannot be read as this harness needs it.`
}

// listNoun names what belongs in a list of the given item type.
func listNoun(item string) string {
	switch item {
	case "string":
		return "names"
	case "int", "int64":
		return "whole numbers"
	default:
		return "entries"
	}
}

// foundWords names the thing the file held, so a sentence can say "not that".
func foundWords(tag string) string {
	switch tag {
	case "seq":
		return "a list"
	case "map":
		return "settings written under it"
	case "null":
		return "nothing at all"
	default:
		return noun(tag)
	}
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
	// Every document in the file is indexed, not just the first: a bundle is
	// read as one file by a person who has to fix it, and a problem in the
	// third document would otherwise be named by line number alone.
	var roots []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			break
		}
		roots = append(roots, &n)
	}
	// One walk over the file for every problem: the editor re-checks the
	// document as a person types, and a file with thousands of problems would
	// otherwise cost thousands of walks.
	idx := indexSettings(roots)

	more := 0
	if len(issues) > plainMaxIssues {
		more = len(issues) - plainMaxIssues
		issues = issues[:plainMaxIssues]
	}
	errs := make([]error, 0, len(issues)+1)
	for _, e := range issues {
		if e == nil {
			continue
		}
		path, msg := plainFallback(e.Message)
		for _, r := range plainRules {
			if m := r.re.FindStringSubmatch(strings.TrimSpace(e.Message)); m != nil {
				at := idx.at(e.Mark.Line, e.Mark.Column, r.names)
				path, msg = r.say(m, at)
				break
			}
		}
		errs = append(errs, &FieldError{Path: path, Msg: msg, Detail: libraryText(e)})
	}
	if more > 0 {
		errs = append(errs, &FieldError{
			Path: "the harness",
			Msg:  "and " + strconv.Itoa(more) + " more problem" + plural(more) + " in this file. Fix these first and the rest will show up.",
		})
	}
	if len(errs) == 0 {
		return err
	}
	return errors.Join(errs...)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func plainFallback(message string) (string, string) {
	return "the harness", "cannot be read here: " + strings.TrimSpace(message)
}

// libraryText keeps what the library said, for anyone reporting a bug.
func libraryText(e *yaml.LoadError) string {
	text := e.Message
	if e.ContextMsg != "" {
		text += " (" + e.ContextMsg + ")"
	}
	if e.Mark.Line > 0 {
		return fmt.Sprintf("yaml: line %d: %s", e.Mark.Line, text)
	}
	return "yaml: " + text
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

// pathOr is path, standing in with a name taken from the message when the file
// could not be read far enough to name the setting.
func (w where) pathOr(name string) string {
	if w.setting != "" || w.section() != "" {
		return w.path()
	}
	if w.mark > 0 {
		return "line " + strconv.Itoa(w.mark)
	}
	return name
}

// index remembers, for every position in a file, the setting written there.
//
// The decoder names a position, and two settings can share one: a block
// mapping's own node starts at its first key, so `credentials:` and the `omlx:`
// under it both begin on the same line and column. Which one the author means
// depends on the problem - a problem about a value belongs to the outer setting
// whose value that node is, a problem about a name belongs to the inner key -
// so both are remembered and the rule picks.
type index struct {
	byValue map[[2]int]where
	byKey   map[[2]int]where
	byLine  map[int]where
}

// maxPlainDepth bounds the walk over a document a caller supplied. The decoder
// has already refused anything deeper than this, so a real harness is never cut
// short; the bound is here for hand-made input.
const maxPlainDepth = 128

func indexSettings(roots []*yaml.Node) *index {
	ix := &index{
		byValue: map[[2]int]where{},
		byKey:   map[[2]int]where{},
		byLine:  map[int]where{},
	}
	// Marks are absolute over the file, so one index serves every document.
	for _, r := range roots {
		if r != nil {
			indexWalk(r, nil, ix, 0)
		}
	}
	return ix
}

func indexWalk(n *yaml.Node, trail []string, ix *index, depth int) {
	if n == nil || depth > maxPlainDepth {
		return
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		indexWalk(n.Content[0], trail, ix, depth+1)
		return
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			here := where{trail: trail, setting: k.Value, mark: k.Line}
			// The first (outermost) setting that starts at a position owns a
			// value; the last (innermost) one owns a name written there.
			if _, seen := ix.byValue[[2]int{k.Line, k.Column}]; !seen {
				ix.byValue[[2]int{k.Line, k.Column}] = here
			}
			ix.byKey[[2]int{k.Line, k.Column}] = here
			if _, seen := ix.byValue[[2]int{v.Line, v.Column}]; !seen {
				ix.byValue[[2]int{v.Line, v.Column}] = here
			}
			if _, seen := ix.byKey[[2]int{v.Line, v.Column}]; !seen {
				ix.byKey[[2]int{v.Line, v.Column}] = here
			}
			if _, seen := ix.byLine[k.Line]; !seen {
				ix.byLine[k.Line] = here
			}
			if _, seen := ix.byLine[v.Line]; !seen {
				ix.byLine[v.Line] = here
			}
			indexWalk(v, append(append([]string{}, trail...), k.Value), ix, depth+1)
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			here := where{trail: trail, mark: item.Line}
			if _, seen := ix.byValue[[2]int{item.Line, item.Column}]; !seen {
				ix.byValue[[2]int{item.Line, item.Column}] = here
			}
			if _, seen := ix.byLine[item.Line]; !seen {
				ix.byLine[item.Line] = here
			}
			indexWalk(item, trail, ix, depth+1)
		}
	}
}

// at returns the setting at a position. A problem that names a setting (an
// unknown or repeated key) wants the innermost key written there; a problem
// about a value wants the outer setting whose value it is. With no position
// match, the line is enough, and with nothing at all the sentence says only
// which file to look in.
func (ix *index) at(line, col int, key bool) where {
	if line <= 0 {
		return where{}
	}
	m := ix.byValue
	if key {
		m = ix.byKey
	}
	if w, ok := m[[2]int{line, col}]; ok {
		return w
	}
	other := ix.byKey
	if key {
		other = ix.byValue
	}
	if w, ok := other[[2]int{line, col}]; ok {
		return w
	}
	if w, ok := ix.byLine[line]; ok {
		w.mark = line
		return w
	}
	return where{mark: line}
}

// quote wraps a person's own words, so they read as a value and not as prose.
func quote(s string) string { return `"` + s + `"` }

// plain makes text safe to put inside a sentence: it has to survive a terminal
// and a JSON response, and the library quotes only the first bytes of a long or
// non-UTF-8 value, which can cut a multi-byte character in half.
func plain(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "?")
}

// oneWord names a value that stands where settings belong.
func oneWord(tag string) string {
	switch tag {
	case "seq":
		return "list"
	case "map":
		return "set of settings"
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
