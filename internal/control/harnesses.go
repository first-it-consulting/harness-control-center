package control

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The harness catalogue: harnesses.yaml, next to models.yaml, holds a
// per-harness thinking-budget default. A "harness" here is the agent
// program a run boots - the runtime, claude-code today - not a saved agent
// (those live in the library, /api/harnesses). The Control Center resolves
// a harness's default into its spec.model.thinkingTokens before it checks,
// explains and submits, so the runner and hcc explain see the effective
// budget. An agent's own thinkingTokens always wins, and the library file
// on disk is never rewritten by resolution.

// defaultHarnessThinkingTokens is the budget a claude-code agent thinks
// with when the catalogue does not say: enough to reason, low enough to
// bound an overnight run.
const defaultHarnessThinkingTokens = 8000

// anthropicAPIHost is Anthropic's own API. The catalogue's thinking default
// is for models outside it: the guest's hcc_thinking_env
// (deploy/images/common.sh) turns on the capability that makes Claude Code
// send a budget only outside Anthropic's API, so at it - or with no endpoint,
// the runtime's own Anthropic default - a budget would only cap adaptive
// thinking, which nobody chose. The guest matches on the same normalised host.
const anthropicAPIHost = "api.anthropic.com"

// knownHarnesses are the agent programs a catalogue entry may name. Only
// claude-code can run today; a name outside this is a mistake, not a
// placeholder for a harness that does not exist yet.
var knownHarnesses = []string{spec.RuntimeClaudeCode}

// HarnessDefaults is one harness's defaults in harnesses.yaml.
type HarnessDefaults struct {
	Name string `yaml:"name" json:"name"`
	// ThinkingTokens is the budget a harness's agents think with by
	// default. Nil or 0 means no cap: the agent, and so the runtime,
	// decides how much to think.
	ThinkingTokens *int `yaml:"thinkingTokens,omitempty" json:"thinkingTokens,omitempty"`
	// MaxOutputTokens is the cap one answer may reach by default. Nil or 0
	// means the model decides. It is not tied to the thinking budget: a
	// harness may cap answers without capping thinking.
	MaxOutputTokens *int `yaml:"maxOutputTokens,omitempty" json:"maxOutputTokens,omitempty"`
	// MaxTurns is how many agent turns a harness's jobs may take by
	// default. Nil or 0 means no limit. It caps the agent, not the model,
	// so it reaches a harness with no model too.
	MaxTurns *int `yaml:"maxTurns,omitempty" json:"maxTurns,omitempty"`
	// Effort is how hard a harness's models work by default, one of
	// spec.EffortLevels. Empty means the runtime decides. It is the
	// model's, so it reaches a harness with no model nowhere.
	Effort string `yaml:"effort,omitempty" json:"effort,omitempty"`
	// Base is the base a harness's agents run on by default, one of
	// spec.Bases (ADR-0035). Empty means the one every runner has. An agent
	// that names a base keeps it, the default one too.
	Base string `yaml:"base,omitempty" json:"base,omitempty"`
}

// HarnessCatalog is harnesses.yaml: the per-harness defaults.
type HarnessCatalog struct {
	Harnesses []HarnessDefaults `yaml:"harnesses" json:"harnesses"`
}

// Defaults returns the catalogue entry for a harness.
func (c HarnessCatalog) Defaults(name string) (HarnessDefaults, bool) {
	i := slices.IndexFunc(c.Harnesses, func(d HarnessDefaults) bool { return d.Name == name })
	if i < 0 {
		return HarnessDefaults{}, false
	}
	return c.Harnesses[i], true
}

