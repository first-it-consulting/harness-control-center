//go:build unix

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// metaFake serves a connection's model list and its metadata answers:
// chat are the ids offered as chat models, broken makes every metadata
// call fail. It counts the metadata calls per path.
type metaFake struct {
	mu         sync.Mutex
	mode       string
	chat       map[string]bool
	onlyImage  bool // the mlx list carries no chat model at all
	calls      map[string]int
	showBodies []string
}

// base is the fake's address: a re-PUT connection uses it with a suffix
// appended, so the entry differs from the cached one.
func base() string { return "http://llm.lan:8080" }

func (f *metaFake) idList(ids ...string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, `{"id":"`+id+`"}`)
	}
	return `{"data":[` + strings.Join(parts, ",") + `]}`
}

func (f *metaFake) handle(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.mu.Lock()
	mode, chat, onlyImage := f.mode, f.chat, f.onlyImage
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[r.URL.Path]++
	f.mu.Unlock()
	if mode == "broken" && r.URL.Path != "/v1/models" {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	switch r.URL.Path {
	case "/v1/models", "/other/v1/models":
		if mode == "ollama-tags" {
			http.NotFound(w, r)
			return
		}
		if mode == "mlx" {
			if onlyImage {
				_, _ = w.Write([]byte(`{"data":[{"id":"image-model","capabilities":["image"]}]}`))
				return
			}
			// mlx-serve's real shape: most entries carry the server's
			// own "capabilities" array; one model carries none at all
			// (mlx-serve reports them only for some models/states) -
			// it says nothing and stays.
			_, _ = w.Write([]byte(`{"data":[` +
				`{"id":"chat-model","capabilities":["chat","tool_use"]},` +
				`{"id":"image-model","capabilities":["image"]},` +
				`{"id":"nocaps-model"}]}`))
			return
		}
		// A connection moved under /other (a re-PUT, a cache test) has
		// its own shorter list: an answer from the old cache entry would
		// show the old ids.
		if r.URL.Path != "/v1/models" {
			_, _ = w.Write([]byte(f.idList("only-chat")))
			return
		}
		_, _ = w.Write([]byte(f.idList("chat-model", "image-model")))
	case "/model/info", "/other/model/info":
		if r.URL.Path != "/model/info" {
			// A moved connection answers every model as chat.
			_, _ = w.Write([]byte(`{"data":[{"model_name":"only-chat","model_info":{"mode":"chat"}}]}`))
			return
		}
		if mode == "mlx" || mode == "no-info" {
			// A server that does not answer /model/info at all (like
			// mlx-serve): a bare 404 (no JSON object), which says
			// nothing and is not a failing call.
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Real LiteLLM answers one document for the whole listing,
		// entries keyed by model_name; the mode can be null.
		chatMode := `"chat"`
		if chat["uppercase"] {
			chatMode = `"Chat"`
		} else if chat["null-mode"] {
			chatMode = "null"
		}
		nonChat := `"image_generation"`
		if mode == "evil" {
			// A server word with markup and control characters in it:
			// it must reach the browser as one safe line at most.
			nonChat = `"<b>image</b>\u001b[31mgeneration"`
		}
		_, _ = w.Write([]byte(`{"data":[` +
			`{"model_name":"chat-model","model_info":{"mode":` + chatMode + `}},` +
			`{"model_name":"image-model","model_info":{"mode":` + nonChat + `}}]}`))
	case "/api/tags":
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"},{"name":"stable-diffusion:v1"},{"name":"plainmodel"}]}`))
	case "/api/show":
		var body struct {
			Name string `json:"name"`
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("api/show body: %v", err)
		}
		f.mu.Lock()
		f.showBodies = append(f.showBodies, body.Name)
		f.mu.Unlock()
		if body.Name == "stable-diffusion:v1" {
			_, _ = w.Write([]byte(`{"capabilities":["embedding"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"capabilities":["completion","tools"]}`))
	case "/models":
		// This is the OpenRouter metadata call: that connection's own
		// model list answers at /v1/models like every other type.
		if mode == "openrouter-noarch" {
			_, _ = w.Write([]byte(`{"data":[{"id":"chat-model"},{"id":"image-model"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[` +
			`{"id":"chat-model","architecture":{"output_modalities":["text"]}},` +
			`{"id":"image-model","architecture":{"output_modalities":["image"]}}]}`))
	case "/no-such-path":
		// An unknown path on a real LiteLLM answers a JSON error (the
		// shape its single-model /model/info answers have); the Control
		// Center's own path never goes there.
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such path"}`))
	case "/bare/model/info":
		// A bare 404 (no body): a server without the path at all.
		w.WriteHeader(http.StatusNotFound)
	default:
		http.NotFound(w, r)
	}
}

// callsUnder counts answers whose path starts with prefix: a moved
// connection's calls carry its new prefix.
func (f *metaFake) callsUnder(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for p, c := range f.calls {
		if strings.HasPrefix(p, prefix) {
			n += c
		}
	}
	return n
}

func (f *metaFake) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

func (f *metaFake) setMode(m string) {
	f.mu.Lock()
	f.mode = m
	f.mu.Unlock()
}

// idsOf reads the ids of a model answer. An empty list is a fine
// answer, so an absent "models" key says so plainly instead of panicking.
func idsOf(t *testing.T, out map[string]any) []string {
	t.Helper()
	list, ok := out["models"].([]any)
	if !ok {
		t.Fatalf("the answer carries no model list: %v", out)
	}
	var ids []string
	for _, m := range list {
		ids = append(ids, m.(map[string]any)["id"].(string))
	}
	return ids
}

func metaTestSetup(t *testing.T, providers ...Provider) (*testServer, *metaFake) {
	t.Helper()
	ts := newTestServer(t)
	f := &metaFake{mode: "litellm", chat: map[string]bool{"chat-model": true}}
	fakeProvider(t, ts, func(w http.ResponseWriter, r *http.Request) { f.handle(t, w, r) })
	if code := ts.do(http.MethodPut, "/api/providers", Catalog{Providers: providers}, nil); code != http.StatusOK {
		t.Fatalf("PUT providers: %d", code)
	}
	return ts, f
}

func askModels(t *testing.T, ts *testServer, name string) (int, map[string]any) {
	t.Helper()
	var out map[string]any
	code := ts.do(http.MethodPost, "/api/providers/"+name+"/models", nil, &out)
	return code, out
}

// LiteLLM: /model/info mode other than chat/completion is dropped;
// missing metadata (a 404) keeps the model.
func TestModelMetadataLiteLLM(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	code, out := askModels(t, ts, "llm")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); len(ids) != 1 || ids[0] != "chat-model" {
		t.Errorf("ids = %v, want only chat-model", ids)
	}
	if f.count("/model/info") != 1 {
		t.Errorf("model/info calls = %d, want 1 (one call for all)", f.count("/model/info"))
	}
	// The complete listing is cached: asking again asks the server nothing.
	if _, out := askModels(t, ts, "llm"); len(idsOf(t, out)) != 1 {
		t.Errorf("cached: %v", out)
	}
	if f.count("/v1/models") != 1 || f.count("/model/info") != 1 {
		t.Errorf("the cache was not used: %v", f.calls)
	}
}

// A null mode - what real LiteLLM answers for many models - says
// nothing: the model stays.
func TestModelMetadataLiteLLMNullModeKeeps(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.mu.Lock()
	f.chat["null-mode"] = true
	f.mu.Unlock()
	code, out := askModels(t, ts, "llm")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); len(ids) != 1 || ids[0] != "chat-model" {
		t.Errorf("a null mode dropped the model: %v", ids)
	}
}

// mlx-serve: the /v1/models entries carry their own "capabilities"
// array, so the list decides by itself - no /model/info call (mlx-serve
// answers 404 there anyway) - and the capabilities do not travel to
// the browser.
func TestModelMetadataCapabilitiesInList(t *testing.T) {
	want := []string{"chat-model", "nocaps-model"} // nocaps: the list says nothing, keep
	for _, typ := range []string{"litellm", "omlx", "other"} {
		ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: typ, URL: "http://llm.lan:8080"})
		f.setMode("mlx")
		code, out := askModels(t, ts, "mlx")
		if code != http.StatusOK {
			t.Fatalf("%s: models: %d %v", typ, code, out)
		}
		if ids := idsOf(t, out); strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Errorf("%s: ids = %v, want %v", typ, ids, want)
		}
		if f.count("/model/info") != 0 {
			t.Errorf("%s: /model/info called %d times, want 0 (the list answered)", typ, f.count("/model/info"))
		}
		if rec := ts.rawJSON(http.MethodPost, "/api/providers/mlx/models", nil); strings.Contains(rec.Body.String(), "capabilities") {
			t.Errorf("%s: the capabilities reached the browser: %s", typ, rec.Body.String())
		}
		// The listing was complete: asking again asks the server nothing.
		if _, out := askModels(t, ts, "mlx"); strings.Join(idsOf(t, out), ",") != strings.Join(want, ",") {
			t.Errorf("%s: cached: %v", typ, out)
		}
		if f.count("/v1/models") != 1 {
			t.Errorf("%s: the cache was not used: %v", typ, f.calls)
		}
	}
}

