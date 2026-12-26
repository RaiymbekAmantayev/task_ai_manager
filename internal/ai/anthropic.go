package ai

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// AnthropicProvider calls the Claude Messages API. It is constructed only when
// AI_ENABLED=true, AI_PROVIDER=anthropic and ANTHROPIC_API_KEY is set.
type AnthropicProvider struct {
	client anthropic.Client
}

func NewAnthropic(apiKey string) *AnthropicProvider {
	// SDK retries are disabled: retries are controlled by the processing queue
	// (exponential backoff, attempt limit, budget re-check) — spec §24.
	return &AnthropicProvider{client: anthropic.NewClient(option.WithAPIKey(apiKey), option.WithMaxRetries(0))}
}

func (p *AnthropicProvider) Code() string { return "ANTHROPIC" }

func (p *AnthropicProvider) Complete(ctx context.Context, req Request) (*Response, error) {
	var content []anthropic.ContentBlockParamUnion
	for _, img := range req.Images {
		content = append(content, anthropic.NewImageBlockBase64(img.MediaType, base64.StdEncoding.EncodeToString(img.Data)))
	}
	content = append(content, anthropic.NewTextBlock(req.Prompt))
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(req.Model),
		MaxTokens: int64(req.MaxTokens),
		System: []anthropic.TextBlockParam{{
			Text:         req.System,
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(content...),
		},
	}
	if req.Thinking {
		adaptive := anthropic.ThinkingConfigAdaptiveParam{}
		params.Thinking = anthropic.ThinkingConfigParamUnion{OfAdaptive: &adaptive}
	}
	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		return nil, classifyAnthropic(err)
	}
	u := Usage{
		InputTokens:      int(msg.Usage.InputTokens),
		OutputTokens:     int(msg.Usage.OutputTokens),
		CacheWriteTokens: int(msg.Usage.CacheCreationInputTokens),
		CacheReadTokens:  int(msg.Usage.CacheReadInputTokens),
	}
	var sb strings.Builder
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.TextBlock); ok {
			sb.WriteString(t.Text)
		}
	}
	if msg.StopReason == anthropic.StopReasonRefusal {
		return nil, &ProviderError{Class: ErrRefusal, Status: 200, Message: "model declined the request", Usage: &u}
	}
	return &Response{
		Text:       sb.String(),
		Usage:      u,
		ResponseID: msg.ID,
		StopReason: string(msg.StopReason),
		Model:      string(msg.Model),
	}, nil
}

func classifyAnthropic(err error) error {
	var apierr *anthropic.Error
	if errors.As(err, &apierr) {
		pe := &ProviderError{Status: apierr.StatusCode, RequestID: apierr.RequestID, Message: truncateErr(apierr.Error())}
		switch {
		case apierr.StatusCode == 429 && apierr.ErrorCode() == anthropic.ErrorCodeEnforcedSpendLimitReached:
			pe.Class = ErrSpendLimit
		case apierr.StatusCode == 429:
			pe.Class, pe.Retryable = ErrRateLimit, true
		case apierr.StatusCode == 529:
			pe.Class, pe.Retryable = ErrOverloaded, true
		case apierr.StatusCode >= 500:
			pe.Class, pe.Retryable = ErrServer, true
		case apierr.StatusCode == 401 || apierr.StatusCode == 403 || apierr.StatusCode == 402:
			pe.Class = ErrAuth
		case apierr.StatusCode == 408:
			pe.Class, pe.Retryable = ErrTimeout, true
		default:
			pe.Class = ErrInvalidRequest
		}
		return pe
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ProviderError{Class: ErrTimeout, Retryable: true, Message: "request timed out"}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return &ProviderError{Class: ErrNetwork, Retryable: true, Message: truncateErr(err.Error())}
	}
	return &ProviderError{Class: ErrUnknown, Retryable: true, Message: truncateErr(err.Error())}
}

func truncateErr(s string) string {
	if len(s) > 500 {
		return s[:500]
	}
	return s
}
