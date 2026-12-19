//go:build unix

package control

// The model list and its one hint: every model a provider lists with a
// sane id is answered, in both views; the "capabilities" word of a list
// entry rides along as a safe hint (Kind) and nothing else of the
// capabilities does; no metadata path is ever asked.

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// metaFake serves a connection's model list and counts every request.
// The metadata paths (/model/info, /api/show, /models) answer 500: a
// listing that asks one of them fails loudly instead of quietly.
type metaFake struct {
	mu    sync.Mutex
	mode  string
	calls map[string]int
}

func (f *metaFake) handle(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.mu.Lock()
	mode := f.mode
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[r.URL.Path]++
	f.mu.Unlock()
	switch r.URL.Path {
	case "/model/info", "/api/show", "/models":
		w.WriteHeader(http.StatusInternalServerError)
	case "/v1/models":
		switch mode {
		case "ollama-tags":
			http.NotFound(w, r)
		case "mlx":
			// mlx-serve's real shape: most entries carry the server's own
			// "capabilities" array; one model carries none at all (mlx-serve
			// reports them only for some models/states).
			_, _ = w.Write([]byte(`{"data":[` +
				`{"id":"chat-model","capabilities":["chat","tool_use"]},` +
				`{"id":"image-model","capabilities":["image"]},` +
				`{"id":"nocaps-model"}]}`))
		case "evil":
			// A capabilities word with markup and control characters: the
			// hint must reach the browser as one safe line.
			_, _ = w.Write([]byte(`{"data":[{"id":"x-model","display_name":"<b>\u001b[31mX","capabilities":["<b>\u001b[31mImage"]}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"chat-model"},{"id":"image-model"}]}`))
		}
	case "/api/tags":
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"},{"name":"plainmodel"}]}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *metaFake) setMode(m string) {
	f.mu.Lock()
	f.mode = m
	f.mu.Unlock()
}

func (f *metaFake) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

func (f *metaFake) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.calls {
		out = append(out, p)
	}
	return out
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
	f := &metaFake{}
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

// A listing asks the provider for its list. A litellm connection also asks
// /model/info once per listing for the prices it reports (ADR-0030) - best
// effort, and the only metadata call a listing makes: no /api/show, no
// OpenRouter /models (its prices ride the list itself), and no other type
// asks for anything beside its list.
func TestListingAsksNoMetadata(t *testing.T) {
	ts, f := metaTestSetup(t,
		Provider{Name: "lit", Type: "litellm", URL: "http://llm.lan:8080"},
		Provider{Name: "mlx", Type: "omlx", URL: "http://llm.lan:8080"},
		Provider{Name: "oll", Type: "ollama", URL: "http://llm.lan:8080"},
		Provider{Name: "router", Type: "openrouter", URL: "http://llm.lan:8080"},
		Provider{Name: "plain", Type: "other", URL: "http://llm.lan:8080"},
	)
	for _, name := range []string{"lit", "mlx", "oll", "router", "plain"} {
		for _, view := range []string{"", "?view=manage"} {
			if code, out := askModels(t, ts, name); code != http.StatusOK {
				t.Fatalf("%s%s: %d %v", name, view, code, out)
			}
		}
	}
	// Ollama's list falls back to /api/tags when /v1/models is missing;
	// everything else answers at /v1/models.
	f.setMode("ollama-tags")
	if code, out := askModels(t, ts, "oll"); code != http.StatusOK || len(idsOf(t, out)) != 2 {
		t.Fatalf("ollama tags: %d %v", code, out)
	}
	// The two litellm listings each asked /model/info once for prices;
	// nothing else asks for metadata, and no type asks twice for its list.
	if n := f.count("/model/info"); n != 2 {
		t.Errorf("/model/info was asked %d times, want the two litellm listings: %v", n, f.paths())
	}
	for _, p := range []string{"/api/show", "/models"} {
		if n := f.count(p); n != 0 {
			t.Errorf("%s was asked %d times: %v", p, n, f.paths())
		}
	}
}

// The capabilities word rides along as the hint: a chat model and a
// model the server says nothing about wear no chip, an image model wears
// "image". The capabilities themselves never leave the Control Center.
func TestKindHintFromCapabilities(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("mlx")
	var out struct {
		Models []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Kind  string `json:"kind"`
		} `json:"models"`
	}
	code := ts.do(http.MethodPost, "/api/providers/mlx/models?view=manage", nil, &out)
	if code != http.StatusOK {
		t.Fatalf("manage view: %d %v", code, out)
	}
	want := map[string]string{"chat-model": "", "image-model": "image", "nocaps-model": ""}
	if len(out.Models) != len(want) {
		t.Fatalf("manage list = %+v, want every listed model", out.Models)
	}
	for _, m := range out.Models {
		w, ok := want[m.ID]
		if !ok {
			t.Errorf("unexpected entry %q", m.ID)
			continue
		}
		if m.Kind != w {
			t.Errorf("%q kind = %q, want %q", m.ID, m.Kind, w)
		}
	}
	// The hint is the same in the pickers view, and the raw capabilities
	// are in neither.
	rec := ts.rawJSON(http.MethodPost, "/api/providers/mlx/models", nil)
	if strings.Contains(rec.Body.String(), "capabilities") || strings.Contains(rec.Body.String(), "tool_use") {
		t.Errorf("the capabilities reached the browser: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"kind":"image"`) {
		t.Errorf("the pickers view lost the hint: %s", rec.Body.String())
	}
}

// A server's word for a model is the server's, not ours: the hint reaches
// the browser as one safe line, never as markup or control characters.
func TestKindHintIsSafe(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "llm", Type: "litellm", URL: "http://llm.lan:8080"})
	f.setMode("evil")
	var out struct {
		Models []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Kind  string `json:"kind"`
		} `json:"models"`
	}
	if code := ts.do(http.MethodPost, "/api/providers/llm/models?view=manage", nil, &out); code != http.StatusOK {
		t.Fatalf("manage view: %d", code)
	}
	if len(out.Models) != 1 {
		t.Fatalf("models = %+v", out.Models)
	}
	m := out.Models[0]
	// The hint is the server's word made safe: markup gone, control
	// characters shown as text. The label keeps its markup as text (the
	// UI builds text nodes) but never a control character.
	if m.Kind == "" || strings.ContainsAny(m.Kind, "\x1b<>") {
		t.Errorf("the hint reached the browser unsafely: %q", m.Kind)
	}
	if strings.ContainsAny(m.Label, "\x1b") {
		t.Errorf("the label reached the browser unsafely: %q", m.Label)
	}
}