// A 404 on /model/info is a server that does not answer there: it says
// nothing, keeps the models, and is not a failing call - a quick
// refresh answers from the brief entry (no repeated calls), and the
// listing is never cached as if it had decided anything.
func TestModelMetadataLiteLLMInfoNotFound(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("no-info") // a plain list, and a 404 on /model/info
	code, out := askModels(t, ts, "llm")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); len(ids) != 2 {
		t.Errorf("a 404 on /model/info hid models: %v", ids)
	}
	if _, out := askModels(t, ts, "llm"); len(idsOf(t, out)) != 2 {
		t.Errorf("cached: %v", out)
	}
	if f.count("/v1/models") != 1 || f.count("/model/info") != 1 {
		t.Errorf("a 404 was treated as a failing call: %v", f.calls)
	}
	ts.s.metaMu.Lock()
	remembered := false
	for _, e := range ts.s.metaCache.lists {
		remembered = true
		if !e.complete {
			t.Errorf("a server with no metadata path left an incomplete listing: %v", e.kept)
		}
	}
	if !remembered {
		t.Error("the 404 listing was not remembered at all")
	}
	ts.s.metaMu.Unlock()
}

// A 404 whose body is a JSON error document is a server that has the
// path and answered it (real LiteLLM's shape): a failing call, and the
// listing keeps the plain list. A bare 404 is a server without the
// path: an empty answer, not a failing call.
func TestModelMetadataInfo404Bodies(t *testing.T) {
	ts, _ := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	if _, err := ts.s.fetchMeta(context.Background(), Provider{Name: "llm", Type: "litellm", URL: base()}, "", "",
		metaRequest{path: "/no-such-path"}); err == nil {
		t.Error("a JSON 404 answered as no error")
	}
	// A connection under the fake's bare-404 prefix: the metadata path
	// there answers a bare 404.
	bare := Provider{Name: "llm", Type: "litellm", URL: base() + "/bare"}
	if raw, err := ts.s.fetchMeta(context.Background(), bare, "", "", metaRequest{path: litellmInfoPath}); err != nil || !bytes.Equal(raw, []byte(noInfoAnswer)) {
		t.Errorf("a bare 404 on the metadata path: %s %v, want the no-answer sentinel", raw, err)
	}
}

