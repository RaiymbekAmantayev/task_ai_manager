// Package connectors contains read-only adapters to external systems used by investigations (spec §14.4–14.7).
// Every connector returns the raw API responses it used so they can be stored as immutable evidence.
package connectors

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RawResponse is one API response kept as evidence. URL is sanitized (no credentials or tokens).
type RawResponse struct {
	Method      string
	URL         string
	Status      int
	ContentType string
	Body        []byte
	FetchedAt   time.Time
}

type ObjectRequest struct {
	ObjectType string
	ObjectID   string
}

type ExternalObject struct {
	System    string
	Type      string
	ID        string
	Name      string
	Data      map[string]any
	UpdatedAt *time.Time
	CreatedAt *time.Time
	Responses []RawResponse
	Related   []ObjectRef
}

type ObjectRef struct {
	Type string
	ID   string
}

type HistoryRequest struct {
	ObjectType string
	ObjectID   string
	From       *time.Time
	To         *time.Time
}

// ExternalEvent is a normalized event. Times are distinguished explicitly (spec §14.8):
// OccurredAt is when the object actually changed; SentAt/ReceivedAt/ProcessedAt describe delivery.
type ExternalEvent struct {
	SourceEventID string
	EventType     string
	ObjectType    string
	ObjectID      string
	Actor         string
	OccurredAt    *time.Time
	SentAt        *time.Time
	ReceivedAt    *time.Time
	ProcessedAt   *time.Time
	RequestID     string
	CorrelationID string
	WebhookID     string
	SourceRef     string
	Data          map[string]any
	// ResponseIndex points into EventHistory.Responses (the evidence the event was extracted from).
	ResponseIndex int
}

type EventHistory struct {
	Events    []ExternalEvent
	Responses []RawResponse
	// Complete is false when the provider does not expose full history or pagination was cut.
	Complete bool
	Notes    []string
}

type RelatedObjectsRequest struct {
	ObjectType string
	ObjectID   string
}

// ExternalSystemConnector is the adapter interface from spec §14.6.
type ExternalSystemConnector interface {
	GetObject(ctx context.Context, req ObjectRequest) (*ExternalObject, error)
	GetHistory(ctx context.Context, req HistoryRequest) (*EventHistory, error)
	GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error)
	HealthCheck(ctx context.Context) error
	// ObjectTypes lists the object types this connector understands.
	ObjectTypes() []string
}

var (
	ErrNotFound      = errors.New("object not found")
	ErrUnauthorized  = errors.New("unauthorized: credentials are invalid or expired")
	ErrForbidden     = errors.New("forbidden: the token lacks permission for this data")
	ErrUnsupported   = errors.New("unsupported object type")
	ErrRateLimited   = errors.New("rate limited by the provider")
	ErrNotConfigured = errors.New("connection is not configured")
)

// Config describes a connection (secrets are decrypted by the caller and passed in Token).
type Config struct {
	System       string
	BaseURL      string
	Token        string
	Settings     map[string]any
	RatePerSec   float64
	MaxPages     int
	UserAgent    string
	QuotaCounter func(ctx context.Context) // called once per outgoing request (api_quota_usage)
}

// New builds a connector for an external system code.
func New(cfg Config) (ExternalSystemConnector, error) {
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = 20
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "PersonalAIDevManager/1.0"
	}
	switch strings.ToUpper(cfg.System) {
	case "MOCK":
		return NewMock(), nil
	case "AMOCRM":
		if cfg.BaseURL == "" || cfg.Token == "" {
			return nil, ErrNotConfigured
		}
		return newAmo(cfg), nil
	case "HOLLIHOP":
		if cfg.BaseURL == "" || cfg.Token == "" {
			return nil, ErrNotConfigured
		}
		return newHollihop(cfg), nil
	case "HH":
		if cfg.Token == "" {
			return nil, ErrNotConfigured
		}
		if cfg.BaseURL == "" {
			cfg.BaseURL = "https://api.hh.ru"
		}
		return newHH(cfg), nil
	}
	return nil, fmt.Errorf("no connector for system %q", cfg.System)
}

func tptr(t time.Time) *time.Time { return &t }

func unixPtr(v any) *time.Time {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return tptr(time.Unix(int64(n), 0).UTC())
		}
	case int64:
		if n > 0 {
			return tptr(time.Unix(n, 0).UTC())
		}
	}
	return nil
}

// ParseTime accepts RFC3339 variants and HH's "2006-01-02T15:04:05-0700".
func ParseTime(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05-0700", "2006-01-02T15:04:05.000-0700", "2006-01-02 15:04:05.000", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return tptr(t.UTC())
		}
	}
	return nil
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}