// The manage view lists everything the server answered (the Models
// table wears a switch for all of them); the pickers view is that list
// minus the connection's hide list.
func TestManageViewListsEverything(t *testing.T) {
	ts, f := metaTestSetup(t, Provider{Name: "mlx", Type: "litellm", URL: "http://llm.lan:8080",
		HiddenModels: []string{"image-model"}})
	f.setMode("mlx")
	var manage struct {
		Models []map[string]any `json:"models"`
	}
	code := ts.do(http.MethodPost, "/api/providers/mlx/models?view=manage", nil, &manage)
	if code != http.StatusOK {
		t.Fatalf("manage view: %d %v", code, manage)
	}
	ids := make([]string, 0, len(manage.Models))
	for _, m := range manage.Models {
		ids = append(ids, m["id"].(string))
		for _, dead := range []string{"dropped", "hidden", "reason"} {
			if _, ok := m[dead]; ok {
				t.Errorf("the manage view still wears %q: %v", dead, m)
			}
		}
	}
	if strings.Join(ids, ",") != "chat-model,image-model,nocaps-model" {
		t.Errorf("manage ids = %v, want every listed model in order", ids)
	}
	code, pick := askModels(t, ts, "mlx")
	if code != http.StatusOK {
		t.Fatalf("picker view: %d %v", code, pick)
	}
	if got := strings.Join(idsOf(t, pick), ","); got != "chat-model,nocaps-model" {
		t.Errorf("picker ids = %s, want the list minus the hidden model", got)
	}
}