// A connection test decides by the list's own capabilities (no
// /model/info call), shows the dropped models with the server's word
// for them, and the capabilities themselves never reach the browser.
func TestProviderTestNeverAsksMetadata(t *testing.T) {
	ts, f := metaTestSetup(t)
	f.setMode("mlx")
	body := map[string]any{"name": "mlx", "type": "litellm", "url": base(), "local": true}
	var out struct {
		Models  []map[string]any `json:"models"`
		Dropped []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		} `json:"dropped"`
	}
	if code := ts.do(http.MethodPost, "/api/providers/test", body, &out); code != http.StatusOK {
		t.Fatalf("test: %d %v", code, out)
	}
	if len(out.Models) != 2 { // chat-model and nocaps-model; image-model dropped
		t.Errorf("kept models = %v, want the two that say nothing against them", out.Models)
	}
	if len(out.Dropped) != 1 || out.Dropped[0].ID != "image-model" || out.Dropped[0].Reason != "image" {
		t.Errorf("dropped = %+v, want image-model with the reason image", out.Dropped)
	}
	if f.count("/model/info") != 0 {
		t.Errorf("the connection test asked metadata: %v", f.calls)
	}
	if rec := ts.rawJSON(http.MethodPost, "/api/providers/test", body); strings.Contains(rec.Body.String(), "capabilities") {
		t.Errorf("the capabilities reached the browser: %s", rec.Body.String())
	}
}

