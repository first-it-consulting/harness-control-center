package runnerd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Settings are the parts of runner.yaml a person may change from the
// Control Center. Everything else in the file (paths, provider, images,
// identities, network) is the installer's.
type Settings struct {
	MaxConcurrent       int                     `json:"maxConcurrent"`
	MaxPluginVMs        int                     `json:"maxPluginVMs"`
	MaxDiskMiB          int                     `json:"maxDiskMiB"`
	RetentionJobs       int                     `json:"retentionJobs"`
	RetentionAge        string                  `json:"retentionAge"`
	ApprovalTimeout     string                  `json:"approvalTimeout"`
	MinScheduleInterval string                  `json:"minScheduleInterval"`
	ContactTimeout      string                  `json:"contactTimeout"`
	Pricing             map[string]budget.Price `json:"pricing"`
	// ToolsDeny is the admin's brake (ADR-0026): these package names are
	// refused for every agent on this runner, whatever a harness asks for.
	// It lives in its own file (Config.ToolsDenyFile), not in runner.yaml,
	// because the runner reads it again for every job.
	ToolsDeny []string `json:"toolsDeny"`
}

// SettingsBounds are the largest values the Control Center may set on
// this host. A value above its bound is accepted only if it is the one
// already configured: the UI never widens a limit past its bound.
type SettingsBounds struct {
	MaxConcurrent int `json:"maxConcurrent"`
	MaxPluginVMs  int `json:"maxPluginVMs"`
	MaxDiskMiB    int `json:"maxDiskMiB"`
	// ContactTimeoutOff: contactTimeout may be set to "off" (schedules
	// never pause for want of a person). Only the file's own bounds
	// allow it.
	ContactTimeoutOff bool `json:"contactTimeoutOff"`
}

// SettingsView is what GET /v1/settings answers.
type SettingsView struct {
	Settings Settings       `json:"settings"`
	Bounds   SettingsBounds `json:"bounds"`
	// Config is the runner's configuration file, for a Control Center on
	// the same computer (the Mac's runner); never shown in the UI.
	Config string `json:"config,omitempty"`
}

// MaxPricedModels bounds the pricing table.
const MaxPricedModels = 64

// MaxDeniedTools bounds the deny list. It is a brake, not a catalogue:
// hundreds of names would only hide the one that matters.
const MaxDeniedTools = 200

// maxPrice bounds a price in USD per million tokens.
const maxPrice = 1e4

// pricedModelRe is the syntax of a model name in the pricing table.
var pricedModelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

// Settings returns c's settings (after LoadConfig's defaults).
func (c *Config) Settings() Settings {
	p := map[string]budget.Price{}
	for k, v := range c.Pricing {
		p[k] = v
	}
	return Settings{
		MaxConcurrent:       c.MaxConcurrent,
		MaxPluginVMs:        c.PluginVMs(),
		MaxDiskMiB:          c.MaxDiskMiB,
		RetentionJobs:       c.Retention.MaxJobs,
		RetentionAge:        c.Retention.MaxAge,
		ApprovalTimeout:     c.ApprovalTimeout,
		MinScheduleInterval: c.MinScheduleInterval,
		ContactTimeout:      c.ContactTimeout,
		Pricing:             p,
		ToolsDeny:           readDenyList(c.ToolsDenyFile),
	}
}