// Validate checks every entry: it names a harness hcc can run, once each,
// with a budget the spec would accept (0, or no cap).
func (c HarnessCatalog) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	seen := map[string]bool{}
	for _, d := range c.Harnesses {
		what := "harness " + d.Name
		switch {
		case !slices.Contains(knownHarnesses, d.Name):
			add("%s: %q is not a harness hcc can run", what, safetext.Line(d.Name))
		case seen[d.Name]:
			add("%s: there is another entry with that name", what)
		}
		seen[d.Name] = true
		if n := d.ThinkingTokens; n != nil && *n != 0 && (*n < spec.MinThinkingTokens || *n > spec.MaxThinkingTokens) {
			add("%s: thinkingTokens must be 0 (no cap) or between %d and %d", what, spec.MinThinkingTokens, spec.MaxThinkingTokens)
		}
		if n := d.MaxOutputTokens; n != nil && *n != 0 && (*n < spec.MinOutputTokens || *n > spec.MaxOutputTokens) {
			add("%s: maxOutputTokens must be 0 (the model decides) or between %d and %d", what, spec.MinOutputTokens, spec.MaxOutputTokens)
		}
		if n := d.MaxTurns; n != nil && *n != 0 && (*n < 1 || *n > spec.MaxTurns) {
			add("%s: maxTurns must be 0 (no limit) or between 1 and %d", what, spec.MaxTurns)
		}
		if e := d.Effort; e != "" && !slices.Contains(spec.EffortLevels, e) {
			add("%s: effort must be one of %s", what, strings.Join(spec.EffortLevels, ", "))
		}
		if d.Base != "" && !slices.Contains(spec.Bases, d.Base) {
			add("%s: base must be one of %s", what, strings.Join(spec.Bases, ", "))
		}
	}
	return errors.Join(errs...)
}

func (s *Server) harnessesPath() string {
	return filepath.Join(filepath.Dir(s.cfgPath), "harnesses.yaml")
}

// defaultHarnessCatalog is the catalogue used when the file is missing: a
// claude-code agent thinks up to the default budget.
func defaultHarnessCatalog() HarnessCatalog {
	n := defaultHarnessThinkingTokens
	return HarnessCatalog{Harnesses: []HarnessDefaults{{Name: spec.RuntimeClaudeCode, ThinkingTokens: &n}}}
}

