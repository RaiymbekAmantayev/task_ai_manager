package ai

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// Modes (spec §24).
const (
	ModeDisabled       = "AI_DISABLED"
	ModeAvailable      = "AI_AVAILABLE"
	ModeUnavailable    = "AI_UNAVAILABLE"
	ModeBudgetExceeded = "AI_BUDGET_EXCEEDED"
	ModeFallback       = "FALLBACK_MODE"
)

const (
	TierStandard = "STANDARD"
	TierComplex  = "COMPLEX"
	CatReserve   = "RESERVE"
)

// Options come from configuration (AI_* env). The provider is nil when AI is disabled.
type Options struct {
	Enabled          bool
	DisabledReason   string
	DefaultModel     string
	ComplexModel     string
	MonthlyBudgetUSD float64
	DailyBudgetUSD   float64
}

// Hooks used to apply accepted suggestions to other modules without import cycles.
type Hooks struct {
	ApplySpecSections func(ctx context.Context, versionID uuid.UUID, sections map[string]string) error
	AddHypothesis     func(ctx context.Context, investigationID uuid.UUID, statement string, rootCause bool) error
	RecordTaskEvent   func(ctx context.Context, taskID uuid.UUID, typ string, to any, reason string) error
}

type Service struct {
	db       *database.DB
	log      *slog.Logger
	perms    *permissions.Service
	audit    *audit.Service
	notify   *notifications.Service
	provider Provider
	opts     Options
	breaker  *Breaker
	Hooks    Hooks
	now      func() time.Time
	// CallTimeout bounds one provider call.
	CallTimeout time.Duration
}

func New(db *database.DB, log *slog.Logger, perms *permissions.Service, a *audit.Service, n *notifications.Service, provider Provider, o Options) *Service {
	s := &Service{db: db, log: log, perms: perms, audit: a, notify: n, provider: provider, opts: o,
		breaker: NewBreaker(3, 2*time.Minute), now: time.Now, CallTimeout: 3 * time.Minute}
	s.breaker.onChange = s.onBreakerChange
	return s
}

// Breaker exposes the circuit breaker (tests, health).
func (s *Service) Breaker() *Breaker { return s.breaker }

// Init applies AI_* defaults to ai_settings until the OWNER changes them in the Dashboard.
func (s *Service) Init(ctx context.Context) error {
	if s.opts.MonthlyBudgetUSD > 0 && s.opts.MonthlyBudgetUSD <= 50 {
		total := int64(s.opts.MonthlyBudgetUSD * MicroUSD)
		std, cpx := total*70/100, total*20/100
		if _, err := s.db.Pool.Exec(ctx, `UPDATE ai_settings SET monthly_limit_micro_usd=$1, standard_share_micro_usd=$2,
			complex_share_micro_usd=$3, reserve_share_micro_usd=$4 WHERE id=1 AND updated_by IS NULL`, total, std, cpx, total-std-cpx); err != nil {
			return err
		}
	}
	if s.opts.DailyBudgetUSD > 0 {
		if _, err := s.db.Pool.Exec(ctx, `UPDATE ai_settings SET daily_limit_micro_usd=$1 WHERE id=1 AND updated_by IS NULL`,
			int64(s.opts.DailyBudgetUSD*MicroUSD)); err != nil {
			return err
		}
	}
	_, err := s.currentPeriod(ctx)
	return err
}

// ---------- settings ----------