// normalizeDeny checks a deny list and returns it as it is stored: each
// entry a bare package name (a version is cut off, because a brake must not
// be dodged or narrowed by one), deduped and sorted.
func normalizeDeny(names []string) ([]string, error) {
	if len(names) > MaxDeniedTools {
		return nil, fmt.Errorf("at most %d tools can be refused", MaxDeniedTools)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if !spec.ValidPackage(n) {
			return nil, fmt.Errorf("%q is not a tool name", n)
		}
		name, _, _ := strings.Cut(n, "@")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	slices.Sort(out)
	return out, nil
}

// readDenyList returns what the deny file refuses today, so the settings
// card cannot claim a brake is empty while the runner still applies one.
// It therefore reads the file the way the runner does (runner.denyList):
// whitespace-separated entries, each denied by the name before its "@",
// whatever the rest of the entry says. A file that is not there, or cannot
// be read, is an empty list: the brake is empty until an admin fills it in.
//
// An entry the runner would refuse but this page cannot store back
// (normalizeDeny checks the package-name charset) is shown as it is, so
// saving it is refused rather than quietly dropping the brake.
func readDenyList(path string) []string {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path) //nolint:gosec // the configuration names the file
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, f := range strings.Fields(string(b)) {
		name, _, _ := strings.Cut(f, "@")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// writeDenyList writes names to path, atomically: a temporary file in the
// same directory, then a rename, so a reader never sees half a list. The
// file is world-readable and writable by nobody else, which is what
// checkDenyFile accepts.
func writeDenyList(path string, names []string) error {
	if path == "" {
		return errors.New("runnerd: this runner names no tool deny list")
	}
	data := []byte(strings.Join(names, "\n"))
	if len(names) > 0 {
		data = append(data, '\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// HostBounds are the bounds on this host: no more VMs at once than it
// has CPUs.
func HostBounds() SettingsBounds {
	cpus := min(max(runtime.NumCPU(), 1), 64)
	return SettingsBounds{MaxConcurrent: cpus, MaxPluginVMs: cpus, MaxDiskMiB: sandbox.MaxDiskMiB}
}

// FileBounds are the bounds runner.yaml itself allows, for putting back
// settings that were in the file before (an update rewrites it).
func FileBounds() SettingsBounds {
	return SettingsBounds{MaxConcurrent: 64, MaxPluginVMs: 64, MaxDiskMiB: sandbox.MaxDiskMiB, ContactTimeoutOff: true}
}

// Check reports whether s may replace current within b. The full
// configuration is validated again when it is written (ApplySettings).
func (s Settings) Check(current Settings, b SettingsBounds) error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	bounded := func(name string, v, lo, hi, cur int) {
		if v == cur && v >= lo {
			return
		}
		if v < lo || v > hi {
			add("%s must be between %d and %d on this runner", name, lo, hi)
		}
	}
	bounded("maxConcurrent", s.MaxConcurrent, 1, b.MaxConcurrent, current.MaxConcurrent)
	bounded("maxPluginVMs", s.MaxPluginVMs, 0, b.MaxPluginVMs, current.MaxPluginVMs)
	bounded("maxDiskMiB", s.MaxDiskMiB, 1, b.MaxDiskMiB, current.MaxDiskMiB)
	// Never pausing schedules for want of a person is a decision for
	// whoever edits the file as root.
	if s.ContactTimeout == "off" && current.ContactTimeout != "off" && !b.ContactTimeoutOff {
		add("contactTimeout can be turned off only in the runner's configuration file")
	}
	if err := validatePricing(s.Pricing); err != nil {
		errs = append(errs, err)
	}
	if _, err := normalizeDeny(s.ToolsDeny); err != nil {
		add("%s", err)
	}
	return errors.Join(errs...)
}

// validatePricing checks a price table on its own: the count, every model
// name, and every price.
func validatePricing(table map[string]budget.Price) error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(table) > MaxPricedModels {
		add("at most %d models can have a price", MaxPricedModels)
	}
	for model, p := range table {
		if !pricedModelRe.MatchString(model) {
			add("invalid model name %q in pricing", model)
		}
		if !validPrice(p.InputPerMTok) || !validPrice(p.OutputPerMTok) {
			add("pricing for %q must be between 0 and %g USD per million tokens", model, maxPrice)
		}
	}
	return errors.Join(errs...)
}

func validPrice(p float64) bool { return !math.IsNaN(p) && p >= 0 && p <= maxPrice }

// ApplyPricing writes a price table into the runner configuration at path,
// replacing the prices it held and keeping everything else in the file
// (and its comments) (ADR-0030). It restarts nothing: the runner wears a
// new table from its next jobs, and a job already running keeps the price
// it started with, because a job's meter holds its own price.
func ApplyPricing(path string, table map[string]budget.Price) error {
	configFileMu.Lock()
	defer configFileMu.Unlock()
	if err := validatePricing(table); err != nil {
		return err
	}
	f, err := os.Open(path) //nolint:gosec // the operator chooses the config file
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes))
	fi, statErr := f.Stat()
	_ = f.Close() // read-only
	if err != nil {
		return err
	}
	if statErr != nil {
		return statErr
	}
	out, err := withPricing(data, table)
	if err != nil {
		return err
	}
	if _, err := parseConfig(out, path); err != nil {
		return err
	}
	return replaceFile(path, out, fi)
}

// ApplySettings writes s into the runner configuration at path, keeping
// everything else in the file (and its comments), and writes its tool deny
// list to the file that configuration names (toolsDenyFile). It checks s
// against the file's current settings and b, validates the whole result as
// LoadConfig would, and replaces the file atomically with the same mode
// and owner.
//
// The deny list is written after the configuration, so a failure there
// leaves runner.yaml as it was written and says so: the brake is the thing
// that must not change by accident, and it only changes when this returns
// no error.
func ApplySettings(path string, s Settings, b SettingsBounds) error {
	configFileMu.Lock()
	defer configFileMu.Unlock()
	f, err := os.Open(path) //nolint:gosec // the operator chooses the config file
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes))
	fi, statErr := f.Stat()
	_ = f.Close() // read-only
	if err != nil {
		return err
	}
	if statErr != nil {
		return statErr
	}
	cur, err := parseConfig(data, path)
	if err != nil {
		return err
	}
	if err := s.Check(cur.Settings(), b); err != nil {
		return err
	}
	out, err := withSettings(data, s)
	if err != nil {
		return err
	}
	if _, err := parseConfig(out, path); err != nil {
		return err
	}
	if err := replaceFile(path, out, fi); err != nil {
		return err
	}
	deny, err := normalizeDeny(s.ToolsDeny)
	if err != nil {
		return err
	}
	if err := writeDenyList(cur.ToolsDenyFile, deny); err != nil {
		return fmt.Errorf("the settings are saved, but the tool deny list in %s was not written: %w", cur.ToolsDenyFile, err)
	}
	return nil
}

