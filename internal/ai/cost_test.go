package ai

import "testing"

func ptr(v int64) *int64 { return &v }

func TestCostUsesSeparateInputAndOutputPrices(t *testing.T) {
	sonnet := Pricing{InputPerMTok: 3_000_000, OutputPerMTok: 15_000_000}
	// 1M input at $3 + 1M output at $15 = $18.
	if got := sonnet.Cost(Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}).Total; got != 18_000_000 {
		t.Fatalf("1M/1M = %d, want 18000000", got)
	}
	// 10k input = $0.03, 2k output = $0.03 → $0.06.
	b := sonnet.Cost(Usage{InputTokens: 10_000, OutputTokens: 2_000})
	if b.Input != 30_000 || b.Output != 30_000 || b.Total != 60_000 {
		t.Fatalf("10k/2k = %+v", b)
	}
	// Same tokens must not cost the same for input and output.
	if sonnet.Cost(Usage{InputTokens: 1000}).Total == sonnet.Cost(Usage{OutputTokens: 1000}).Total {
		t.Fatal("input and output priced identically")
	}
	opus := Pricing{InputPerMTok: 15_000_000, OutputPerMTok: 75_000_000}
	if got := opus.Cost(Usage{InputTokens: 100_000, OutputTokens: 10_000}).Total; got != 1_500_000+750_000 {
		t.Fatalf("opus = %d", got)
	}
}

func TestCostRoundsUpAndHandlesCache(t *testing.T) {
	p := Pricing{InputPerMTok: 3_000_000, OutputPerMTok: 15_000_000, CacheWritePerMTok: ptr(3_750_000), CacheReadPerMTok: ptr(300_000)}
	// 1 input token = 3 micro-USD exactly; 1 cache-read token = 0.3 → rounds up to 1.
	b := p.Cost(Usage{InputTokens: 1, CacheReadTokens: 1, CacheWriteTokens: 1000})
	if b.Input != 3 || b.CacheRead != 1 || b.CacheWrite != 3750 {
		t.Fatalf("breakdown %+v", b)
	}
	// Missing cache prices fall back to input price.
	q := Pricing{InputPerMTok: 1_000_000, OutputPerMTok: 1_000_000}
	if q.Cost(Usage{CacheReadTokens: 1_000_000}).CacheRead != 1_000_000 {
		t.Fatal("cache fallback")
	}
	if p.Cost(Usage{}).Total != 0 {
		t.Fatal("zero usage must cost zero")
	}
}

func TestEstimateIsUpperBound(t *testing.T) {
	p := Pricing{InputPerMTok: 3_000_000, OutputPerMTok: 15_000_000}
	if got := p.Estimate(1000, 4000); got != 3000+60000 {
		t.Fatalf("estimate %d", got)
	}
	if EstimateTokens("hello world, this is twelve") < 8 {
		t.Fatal("estimate too low")
	}
}