// parseHarnessCatalog reads harnesses.yaml's bytes strictly: an unknown
// field is an error. A missing or empty file is an empty catalogue.
func parseHarnessCatalog(data []byte, path string) (HarnessCatalog, error) {
	var file HarnessCatalog
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
			return HarnessCatalog{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	return file, nil
}

// loadHarnessCatalog reads harnesses.yaml. A missing file is the built-in
// default. A malformed one is an error: the run path falls back to the
// default and warns, so a bad file never stops a run, and the Harnesses
// page shows the error.
func (s *Server) loadHarnessCatalog() (HarnessCatalog, error) {
	data, err := os.ReadFile(s.harnessesPath())
	if errors.Is(err, os.ErrNotExist) {
		return defaultHarnessCatalog(), nil
	}
	if err != nil {
		return HarnessCatalog{}, err
	}
	file, err := parseHarnessCatalog(data, s.harnessesPath())
	if err != nil {
		return HarnessCatalog{}, err
	}
	if err := file.Validate(); err != nil {
		return HarnessCatalog{}, fmt.Errorf("%s: %w", s.harnessesPath(), err)
	}
	return file, nil
}

// readHarnessFile is the catalogue as it stands on disk, for a save to
// merge into: empty when the file is missing or malformed, so a save
// replaces a broken file rather than failing on it. It never substitutes
// the built-in default - writing that into the file would make an implicit
// default explicit the person never chose.
func (s *Server) readHarnessFile() HarnessCatalog {
	data, err := os.ReadFile(s.harnessesPath())
	if err != nil {
		return HarnessCatalog{}
	}
	file, err := parseHarnessCatalog(data, s.harnessesPath())
	if err != nil {
		return HarnessCatalog{}
	}
	return file
}

// resolveHarnessDefaults applies the catalogue's defaults - the turn limit,
// the thinking budget, the output cap and the effort level - to a harness
// that asked for none of them, and reports whether it set one. A harness
// with no model keeps its turn limit and takes nothing else, an agent that
// set its own value keeps it, a harness the catalogue does not name is left
// alone, and a default the spec would reject - out of bounds, reaching
// maxOutputTokens, or a level outside spec.EffortLevels - is not applied.
func resolveHarnessDefaults(h *spec.Harness, cat HarnessCatalog) bool {
	d, ok := cat.Defaults(h.Spec.Runtime)
	if !ok {
		return false
	}
	set := false
	// The turn limit caps the agent, not the model, so it reaches a harness
	// with no model too - unlike the two below, which are the model's.
	if h.Spec.Budget.MaxTurns == 0 {
		if n := capFrom(d.MaxTurns, 1, spec.MaxTurns); n > 0 {
			h.Spec.Budget.MaxTurns = n
			set = true
		}
	}
	if b := defaultBase(h.Spec.Sandbox.Image, h.Spec.Sandbox.Base, h.Spec.Runtime, d); b != "" {
		h.Spec.Sandbox.Base = b
		set = true
	}
	m := h.Spec.Model
	if m == nil {
		return set
	}
	if m.ThinkingTokens == 0 {
		// The default is for models outside Anthropic's API. At it - or with no
		// endpoint, which is the runtime's own Anthropic default - Claude Code
		// thinks adaptively on its own and a fixed cap would change that for an
		// agent nobody configured it for. An agent's own value still applies
		// there. EndpointHostPort normalises the host as the guest does.
		if _, host, _ := m.EndpointHostPort(); host != "" && host != anthropicAPIHost {
			if n := capFrom(d.ThinkingTokens, spec.MinThinkingTokens, spec.MaxThinkingTokens); n > 0 && (m.MaxOutputTokens == 0 || n < m.MaxOutputTokens) {
				m.ThinkingTokens = n
				set = true
			}
		}
	}
	// The output cap is not tied to the endpoint or to the thinking budget:
	// it bounds one answer wherever the model runs.
	if m.MaxOutputTokens == 0 {
		if n := capFrom(d.MaxOutputTokens, spec.MinOutputTokens, spec.MaxOutputTokens); n > 0 {
			m.MaxOutputTokens = n
			set = true
		}
	}
	// Effort says how the model works, so like the output cap it is not
	// tied to the endpoint. A default the spec would refuse is left alone,
	// as capFrom leaves such a budget.
	if m.Effort == "" && slices.Contains(spec.EffortLevels, d.Effort) {
		m.Effort = d.Effort
		set = true
	}
	return set
}

// defaultBase is the base the catalogue gives an agent that names none, or ""
// when it gives nothing: the default is the one every runner has, the agent
// chose for itself (the default one is a choice too), or it runs in an image
// that is not the harness's own.
func defaultBase(image, base, runtime string, d HarnessDefaults) string {
	if base != "" || image != runtime || d.Base == spec.BaseAlpine || !slices.Contains(spec.Bases, d.Base) {
		return ""
	}
	return d.Base
}

// agentEntries lists the library with the image each agent boots: the catalogue's
// base is not in an agent's file, and a page that reads the version off the
// image would name the wrong one.
func (s *Server) agentEntries() ([]Entry, error) {
	list, err := s.lib.List()
	if err != nil {
		return nil, err
	}
	s.harnessMu.Lock()
	cat, err := s.loadHarnessCatalog()
	s.harnessMu.Unlock()
	if err != nil {
		return list, nil // a run falls back to the built-in defaults, which name no base
	}
	for i, e := range list {
		if d, ok := cat.Defaults(e.Runtime); ok {
			if b := defaultBase(e.Image, e.base, e.Runtime, d); b != "" {
				list[i].Image = spec.ImageFor(e.Image, b)
			}
		}
	}
	return list, nil
}

// capFrom is one catalogue lever as a cap to apply: 0 (no cap), a negative
// and every value the spec would refuse are left alone, as an agent's own
// value is.
func capFrom(n *int, lo, hi int) int {
	if n == nil || *n <= 0 || *n < lo || *n > hi {
		return 0
	}
	return *n
}

// applyHarnessDefaults resolves the catalogue's thinking budget into a
// harness document and returns the document to check, explain and submit.
// A document that does not parse is returned as it is (the check reports
// the parse error); a catalogue that does not load falls back to the
// built-in default with a warning, so a bad file never stops a run. The
// library file on disk is never touched.
func (s *Server) applyHarnessDefaults(doc []byte) []byte {
	h, err := spec.Parse(doc)
	if err != nil {
		return doc
	}
	cat, err := s.loadHarnessCatalog()
	if err != nil {
		s.log.Warn("the harness catalogue is unreadable; using the built-in thinking budget", "error", safetext.Line(err.Error()))
		cat = defaultHarnessCatalog()
	}
	if !resolveHarnessDefaults(h, cat) {
		return doc
	}
	out, err := yaml.Marshal(h)
	if err != nil {
		s.log.Warn("the resolved harness could not be written; running it as it is", "error", safetext.Line(err.Error()))
		return doc
	}
	return out
}

// pinLocalDoc unwinds a target that pins a local runner ("local:<name>")
// to the plain "local" in the document the runner receives: the runner
// keeps one comparison against its own target, and the name was already
// settled where the runner is known. It answers false, and the document
// as it is, when the target pins nothing or the document will not write.
// The harness it is given is not changed: the caller still reads the pin
// from it (the member checks, the explanation), so the unwinding happens on
// a copy.
func (s *Server) pinLocalDoc(h *spec.Harness) ([]byte, bool) {
	if _, ok := strings.CutPrefix(h.Spec.Target, "local:"); !ok {
		return nil, false
	}
	c := *h
	c.Spec.Target = "local"
	out, err := yaml.Marshal(&c)
	if err != nil {
		s.log.Warn("the pinned agent could not be written; running it as it is", "error", safetext.Line(err.Error()))
		return nil, false
	}
	return out, true
}

// superviseeDocs appends each member's document to the bundle the runner
// receives, with the harness catalogue's thinking budget resolved into it, so
// a member runs under a supervisor exactly as it would alone - the same agent
// must not get a cap alone and no cap under a supervisor.
func (s *Server) superviseeDocs(doc string, agents []supervisee) string {
	for _, a := range agents {
		doc += "\n---\n" + s.memberDoc(a.doc)
	}
	return doc
}

// memberDoc answers one member's document for the bundle with its local
// pin unwound: a member pinned to the runner its supervisor runs on
// carries the plain "local", as an unpinned member already does. A member
// pinned elsewhere never reaches here - checkMemberPins refused it.
func (s *Server) memberDoc(doc string) string {
	out := s.applyHarnessDefaults([]byte(doc))
	h, err := spec.Parse(out)
	if err != nil {
		return string(out)
	}
	if _, pinned := strings.CutPrefix(h.Spec.Target, "local:"); !pinned {
		return string(out)
	}
	h.Spec.Target = "local"
	b, err := yaml.Marshal(h)
	if err != nil {
		return string(out)
	}
	return string(b)
}

// harnessCatalogView is one harness as the Harnesses page shows it.
type harnessCatalogView struct {
	Name            string               `json:"name"`
	DisplayName     string               `json:"displayName"`
	ThinkingTokens  int                  `json:"thinkingTokens"`
	MaxOutputTokens int                  `json:"maxOutputTokens"`
	MaxTurns        int                  `json:"maxTurns"`
	Effort          string               `json:"effort"`
	Base            string               `json:"base"`
	AgentList       []harnessAgentView   `json:"agents"`
	Versions        []harnessVersionView `json:"versions"`
}

// harnessAgentView is one agent a harness governs, as the Used by tab
// lists it: its name, where it runs and the thinking budget it overrides
// the harness with (0: it takes the harness's).
type harnessAgentView struct {
	Name           string `json:"name"`
	Target         string `json:"target"`
	ThinkingTokens int    `json:"thinkingTokens"`
}

// harnessVersionView is one runner's copy of a harness's image.
type harnessVersionView struct {
	Runner  string `json:"runner"`
	Image   string `json:"image"`
	Version string `json:"version"`
	// Manifest is false when the runner read no manifest for this image:
	// it was built before versions were recorded, so the page says
	// "unknown" and offers an update instead of guessing a version.
	Manifest bool `json:"manifest"`
	// Prev is the version the runner's previous image of this image
	// carries, when it keeps one: the menu offers a roll back to it.
	Prev string `json:"prev,omitempty"`
}

// harnessCatalogGet answers GET /api/harness-catalog: the harnesses the
// catalogue knows, each with its budget, how many saved agents use it and
// the versions the runners carry.
func (s *Server) harnessCatalogGet(w http.ResponseWriter, r *http.Request) {
	s.harnessMu.Lock()
	cat, err := s.loadHarnessCatalog()
	s.harnessMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"harnesses": s.harnessCatalogViews(r.Context(), cat)})
}

