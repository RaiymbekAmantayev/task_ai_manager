// Package ai is the optional AI layer (spec §20–24): provider abstraction, model router,
// budget reservation/settlement, processing queue, circuit breaker and Fallback Mode.
// The core platform never depends on this package being available.
package ai

import (
	"unicode/utf8"

	"github.com/google/uuid"
)

// Money is stored as micro-USD (1 USD = 1_000_000) to avoid floating point errors.
const MicroUSD = 1_000_000

// Pricing is one effective price row of ai_model_pricing (per 1M tokens, micro-USD).
type Pricing struct {
	ID                uuid.UUID `db:"id" json:"id"`
	ModelID           string    `db:"model_id" json:"model_id"`
	InputPerMTok      int64     `db:"input_per_mtok_micro_usd" json:"input_per_mtok_micro_usd"`
	OutputPerMTok     int64     `db:"output_per_mtok_micro_usd" json:"output_per_mtok_micro_usd"`
	CacheWritePerMTok *int64    `db:"cache_write_per_mtok_micro_usd" json:"cache_write_per_mtok_micro_usd"`
	CacheReadPerMTok  *int64    `db:"cache_read_per_mtok_micro_usd" json:"cache_read_per_mtok_micro_usd"`
}

// Usage is the token usage reported by the provider. InputTokens excludes cache reads/writes,
// which are billed separately (spec §22.8).
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
}

// tokCost = ceil(tokens / 1_000_000 * pricePerMTok) in micro-USD. Rounding up never under-counts.
func tokCost(tokens int, perMTok int64) int64 {
	if tokens <= 0 || perMTok <= 0 {
		return 0
	}
	n := int64(tokens) * perMTok
	return (n + 999_999) / 1_000_000
}

// Breakdown is the cost split by billing category.
type Breakdown struct {
	Input      int64 `json:"input_micro_usd"`
	Output     int64 `json:"output_micro_usd"`
	CacheWrite int64 `json:"cache_write_micro_usd"`
	CacheRead  int64 `json:"cache_read_micro_usd"`
	Total      int64 `json:"total_micro_usd"`
}

// Cost applies the formula of spec §22.8: input and output tokens are priced separately;
// cache write/read use their own prices (falling back to the input price when unknown).
func (p Pricing) Cost(u Usage) Breakdown {
	b := Breakdown{
		Input:  tokCost(u.InputTokens, p.InputPerMTok),
		Output: tokCost(u.OutputTokens, p.OutputPerMTok),
	}
	cw, cr := p.InputPerMTok, p.InputPerMTok
	if p.CacheWritePerMTok != nil {
		cw = *p.CacheWritePerMTok
	}
	if p.CacheReadPerMTok != nil {
		cr = *p.CacheReadPerMTok
	}
	b.CacheWrite = tokCost(u.CacheWriteTokens, cw)
	b.CacheRead = tokCost(u.CacheReadTokens, cr)
	b.Total = b.Input + b.Output + b.CacheWrite + b.CacheRead
	return b
}

// Estimate is the pre-execution upper bound: estimated input plus the full output limit (spec §22.9).
func (p Pricing) Estimate(inputTokens, maxOutputTokens int) int64 {
	return p.Cost(Usage{InputTokens: inputTokens, OutputTokens: maxOutputTokens}).Total
}

// EstimateTokens is a deliberately conservative token estimate (≈3 characters per token,
// which over-estimates both English and Cyrillic text) plus a 10% margin.
func EstimateTokens(s string) int {
	n := utf8.RuneCountInString(s)
	t := n/3 + 1
	return t + t/10
}

// USD converts micro-USD to dollars for display.
func USD(micro int64) float64 { return float64(micro) / MicroUSD }
