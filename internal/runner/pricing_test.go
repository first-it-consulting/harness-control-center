package runner

import (
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// TestSetPricingWearsWithoutARestart is ADR-0030 on the runner's side: a
// table pushed after the start is worn from the next job, and the table
// the runner started with is gone from what it wears. A nil table wears
// nothing at all.
func TestSetPricingWearsWithoutARestart(t *testing.T) {
	r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base"},
		Pricing: map[string]budget.Price{"started": {InputPerMTok: 1, OutputPerMTok: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	started := &spec.Harness{Spec: spec.Spec{Model: &spec.Model{Name: "started"}}}
	if p := r.price(started); p == nil || *p != (budget.Price{InputPerMTok: 1, OutputPerMTok: 2}) {
		t.Fatalf("the started table is not worn: %+v", p)
	}
	r.SetPricing(map[string]budget.Price{"pushed": {InputPerMTok: 3, OutputPerMTok: 15}})
	if p := r.price(started); p != nil {
		t.Errorf("the table the runner started with is still worn: %+v", p)
	}
	pushed := &spec.Harness{Spec: spec.Spec{Model: &spec.Model{Name: "pushed"}}}
	if p := r.price(pushed); p == nil || *p != (budget.Price{InputPerMTok: 3, OutputPerMTok: 15}) {
		t.Errorf("the pushed table is not worn: %+v", p)
	}
	r.SetPricing(nil)
	if p := r.price(pushed); p != nil {
		t.Errorf("a nil table still wears a price: %+v", p)
	}
}