type Settings struct {
	AIEnabled        bool       `db:"ai_enabled" json:"ai_enabled"`
	OpusEnabled      bool       `db:"opus_enabled" json:"opus_enabled"`
	MonthlyLimit     int64      `db:"monthly_limit_micro_usd" json:"monthly_limit_micro_usd"`
	DailyLimit       *int64     `db:"daily_limit_micro_usd" json:"daily_limit_micro_usd"`
	StandardShare    int64      `db:"standard_share_micro_usd" json:"standard_share_micro_usd"`
	ComplexShare     int64      `db:"complex_share_micro_usd" json:"complex_share_micro_usd"`
	ReserveShare     int64      `db:"reserve_share_micro_usd" json:"reserve_share_micro_usd"`
	AboveConfirmedBy *uuid.UUID `db:"above_default_confirmed_by" json:"above_default_confirmed_by"`
	AboveConfirmedAt *time.Time `db:"above_default_confirmed_at" json:"above_default_confirmed_at"`
	UpdatedAt        time.Time  `db:"updated_at" json:"updated_at"`
}

func (s *Service) settings(ctx context.Context) (*Settings, error) {
	st, err := database.CollectOne[Settings](s.db.Q(ctx).Query(ctx, `SELECT ai_enabled, opus_enabled, monthly_limit_micro_usd, daily_limit_micro_usd, standard_share_micro_usd,
		complex_share_micro_usd, reserve_share_micro_usd, above_default_confirmed_by, above_default_confirmed_at, updated_at FROM ai_settings WHERE id=1`))
	if err != nil {
		return nil, err
	}
	return &st, nil
}

type SettingsInput struct {
	AIEnabled   *bool `json:"ai_enabled"`
	OpusEnabled *bool `json:"opus_enabled"`
}