// The manage view of a connection lists kept and dropped models alike,
// marks the dropped ones with the server's word, and says which are
// hidden - including a hide entry for a model the server no longer
// lists.
func TestModelMetadataManageView(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: "litellm", URL: "http://llm.lan:8080",
		HiddenModels: []string{"gone-model"}})
	f.setMode("mlx")
	var out struct {
		Models []struct {
			ID      string `json:"id"`
			Reason  string `json:"reason"`
			Dropped bool   `json:"dropped"`
			Hidden  bool   `json:"hidden"`
		} `json:"models"`
	}
	code := ts.do(http.MethodPost, "/api/providers/mlx/models?view=manage", nil, &out)
	if code != http.StatusOK {
		t.Fatalf("manage view: %d %v", code, out)
	}
	want := map[string]struct {
		reason  string
		dropped bool
		hidden  bool
	}{
		"chat-model":   {"", false, false},
		"nocaps-model": {"", false, false},
		"image-model":  {"image", true, false},
		"gone-model":   {"", false, true}, // hidden, though no longer listed
	}
	if len(out.Models) != len(want) {
		t.Fatalf("manage list = %+v, want one entry per model", out.Models)
	}
	for _, m := range out.Models {
		w, ok := want[m.ID]
		if !ok {
			t.Errorf("unexpected entry %q", m.ID)
			continue
		}
		if m.Reason != w.reason || m.Dropped != w.dropped || m.Hidden != w.hidden {
			t.Errorf("%q = reason %q dropped %v hidden %v, want reason %q dropped %v hidden %v",
				m.ID, m.Reason, m.Dropped, m.Hidden, w.reason, w.dropped, w.hidden)
		}
	}
	// The capabilities never reach the browser, in either view.
	if rec := ts.rawJSON(http.MethodPost, "/api/providers/mlx/models?view=manage", nil); strings.Contains(rec.Body.String(), "capabilities") {
		t.Errorf("the capabilities reached the browser: %s", rec.Body.String())
	}
	// The picker view never sees a dropped model or a hidden one.
	var pick struct {
		Models []map[string]any `json:"models"`
	}
	if code := ts.do(http.MethodPost, "/api/providers/mlx/models", nil, &pick); code != http.StatusOK {
		t.Fatalf("picker view: %d", code)
	}
	if len(pick.Models) != 2 {
		t.Errorf("picker view = %v, want only the two offerable models", pick.Models)
	}
}

// A server's word for a model is the server's, not ours: it reaches the
// browser as one safe line, never as markup or control characters.
func TestModelMetadataReasonIsSafe(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("evil")
	var out struct {
		Models []struct {
			ID      string `json:"id"`
			Reason  string `json:"reason"`
			Dropped bool   `json:"dropped"`
		} `json:"models"`
	}
	if code := ts.do(http.MethodPost, "/api/providers/llm/models?view=manage", nil, &out); code != http.StatusOK {
		t.Fatalf("manage view: %d", code)
	}
	for _, m := range out.Models {
		if m.ID == "image-model" {
			if !m.Dropped || strings.ContainsAny(m.Reason, "\x1b<") {
				t.Errorf("the reason reached the browser unsafely: %q", m.Reason)
			}
		}
	}
}

