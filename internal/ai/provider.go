package ai

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Provider is the provider abstraction (spec §20.1). Business operations (task analysis,
// spec drafting, code review, investigation analysis) are built on top of a single
// structured-completion call, so a new provider only implements Complete.
type Provider interface {
	Code() string // MOCK | ANTHROPIC (ai_providers.code)
	Complete(ctx context.Context, req Request) (*Response, error)
}

type Request struct {
	Operation string
	Model     string
	System    string
	Prompt    string
	Images    []Image // shown to the model before the prompt
	MaxTokens int
	Thinking  bool // adaptive thinking for COMPLEX-tier operations
}

// Image is a picture for the model to read.
type Image struct {
	MediaType string // image/jpeg | image/png
	Data      []byte
}

type Response struct {
	Text       string
	Usage      Usage
	ResponseID string
	RequestID  string
	StopReason string
	Model      string
	Duration   time.Duration // measured by the service, not the provider
}

// Error classes (spec §24: error classification).
const (
	ErrRateLimit      = "RATE_LIMIT"
	ErrOverloaded     = "OVERLOADED"
	ErrServer         = "SERVER"
	ErrTimeout        = "TIMEOUT"
	ErrNetwork        = "NETWORK"
	ErrAuth           = "AUTH"
	ErrInvalidRequest = "INVALID_REQUEST"
	ErrRefusal        = "REFUSAL"
	ErrSpendLimit     = "PROVIDER_SPEND_LIMIT"
	ErrUnknown        = "UNKNOWN"
)

// ProviderError is a classified provider failure.
type ProviderError struct {
	Class     string
	Status    int
	Retryable bool
	Message   string
	RequestID string
	Usage     *Usage // usage already consumed (e.g. refusal), still billed
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("ai provider error %s (status %d): %s", e.Class, e.Status, e.Message)
}

// countsForBreaker reports whether the failure indicates provider unavailability
// (as opposed to a problem with one specific request).
func (e *ProviderError) countsForBreaker() bool {
	switch e.Class {
	case ErrInvalidRequest, ErrRefusal:
		return false
	}
	return true
}

func asProviderError(err error) *ProviderError {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ProviderError{Class: ErrTimeout, Retryable: true, Message: "request timed out"}
	}
	return &ProviderError{Class: ErrUnknown, Retryable: true, Message: err.Error()}
}
