package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Model providers: the services harnesses reach models at (Anthropic's
// API, Ollama, oMLX, LiteLLM …). A harness picks a provider and one of its
// models, and gets a copy (its spec.model), so it runs the same on every
// runner. The Control Center asks a provider for its models with the
// provider's credential from the store, and only if that credential may
// go to the provider's host. Claude Code speaks Anthropic's Messages API,
// so a provider must offer it.

// Provider types: what kind of server it is (for its model list and the
// defaults the UI offers).
var providerTypes = []string{"anthropic", "ollama", "omlx", "litellm", "lmstudio", "openrouter", "other"}

// Bounds.
const (
	MaxProviders      = 32
	maxProviderModels = 500
	maxModelsBody     = 4 << 20
	providerTimeout   = 15 * time.Second
)

// Provider is one model service.
type Provider struct {
	Name string `yaml:"name" json:"name"`
	Type string `yaml:"type" json:"type"`
	URL  string `yaml:"url" json:"url"`
	// Credential names a credential of the Control Center's store.
	Credential string `yaml:"credential,omitempty" json:"credential,omitempty"`
	// Local: it is in the person's own network (a harness using it then
	// needs network.allowPrivateNetworks). Internal names (*.lan …) are
	// local anyway; this covers a home server with a public-looking name.
	Local bool `yaml:"local,omitempty" json:"local,omitempty"`
	// Disabled: kept, but not offered to harnesses.
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`
	// HiddenModels are models the person does not want in the pickers
	// (an image model on a chat connection …). They vanish from the
	// model list the API returns; a harness that already uses one keeps
	// working and is still shown by name.
	HiddenModels []string `yaml:"hiddenModels,omitempty" json:"hiddenModels,omitempty"`
	// Prices are the person's own prices per model, in USD per million
	// tokens (ADR-0030): what the Models page's price cell wears until a
	// provider reports one or the connection is marked free.
	Prices map[string]budget.Price `yaml:"prices,omitempty" json:"prices,omitempty"`
	// Free marks a connection that runs on the person's own hardware:
	// its models cost nothing, and the runner meters them as a known
	// price of zero rather than as no price at all.
	Free bool `yaml:"free,omitempty" json:"free,omitempty"`
}

// Private reports whether the provider is in the person's own network.
func (p Provider) Private() bool {
	if p.Local {
		return true
	}
	u, err := url.Parse(p.URL)
	return err == nil && spec.IsPrivateName(spec.NormalizeHost(u.Hostname()))
}

// Catalog is models.yaml: the providers.
type Catalog struct {
	Providers []Provider `yaml:"providers" json:"providers"`
}

// Provider returns the provider called name.
func (c *Catalog) Provider(name string) (Provider, bool) {
	i := slices.IndexFunc(c.Providers, func(p Provider) bool { return p.Name == name })
	if i < 0 {
		return Provider{}, false
	}
	return c.Providers[i], true
}

// Validate checks every provider as a harness's spec.model would be.
func (c *Catalog) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(c.Providers) > MaxProviders {
		add("at most %d providers", MaxProviders)
	}
	seen := map[string]bool{}
	for _, p := range c.Providers {
		what := "provider " + p.Name
		switch {
		case !nameRe.MatchString(p.Name):
			add("provider name %q must be 1-63 lowercase letters, digits or '-'", p.Name)
		case seen[p.Name]:
			add("%s: there is another provider with that name", what)
		}
		seen[p.Name] = true
		if !slices.Contains(providerTypes, p.Type) {
			add("%s: unknown type %q", what, p.Type)
		}
		m := spec.Model{Name: "model", Endpoint: p.URL, Credential: p.Credential}
		if err := spec.ValidateModel(&m, p.Private()); err != nil {
			add("%s: %s", what, fieldErrors(err))
		}
		for _, m := range p.HiddenModels {
			if !modelIDSane(m) {
				add("%s: hidden model %q is not a model name", what, safetext.Line(m))
			}
		}
		for _, m := range slices.Sorted(maps.Keys(p.Prices)) {
			if !modelIDSane(m) {
				add("%s: priced model %q is not a model name", what, safetext.Line(m))
			}
			if pr := p.Prices[m]; !sanePrice(pr.InputPerMTok) || !sanePrice(pr.OutputPerMTok) {
				add("%s: the price of %q must be between 0 and %g USD per million tokens", what, safetext.Line(m), maxModelPrice)
			}
		}
	}
	return errors.Join(errs...)
}

// fieldErrors is err's messages without the "spec.model." prefix.
func fieldErrors(err error) string {
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		return strings.TrimPrefix(err.Error(), "spec.model.")
	}
	parts := make([]string, 0, len(joined.Unwrap()))
	for _, e := range joined.Unwrap() {
		parts = append(parts, strings.TrimPrefix(e.Error(), "spec.model."))
	}
	return strings.Join(parts, "; ")
}

func (s *Server) modelsPath() string { return filepath.Join(filepath.Dir(s.cfgPath), "models.yaml") }

// LoadCatalog reads a catalog file; a missing one is empty. A catalog of
// the first format (endpoints and models) becomes providers.
func LoadCatalog(path string) (*Catalog, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the user's own file
	if errors.Is(err, os.ErrNotExist) {
		return &Catalog{}, nil
	}
	if err != nil {
		return nil, err
	}
	var file struct {
		Providers []Provider `yaml:"providers"`
		Endpoints []struct {
			Name, Kind, URL, Credential string
		} `yaml:"endpoints"`
		Models []yaml.Node `yaml:"models"`
	}
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	c := Catalog{Providers: file.Providers}
	for _, e := range file.Endpoints {
		t := "other"
		if e.Kind == "anthropic" {
			t = "anthropic"
		}
		c.Providers = append(c.Providers, Provider{Name: e.Name, Type: t, URL: e.URL, Credential: e.Credential})
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// ProviderView is a provider as the UI shows it.
type ProviderView struct {
	Provider
	Private bool `json:"private"`
	// UsedBy are the saved harnesses whose model is at this provider.
	UsedBy []string `json:"usedBy"`
}

func (s *Server) providersGet(w http.ResponseWriter, _ *http.Request) {
	s.modelsMu.Lock()
	c, err := LoadCatalog(s.modelsPath())
	s.modelsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.providerViews(c)})
}

func (s *Server) providersPut(w http.ResponseWriter, r *http.Request) {
	var c Catalog
	if !readJSON(w, r, &c) {
		return
	}
	if err := c.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the providers are not valid", "errors": splitLines(err)})
		return
	}
	data, err := yaml.Marshal(&c)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.modelsMu.Lock()
	before, _ := LoadCatalog(s.modelsPath()) // unreadable: every switched-off one counts as new
	err = writeFileAtomic(s.modelsPath(), data)
	s.modelsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordSettings("providers")
	s.log.Info("model providers saved", "providers", len(c.Providers))
	off, on := switchedConnections(before, &c)
	sched := s.syncSchedules(r.Context(), off, on)
	// A saved price or a switched-free connection is a price change: the
	// runners get the resolved table in the background (ADR-0030). The
	// save answers before they do.
	s.pushPricesLater()
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.providerViews(&c), "schedules": sched})
}

// sameEndpoint reports whether a harness's model endpoint is a
// connection's address: the trimmed URL, like providerViews maps
// "used by" - a trailing slash is the same server.
func sameEndpoint(modelEndpoint, providerURL string) bool {
	return strings.TrimSuffix(modelEndpoint, "/") == strings.TrimSuffix(providerURL, "/")
}

// offConnection returns the switched-off connection a harness's model
// sits at, false when it sits at none: a harness stores its own copy of
// the model (endpoint and credential), so a connection is recognised by
// its address and its credential - exactly as the connection row's
// "used by" does, and one step further: two connections at one address
// with different keys must not blame each other. A model with no
// credential matches a credential-less connection at its address. The
// catalog not being readable is not a refusal: false lets the run go on
// to the failure it would have had before the switch existed.
func (s *Server) offConnection(m *spec.Model) (string, bool) {
	if m == nil {
		return "", false
	}
	scheme, host, port := m.EndpointHostPort()
	credName := ""
	if m.Credential != "" {
		e, _, held, err := s.storedCredential(m.Credential)
		if err != nil || !held {
			return "", false
		}
		if e.Scheme != scheme || e.Port != port || !slices.Contains(e.Hosts, host) {
			return "", false // not this connection's credential
		}
		credName = m.Credential
	}
	s.modelsMu.Lock()
	c, err := LoadCatalog(s.modelsPath())
	s.modelsMu.Unlock()
	if err != nil {
		return "", false
	}
	for _, p := range c.Providers {
		if !p.Disabled || !sameEndpoint(m.Endpoint, p.URL) {
			continue
		}
		if p.Credential != credName {
			continue
		}
		return p.Name, true
	}
	return "", false
}

// offConnectionWhy is the sentence every start path gives: the same
// words for a run, a schedule being added and a supervisor's member, so
// one sentence teaches one fix. It is a person's sentence, not an error
// string, so it starts with the agent's name and ends with a full stop.
func offConnectionWhy(agent, conn string) string {
	return fmt.Sprintf("%s uses the connection %s, which is switched off. Switch it on in Models > Connections, or edit the agent to use another connection.", agent, conn)
}

// offConnectionErr wraps that sentence as the refusal's error.
func offConnectionErr(agent, conn string) error {
	return errors.New(offConnectionWhy(agent, conn))
}

func (s *Server) providerViews(c *Catalog) []ProviderView {
	out := make([]ProviderView, len(c.Providers))
	for i, p := range c.Providers {
		out[i] = ProviderView{Provider: p, Private: p.Private(), UsedBy: []string{}}
	}
	entries, err := s.lib.List()
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.Error != "" {
			continue
		}
		h, err := s.libraryParse(e.Name)
		if err != nil || h.Spec.Model == nil {
			continue
		}
		for i := range out {
			if sameEndpoint(h.Spec.Model.Endpoint, out[i].URL) {
				out[i].UsedBy = append(out[i].UsedBy, e.Name)
			}
		}
	}
	return out
}

// ProviderModel is a model a provider offers.
type ProviderModel struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	// Kind is the server's own word for what the model is, from the list
	// entry's "capabilities" array (mlx-serve answers ["chat","tool_use"],
	// ["image"], ["transcription"] …), made safe. Empty when the server
	// does not say, or says the model is a chat model. It is a hint the
	// UI shows beside the name; it never hides or switches anything.
	Kind string `json:"kind,omitempty"`
	// Price is what the provider itself reports the model costs per
	// million tokens (ADR-0030), nil when it reports none. PriceSource
	// names the report (litellm, openrouter). A reported price is a hint
	// beside the name like Kind: it never hides or switches anything.
	Price       *budget.Price `json:"price,omitempty"`
	PriceSource string        `json:"priceSource,omitempty"`
}

// providerModels asks a provider which models it has. Every model it
// lists with a sane id is answer - nothing is filtered: the person
// decides which ones the pickers offer, with the switch in the Models
// list. The answer is modeled by ?view=: the default ("pickers") is
// what a harness can pick - everything the server listed minus the
// connection's hide list; "manage" is the Models list's own view -
// everything the server listed, so the page can wear a switch for all
// of them and show the hide list's leftovers ("no longer offered").
func (s *Server) providerModels(w http.ResponseWriter, r *http.Request) {
	s.modelsMu.Lock()
	c, err := LoadCatalog(s.modelsPath())
	s.modelsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	p, ok := c.Provider(r.PathValue("name"))
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no provider called "+r.PathValue("name")))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerTimeout)
	defer cancel()
	header, value, err := s.providerAuth(p)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("asking %s for its models: %s", p.Name, safetext.Line(err.Error())))
		return
	}
	models, reported, err := s.fetchModelsWith(ctx, p, header, value)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("asking %s for its models: %s", p.Name, safetext.Line(err.Error())))
		return
	}
	// The listing is also where the reported prices are learned: the
	// next push of the resolved table wears them (ADR-0030).
	s.rememberPrices(p.Name, models, reported)
	if r.URL.Query().Get("view") == "manage" {
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}
	shown := slices.DeleteFunc(models, func(m ProviderModel) bool {
		return slices.Contains(p.HiddenModels, m.ID)
	})
	writeJSON(w, http.StatusOK, map[string]any{"models": shown})
}

// modelIDSane reports whether an answer's model name is one a harness
// could use (a provider answer is not trusted to be well-formed).
func modelIDSane(id string) bool {
	return spec.ValidateModel(&spec.Model{Name: id, Endpoint: "https://a.example"}, false) == nil
}

// fetchModelsWith lists a provider's models, sending header: value (if
// any): GET <url>/v1/models (Anthropic's and OpenAI-style APIs), or
// Ollama's /api/tags. With the list it asks the prices a provider reports
// (ADR-0030): OpenRouter's list wears them already, LiteLLM's answers a
// /model/info beside it - one call per listing, best effort: an answer
// that is missing, refused or malformed leaves the listing alone with no
// price, never a failed listing. The second answer is the reported prices
// by model name, nil when the provider reports none.
func (s *Server) fetchModelsWith(ctx context.Context, p Provider, header, value string) ([]ProviderModel, map[string]budget.Price, error) {
	base := strings.TrimSuffix(p.URL, "/")
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if header != "" {
			req.Header.Set(header, value)
		}
		if p.Type == "anthropic" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		return s.providerClient.Do(req)
	}
	resp, err := get("/v1/models")
	if err == nil && resp.StatusCode == http.StatusNotFound && p.Type == "ollama" {
		_ = resp.Body.Close()
		resp, err = get("/api/tags")
	}
	if err != nil {
		return nil, nil, whyUnreachable(p.URL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxModelsBody {
		return nil, nil, errors.New("its answer is too large")
	}
	switch {
	case (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && header == "":
		return nil, nil, fmt.Errorf("it wants a credential (%s): add its key on the Secrets & variables page and choose it for this provider", resp.Status)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, nil, fmt.Errorf("it refused the credential (%s)", resp.Status)
	case resp.StatusCode != http.StatusOK:
		return nil, nil, fmt.Errorf("it answered %s", resp.Status)
	}
	var list struct {
		Data []struct {
			ID           string   `json:"id"`
			DisplayName  string   `json:"display_name"`
			Capabilities []string `json:"capabilities"`
			Pricing      struct {
				Prompt     *string `json:"prompt"`
				Completion *string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, nil, errors.New("its answer is not a model list")
	}
	var out []ProviderModel
	for _, d := range list.Data {
		out = append(out, ProviderModel{ID: d.ID, Label: d.DisplayName, Kind: kindHint(d.Capabilities)})
	}
	for _, m := range list.Models {
		out = append(out, ProviderModel{ID: m.Name})
	}
	// Only what a harness could use, once each.
	out = slices.DeleteFunc(out, func(m ProviderModel) bool { return !modelIDSane(m.ID) })
	slices.SortFunc(out, func(a, b ProviderModel) int { return strings.Compare(a.ID, b.ID) })
	out = slices.CompactFunc(out, func(a, b ProviderModel) bool { return a.ID == b.ID })
	for i := range out {
		out[i].Label = safetext.Line(out[i].Label)
	}
	if len(out) > maxProviderModels {
		out = out[:maxProviderModels]
	}
	if out == nil {
		out = []ProviderModel{}
	}
	// The prices the provider reports, beside the models they price.
	reported := map[string]budget.Price{}
	switch p.Type {
	case sourceOpenRouter:
		reported = openRouterPrices(body)
		attachPrices(out, reported, sourceOpenRouter)
	case sourceLiteLLM:
		if info, err := get("/model/info"); err == nil {
			if infoBody, readErr := io.ReadAll(io.LimitReader(info.Body, maxModelsBody+1)); readErr == nil &&
				len(infoBody) <= maxModelsBody && info.StatusCode == http.StatusOK {
				reported = litellmPrices(infoBody)
			}
			_ = info.Body.Close()
		}
		attachPrices(out, reported, sourceLiteLLM)
	}
	return out, reported, nil
}

// attachPrices wears each reported price on the model it prices, and the
// report's word beside it. A model the report does not name wears none.
func attachPrices(models []ProviderModel, reported map[string]budget.Price, src string) {
	for i := range models {
		p, ok := reported[models[i].ID]
		if !ok || !sanePrice(p.InputPerMTok) || !sanePrice(p.OutputPerMTok) {
			continue
		}
		models[i].Price = &p
		models[i].PriceSource = src
	}
}

// whyUnreachable says why a provider could not be reached, in words that
// point at the fix.
func whyUnreachable(rawURL string, err error) error {
	where := rawURL
	if _, host, port := (&spec.Model{Endpoint: rawURL}).EndpointHostPort(); host != "" {
		where = host + ":" + strconv.Itoa(port)
	}
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return fmt.Errorf("the name %s is not known: check the address", dns.Name)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("nothing is listening at %s: is the server running, and on this port?", where)
	case errors.As(err, &ne) && ne.Timeout():
		return fmt.Errorf("no answer from %s in time: is the address right, or is a firewall in the way?", where)
	default:
		return fmt.Errorf("cannot reach %s", where)
	}
}

// providerAuth is the header a provider's models are asked with: its
// credential from the store, but only if that credential may go to the
// provider's host and port (never anywhere else).
func (s *Server) providerAuth(p Provider) (header, value string, err error) {
	if p.Credential == "" {
		return "", "", nil
	}
	e, secret, held, err := s.storedCredential(p.Credential)
	if err != nil {
		return "", "", err
	}
	if !held {
		return "", "", fmt.Errorf("the credential %s is not on the Secrets & variables page", p.Credential)
	}
	scheme, host, port := (&spec.Model{Endpoint: p.URL}).EndpointHostPort()
	if scheme != e.Scheme || port != e.Port || !slices.Contains(e.Hosts, host) {
		return "", "", fmt.Errorf("the credential %s is not for %s://%s:%d", p.Credential, scheme, host, port)
	}
	return e.Header, e.Prefix + secret, nil
}

// providerTestRequest is POST /api/providers/test: a connection as it
// is being edited, with a key typed for it (sent only to its own URL)
// or the name of a stored credential.
type providerTestRequest struct {
	Provider
	Auth *struct {
		Header string `json:"header"`
		Prefix string `json:"prefix"`
		Key    string `json:"key"`
	} `json:"auth,omitempty"`
}

var authHeaderRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// providerTest checks a connection before it is saved: does it answer,
// and with which models.
func (s *Server) providerTest(w http.ResponseWriter, r *http.Request) {
	var req providerTestRequest
	if !readJSON(w, r, &req) {
		return
	}
	defer func() {
		if req.Auth != nil {
			req.Auth.Key = ""
		}
	}()
	p := req.Provider
	if p.Name == "" {
		p.Name = "test"
	}
	c := Catalog{Providers: []Provider{p}}
	if err := c.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	header, value := "", ""
	switch {
	case req.Auth != nil && req.Auth.Key != "":
		if !authHeaderRe.MatchString(req.Auth.Header) || strings.ContainsAny(req.Auth.Prefix+req.Auth.Key, "\r\n\x00") {
			writeError(w, http.StatusBadRequest, errors.New("invalid header or key"))
			return
		}
		header, value = req.Auth.Header, req.Auth.Prefix+req.Auth.Key
	case p.Credential != "":
		var err error
		if header, value, err = s.providerAuth(p); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerTimeout)
	defer cancel()
	// A test shows the connection as typed: every model it lists, with
	// the server's quiet word for what each one is. Nothing is filtered
	// and nothing is remembered - a test is not a catalog entry.
	// A test is not a catalog entry: it shows the prices but remembers
	// nothing, so the push keeps wearing the last listing's.
	models, _, err := s.fetchModelsWith(ctx, p, header, value)
	if err != nil {
		writeError(w, http.StatusBadGateway, errors.New(safetext.Line(err.Error())))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

// newProviderClient asks providers: bounded in time, and never following
// a redirect (which could carry the credential elsewhere).
func newProviderClient() *http.Client {
	return &http.Client{
		Timeout:       providerTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// splitLines is a joined error's messages.
func splitLines(err error) []string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var out []string
		for _, e := range joined.Unwrap() {
			out = append(out, splitLines(e)...)
		}
		return out
	}
	return []string{err.Error()}
}