// harnessCatalogPut answers PUT /api/harness-catalog/{name}: it sets one
// harness's thinking budget, keeping the others. A budget of 0 means no
// cap. The file is written atomically, as models.yaml is.
func (s *Server) harnessCatalogPut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body HarnessDefaults
	if !readJSON(w, r, &body) {
		return
	}
	body.Name = name
	s.harnessMu.Lock()
	cat := s.readHarnessFile()
	out := make([]HarnessDefaults, 0, len(cat.Harnesses)+1)
	replaced := false
	for _, d := range cat.Harnesses {
		if d.Name == name {
			out = append(out, body)
			replaced = true
			continue
		}
		out = append(out, d)
	}
	if !replaced {
		out = append(out, body)
	}
	cat.Harnesses = out
	if err := cat.Validate(); err != nil {
		s.harnessMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the harness budget is not valid", "errors": splitLines(err)})
		return
	}
	data, err := yaml.Marshal(&cat)
	if err != nil {
		s.harnessMu.Unlock()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	err = writeFileAtomic(s.harnessesPath(), data)
	s.harnessMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("harness budget saved", "harness", name)
	writeJSON(w, http.StatusOK, map[string]any{"harnesses": s.harnessCatalogViews(r.Context(), cat)})
}

func (s *Server) harnessCatalogViews(ctx context.Context, cat HarnessCatalog) []harnessCatalogView {
	agents := s.harnessAgentsByRuntime()
	versions := s.harnessVersions(ctx)
	out := make([]harnessCatalogView, len(cat.Harnesses))
	for i, d := range cat.Harnesses {
		tokens := 0
		if d.ThinkingTokens != nil {
			tokens = *d.ThinkingTokens
		}
		outCap := 0
		if d.MaxOutputTokens != nil {
			outCap = *d.MaxOutputTokens
		}
		vs := versions[d.Name]
		if vs == nil {
			vs = []harnessVersionView{}
		}
		alist := agents[d.Name]
		if alist == nil {
			alist = []harnessAgentView{}
		}
		turns := 0
		if d.MaxTurns != nil {
			turns = *d.MaxTurns
		}
		out[i] = harnessCatalogView{
			Name:            d.Name,
			DisplayName:     policy.HarnessDisplayName(d.Name),
			ThinkingTokens:  tokens,
			MaxOutputTokens: outCap,
			MaxTurns:        turns,
			Effort:          d.Effort,
			Base:            d.Base,
			AgentList:       alist,
			Versions:        vs,
		}
	}
	return out
}