// The blank-row regression, from the server side: no provider answer -
// however malformed - makes either view carry an entry with an empty or
// missing id. A model whose id is not sane is dropped; an answer that is
// not a model list fails as a whole (a 502 the page wears as "the
// connection did not answer"), never as a blank row.
func TestProviderAnswersNeverYieldBlankIDs(t *testing.T) {
	shapes := []struct {
		name string
		list string
		bad  bool // the whole answer must fail, not list
	}{
		{"id-null", `{"data":[{"id":null,"display_name":"x"}]}`, false},
		{"id-empty", `{"data":[{"id":"","display_name":"x"}]}`, false},
		{"id-spaces", `{"data":[{"id":" my model "}]}`, false},
		{"id-unicode", `{"data":[{"id":"модель"}]}`, false},
		{"id-long", `{"data":[{"id":"` + strings.Repeat("x", 200) + `"}]}`, false},
		{"id-number", `{"data":[{"id":42}]}`, true},
		{"data-object", `{"data":{"a":1}}`, true},
		{"sane-and-mad", `{"data":[{"id":"ok-model"},{"id":null},{"id":""}]}`, false},
		{"dup-ids", `{"data":[{"id":"x"},{"id":"x"},{"id":"y"}]}`, false},
		{"models-fallback", `{"models":[{"name":"ollama-1"}]}`, false},
		{"caps-variants", `{"data":[{"id":"a","capabilities":[]},{"id":"b","capabilities":["CHAT"]},{"id":"c","capabilities":null}]}`, false},
	}
	for _, sh := range shapes {
		t.Run(sh.name, func(t *testing.T) {
			ts := newTestServer(t)
			fakeProvider(t, ts, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = w.Write([]byte(sh.list))
					return
				}
				http.NotFound(w, r)
			})
			if code := ts.do(http.MethodPut, "/api/providers", Catalog{Providers: []Provider{
				{Name: "p", Type: "litellm", URL: "http://llm.lan:8080"},
			}}, nil); code != http.StatusOK {
				t.Fatalf("PUT: %d", code)
			}
			for _, view := range []string{"", "?view=manage"} {
				rec := ts.rawJSON(http.MethodPost, "/api/providers/p/models"+view, nil)
				if sh.bad {
					if rec.Code != http.StatusBadGateway {
						t.Errorf("view %q: %d, want a 502: %s", view, rec.Code, rec.Body.String())
					}
					continue
				}
				if rec.Code != http.StatusOK {
					t.Fatalf("view %q: %d %s", view, rec.Code, rec.Body.String())
				}
				var out struct {
					Models []json.RawMessage `json:"models"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatalf("view %q: %v", view, err)
				}
				for _, raw := range out.Models {
					var m map[string]any
					if err := json.Unmarshal(raw, &m); err != nil {
						t.Fatalf("view %q: entry %s", view, raw)
					}
					id, ok := m["id"].(string)
					if !ok || id == "" {
						t.Errorf("BLANK ID view %q: %s", view, raw)
					}
				}
			}
		})
	}
}

// hiddenModels: hidden models vanish from the pickers view (the manage
// view still lists them, so its switch can bring them back), a harness
// that uses one keeps working, and an unknown hidden name is refused
// when the providers are saved.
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
	if ids := idsOf(t, out); len(ids) != 1 || ids[0] != "chat-model" {
		t.Errorf("hidden model still offered: %v", ids)
	}
	// The manage view still lists it (its switch turns it back on).
	var manage struct {
		Models []map[string]any `json:"models"`
	}
	if code := ts.do(http.MethodPost, "/api/providers/llm/models?view=manage", nil, &manage); code != http.StatusOK {
		t.Fatalf("manage: %d", code)
	}
	if len(manage.Models) != 2 {
		t.Errorf("manage view = %v, want both listed models", manage.Models)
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
