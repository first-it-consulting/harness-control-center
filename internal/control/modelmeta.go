package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// Model metadata: which of a provider's listed models a chat agent could
// actually use. Where the server reports the model's type, the Control
// Center reads it and drops models that are clearly not chat models:
//
//   - A "capabilities" array on a /v1/models entry (mlx-serve answers
//     ["chat","tool_use"] for chat models, ["image"], ["transcription"]
//     … for the rest). This is the server's own words about the model,
//     so it applies whatever the connection's type says, and the model
//     list already carried it - no extra call. An entry without one
//     says nothing and stays (mlx-serve reports capabilities only for
//     some models). When any entry of a listing carries one,
//     /model/info is not asked at all, because a capabilities-only
//     server (mlx-serve) answers 404 there.
//   - LiteLLM /model/info: one call for the whole listing, data[]
//     entries matched by model_name; model_info.mode other than
//     chat/completion (image_generation, embedding …). A null mode -
//     which real LiteLLM answers often - says nothing: keep. A 404
//     (a server that does not answer there, like mlx-serve) says
//     nothing either: keep, not an error.
//   - Ollama /api/show (per model, only when its tag carries a version):
//     capabilities without completion.
//   - OpenRouter /models: architecture.output_modalities without text.
//
// Unknown or missing metadata keeps the model: we never hide by guess.
// Fetching is best effort with the provider's own timeouts; a failing
// metadata call keeps the plain list. Answers are cached per connection
// and provider type for modelMetaTTL, and only a complete metadata
// listing is cached as a list (a partial one must not survive as the
// cached answer of a later refresh).

const (
	modelMetaTTL        = 5 * time.Minute
	maxOllamaShowModels = 64 // per listing: /api/show is one call per model
	// listRetryAfter is how long an incomplete filtered listing is
	// kept: long enough that a quick refresh does not ask the provider
	// again, far short of the full TTL a complete listing earns.
	listRetryAfter = 15 * time.Second
	// litellmInfoPath is LiteLLM's whole-listing metadata path; a 404
	// there means the server does not answer it, not that the call
	// failed (see fetchMeta).
	litellmInfoPath = "/model/info"
	// noInfoAnswer is what fetchMeta hands back for a bare 404 on the
	// whole-listing path: a sentinel, not a shape a server answers.
	noInfoAnswer = `{"hcc_no_info":true}`
)

// litellmNoAnswer reports a /model/info answer that stands for "this
// server does not answer there": the sentinel fetchMeta turns a bare 404
// into. An answered-empty listing (data:[] from the server itself) is
// not this - it is a real answer that says nothing about any model, and
// the listing built from it stays incomplete.
func litellmNoAnswer(raw []byte) bool {
	return bytes.Equal(raw, []byte(noInfoAnswer))
}

// jsonIsObject reports whether an answer starts with a JSON object (a
// server's own error document) rather than an error page or empty body.
func jsonIsObject(raw []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(raw, " \t\r\n"), []byte("{"))
}