func (s *Service) UpdateSettings(ctx context.Context, in SettingsInput) (*Settings, error) {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return nil, err
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE ai_settings SET ai_enabled=COALESCE($1, ai_enabled), opus_enabled=COALESCE($2, opus_enabled),
			updated_by=$3, updated_at=now() WHERE id=1`, in.AIEnabled, in.OpusEnabled, actor.UserIDPtr(ctx)); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "ai.settings_updated", nil, "ai_settings", 1, map[string]any{"ai_enabled": in.AIEnabled, "opus_enabled": in.OpusEnabled})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.settings(ctx)
}

// ---------- status ----------

type Status struct {
	Mode           string `json:"mode"`
	FallbackMode   bool   `json:"fallback_mode"`
	Reason         string `json:"reason,omitempty"`
	Provider       string `json:"provider"`
	ProviderHealth string `json:"provider_health"`
	CircuitState   string `json:"circuit_state"`
	OpusEnabled    bool   `json:"opus_enabled"`
	IsMock         bool   `json:"is_mock"`
	PendingQueue   int    `json:"pending_queue"`
}

// Status reports the real AI state. Anything other than AI_AVAILABLE means the core works in
// Fallback Mode (manual specs, deterministic analysis, timeline building) — spec §24.
func (s *Service) Status(ctx context.Context) Status {
	st := Status{Provider: "NONE", ProviderHealth: "UNKNOWN", CircuitState: s.breaker.State()}
	_ = s.db.Pool.QueryRow(ctx, `SELECT count(*) FROM ai_processing_queue WHERE status IN ('PENDING','WAITING_FALLBACK','RUNNING')`).Scan(&st.PendingQueue)
	finish := func(mode, reason string) Status {
		st.Mode, st.Reason = mode, reason
		st.FallbackMode = mode != ModeAvailable
		return st
	}
	if s.provider == nil || !s.opts.Enabled {
		r := s.opts.DisabledReason
		if r == "" {
			r = "AI is not configured"
		}
		return finish(ModeDisabled, r)
	}
	st.Provider = s.provider.Code()
	st.IsMock = st.Provider == "MOCK"
	_ = s.db.Pool.QueryRow(ctx, `SELECT health_status FROM ai_providers WHERE code=$1`, st.Provider).Scan(&st.ProviderHealth)
	set, err := s.settings(ctx)
	if err != nil {
		return finish(ModeUnavailable, "settings unavailable")
	}
	st.OpusEnabled = set.OpusEnabled
	if !set.AIEnabled {
		return finish(ModeDisabled, "AI disabled by OWNER")
	}
	if p, err := s.currentPeriod(ctx); err == nil && p.Spent+p.Reserved >= p.TotalLimit {
		return finish(ModeBudgetExceeded, "monthly AI budget exhausted")
	}
	switch st.CircuitState {
	case CircuitOpen:
		return finish(ModeUnavailable, "provider unavailable (circuit open)")
	case CircuitHalfOpen:
		return finish(ModeFallback, "provider recovering (probing)")
	}
	return finish(ModeAvailable, "")
}

// Available is used by the task workflow (AI_REVIEW requires AI) — Fallback Mode otherwise.
func (s *Service) Available(ctx context.Context) bool { return s.Status(ctx).Mode == ModeAvailable }

func (s *Service) onBreakerChange(from, to string) {
	ctx, cancel := context.WithTimeout(actor.System(context.Background()), 10*time.Second)
	defer cancel()
	if s.provider == nil {
		return
	}
	code := s.provider.Code()
	health := map[string]string{CircuitClosed: "HEALTHY", CircuitOpen: "DOWN", CircuitHalfOpen: "DEGRADED"}[to]
	_, _ = s.db.Pool.Exec(ctx, `UPDATE ai_providers SET circuit_state=$2, health_status=$3,
		circuit_opened_at=CASE WHEN $2='OPEN' THEN now() ELSE circuit_opened_at END, updated_at=now() WHERE code=$1`, code, to, health)
	_, _ = s.db.Pool.Exec(ctx, `INSERT INTO ai_provider_events (provider_code, event_type, details) VALUES ($1,'CIRCUIT_CHANGED',$2)`,
		code, map[string]any{"from": from, "to": to})
	if to == CircuitOpen {
		if owner, err := s.notify.Owner(ctx); err == nil {
			_ = s.notify.Notify(ctx, notifications.Message{UserID: owner, EventType: notifications.AIProviderUnavailable,
				Title: "AI-провайдер недоступен",
				Body:  "Система перешла в Fallback Mode: задачи, согласование ТЗ и расследования работают без AI. Очередь AI будет обработана после восстановления.",
				Path:  "/ai", DedupKey: "ai_unavailable:" + s.now().UTC().Format("2006-01-02T15")})
		}
	}
}

func (s *Service) recordProviderError(ctx context.Context, pe *ProviderError) {
	if s.provider == nil {
		return
	}
	_, _ = s.db.Pool.Exec(ctx, `UPDATE ai_providers SET last_error=$2, updated_at=now() WHERE code=$1`, s.provider.Code(), pe.Class+": "+pe.Message)
	_, _ = s.db.Pool.Exec(ctx, `INSERT INTO ai_provider_events (provider_code, event_type, details) VALUES ($1,'ERROR',$2)`,
		s.provider.Code(), map[string]any{"class": pe.Class, "status": pe.Status, "retryable": pe.Retryable})
}

// ---------- models, pricing, routes ----------

type Model struct {
	ID               string `db:"id" json:"id"`
	ProviderCode     string `db:"provider_code" json:"provider_code"`
	DisplayName      string `db:"display_name" json:"display_name"`
	Tier             string `db:"tier" json:"tier"`
	MaxContextTokens int    `db:"max_context_tokens" json:"max_context_tokens"`
	MaxOutputTokens  int    `db:"max_output_tokens" json:"max_output_tokens"`
	Enabled          bool   `db:"enabled" json:"enabled"`
	IsTest           bool   `db:"is_test" json:"is_test"`
}

type ModelWithPricing struct {
	Model
	Pricing *Pricing `json:"pricing"`
}

func (s *Service) Models(ctx context.Context) ([]ModelWithPricing, error) {
	if err := s.perms.Require(ctx, permissions.ViewAIUsage, nil); err != nil {
		return nil, err
	}
	ms, err := database.CollectRows[Model](s.db.Q(ctx).Query(ctx, `SELECT * FROM ai_models ORDER BY provider_code, tier, id`))
	if err != nil {
		return nil, err
	}
	out := make([]ModelWithPricing, 0, len(ms))
	for _, m := range ms {
		p, err := s.pricing(ctx, m.ID)
		if err != nil && !apperr.Is(err, "ai_pricing_missing") {
			return nil, err
		}
		out = append(out, ModelWithPricing{Model: m, Pricing: p})
	}
	return out, nil
}

func (s *Service) pricing(ctx context.Context, modelID string) (*Pricing, error) {
	p, err := database.CollectOne[Pricing](s.db.Q(ctx).Query(ctx, `SELECT id, model_id, input_per_mtok_micro_usd, output_per_mtok_micro_usd,
		cache_write_per_mtok_micro_usd, cache_read_per_mtok_micro_usd FROM ai_model_pricing
		WHERE model_id=$1 AND effective_from<=now() AND (effective_to IS NULL OR effective_to>now())`, modelID))
	if database.IsNoRows(err) {
		return nil, apperr.Unavailable("ai_pricing_missing", "no effective price for model "+modelID)
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

type PricingInput struct {
	InputPerMTok      int64      `json:"input_per_mtok_micro_usd"`
	OutputPerMTok     int64      `json:"output_per_mtok_micro_usd"`
	CacheWritePerMTok *int64     `json:"cache_write_per_mtok_micro_usd"`
	CacheReadPerMTok  *int64     `json:"cache_read_per_mtok_micro_usd"`
	EffectiveFrom     *time.Time `json:"effective_from"`
	Source            string     `json:"source"`
}

// SetPricing records a new price; history is preserved (the current row gets effective_to).
func (s *Service) SetPricing(ctx context.Context, modelID string, in PricingInput) (*Pricing, error) {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return nil, err
	}
	if in.InputPerMTok < 0 || in.OutputPerMTok < 0 || in.InputPerMTok == 0 && in.OutputPerMTok == 0 {
		return nil, apperr.Validation("prices must be positive")
	}
	from := s.now().UTC()
	if in.EffectiveFrom != nil {
		from = in.EffectiveFrom.UTC()
	}
	src := in.Source
	if src == "" {
		src = "OWNER_MANUAL"
	}
	if !slices.Contains([]string{"OWNER_MANUAL", "PROVIDER_PRICE_LIST"}, src) {
		return nil, apperr.Validation("source must be OWNER_MANUAL or PROVIDER_PRICE_LIST")
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var exists bool
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_models WHERE id=$1)`, modelID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return apperr.NotFound("model")
		}
		var latestFrom time.Time
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT effective_from FROM ai_model_pricing WHERE model_id=$1 AND effective_to IS NULL FOR UPDATE`, modelID).Scan(&latestFrom)
		if err == nil {
			if !from.After(latestFrom) {
				return apperr.Rule("pricing_effective_from", "effective_from must be after the current price start")
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE ai_model_pricing SET effective_to=$2 WHERE model_id=$1 AND effective_to IS NULL`, modelID, from); err != nil {
				return err
			}
		} else if !database.IsNoRows(err) {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO ai_model_pricing (model_id, effective_from, input_per_mtok_micro_usd, output_per_mtok_micro_usd,
			cache_write_per_mtok_micro_usd, cache_read_per_mtok_micro_usd, source, changed_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			modelID, from, in.InputPerMTok, in.OutputPerMTok, in.CacheWritePerMTok, in.CacheReadPerMTok, src, actor.UserIDPtr(ctx)); err != nil {
			return database.MapError(err)
		}
		_, err = s.audit.Log(ctx, "ai.pricing_changed", nil, "ai_model", modelID, map[string]any{
			"input": in.InputPerMTok, "output": in.OutputPerMTok, "effective_from": from})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.pricing(ctx, modelID)
}