// withSettings returns the YAML document data with s's keys set.
func withSettings(data []byte, s Settings) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("runnerd: the configuration is not a YAML mapping")
	}
	root := doc.Content[0]
	setScalar(root, "maxConcurrent", strconv.Itoa(s.MaxConcurrent), "!!int")
	setScalar(root, "maxPluginVMs", strconv.Itoa(s.MaxPluginVMs), "!!int")
	setScalar(root, "maxDiskMiB", strconv.Itoa(s.MaxDiskMiB), "!!int")
	ret := mappingAt(root, "retention")
	setScalar(ret, "maxJobs", strconv.Itoa(s.RetentionJobs), "!!int")
	setScalar(ret, "maxAge", s.RetentionAge, "!!str")
	setScalar(root, "approvalTimeout", s.ApprovalTimeout, "!!str")
	setScalar(root, "minScheduleInterval", s.MinScheduleInterval, "!!str")
	setScalar(root, "contactTimeout", s.ContactTimeout, "!!str")
	if len(s.Pricing) == 0 {
		deleteKey(root, "pricing")
	} else {
		setNode(root, "pricing", pricingNode(s.Pricing))
	}
	return encodeDoc(&doc)
}

// withPricing returns the YAML document data with table as its prices,
// keeping everything else in the file.
func withPricing(data []byte, table map[string]budget.Price) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("runnerd: the configuration is not a YAML mapping")
	}
	root := doc.Content[0]
	if len(table) == 0 {
		deleteKey(root, "pricing")
	} else {
		setNode(root, "pricing", pricingNode(table))
	}
	return encodeDoc(&doc)
}

// pricingNode is the configuration's pricing mapping: one flow mapping per
// model, sorted so a rewrite is stable.
func pricingNode(table map[string]budget.Price) *yaml.Node {
	pricing := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	models := make([]string, 0, len(table))
	for m := range table {
		models = append(models, m)
	}
	slices.Sort(models)
	for _, m := range models {
		p := table[m]
		price := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		// Untagged: "1" reads as a float too, without "!!float".
		setScalar(price, "input", strconv.FormatFloat(p.InputPerMTok, 'f', -1, 64), "")
		setScalar(price, "output", strconv.FormatFloat(p.OutputPerMTok, 'f', -1, 64), "")
		pricing.Content = append(pricing.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: m}, price)
	}
	return pricing
}

// encodeDoc writes a document back as YAML, refusing a document the
// encoder would mangle: odd keys (a mapping or a comment as a key) can come
// out as a document that no longer parses, and the runner's configuration
// is not a thing to break.
func encodeDoc(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	var check map[string]any
	if err := yaml.Unmarshal(buf.Bytes(), &check); err != nil {
		return nil, errors.New("runnerd: the configuration cannot be rewritten safely; edit the file by hand")
	}
	return buf.Bytes(), nil
}

