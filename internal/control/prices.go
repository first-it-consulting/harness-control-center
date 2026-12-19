package control

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// Model prices (ADR-0030): what a model costs per million tokens, so the
// runner's budget meter can say what today's runs cost and stop them at
// their budget. A price is a number the Control Center resolves and the
// runner enforces; it never changes what an agent may reach.
//
// Four sources, first hit wins per model: the manual override the person
// sets on the Models page (models.yaml, per connection and model), the
// price the provider itself reports (LiteLLM's /model/info or OpenRouter's
// model list, fetched with the listing and never stored), a connection
// marked free (it runs on the person's own hardware, so its models cost
// nothing), and nothing at all - a model with no price is metered in
// tokens only.

// maxModelPrice bounds a price in USD per million tokens. Nothing real
// costs this much; a provider answer above it is a wrong answer and is
// ignored rather than stored.
const maxModelPrice = 1000.0

// The sources a provider can report a price from, as the price's word.
const (
	sourceLiteLLM    = "litellm"
	sourceOpenRouter = "openrouter"
)

// sanePrice reports whether p is a price worth keeping: a finite number
// of dollars per million tokens, at or above zero and below the bound. A
// negative, NaN, infinite or absurd price is a wrong answer, not a price.
func sanePrice(p float64) bool {
	return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p < maxModelPrice
}