// saysChat reports whether a capabilities list (a /v1/models entry's own
// words, or Ollama's /api/show answer) names a chat/completion model. An
// empty list says nothing and is handled by the caller as unknown (the
// model stays).
func saysChat(caps []string) bool {
	return slices.ContainsFunc(caps, func(c string) bool {
		return strings.EqualFold(c, "chat") || strings.EqualFold(c, "completion")
	})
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

// nonChatMode is the one word a whole-listing server (LiteLLM's mode)
// says a model is, when that word is not chat or completion (a chat
// mode keeps the model, so it is never a reason).
func nonChatMode(mode string) string {
	if saysChatMode(mode) {
		return ""
	}
	return mode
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

// capsInList says whether any entry of a listing carries its own
// "capabilities" array: then the list has answered for itself and no
// metadata call is asked (a capabilities-only server like mlx-serve has
// nothing else to answer).
func capsInList(models []ProviderModel) bool {
	return slices.ContainsFunc(models, func(m ProviderModel) bool { return len(m.Caps) > 0 })
}

// chatCaps splits a listing by its entries' own capabilities: the kept
// models (those that say nothing against themselves - no
// "capabilities" at all, a server like mlx-serve reports them only for
// some models - or name chat/completion, plus every model `keep` names,
// a harness already uses it and keeps working so the picker shows it)
// and the dropped ones with, in one word, what the server says they
// are. Capabilities never travel past this function. Both results are
// never nil.
func chatCaps(models []ProviderModel, keep func(ProviderModel) bool) (kept, dropped []ProviderModel) {
	kept = make([]ProviderModel, 0, len(models))
	dropped = []ProviderModel{}
	for _, m := range models {
		unknown := len(m.Caps) == 0 // it says nothing: keep
		against := !unknown && !saysChat(m.Caps)
		if against && (keep == nil || !keep(m)) {
			m.Reason = serverWord(capsReason(m.Caps))
			m.Caps = nil
			dropped = append(dropped, m)
			continue
		}
		m.Caps = nil
		kept = append(kept, m)
	}
	return kept, dropped
}

type litellmEntry struct {
	ModelName string `json:"model_name"`
	ModelInfo struct {
		Mode string `json:"mode"`
	} `json:"model_info"`
}

// litellmListing parses a LiteLLM /model/info answer: one document for
// every model, data[] entries matched by model_name.
func litellmListing(raw []byte) ([]litellmEntry, error) {
	var doc struct {
		Data []litellmEntry `json:"data"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Data, nil
}

// litellmMode is the mode /model/info names this model, ok false when
// the answer does not carry it (or names it twice, which says nothing
// trustworthy either). A mode of "" is a null/missing mode: present,
// but it says nothing.
func litellmMode(raw []byte, id string) (mode string, ok bool) {
	data, err := litellmListing(raw)
	if err != nil {
		return "", false
	}
	found := false
	for _, d := range data {
		if d.ModelName != id {
			continue
		}
		if found {
			return "", false
		}
		found = true
		mode = d.ModelInfo.Mode
	}
	return mode, found
}

// saysChatMode reports whether a LiteLLM mode (from /model/info) names
// a chat/completion model. An empty mode says nothing and is handled by
// the caller as unknown.
func saysChatMode(mode string) bool {
	m := strings.ToLower(mode)
	return m == "chat" || m == "completion"
}

// notChat says, from one model's metadata answer, whether the server
// says this is clearly not a chat/completion model, and in one word
// what the server says it is instead ("" when nothing was said; the
// caller makes the word safe). unknown is true when the server told us
// nothing (then the model stays and the reason is empty).
func notChat(p Provider, id string, raw []byte) (drop bool, reason string, unknown bool) {
	switch p.Type {
	case "litellm", "omlx":
		mode, ok := litellmMode(raw, id)
		if !ok || mode == "" { // no entry, or a null mode: it says nothing
			return false, "", true
		}
		// A chat mode is kept, so its mode is never a reason.
		return !saysChatMode(mode), nonChatMode(mode), false
	case "ollama":
		var doc struct {
			Capabilities []string `json:"capabilities"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Capabilities) == 0 {
			return false, "", true
		}
		return !saysChat(doc.Capabilities), capsReason(doc.Capabilities), false
	case "openrouter":
		var doc struct {
			Data []struct {
				ID           string `json:"id"`
				Architecture struct {
					OutputModalities []string `json:"output_modalities"`
				} `json:"architecture"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, "", true
		}
		for _, d := range doc.Data {
			if d.ID != id {
				continue
			}
			if len(d.Architecture.OutputModalities) == 0 {
				return false, "", true
			}
			isChat := slices.ContainsFunc(d.Architecture.OutputModalities, func(m string) bool {
				return strings.EqualFold(m, "text")
			})
			// Its own words against it: the modalities it answers with
			// besides text, or all of them when none is text.
			r := ""
			if !isChat {
				r = capsReason(d.Architecture.OutputModalities)
			}
			return !isChat, r, false
		}
		return false, "", true
	default:
		// anthropic, lmstudio, other: these servers tell us nothing
		// about a model's type where we ask.
		return false, "", true
	}
}

// metaRequest is one metadata call: a path, and a body for the providers
// that answer a model's type only to a POST naming it (Ollama). key is
// what the cache remembers the answer under (the path plus the model,
// when one path answers for many models).
type metaRequest struct {
	path string
	key  string
	body []byte
}

// metaCacheKey is what one connection's metadata answers are cached
// under: everything in the entry that changes an answer (URL, type,
// credential), plus the path. The credential belongs in it: the same
// path can answer differently for a key than without one, and a cached
// answer must never be handed to a differently authenticated connection.
func metaCacheKey(p Provider, pathKey string) modelMetaKey {
	return modelMetaKey{provider: p.Name, typ: p.Type, path: p.URL + "|" + p.Credential + "|" + pathKey}
}

// wholeListingMeta is the metadata call one connection answers for
// every listed model at once: LiteLLM's /model/info (data[] carries
// every model) and OpenRouter's /models. ok is false for types that
// answer per model (Ollama) or not at all.
func wholeListingMeta(p Provider) (metaRequest, bool) {
	switch p.Type {
	case "litellm", "omlx":
		return metaRequest{path: litellmInfoPath}, true
	case "openrouter":
		return metaRequest{path: "/models"}, true
	}
	return metaRequest{}, false
}

// metaRequestFor is where this provider type reports one model's type
// when it does not answer the whole listing at once. ok is false for
// types and models it cannot answer for.
func metaRequestFor(p Provider, id string) (metaRequest, bool) {
	if p.Type != "ollama" {
		return metaRequest{}, false
	}
	// Ollama's newer API answers /api/show; older servers (and servers
	// standing in for one) do not, and their list carries no version
	// tag: then we know nothing and keep everything.
	_, tag, hasTag := strings.Cut(id, ":")
	if !hasTag || tag == "latest" {
		return metaRequest{}, false
	}
	body, err := json.Marshal(map[string]string{"name": id})
	if err != nil {
		return metaRequest{}, false
	}
	return metaRequest{path: "/api/show", key: "/api/show?name=" + id, body: body}, true
}

// metaListKey is the cache key of a connection's filtered model list:
// everything in the catalog entry that changes the answer (URL, type,
// credential), so a saved connection change answers from the provider
// again rather than from a cache the old entry filled. The hide list is
// deliberately not in it - it is applied after the cache, so hiding a
// model takes effect at once and unhiding it needs no cache miss.
func (s *Server) metaListKey(p Provider) modelMetaKey {
	return modelMetaKey{provider: p.Name, typ: p.Type, path: "list|" + p.URL + "|" + p.Credential}
}

// filteredChatModels is a connection's model list with the metadata
// filter: the cached listing of the same catalog entry when fresh (TTL,
// and the cache key changes with anything in the entry that changes the
// answer; an incomplete listing lives only listRetryAfter, so it never
// sits in place of a listing that could decide the models itself - see
// cachedModelListing and storeList), else a fresh list fetch and fresh
// metadata calls. It returns the kept chat models and the dropped ones
// with what the server says they are; capabilities never travel past
// it. A failing provider call is an error; a failing metadata call (or
// a provider type that reports nothing) keeps the plain list. A listing
// whose entries carry their own "capabilities" array is decided by that
// alone - the list's own words, no extra call. The model a saved
// harness already uses is never dropped: every rule that would hide it
// asks the caller instead (used).
func (s *Server) filteredChatModels(ctx context.Context, p Provider, used map[string]bool) (kept, dropped []ProviderModel, err error) {
	return s.cachedOrFiltered(ctx, s.metaListKey(p), p, used)
}

// cachedOrFiltered answers a connection's filtered listing from the
// fresh cache of exactly this catalog entry, or fetches and filters.
func (s *Server) cachedOrFiltered(ctx context.Context, key modelMetaKey, p Provider, used map[string]bool) (kept, dropped []ProviderModel, err error) {
	if cached, ok := s.cachedModelListing(key); ok {
		return cached.kept, cached.dropped, nil
	}
	header, value, err := s.providerAuth(p)
	if err != nil {
		return nil, nil, err
	}
	models, err := s.fetchModelsWith(ctx, p, header, value)
	if err != nil {
		return nil, nil, err // an unreachable provider is never answered from a stale listing
	}
	get := func(ctx context.Context, req metaRequest) ([]byte, error) {
		return s.fetchMeta(ctx, p, header, value, req)
	}
	inUse := func(m ProviderModel) bool { return used[m.ID] }
	kept, dropped = s.filterByMetadata(ctx, p, key, models, get, inUse)
	return kept, dropped, nil
}

// filterByMetadata splits a plain list into kept and dropped (with the
// server's one-word reason) models. Best effort: a failing metadata
// call (or a type that reports nothing) keeps the plain list and drops
// nothing. See filteredChatModels for the rules. A listing whose
// entries carry their own "capabilities" array is decided by that
// alone, without any metadata call - and for a connection test (the
// zero listKey: not a catalog entry) no metadata is asked at all and
// nothing is remembered.
func (s *Server) filterByMetadata(ctx context.Context, p Provider, listKey modelMetaKey,
	models []ProviderModel, get func(ctx context.Context, req metaRequest) ([]byte, error),
	used func(ProviderModel) bool) (kept, dropped []ProviderModel) {
	metaCtx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()

	if capsInList(models) { // the list answered for itself
		kept, dropped = chatCaps(models, used)
		if listKey.provider == "" { // a test: decided, and nothing remembered
			return kept, dropped
		}
		s.metaCache.storeList(listKey, kept, dropped, true)
		return kept, dropped
	}
	if listKey.provider == "" { // a test with nothing to decide it by
		return stripCaps(models), []ProviderModel{}
	}
	models = stripCaps(models) // filtered below; caps never leave the CC

	if whole, ok := wholeListingMeta(p); ok {
		// One call answers for every model (LiteLLM, OpenRouter). A
		// server that does not answer it at all (a 404, like mlx-serve's
		// /model/info) says nothing about any model: that is an empty
		// answer, not a failing call, and every model stays. A failing
		// call keeps the plain list and is not remembered as a listing:
		// the next ask tries again.
		raw, err := s.modelMeta(metaCtx, p, whole, get)
		if err != nil {
			return models, []ProviderModel{} // keep the plain list; nothing of it is certain
		}
		// "complete" means a later listing could not learn more: the
		// answer named every model, or the server has no metadata path
		// at all (the sentinel - it said nothing, about everything,
		// and will not start). A model a real document does not name
		// says nothing and stays; a listing that left models unknown
		// is remembered only briefly (see storeList), so a later
		// listing asks again.
		complete := (p.Type == "litellm" || p.Type == "omlx") && litellmNoAnswer(raw)
		kept = make([]ProviderModel, 0, len(models))
		dropped = []ProviderModel{}
		for _, m := range models {
			drop, reason, unk := notChat(p, m.ID, raw)
			complete = complete || !unk
			// A model a harness uses here stays even when the server
			// says it is not a chat model: the harness keeps working
			// with its model, so the picker shows it too.
			if drop && (used == nil || !used(m)) {
				m.Reason = serverWord(reason)
				dropped = append(dropped, m)
				continue
			}
			kept = append(kept, m)
		}
		s.metaCache.storeList(listKey, kept, dropped, complete)
		return kept, dropped
	}

	// Per-model calls, for the one type that only answers per model
	// (Ollama), bounded so a big listing stays one refresh.
	complete := true
	metaModels := models
	if len(models) > maxOllamaShowModels {
		metaModels = models[:maxOllamaShowModels]
		complete = false
	}
	kept = make([]ProviderModel, 0, len(models))
	dropped = []ProviderModel{}
	for _, m := range metaModels {
		req, ok := metaRequestFor(p, m.ID)
		if !ok {
			complete = false
			kept = append(kept, m)
			continue
		}
		raw, err := s.modelMeta(metaCtx, p, req, get)
		if err != nil {
			complete = false // a failing call keeps this model
			kept = append(kept, m)
			continue
		}
		drop, reason, unk := notChat(p, m.ID, raw)
		complete = complete && !unk
		// A model a harness uses here stays even when the server says
		// it is not a chat model (see the whole-listing branch).
		if drop && (used == nil || !used(m)) {
			m.Reason = serverWord(reason)
			dropped = append(dropped, m)
			continue
		}
		kept = append(kept, m)
	}
	kept = append(kept, models[len(metaModels):]...) // beyond the cap: kept unseen
	s.metaCache.storeList(listKey, kept, dropped, complete)
	return kept, dropped
}

// modelMeta returns the raw metadata answer for one path of one
// connection, from the cache when fresh. An error is not cached: the
// next listing asks again.
func (s *Server) modelMeta(ctx context.Context, p Provider, req metaRequest,
	get func(ctx context.Context, req metaRequest) ([]byte, error)) ([]byte, error) {
	cacheKey := req.key
	if cacheKey == "" {
		cacheKey = req.path
	}
	key := metaCacheKey(p, cacheKey)
	s.metaMu.Lock()
	e, fresh := s.metaCache.entries[key]
	if fresh {
		fresh = time.Now().Before(e.until)
	}
	s.metaMu.Unlock()
	if fresh {
		return e.raw, nil
	}
	raw, err := get(ctx, req)
	if err != nil {
		return nil, err
	}
	s.metaMu.Lock()
	if s.metaCache.entries == nil {
		s.metaCache.entries = map[modelMetaKey]modelMetaEntry{}
	}
	s.metaCache.entries[key] = modelMetaEntry{raw: raw, until: time.Now().Add(modelMetaTTL)}
	s.metaMu.Unlock()
	return raw, nil
}

// cachedModelListing is the filtered model listing a fresh listing of
// exactly this catalog entry produced. An incomplete listing answers
// only within listRetryAfter (it was kept to spare a quick refresh the
// provider calls); a complete one lives for the full modelMetaTTL.
func (s *Server) cachedModelListing(key modelMetaKey) (modelMetaModels, bool) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	now := time.Now()
	s.metaCache.lists = slices.DeleteFunc(s.metaCache.lists, func(e modelMetaModels) bool { return now.After(e.until) })
	for _, e := range s.metaCache.lists {
		if e.key == key {
			out := modelMetaModels{
				kept:     append([]ProviderModel{}, e.kept...),
				dropped:  append([]ProviderModel{}, e.dropped...),
				complete: e.complete,
				until:    e.until,
			}
			return out, true
		}
	}
	return modelMetaModels{}, false
}

type modelMetaKey struct{ provider, typ, path string }

type modelMetaEntry struct {
	raw   []byte
	until time.Time
}

type modelMetaModels struct {
	key modelMetaKey
	// kept and dropped are the filtered listing (dropped entries carry
	// the server's reason, never their capabilities); complete says it
	// decided every model. An incomplete one (a model the metadata did
	// not name, a cap reached, a failing call) is kept only until
	// listRetryAfter, so a quick refresh does not ask the provider
	// again without letting a partial listing sit for the full TTL.
	kept     []ProviderModel
	dropped  []ProviderModel
	complete bool
	until    time.Time
}

// modelMetaCache holds raw metadata answers per connection, provider
// type and path, and the filtered list of each complete listing, for
// modelMetaTTL. The Server's metaMu guards it.
type modelMetaCache struct {
	entries map[modelMetaKey]modelMetaEntry
	lists   []modelMetaModels
}

// storeList remembers a filtered listing - complete or not - and drops
// the raw per-model answers of the same connection (they are the bulk
// and no longer needed; "same connection" ignores the path part of the
// key). A complete listing lives for modelMetaTTL; an incomplete one
// only for listRetryAfter, so it never becomes the silent answer of a
// later listing that could have decided the models itself.
func (c *modelMetaCache) storeList(key modelMetaKey, kept, dropped []ProviderModel, complete bool) {
	until := time.Now().Add(listRetryAfter)
	if complete {
		until = time.Now().Add(modelMetaTTL)
	}
	c.lists = append(c.lists, modelMetaModels{key: key, kept: kept, dropped: dropped, complete: complete, until: until})
	for k := range c.entries {
		if k.provider == key.provider && k.typ == key.typ {
			delete(c.entries, k)
		}
	}
}

// fetchMeta asks the provider one metadata question: GET the path, or
// POST the body when there is one. The answer is bounded like the
// model list; a non-200 is an error (the caller then keeps the model).
// A 404 with a JSON object body is the answer of a server that has the
// path and answers it per model (LiteLLM's single-model /model/info
// answers 404 for a model it does not know): kept, and it says nothing.
// A bare 404 - HTML, no object - is a server without the path at all
// (mlx-serve): an empty answer, not a failing call (see the caller).
func (s *Server) fetchMeta(ctx context.Context, p Provider, header, value string, req metaRequest) ([]byte, error) {
	base := strings.TrimSuffix(p.URL, "/")

	method, body := http.MethodGet, io.Reader(nil)
	if len(req.body) > 0 {
		method, body = http.MethodPost, bytes.NewReader(req.body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, base+req.path, body)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	if len(req.body) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if header != "" {
		httpReq.Header.Set(header, value)
	}
	resp, err := s.providerClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxModelsBody {
		return nil, errors.New("its answer is too large")
	}
	if resp.StatusCode == http.StatusNotFound && req.path == litellmInfoPath && !jsonIsObject(raw) {
		return []byte(noInfoAnswer), nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("it answered " + resp.Status)
	}
	return raw, nil
}