// harnessAgentsByRuntime names the saved agents by their runtime, so the
// page can say how many agents a harness's defaults govern and who they are.
func (s *Server) harnessAgentsByRuntime() map[string][]harnessAgentView {
	names := map[string][]harnessAgentView{}
	if s.lib == nil {
		return names
	}
	entries, err := s.lib.List()
	if err != nil {
		return names
	}
	for _, e := range entries {
		if e.Error != "" {
			continue
		}
		h, err := s.libraryParse(e.Name)
		if err != nil {
			continue
		}
		row := harnessAgentView{Name: e.Name, Target: h.Spec.Target}
		if h.Spec.Model != nil {
			row.ThinkingTokens = h.Spec.Model.ThinkingTokens
		}
		names[h.Spec.Runtime] = append(names[h.Spec.Runtime], row)
	}
	return names
}

// harnessVersions asks each runner which harness images it carries, keyed
// by harness name. A runner that is down contributes nothing; the versions
// are a hint beside the budget, never a gate.
func (s *Server) harnessVersions(ctx context.Context) map[string][]harnessVersionView {
	out := map[string][]harnessVersionView{}
	var mu sync.Mutex
	s.eachRunner(ctx, func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		st, err := c.Info(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		for image, entries := range st.Harnesses {
			for _, e := range entries {
				out[e.Name] = append(out[e.Name], harnessVersionView{Runner: ref.Name, Image: image, Version: e.Version, Manifest: e.Manifest, Prev: st.HarnessPrev[image]})
			}
		}
		return nil
	})
	// The runners answer in any order; the rows keep the configured one, so
	// a page that asks again does not shuffle them.
	order := map[string]int{}
	for i, ref := range s.config().Runners {
		order[ref.Name] = i
	}
	for _, vs := range out {
		slices.SortStableFunc(vs, func(a, b harnessVersionView) int {
			return cmp.Or(order[a.Runner]-order[b.Runner], strings.Compare(a.Image, b.Image))
		})
	}
	return out
}