// litellmPrices reads a LiteLLM /model/info answer: one entry per model,
// its name at the top level and its per-token costs under model_info.
// The costs are per token, so they are multiplied to per million. An
// entry without a name, or with a cost that is not a sane price, is
// skipped: a price is never a reason to drop a model.
func litellmPrices(body []byte) map[string]budget.Price {
	var info struct {
		Data []struct {
			ModelName string `json:"model_name"`
			ModelInfo struct {
				InputCostPerToken  *float64 `json:"input_cost_per_token"`
				OutputCostPerToken *float64 `json:"output_cost_per_token"`
			} `json:"model_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return nil
	}
	out := map[string]budget.Price{}
	for _, e := range info.Data {
		if e.ModelName == "" || !modelIDSane(e.ModelName) {
			continue
		}
		if e.ModelInfo.InputCostPerToken == nil || e.ModelInfo.OutputCostPerToken == nil {
			continue
		}
		in, outC := *e.ModelInfo.InputCostPerToken*perMTok, *e.ModelInfo.OutputCostPerToken*perMTok
		if !sanePrice(in) || !sanePrice(outC) {
			continue
		}
		out[e.ModelName] = budget.Price{InputPerMTok: in, OutputPerMTok: outC}
	}
	return out
}

// openRouterPrices reads an OpenRouter model list answer: each entry's
// pricing holds per-token costs as strings. As above: sane or skipped.
func openRouterPrices(body []byte) map[string]budget.Price {
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt     *string `json:"prompt"`
				Completion *string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil
	}
	out := map[string]budget.Price{}
	for _, e := range list.Data {
		if e.ID == "" || !modelIDSane(e.ID) || e.Pricing.Prompt == nil || e.Pricing.Completion == nil {
			continue
		}
		in, err1 := strconv.ParseFloat(*e.Pricing.Prompt, 64)
		outC, err2 := strconv.ParseFloat(*e.Pricing.Completion, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		in, outC = in*perMTok, outC*perMTok
		if !sanePrice(in) || !sanePrice(outC) {
			continue
		}
		out[e.ID] = budget.Price{InputPerMTok: in, OutputPerMTok: outC}
	}
	return out
}

// perMTok turns a per-token cost into a per-million-tokens one.
const perMTok = 1e6

// priceCache holds what one provider last listed: the model ids it
// offered and the prices it reported with them. In memory only - a
// restart forgets, and the next listing fills it again. A connection that
// was never listed, or that reports no prices, wears an empty entry.
type priceCache struct {
	ids    map[string]bool
	prices map[string]budget.Price
}

// ResolvedPrice is one model's price as the Control Center resolved it:
// the price to push and enforce, or free (a price of nothing), or neither.
// Source is the word for where the price came from - "you" for the
// person's override, the provider's name for a reported price - and empty
// for free and for unpriced.
type ResolvedPrice struct {
	Model  string
	Price  *budget.Price
	Free   bool
	Source string
}

// resolvePrices resolves every model the catalog and the last listings
// know of, first hit wins: the manual override on a connection (the
// connections in their file order), then the price a provider reports,
// then a connection marked free - free for the models that connection
// lists, as its last listing said. The answer is ordered by model name so
// a push is deterministic.
func resolvePrices(c *Catalog, cache map[string]priceCache) []ResolvedPrice {
	ids := map[string]bool{}
	for _, p := range c.Providers {
		for m := range p.Prices {
			ids[m] = true
		}
	}
	for name, pc := range cache {
		for id := range pc.prices {
			ids[id] = true
		}
		for _, p := range c.Providers {
			if p.Name == name && p.Free {
				for id := range pc.ids {
					ids[id] = true
				}
			}
		}
	}
	out := make([]ResolvedPrice, 0, len(ids))
	for id := range ids {
		out = append(out, resolveOne(c, cache, id))
	}
	slices.SortFunc(out, func(a, b ResolvedPrice) int { return strings.Compare(a.Model, b.Model) })
	return out
}

// resolveOne resolves one model id across the connections.
func resolveOne(c *Catalog, cache map[string]priceCache, id string) ResolvedPrice {
	for _, p := range c.Providers {
		if pr, ok := p.Prices[id]; ok && sanePrice(pr.InputPerMTok) && sanePrice(pr.OutputPerMTok) {
			return ResolvedPrice{Model: id, Price: &pr, Source: "you"}
		}
	}
	for _, p := range c.Providers {
		pr, ok := cache[p.Name].prices[id]
		if !ok || !sanePrice(pr.InputPerMTok) || !sanePrice(pr.OutputPerMTok) {
			continue
		}
		src := sourceLiteLLM
		if p.Type == sourceOpenRouter {
			src = sourceOpenRouter
		}
		return ResolvedPrice{Model: id, Price: &pr, Source: src}
	}
	for _, p := range c.Providers {
		if p.Free && cache[p.Name].ids[id] {
			return ResolvedPrice{Model: id, Free: true}
		}
	}
	return ResolvedPrice{Model: id}
}

// priceTable is the resolved prices as the runner's pricing map: free
// models wear a price of nothing, so the runner's meter knows the cost and
// says it is known.
func priceTable(resolved []ResolvedPrice) map[string]budget.Price {
	out := map[string]budget.Price{}
	for _, r := range resolved {
		switch {
		case r.Price != nil:
			out[r.Model] = *r.Price
		case r.Free:
			out[r.Model] = budget.Price{}
		}
	}
	return out
}

// rememberPrices stores what a provider last listed - its model ids and
// the prices it reported - for the next push of the resolved table.
func (s *Server) rememberPrices(name string, models []ProviderModel, reported map[string]budget.Price) {
	pc := priceCache{ids: make(map[string]bool, len(models)), prices: make(map[string]budget.Price, len(reported))}
	for _, m := range models {
		pc.ids[m.ID] = true
	}
	maps.Copy(pc.prices, reported)
	s.priceMu.Lock()
	defer s.priceMu.Unlock()
	if s.priceCache == nil {
		s.priceCache = map[string]priceCache{}
	}
	s.priceCache[name] = pc
}

// priceKnowledge reports whether the Control Center knows anything about
// prices: an override, a free connection, or a reported price from a
// listing. A Control Center that knows nothing pushes nothing, so it does
// not wipe the prices a runner holds from before.
func priceKnowledge(c *Catalog, cache map[string]priceCache) bool {
	for _, p := range c.Providers {
		if len(p.Prices) > 0 || p.Free {
			return true
		}
	}
	for _, pc := range cache {
		if len(pc.prices) > 0 {
			return true
		}
	}
	return false
}

// resolvedPrices is the price table as the catalog and the last listings
// resolve it, nil when the Control Center knows no price at all.
func (s *Server) resolvedPrices() map[string]budget.Price {
	c, err := LoadCatalog(s.modelsPath())
	if err != nil {
		return nil
	}
	// The cache is copied whole under the lock, inner maps included: a
	// listing that arrives while a resolve runs must not be able to change
	// the table under it.
	s.priceMu.Lock()
	cache := make(map[string]priceCache, len(s.priceCache))
	for name, pc := range s.priceCache {
		ids := make(map[string]bool, len(pc.ids))
		maps.Copy(ids, pc.ids)
		prices := make(map[string]budget.Price, len(pc.prices))
		maps.Copy(prices, pc.prices)
		cache[name] = priceCache{ids: ids, prices: prices}
	}
	s.priceMu.Unlock()
	if !priceKnowledge(c, cache) {
		return nil
	}
	return priceTable(resolvePrices(c, cache))
}

// pushPricesLater sends the resolved price table to every runner in the
// background: the change that asked for it answers before the runners
// wear it. A push already running makes this one skip itself; the next
// change or the heartbeat asks again.
func (s *Server) pushPricesLater() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	go func() {
		defer cancel()
		s.pushPrices(ctx)
	}()
}

// pushPrices sends the resolved price table to every runner whose table
// differs from it (ADR-0030), one runner after another. A runner with
// jobs running is left alone - applying settings restarts it, which would
// end them - and wears its last table until a later beat. Runners are
// reached only by initiating, like every other call.
func (s *Server) pushPrices(ctx context.Context) {
	if !s.pushMu.TryLock() {
		return
	}
	defer s.pushMu.Unlock()
	table := s.resolvedPrices()
	if table == nil {
		return
	}
	for _, ref := range s.config().Runners {
		s.pushPricesOne(ctx, ref, table)
	}
}

// pushPricesOne sends the table to one runner: skipped when it already
// wears it (the heartbeat's beat is then a no-op - no write, no reload),
// or when it cannot be reached or asked; the reason is logged, never the
// price. A push never restarts the runner (ADR-0030), so a runner with
// jobs running is pushed like any other: its running jobs keep the price
// they started with.
func (s *Server) pushPricesOne(ctx context.Context, ref RunnerRef, table map[string]budget.Price) {
	c, err := s.client(ref.Name)
	if err != nil {
		s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(err.Error()))
		return
	}
	v, err := c.Settings(ctx)
	if err != nil {
		s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(err.Error()))
		return
	}
	if samePricing(v.Settings.Pricing, table) {
		return
	}
	if ref.SSH != "" {
		body, merr := json.Marshal(table)
		if merr != nil {
			s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(merr.Error()))
			return
		}
		if _, serr := runnerd.SudoSSH(ctx, ref.SSH, nil,
			[]string{"runner", "pricing", "set", "--config", remoteConfig}, body); serr != nil {
			s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(serr.Error()))
			return
		}
	} else {
		// The file is written by the privileged side, as with settings:
		// only the runner on this computer's own config is this Control
		// Center's to rewrite (a socket's answer does not choose which
		// file it rewrites), and the daemon never writes its own - a
		// hardened runner keeps /etc read-only for it.
		if v.Config == "" || v.Config != s.local.config {
			s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", "the runner's config file is not this Control Center's to write")
			return
		}
		if werr := runnerd.ApplyPricing(v.Config, table); werr != nil {
			s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(werr.Error()))
			return
		}
		if err := c.Pricing(ctx, table); err != nil {
			s.log.Warn("prices not pushed", "runner", safetext.LogField(ref.Name), "err", safetext.String(err.Error()))
			return
		}
	}
	s.log.Info("prices pushed", "runner", safetext.LogField(ref.Name), "models", len(table))
}

// samePricing reports whether two pricing tables hold the same prices.
func samePricing(a, b map[string]budget.Price) bool {
	if len(a) != len(b) {
		return false
	}
	for m, p := range a {
		q, ok := b[m]
		if !ok || p != q {
			return false
		}
	}
	return true
}