func setScalar(m *yaml.Node, key, value, tag string) {
	setNode(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
}

// setNode sets key in the mapping m, keeping the old value's comments.
func setNode(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			old := m.Content[i+1]
			v.HeadComment, v.LineComment, v.FootComment = old.HeadComment, old.LineComment, old.FootComment
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

// mappingAt returns the mapping under key in m, creating (or replacing a
// non-mapping value with) an empty one.
func mappingAt(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.MappingNode {
			return m.Content[i+1]
		}
	}
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setNode(m, key, n)
	return n
}

func deleteKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = slices.Delete(m.Content, i, i+2)
			return
		}
	}
}

// replaceFile atomically replaces path with data, keeping old's mode and
// owner.
func replaceFile(path string, data []byte, old os.FileInfo) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(old.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := sameOwner(tmp, old); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// EnableSettings serves GET /v1/settings: cfg's settings (those the
// runner runs with) and this host's bounds, and PUT /v1/pricing: a price
// table the Control Center resolved (ADR-0030), worn by the runner without
// a restart. This server never writes the config file - the privileged
// side does that (a hardened runner keeps /etc read-only for the daemon) -
// so config is only the path the view reports, for the Control Center to
// write where it is its own to write.
//
// The view is built per request, because the tool deny list is read from
// its file again every time: a runner that has not restarted still shows
// the list it would apply. The prices are the live table, not the one cfg
// started with: a pushed table is worn from the next job, and the view
// says so.
func (s *Server) EnableSettings(config string, cfg *Config) {
	s.pricingMu.Lock()
	s.livePricing = maps.Clone(cfg.Pricing)
	if s.livePricing == nil {
		s.livePricing = map[string]budget.Price{}
	}
	s.pricingMu.Unlock()
	s.mux.HandleFunc("GET /v1/settings", func(w http.ResponseWriter, _ *http.Request) {
		v := cfg.Settings()
		s.pricingMu.Lock()
		v.Pricing = maps.Clone(s.livePricing)
		s.pricingMu.Unlock()
		writeJSON(w, http.StatusOK, SettingsView{Settings: v, Bounds: HostBounds(), Config: config})
	})
	s.mux.HandleFunc("PUT /v1/pricing", s.setPricing)
}

// setPricing wears a price table the Control Center pushed: it checks the
// table and hands it to the runner, which wears it from its next jobs.
// Nothing restarts, and a job already running keeps the price it started
// with. The file is not the daemon's to write: a hardened runner (systemd
// ProtectSystem) keeps /etc read-only for it, and the config is root's -
// so the privileged side writes the file (the CLI over ssh, or the Control
// Center for a local runner) and this only swaps the live table.
func (s *Server) setPricing(w http.ResponseWriter, r *http.Request) {
	var table map[string]budget.Price
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&table); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the price table is not a JSON mapping"})
		return
	}
	if err := validatePricing(table); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.pricingMu.Lock()
	s.livePricing = maps.Clone(table)
	if s.livePricing == nil {
		s.livePricing = map[string]budget.Price{}
	}
	s.pricingMu.Unlock()
	s.r.SetPricing(table)
	s.log.Info("prices applied", "models", len(table))
	writeJSON(w, http.StatusOK, map[string]string{"runner": "prices applied"})
}

// ErrNoSettings is returned by a runner older than its settings API.
var ErrNoSettings = errors.New("this runner's version cannot report or change its settings yet: update the runner first")

// Settings returns the runner's settings and bounds (ErrNoSettings from
// a runner without the API).
func (c *Client) Settings(ctx context.Context) (SettingsView, error) {
	var v SettingsView
	err := c.do(ctx, http.MethodGet, routeSettings, "/v1/settings", nil, &v)
	if apiErr := (*APIError)(nil); errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return v, ErrNoSettings
	}
	return v, err
}

// Pricing sends the runner the price table the Control Center resolved
// (ADR-0030): the runner wears it from its next jobs, without a restart.
// The file is not the daemon's to write - the privileged side (the CLI
// over ssh, or the Control Center for a local runner) writes it, so a
// hardened runner keeps its root-owned config. ErrNoSettings from a
// runner older than the pricing API.
func (c *Client) Pricing(ctx context.Context, table map[string]budget.Price) error {
	body, err := json.Marshal(table)
	if err != nil {
		return err
	}
	err = c.do(ctx, http.MethodPut, routePricing, "/v1/pricing", bytes.NewReader(body), nil)
	if apiErr := (*APIError)(nil); errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return ErrNoSettings
	}
	return err
}
