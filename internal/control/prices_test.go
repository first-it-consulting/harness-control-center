package control

import (
	"context"
	"net/http"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
)

// TestResolvePrices is the first-hit-wins order: the person's override on
// the connection that names it (connections in their file order), then the
// price a provider reports, then a connection marked free - free only for
// the models its last listing said it offers. A model nothing prices wears
// no price, not a zero.
func TestResolvePrices(t *testing.T) {
	c := &Catalog{Providers: []Provider{
		{Name: "one", Type: "litellm", Prices: map[string]budget.Price{"shared": {InputPerMTok: 3, OutputPerMTok: 15}}},
		{Name: "two", Type: "openrouter", Prices: map[string]budget.Price{"shared": {InputPerMTok: 1, OutputPerMTok: 2}}},
		{Name: "free", Type: "ollama", Free: true},
	}}
	cache := map[string]priceCache{
		"one": {
			ids:    map[string]bool{"shared": true, "only-one": true},
			prices: map[string]budget.Price{"reported": {InputPerMTok: 2, OutputPerMTok: 8}},
		},
		"two": {
			ids:    map[string]bool{"shared": true},
			prices: map[string]budget.Price{"reported": {InputPerMTok: 9, OutputPerMTok: 9}},
		},
		"free": {ids: map[string]bool{"local-model": true}},
	}
	got := resolvePrices(c, cache)
	// Only the models a price can be said of: the override, the reported
	// price and the free connection's listing. A model a connection lists
	// without a price is not in the table at all.
	if len(got) != 3 {
		t.Fatalf("resolved %d models, want 3: %+v", len(got), got)
	}
	byModel := map[string]ResolvedPrice{}
	for _, r := range got {
		byModel[r.Model] = r
	}
	// The override on "one" (first in the file) wins over "two"'s override.
	if r := byModel["shared"]; r.Price == nil || *r.Price != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) || r.Source != "you" {
		t.Errorf("shared = %+v, want the first connection's override", r)
	}
	// The reported price of the connection that reports it first in the
	// file, with its word.
	if r := byModel["reported"]; r.Price == nil || *r.Price != (budget.Price{InputPerMTok: 2, OutputPerMTok: 8}) || r.Source != sourceLiteLLM {
		t.Errorf("reported = %+v, want one's report", r)
	}
	// Free wears a price of nothing, and only for the models the free
	// connection lists.
	if r := byModel["local-model"]; !r.Free || r.Price != nil {
		t.Errorf("local-model = %+v, want free", r)
	}
	if _, ok := byModel["only-one"]; ok {
		t.Error("a model a connection lists without a price is in the table")
	}
	// The order is the model names, so a push is deterministic.
	for i := 1; i < len(got); i++ {
		if got[i-1].Model > got[i].Model {
			t.Fatalf("not ordered: %s before %s", got[i-1].Model, got[i].Model)
		}
	}
}

// TestLiteLLMPrices reads a /model/info answer: per-token costs multiplied
// to per million, and every entry the bounds refuse skipped without taking
// its neighbours with it.
func TestLiteLLMPrices(t *testing.T) {
	body := []byte(`{"data":[
		{"model_name":"good","model_info":{"input_cost_per_token":3e-6,"output_cost_per_token":1.5e-5}},
		{"model_name":"negative","model_info":{"input_cost_per_token":-1,"output_cost_per_token":1e-6}},
		{"model_name":"absurd","model_info":{"input_cost_per_token":1e-3,"output_cost_per_token":1e-6}},
		{"model_name":"half","model_info":{"input_cost_per_token":2e-6}},
		{"model_name":"bad id","model_info":{"input_cost_per_token":2e-6,"output_cost_per_token":2e-6}},
		{"model_name":"","model_info":{"input_cost_per_token":2e-6,"output_cost_per_token":2e-6}}
	]}`)
	got := litellmPrices(body)
	if len(got) != 1 {
		t.Fatalf("litellmPrices = %+v, want only the good entry", got)
	}
	if p := got["good"]; p != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) {
		t.Errorf("good = %+v, want 3 / 15", p)
	}
	if got := litellmPrices([]byte(`not json`)); got != nil {
		t.Errorf("a malformed answer parsed: %+v", got)
	}
}

// TestOpenRouterPrices reads a model list's pricing strings the same way.
func TestOpenRouterPrices(t *testing.T) {
	body := []byte(`{"data":[
		{"id":"good","pricing":{"prompt":"3e-6","completion":"1.5e-5"}},
		{"id":"null","pricing":{"prompt":"3e-6","completion":null}},
		{"id":"garbage","pricing":{"prompt":"free","completion":"1e-6"}},
		{"id":"absurd","pricing":{"prompt":"1e-3","completion":"1e-6"}},
		{"id":"nopricing","pricing":null}
	]}`)
	got := openRouterPrices(body)
	if len(got) != 1 {
		t.Fatalf("openRouterPrices = %+v, want only the good entry", got)
	}
	if p := got["good"]; p != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) {
		t.Errorf("good = %+v, want 3 / 15", p)
	}
}

