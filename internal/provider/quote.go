package provider

import "math"

// Quote is an immutable rate snapshot for a single reported usage event.
// If a used rate is missing, USD is a subtotal and Known is false.
type Quote struct {
	USD             float64 `json:"usd"`
	Known           bool    `json:"known"`
	Source          string  `json:"source"`
	Tier            string  `json:"tier"`
	AboveTokens     int     `json:"above_tokens,omitempty"`
	InputPer1M      float64 `json:"input_per_1m"`
	OutputPer1M     float64 `json:"output_per_1m"`
	CacheReadPer1M  float64 `json:"cache_read_per_1m"`
	CacheWritePer1M float64 `json:"cache_write_per_1m"`
}

// Valid checks the normalized provider receipt. Cache counts are disjoint
// subsets of total input and reasoning tokens are a subset of total output.
func (u Usage) Valid() bool {
	return u.InputTokens >= 0 && u.OutputTokens >= 0 &&
		u.CacheReadInputTokens >= 0 && u.CacheReadInputTokens <= u.InputTokens &&
		u.CacheCreationInputTokens >= 0 && u.CacheCreationInputTokens <= u.InputTokens-u.CacheReadInputTokens &&
		u.ReasoningTokens >= 0 && u.ReasoningTokens <= u.OutputTokens
}

// QuoteUsage selects the whole-request rate from total prompt occupancy.
func QuoteUsage(p Provider, model string, u Usage) Quote {
	if p == nil || model == "" || !u.Valid() {
		return Quote{Source: "unknown"}
	}
	if builtin, ok := p.(catalogProvider); ok {
		o := builtin.metadata().overrides[model]
		if validRate(o.InputPer1M) && validRate(o.OutputPer1M) {
			return quoteRates(p, model, u, "config", 0, rateSet{Input: o.InputPer1M, Output: o.OutputPer1M})
		}
		if row, source := lookupCatalog(p.Slug(), model); source != "" {
			rates, above := row.Cost.rateSet, 0
			for _, threshold := range row.Cost.Tiers {
				if u.InputTokens <= threshold.Tier.Size {
					break
				}
				rates, above = threshold.rateSet, threshold.Tier.Size
			}
			q := quoteRates(p, model, u, source, above, rates)
			// The public catalog lists these models' off-peak rates. A
			// completion receipt lacks the vendor's tariff/holiday decision.
			if p.Slug() == "deepseek" || p.Slug() == "minimax" && model == "DeepSeek-Flash" {
				q.Tier = "off-peak estimate"
			}
			return q
		}
	}
	// A gateway may reuse a built-in slug. Only the actual adapter can
	// identify local inference or billing handled by another service.
	source := "provider"
	if s, ok := p.(interface{ PricingSource() string }); ok {
		switch kind := s.PricingSource(); kind {
		case "subscription", "service":
			return Quote{Source: kind}
		case "local":
			return Quote{Source: "local", Known: true}
		case "config":
			source = "config"
		}
	}
	in, out := p.Pricing(model)
	if in < 0 || out < 0 || in == 0 && out == 0 {
		return Quote{Source: "unknown"}
	}
	return quoteRates(p, model, u, source, 0, rateSet{Input: in, Output: out})
}

func quoteRates(p Provider, model string, u Usage, source string, above int, rates rateSet) Quote {
	read, write := defaultCacheRates(p, model)
	q := Quote{
		Known:  (rates.Input > 0 || u.InputTokens == 0) && (rates.Output > 0 || u.OutputTokens == 0),
		Source: source, Tier: "standard", AboveTokens: above,
		InputPer1M: rates.Input, OutputPer1M: rates.Output, CacheReadPer1M: rates.Input * read, CacheWritePer1M: rates.Input * write,
	}
	if above > 0 {
		q.Tier = "long context"
	}
	if rates.Read != nil {
		q.CacheReadPer1M = *rates.Read
	}
	if rates.Write != nil {
		q.CacheWritePer1M = *rates.Write
	}
	// Reasoning and cache creation/read counts are subsets of the totals.
	fresh := u.InputTokens - u.CacheReadInputTokens - u.CacheCreationInputTokens
	q.USD = (float64(fresh)*q.InputPer1M + float64(u.CacheReadInputTokens)*q.CacheReadPer1M +
		float64(u.CacheCreationInputTokens)*q.CacheWritePer1M + float64(u.OutputTokens)*q.OutputPer1M) / 1e6
	if math.IsNaN(q.USD) || math.IsInf(q.USD, 0) {
		return Quote{Source: "unknown"}
	}
	return q
}
