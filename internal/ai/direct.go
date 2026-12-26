package ai

import (
	"context"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
)

// DirectInput is a synchronous AI call used by modules that need an answer right away
// (customer support replies, service study). It goes through the same routing, budget
// reservation, circuit breaker and settlement as queued operations.
type DirectInput struct {
	Operation      string
	IdempotencyKey string
	System         string // stable part (rules + knowledge): cached by the provider
	Prompt         string // variable part (question, history)
	Images         []Image
	UserID         *uuid.UUID
	SubjectType    string
	SubjectID      *uuid.UUID
}

type DirectResult struct {
	RunID     uuid.UUID      `json:"run_id"`
	Model     string         `json:"model"`
	Result    map[string]any `json:"result"`
	CostMicro int64          `json:"cost_micro_usd"`
	IsTest    bool           `json:"is_test"`
	Truncated bool           `json:"truncated"`
}

// imageTokens is the budget estimate for one picture of up to 1280 px; the real usage is settled.
const imageTokens = 1600

// Direct performs one synchronous AI call. It fails with an apperr when AI is unavailable or the
// budget refuses the request; callers must then fall back to a human.
func (s *Service) Direct(ctx context.Context, in DirectInput) (*DirectResult, error) {
	if st := s.Status(ctx); st.Mode != ModeAvailable {
		return nil, apperr.Unavailable("ai_unavailable", "AI недоступен: "+st.Reason)
	}
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	pl, err := s.planFor(ctx, in.Operation, set)
	if err != nil {
		return nil, err
	}
	route := pl.Route
	maxOut := min(route.MaxOutputTokens, pl.Model.MaxOutputTokens)
	key := in.IdempotencyKey
	if key == "" {
		key = in.Operation + ":" + uuid.NewString()
	}
	estInput, hashed := EstimateTokens(in.System+in.Prompt), in.Operation+"\x00"+in.System+"\x00"+in.Prompt
	for _, img := range in.Images {
		estInput += imageTokens
		hashed += "\x00" + string(crypto.SHA256(img.Data))
	}
	runID, err := s.reserve(ctx, reserveInput{IdempotencyKey: key, Operation: in.Operation, Priority: route.DefaultPriority,
		Model: pl.Model, Pricing: pl.Pricing, UserID: in.UserID, SubjectType: in.SubjectType, SubjectID: in.SubjectID,
		EstInputTokens: estInput, MaxOutputTokens: maxOut,
		InputHash: crypto.SHA256([]byte(hashed))})
	if err != nil {
		return nil, err
	}
	resp, err := s.callProvider(ctx, runID, Request{Operation: in.Operation, Model: pl.Model.ID, System: in.System, Prompt: in.Prompt, Images: in.Images,
		MaxTokens: maxOut, Thinking: pl.Model.Tier == TierComplex && pl.Model.ProviderCode == "ANTHROPIC"})
	if err != nil {
		return nil, err
	}
	result := parseResult(resp.Text)
	truncated := resp.StopReason == "max_tokens"
	if truncated {
		result["truncated"] = true
	}
	cost, err := s.settle(ctx, runID, settleInput{Status: "SUCCEEDED", Usage: &resp.Usage, ResponseID: resp.ResponseID,
		RequestID: resp.RequestID, Duration: resp.Duration, Result: result})
	if err != nil {
		return nil, err
	}
	return &DirectResult{RunID: runID, Model: pl.Model.ID, Result: result, CostMicro: cost, IsTest: pl.Model.IsTest, Truncated: truncated}, nil
}