type Route struct {
	Operation         string    `db:"operation" json:"operation"`
	DefaultTier       string    `db:"default_tier" json:"default_tier"`
	EscalationAllowed bool      `db:"escalation_allowed" json:"escalation_allowed"`
	DefaultPriority   string    `db:"default_priority" json:"default_priority"`
	MaxOutputTokens   int       `db:"max_output_tokens" json:"max_output_tokens"`
	Enabled           bool      `db:"enabled" json:"enabled"`
	UpdatedAt         time.Time `db:"updated_at" json:"updated_at"`
}

const routeCols = `operation, default_tier, escalation_allowed, default_priority, max_output_tokens, enabled, updated_at`

func (s *Service) Routes(ctx context.Context) ([]Route, error) {
	if err := s.perms.Require(ctx, permissions.ViewAIUsage, nil); err != nil {
		return nil, err
	}
	return database.CollectRows[Route](s.db.Q(ctx).Query(ctx, `SELECT `+routeCols+` FROM ai_operation_routes ORDER BY operation`))
}

func (s *Service) route(ctx context.Context, op string) (*Route, error) {
	r, err := database.CollectOne[Route](s.db.Q(ctx).Query(ctx, `SELECT `+routeCols+` FROM ai_operation_routes WHERE operation=$1`, op))
	if database.IsNoRows(err) {
		return nil, apperr.Validation("unknown AI operation " + op)
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

type RouteInput struct {
	DefaultTier       string `json:"default_tier"`
	EscalationAllowed bool   `json:"escalation_allowed"`
	DefaultPriority   string `json:"default_priority"`
	MaxOutputTokens   int    `json:"max_output_tokens"`
	Enabled           bool   `json:"enabled"`
}

func (s *Service) UpdateRoute(ctx context.Context, op string, in RouteInput) (*Route, error) {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{TierStandard, TierComplex}, in.DefaultTier) {
		return nil, apperr.Validation("default_tier must be STANDARD or COMPLEX")
	}
	if !slices.Contains([]string{"P1", "P2", "P3"}, in.DefaultPriority) {
		return nil, apperr.Validation("default_priority must be P1, P2 or P3")
	}
	if in.MaxOutputTokens < 100 || in.MaxOutputTokens > 32000 {
		return nil, apperr.Validation("max_output_tokens must be between 100 and 32000")
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE ai_operation_routes SET default_tier=$2, escalation_allowed=$3, default_priority=$4,
			max_output_tokens=$5, enabled=$6, updated_by=$7, updated_at=now() WHERE operation=$1`,
			op, in.DefaultTier, in.EscalationAllowed, in.DefaultPriority, in.MaxOutputTokens, in.Enabled, actor.UserIDPtr(ctx))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("route")
		}
		_, err = s.audit.Log(ctx, "ai.route_updated", nil, "ai_route", op, map[string]any{"tier": in.DefaultTier, "enabled": in.Enabled})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.route(ctx, op)
}

// pickModel chooses the enabled model of the active provider for a tier, preferring the configured one.
func (s *Service) pickModel(ctx context.Context, tier string) (*Model, *Pricing, error) {
	if s.provider == nil {
		return nil, nil, apperr.Unavailable("ai_disabled", "AI is disabled")
	}
	pref := s.opts.DefaultModel
	if tier == TierComplex {
		pref = s.opts.ComplexModel
	}
	m, err := database.CollectOne[Model](s.db.Q(ctx).Query(ctx, `SELECT * FROM ai_models WHERE provider_code=$1 AND tier=$2 AND enabled
		ORDER BY (id=$3) DESC, id LIMIT 1`, s.provider.Code(), tier, strings.TrimSpace(pref)))
	if database.IsNoRows(err) {
		return nil, nil, apperr.Unavailable("ai_model_unavailable", "no enabled "+strings.ToLower(tier)+" model")
	}
	if err != nil {
		return nil, nil, err
	}
	p, err := s.pricing(ctx, m.ID)
	if err != nil {
		return nil, nil, err
	}
	return &m, p, nil
}