// TestFetchPricesRidesTheListing is the price call's promise: OpenRouter's
// prices wear the list itself, LiteLLM's answer one /model/info beside it,
// and a /model/info that is missing, refused or malformed leaves the
// listing whole with no price.
func TestFetchPricesRidesTheListing(t *testing.T) {
	ts := newTestServer(t)
	mode := "litellm-ok"
	fakeProvider(t, ts, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"m1"},{"id":"m2"}]}`))
		case "/model/info":
			switch mode {
			case "litellm-ok":
				_, _ = w.Write([]byte(`{"data":[{"model_name":"m1","model_info":{"input_cost_per_token":3e-6,"output_cost_per_token":1.5e-5}}]}`))
			case "litellm-404":
				w.WriteHeader(http.StatusNotFound)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ask := func(p Provider) ([]ProviderModel, map[string]budget.Price) {
		models, reported, err := ts.s.fetchModelsWith(context.Background(), p, "", "")
		if err != nil {
			t.Fatalf("listing failed: %v", err)
		}
		return models, reported
	}

	models, reported := ask(Provider{Name: "x", Type: "litellm", URL: "http://llm.lan:8080"})
	if len(models) != 2 {
		t.Fatalf("litellm listing = %+v", models)
	}
	if models[0].Price == nil || *models[0].Price != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) || models[0].PriceSource != sourceLiteLLM {
		t.Errorf("m1 = %+v, want the reported price", models[0])
	}
	if models[1].Price != nil || models[1].PriceSource != "" {
		t.Errorf("m2 = %+v, want no price", models[1])
	}
	if p, ok := reported["m1"]; !ok || p != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) {
		t.Errorf("reported = %+v", reported)
	}

	for _, m := range []string{"litellm-404", "litellm-500"} {
		mode = m // the handler reads the outer mode, not this loop's
		models, reported = ask(Provider{Name: "x", Type: "litellm", URL: "http://llm.lan:8080"})
		if len(models) != 2 || len(reported) != 0 || models[0].Price != nil {
			t.Errorf("%s: listing = %+v reported = %+v, want the list whole and no price", mode, models, reported)
		}
	}

	mode = "openrouter"
	fakeProvider(t, ts, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","pricing":{"prompt":"3e-6","completion":"1.5e-5"}},{"id":"m2"}]}`))
	})
	models, reported = ask(Provider{Name: "x", Type: "openrouter", URL: "http://llm.lan:8080"})
	if len(models) != 2 || models[0].Price == nil || models[0].PriceSource != sourceOpenRouter || models[1].Price != nil || len(reported) != 1 {
		t.Errorf("openrouter = %+v reported = %+v", models, reported)
	}
}

// TestPriceKnowledge is the push's restraint: a Control Center that knows
// no price pushes nothing, so it does not wipe what runners hold; a listing
// with no prices in it is not knowledge.
func TestPriceKnowledge(t *testing.T) {
	empty := map[string]priceCache{}
	if priceKnowledge(&Catalog{}, empty) {
		t.Error("an empty catalog and no cache is knowledge")
	}
	if priceKnowledge(&Catalog{Providers: []Provider{{Name: "a", Type: "other"}}},
		map[string]priceCache{"a": {ids: map[string]bool{"m": true}}}) {
		t.Error("a listing with no prices is knowledge")
	}
	if !priceKnowledge(&Catalog{Providers: []Provider{{Name: "a", Type: "other", Prices: map[string]budget.Price{"m": {}}}}}, empty) {
		t.Error("an override is not knowledge")
	}
	if !priceKnowledge(&Catalog{Providers: []Provider{{Name: "a", Type: "ollama", Free: true}}}, empty) {
		t.Error("a free connection is not knowledge")
	}
	if !priceKnowledge(&Catalog{}, map[string]priceCache{"a": {prices: map[string]budget.Price{"m": {}}}}) {
		t.Error("a reported price is not knowledge")
	}
}

// TestPriceTableWearsFreeAsZero is the pushed shape: a reported or
// overridden price as itself, a free model as a price of nothing, and an
// unpriced model not in the table at all.
func TestPriceTableWearsFreeAsZero(t *testing.T) {
	got := priceTable([]ResolvedPrice{
		{Model: "priced", Price: &budget.Price{InputPerMTok: 3, OutputPerMTok: 15}},
		{Model: "free", Free: true},
		{Model: "none"},
	})
	if len(got) != 2 || got["priced"] != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) || got["free"] != (budget.Price{}) {
		t.Fatalf("priceTable = %+v", got)
	}
}

// TestSamePricing is the push's skip: a runner that already wears the
// table is left alone, one that differs is pushed.
func TestSamePricing(t *testing.T) {
	a := map[string]budget.Price{"m": {InputPerMTok: 3, OutputPerMTok: 15}}
	if !samePricing(a, map[string]budget.Price{"m": {InputPerMTok: 3, OutputPerMTok: 15}}) {
		t.Error("equal tables differ")
	}
	if samePricing(a, nil) || samePricing(a, map[string]budget.Price{"m": {}}) ||
		samePricing(a, map[string]budget.Price{"m": {InputPerMTok: 3, OutputPerMTok: 15}, "n": {}}) {
		t.Error("differing tables read as equal")
	}
}

// FuzzProviderPrices feeds the two provider price answers through their
// parsers: a hostile or malformed body must never panic, and must never
// yield a price the parsers' own bounds refuse.
func FuzzProviderPrices(f *testing.F) {
	f.Add([]byte(`{"data":[{"model_name":"m","model_info":{"input_cost_per_token":3e-6,"output_cost_per_token":1.5e-5}}]}`))
	f.Add([]byte(`{"data":[{"model_name":"m","model_info":{"input_cost_per_token":-1,"output_cost_per_token":"x"}}]}`))
	f.Add([]byte(`{"data":[{"id":"m","pricing":{"prompt":"3e-6","completion":null}}]}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"data":null}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		for _, p := range litellmPrices(body) {
			checkFuzzPrice(t, p)
		}
		for _, p := range openRouterPrices(body) {
			checkFuzzPrice(t, p)
		}
	})
}

func checkFuzzPrice(t *testing.T, p budget.Price) {
	t.Helper()
	if !sanePrice(p.InputPerMTok) || !sanePrice(p.OutputPerMTok) {
		t.Fatalf("a price out of bounds survived the parser: %v", p)
	}
}