// A listing whose capabilities name no chat model is answered with an
// empty list, cached and served as [] (never null).
func TestModelMetadataCapabilitiesNoChat(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("mlx")
	f.mu.Lock()
	f.onlyImage = true
	f.mu.Unlock()
	rec := ts.rawJSON(http.MethodPost, "/api/providers/mlx/models", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("models: %d %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"models":[]`) {
		t.Errorf("empty listing: %s", body)
	}
	// Cached as complete: asking again asks the server nothing and is
	// still [].
	rec = ts.rawJSON(http.MethodPost, "/api/providers/mlx/models", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"models":[]`) {
		t.Errorf("cached empty listing: %d %s", rec.Code, rec.Body.String())
	}
	if f.count("/v1/models") != 1 {
		t.Errorf("the empty listing was not cached: %v", f.calls)
	}
}

// A model a harness already uses must not vanish from the picker just
// because the server says it is not a chat model: the model list of a
// connection a harness uses keeps it, and the harness still saves.
func TestModelMetadataUsedModelStays(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("mlx")
	used := strings.Replace(okHarness, "  prompt: hi\n", `  prompt: hi
  model: {name: image-model, endpoint: 'http://llm.lan:8080'}
  permissions:
    network: {allowPrivateNetworks: true, egress: [{host: llm.lan, ports: [8080]}]}
`, 1)
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": used}, nil); code != http.StatusOK {
		t.Fatalf("save harness using the non-chat model: %d", code)
	}
	code, out := askModels(t, ts, "mlx")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); !slices.Contains(ids, "image-model") {
		t.Errorf("the model a harness uses vanished: %v", ids)
	}
}

// A mode that only differs in case is still chat.
func TestModelMetadataLiteLLMChatVariants(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.mu.Lock()
	f.chat["uppercase"] = true
	f.mu.Unlock()
	if _, out := askModels(t, ts, "llm"); len(idsOf(t, out)) != 1 {
		t.Errorf("uppercase Chat dropped: %v", out)
	}
}

// Ollama: /api/show capabilities without completion are dropped; a tag
// without a version is not asked at all and stays.
func TestModelMetadataOllama(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "ollama", Type: "ollama", URL: "http://llm.lan:8080"})
	f.setMode("ollama-tags")
	code, out := askModels(t, ts, "ollama")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	want := []string{"plainmodel", "qwen3:8b"}
	if ids := idsOf(t, out); strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	f.mu.Lock()
	bodies := strings.Join(f.showBodies, ",")
	f.mu.Unlock()
	if strings.Contains(bodies, "plainmodel") {
		t.Errorf("a versionless tag was asked /api/show: %v", bodies)
	}
	if !strings.Contains(bodies, "qwen3:8b") || !strings.Contains(bodies, "stable-diffusion:v1") {
		t.Errorf("versioned tags not asked: %v", bodies)
	}
}

// OpenRouter: /models output_modalities without text are dropped; a
// model without architecture stays.
func TestModelMetadataOpenRouter(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "router", Type: "openrouter", URL: "http://llm.lan:8080"})
	f.setMode("openrouter")
	code, out := askModels(t, ts, "router")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); len(ids) != 1 || ids[0] != "chat-model" {
		t.Errorf("ids = %v, want only chat-model", ids)
	}
	if f.count("/models") != 1 {
		t.Errorf("metadata calls = %d, want 1 (one call for all)", f.count("/models"))
	}
	// Models without architecture information stay. The first listing
	// is complete and cached for the TTL, so the changed answer can
	// only be seen with a fresh cache.
	f.setMode("openrouter-noarch")
	ts.s.metaMu.Lock()
	ts.s.metaCache = modelMetaCache{}
	ts.s.metaMu.Unlock()
	if _, out := askModels(t, ts, "router"); len(idsOf(t, out)) != 2 {
		t.Errorf("unknown architecture dropped: %v", out)
	}
}

// A saved connection change is never answered from the cache the old
// entry filled: the model list, its metadata answers and the filtered
// listing all key on URL and credential.
func TestModelMetadataCatalogChangeRefetches(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	if _, out := askModels(t, ts, "llm"); len(idsOf(t, out)) != 1 {
		t.Fatalf("first listing: %v", out)
	}
	// Same name, other URL (under the same fake): everything must be
	// asked again, and the answer must be the new connection's own list.
	if code := ts.do(http.MethodPut, "/api/providers", Catalog{Providers: []Provider{
		{Name: "llm", Type: "litellm", URL: base() + "/other"},
	}}, nil); code != http.StatusOK {
		t.Fatalf("re-PUT providers: %d", code)
	}
	_, out := askModels(t, ts, "llm")
	ids := idsOf(t, out)
	if len(ids) != 1 || ids[0] != "only-chat" {
		t.Fatalf("listing after the change: %v, want the moved connection's own list", ids)
	}
	if f.callsUnder("/other/v1/models") != 1 || f.callsUnder("/other/model/info") != 1 {
		t.Errorf("the changed connection was not asked anew: %v", f.calls)
	}
}

// A provider type that reports nothing keeps every model.
func TestModelMetadataUnknownTypeKeeps(t *testing.T) {
	ts, _ := metaTestSetup(t, Provider{Name: "other", Type: "other", URL: "http://llm.lan:8080"})
	code, out := askModels(t, ts, "other")
	if code != http.StatusOK || len(idsOf(t, out)) != 2 {
		t.Errorf("%d %v", code, out)
	}
}

// A failing metadata call keeps the plain list, and a partial answer is
// never cached as the listing.
func TestModelMetadataFailingKeepsPlainList(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("broken")
	code, out := askModels(t, ts, "llm")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	if ids := idsOf(t, out); len(ids) != 2 {
		t.Errorf("a failing metadata call hid models: %v", ids)
	}
	if f.count("/v1/models") != 1 {
		t.Errorf("model list calls = %d", f.count("/v1/models"))
	}
	// Nothing was cached: asking again asks the server again.
	if _, _ = askModels(t, ts, "llm"); f.count("/v1/models") != 2 {
		t.Errorf("a partial listing was cached: %v", f.calls)
	}
}

// hiddenModels: hidden models vanish from the list the API returns, a
// harness that uses one keeps working, and an unknown hidden name is
// refused when the providers are saved.
func TestHiddenModels(t *testing.T) {
	ts, _ := metaTestSetup(t, Provider{
		Name: "llm", Type: "other", URL: "http://llm.lan:8080",
		HiddenModels: []string{"image-model"},
	})
	// A harness that already uses the hidden model is still valid.
	used := strings.Replace(okHarness, "  prompt: hi\n", `  prompt: hi
  model: {name: image-model, endpoint: 'http://llm.lan:8080'}
  permissions:
    network: {allowPrivateNetworks: true, egress: [{host: llm.lan, ports: [8080]}]}
`, 1)
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": used}, nil); code != http.StatusOK {
		t.Fatalf("save harness using a hidden model: %d", code)
	}
	code, out := askModels(t, ts, "llm")
	if code != http.StatusOK {
		t.Fatalf("models: %d %v", code, out)
	}
	ids := idsOf(t, out)
	if len(ids) != 1 || ids[0] != "chat-model" {
		t.Errorf("hidden model still listed: %v", ids)
	}
	// The provider view still carries the hide list (the UI shows it).
	var pv struct {
		Providers []struct {
			Name         string   `json:"name"`
			HiddenModels []string `json:"hiddenModels"`
		} `json:"providers"`
	}
	if code := ts.do(http.MethodGet, "/api/providers", nil, &pv); code != http.StatusOK ||
		len(pv.Providers) != 1 || len(pv.Providers[0].HiddenModels) != 1 || pv.Providers[0].HiddenModels[0] != "image-model" {
		t.Errorf("provider view: %d %+v", code, pv)
	}
	// An unknown name in the hide list is refused when saving.
	bad := Catalog{Providers: []Provider{{Name: "llm", Type: "other", URL: "http://llm.lan:8080", HiddenModels: []string{"not a model"}}}}
	if code := ts.do(http.MethodPut, "/api/providers", bad, nil); code != http.StatusBadRequest {
		t.Errorf("bad hidden model name: %d", code)
	}
	// The refused change kept the working providers.
	if code := ts.do(http.MethodGet, "/api/providers", nil, &pv); code != http.StatusOK || len(pv.Providers[0].HiddenModels) != 1 {
		t.Errorf("a refused change wrote the hide list: %+v", pv)
	}
}
