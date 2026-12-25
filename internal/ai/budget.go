package ai

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/clock"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// DefaultLimit is the spec's monthly limit ($50). Raising above it requires explicit OWNER confirmation.
const DefaultLimit = 50 * MicroUSD

// ConfirmationPhrase must be typed by the OWNER to raise the limit above $50.
const ConfirmationPhrase = "ПОДТВЕРЖДАЮ"

var Thresholds = []int{50, 70, 80, 90, 100}

type Period struct {
	ID          uuid.UUID `db:"id" json:"id"`
	PeriodStart time.Time `db:"period_start" json:"period_start"`
	PeriodEnd   time.Time `db:"period_end" json:"period_end"`
	Timezone    string    `db:"timezone" json:"timezone"`
	TotalLimit  int64     `db:"total_limit_micro_usd" json:"total_limit_micro_usd"`
	Spent       int64     `db:"spent_micro_usd" json:"spent_micro_usd"`
	Reserved    int64     `db:"reserved_micro_usd" json:"reserved_micro_usd"`
	Notified    []int32   `db:"thresholds_notified" json:"thresholds_notified"`
	Status      string    `db:"status" json:"status"`
}

const periodCols = `id, period_start, period_end, timezone, total_limit_micro_usd, spent_micro_usd, reserved_micro_usd, thresholds_notified, status`

type Allocation struct {
	Category string `db:"category" json:"category"`
	Limit    int64  `db:"limit_micro_usd" json:"limit_micro_usd"`
	Spent    int64  `db:"spent_micro_usd" json:"spent_micro_usd"`
	Reserved int64  `db:"reserved_micro_usd" json:"reserved_micro_usd"`
}

// currentPeriod opens the budget period of the current calendar month in Asia/Almaty if needed
// (spec §22.12). Old periods are closed, never deleted.
func (s *Service) currentPeriod(ctx context.Context) (*Period, error) {
	start := clock.MonthStart(s.now(), clock.Almaty())
	end := start.AddDate(0, 1, -1)
	startS, endS := start.Format("2006-01-02"), end.Format("2006-01-02")
	q := s.db.Q(ctx)
	var newID uuid.UUID
	err := q.QueryRow(ctx, `INSERT INTO ai_budget_periods (period_start, period_end, total_limit_micro_usd)
		SELECT $1::date, $2::date, monthly_limit_micro_usd FROM ai_settings WHERE id=1
		ON CONFLICT (period_start) DO NOTHING RETURNING id`, startS, endS).Scan(&newID)
	if err == nil {
		if _, err := q.Exec(ctx, `INSERT INTO ai_budget_allocations (period_id, category, limit_micro_usd)
			SELECT $1, c.category, c.lim FROM ai_settings st, LATERAL (VALUES ('STANDARD', st.standard_share_micro_usd),
			('COMPLEX', st.complex_share_micro_usd), ('RESERVE', st.reserve_share_micro_usd)) AS c(category, lim) WHERE st.id=1
			ON CONFLICT DO NOTHING`, newID); err != nil {
			return nil, err
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_periods SET status='CLOSED' WHERE status='OPEN' AND period_start < $1::date`, startS); err != nil {
			return nil, err
		}
	} else if !database.IsNoRows(err) {
		return nil, err
	}
	p, err := database.CollectOne[Period](q.Query(ctx, `SELECT `+periodCols+` FROM ai_budget_periods WHERE period_start=$1::date`, startS))
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Service) allocations(ctx context.Context, periodID uuid.UUID) (map[string]Allocation, error) {
	rows, err := database.CollectRows[Allocation](s.db.Q(ctx).Query(ctx, `SELECT category, limit_micro_usd, spent_micro_usd, reserved_micro_usd
		FROM ai_budget_allocations WHERE period_id=$1`, periodID))
	if err != nil {
		return nil, err
	}
	m := map[string]Allocation{}
	for _, a := range rows {
		m[a.Category] = a
	}
	return m, nil
}

// runCostExpr counts reserved money for in-flight runs and actual money for finished ones.
const runCostExpr = `CASE WHEN status IN ('RESERVED','RUNNING') THEN reserved_micro_usd ELSE COALESCE(actual_micro_usd,0) END`

type budgetRequest struct {
	Operation string
	Priority  string
	Tier      string
	ModelID   string
	ProjectID *uuid.UUID
	UserID    *uuid.UUID
	Estimate  int64
}

type budgetDecision struct {
	Category    string
	ExceptionID *uuid.UUID
	Rejection   string // empty = allowed
	Message     string
}

// checkBudget applies the budget policy of spec §22.3–22.7. It must run while the period row is
// locked (FOR UPDATE) when reserving, so parallel requests cannot bypass limits.
func (s *Service) checkBudget(ctx context.Context, p *Period, set *Settings, r budgetRequest, consumeException bool) (*budgetDecision, error) {
	reject := func(code, msg string) (*budgetDecision, error) {
		return &budgetDecision{Rejection: code, Message: msg}, nil
	}
	q := s.db.Q(ctx)
	if !set.AIEnabled {
		return reject("ai_disabled", "AI отключён OWNER")
	}
	if r.Tier == TierComplex && !set.OpusEnabled {
		return reject("opus_disabled", "сложная модель (Opus) отключена OWNER")
	}
	used := p.Spent + p.Reserved
	if p.TotalLimit <= 0 || used+r.Estimate > p.TotalLimit {
		return reject("total_limit", fmt.Sprintf("общий месячный лимит $%.2f исчерпан или будет превышен (израсходовано+в резерве $%.4f, оценка $%.4f)",
			USD(p.TotalLimit), USD(used), USD(r.Estimate)))
	}
	pct := used * 100 / p.TotalLimit
	if pct >= 90 && r.Priority != "P1" {
		return reject("priority_reserved_90", "использовано ≥90% бюджета: остаток сохраняется для приоритетных (P1) задач")
	}
	if pct >= 80 && r.Priority == "P3" {
		return reject("optional_blocked_80", "использовано ≥80% бюджета: необязательные (P3) запросы заблокированы")
	}
	if pct >= 80 && r.Tier == TierComplex && r.Priority != "P1" {
		return reject("opus_restricted_80", "использовано ≥80% бюджета: необязательные запросы к Opus ограничены")
	}
	if set.DailyLimit != nil {
		var today int64
		dayStart := clock.DayStart(s.now(), clock.Almaty())
		if err := q.QueryRow(ctx, `SELECT COALESCE(sum(`+runCostExpr+`),0) FROM ai_runs WHERE created_at >= $1`, dayStart).Scan(&today); err != nil {
			return nil, err
		}
		if today+r.Estimate > *set.DailyLimit {
			return reject("daily_limit", fmt.Sprintf("дневной лимит $%.2f будет превышен", USD(*set.DailyLimit)))
		}
	}
	if r.ProjectID != nil {
		var lim *int64
		err := q.QueryRow(ctx, `SELECT limit_micro_usd FROM ai_project_budgets WHERE project_id=$1`, *r.ProjectID).Scan(&lim)
		if err != nil && !database.IsNoRows(err) {
			return nil, err
		}
		if lim != nil {
			var spent int64
			if err := q.QueryRow(ctx, `SELECT COALESCE(sum(`+runCostExpr+`),0) FROM ai_runs WHERE period_id=$1 AND project_id=$2`, p.ID, *r.ProjectID).Scan(&spent); err != nil {
				return nil, err
			}
			if spent+r.Estimate > *lim {
				return reject("project_limit", fmt.Sprintf("лимит проекта $%.2f будет превышен", USD(*lim)))
			}
		}
	}
	if r.UserID != nil {
		type ub struct {
			PeriodKind string  `db:"period_kind"`
			ModelID    *string `db:"model_id"`
			Operation  *string `db:"operation"`
			Limit      int64   `db:"limit_micro_usd"`
		}
		limits, err := database.CollectRows[ub](q.Query(ctx, `SELECT period_kind, model_id, operation, limit_micro_usd FROM ai_user_budgets
			WHERE user_id=$1 AND (model_id IS NULL OR model_id=$2) AND (operation IS NULL OR operation=$3)`, *r.UserID, r.ModelID, r.Operation))
		if err != nil {
			return nil, err
		}
		for _, l := range limits {
			from := clock.MonthStart(s.now(), clock.Almaty())
			if l.PeriodKind == "DAILY" {
				from = clock.DayStart(s.now(), clock.Almaty())
			}
			var spent int64
			if err := q.QueryRow(ctx, `SELECT COALESCE(sum(`+runCostExpr+`),0) FROM ai_runs WHERE user_id=$1 AND created_at >= $2
				AND ($3::text IS NULL OR model_id=$3) AND ($4::text IS NULL OR operation=$4)`, *r.UserID, from, l.ModelID, l.Operation).Scan(&spent); err != nil {
				return nil, err
			}
			if spent+r.Estimate > l.Limit {
				return reject("user_limit", fmt.Sprintf("персональный лимит пользователя ($%.2f, %s) будет превышен", USD(l.Limit), l.PeriodKind))
			}
		}
	}
	allocs, err := s.allocations(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	cat := r.Tier
	a := allocs[cat]
	if a.Spent+a.Reserved+r.Estimate <= a.Limit {
		return &budgetDecision{Category: cat}, nil
	}
	// Category soft budget exceeded: one-off OWNER exception, then reserve for P1 only (spec §22.3).
	var exID uuid.UUID
	lock := ""
	if consumeException {
		lock = " FOR UPDATE SKIP LOCKED"
	}
	err = q.QueryRow(ctx, `SELECT id FROM ai_budget_exceptions WHERE period_id=$1 AND used_by_run_id IS NULL AND expires_at > now()
		AND (operation IS NULL OR operation=$2) AND max_micro_usd >= $3 ORDER BY granted_at LIMIT 1`+lock, p.ID, r.Operation, r.Estimate).Scan(&exID)
	if err == nil {
		return &budgetDecision{Category: cat, ExceptionID: &exID}, nil
	}
	if !database.IsNoRows(err) {
		return nil, err
	}
	res := allocs[CatReserve]
	if r.Priority == "P1" && res.Spent+res.Reserved+r.Estimate <= res.Limit {
		return &budgetDecision{Category: CatReserve}, nil
	}
	return reject("category_soft_limit_"+cat, fmt.Sprintf("плановый лимит категории %s ($%.2f) исчерпан; резерв доступен только для P1, либо OWNER может выдать разовое разрешение",
		cat, USD(a.Limit)))
}

type reserveInput struct {
	IdempotencyKey   string
	Operation        string
	Priority         string
	Model            *Model
	Pricing          *Pricing
	ProjectID        *uuid.UUID
	UserID           *uuid.UUID
	TaskID           *uuid.UUID
	InvestigationID  *uuid.UUID
	SubjectType      string
	SubjectID        *uuid.UUID
	ParentRunID      *uuid.UUID
	EscalationReason string
	EstInputTokens   int
	MaxOutputTokens  int
	InputHash        []byte
	Manifest         any
}

// BudgetError is returned when a request is rejected by the budget policy.
func budgetError(d *budgetDecision) *apperr.Error {
	return apperr.New(429, "ai_budget_exceeded", d.Message).With("reason", d.Rejection)
}

// reserve atomically checks the budget and reserves the estimated cost. A rejected request is still
// recorded (REJECTED_BUDGET) for the usage report.
func (s *Service) reserve(ctx context.Context, in reserveInput) (uuid.UUID, error) {
	var runID uuid.UUID
	var rejected *budgetDecision
	est := in.Pricing.Estimate(in.EstInputTokens, in.MaxOutputTokens)
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		p, err := s.currentPeriod(ctx)
		if err != nil {
			return err
		}
		q := s.db.Q(ctx)
		lp, err := database.CollectOne[Period](q.Query(ctx, `SELECT `+periodCols+` FROM ai_budget_periods WHERE id=$1 FOR UPDATE`, p.ID))
		if err != nil {
			return err
		}
		set, err := s.settings(ctx)
		if err != nil {
			return err
		}
		d, err := s.checkBudget(ctx, &lp, set, budgetRequest{Operation: in.Operation, Priority: in.Priority, Tier: in.Model.Tier,
			ModelID: in.Model.ID, ProjectID: in.ProjectID, UserID: in.UserID, Estimate: est}, true)
		if err != nil {
			return err
		}
		status, cat := "RESERVED", d.Category
		if d.Rejection != "" {
			status, cat, rejected = "REJECTED_BUDGET", in.Model.Tier, d
		}
		err = q.QueryRow(ctx, `INSERT INTO ai_runs (idempotency_key, period_id, provider_code, model_id, budget_category, operation, priority,
			project_id, user_id, task_id, investigation_id, subject_type, subject_id, parent_run_id, escalation_reason, status,
			estimated_input_tokens, max_output_tokens, reserved_micro_usd, pricing_id, is_test, input_hash, context_manifest, rejection_reason, finished_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,
			CASE WHEN $16='REJECTED_BUDGET' THEN now() END) RETURNING id`,
			in.IdempotencyKey, lp.ID, in.Model.ProviderCode, in.Model.ID, cat, in.Operation, in.Priority,
			in.ProjectID, in.UserID, in.TaskID, in.InvestigationID, nullIfEmpty(in.SubjectType), in.SubjectID, in.ParentRunID,
			nullIfEmpty(in.EscalationReason), status, in.EstInputTokens, in.MaxOutputTokens,
			map[bool]int64{true: 0, false: est}[rejected != nil], in.Pricing.ID, in.Model.IsTest, in.InputHash, manifestOrEmpty(in.Manifest),
			rejectionText(rejected)).Scan(&runID)
		if err != nil {
			return database.MapError(err)
		}
		if rejected != nil {
			return nil
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_periods SET reserved_micro_usd = reserved_micro_usd + $2 WHERE id=$1`, lp.ID, est); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_allocations SET reserved_micro_usd = reserved_micro_usd + $3 WHERE period_id=$1 AND category=$2`, lp.ID, cat, est); err != nil {
			return err
		}
		if d.ExceptionID != nil {
			if _, err := q.Exec(ctx, `UPDATE ai_budget_exceptions SET used_by_run_id=$2 WHERE id=$1`, *d.ExceptionID, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	if rejected != nil {
		return runID, budgetError(rejected)
	}
	return runID, nil
}

type settleInput struct {
	Status     string // SUCCEEDED | FAILED | CANCELLED | STALE_RESERVATION
	Usage      *Usage
	ResponseID string
	RequestID  string
	Duration   time.Duration
	ErrClass   string
	ErrMessage string
	Result     any
}

// settle converts the reservation into the actual cost from provider usage (spec §22.8: the
// estimate is never the final cost) and sends threshold notifications (spec §22.4).
func (s *Service) settle(ctx context.Context, runID uuid.UUID, in settleInput) (int64, error) {
	var actual int64
	var crossed []int
	var limit, spentAfter int64
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		var periodID, pricingID uuid.UUID
		var status, category string
		var reserved int64
		if err := q.QueryRow(ctx, `SELECT period_id, pricing_id, status, budget_category, reserved_micro_usd FROM ai_runs WHERE id=$1`, runID).
			Scan(&periodID, &pricingID, &status, &category, &reserved); err != nil {
			return err
		}
		lp, err := database.CollectOne[Period](q.Query(ctx, `SELECT `+periodCols+` FROM ai_budget_periods WHERE id=$1 FOR UPDATE`, periodID))
		if err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `SELECT status FROM ai_runs WHERE id=$1 FOR UPDATE`, runID).Scan(&status); err != nil {
			return err
		}
		if status != "RESERVED" && status != "RUNNING" {
			return nil // already settled (idempotent)
		}
		p, err := database.CollectOne[Pricing](q.Query(ctx, `SELECT id, model_id, input_per_mtok_micro_usd, output_per_mtok_micro_usd,
			cache_write_per_mtok_micro_usd, cache_read_per_mtok_micro_usd FROM ai_model_pricing WHERE id=$1`, pricingID))
		if err != nil {
			return err
		}
		var u Usage
		if in.Usage != nil {
			u = *in.Usage
			actual = p.Cost(u).Total
		}
		var durMS *int
		if in.Duration > 0 {
			d := int(in.Duration / time.Millisecond)
			durMS = &d
		}
		if _, err := q.Exec(ctx, `UPDATE ai_runs SET status=$2, input_tokens=$3, output_tokens=$4, cache_write_tokens=$5, cache_read_tokens=$6,
			actual_micro_usd=$7, provider_response_id=$8, request_id=$9, duration_ms=$10, error_class=$11, error_message=$12, result=$13, finished_at=now()
			WHERE id=$1`, runID, in.Status, nilIfZero(in.Usage, u.InputTokens), nilIfZero(in.Usage, u.OutputTokens), nilIfZero(in.Usage, u.CacheWriteTokens),
			nilIfZero(in.Usage, u.CacheReadTokens), actual, nullIfEmpty(in.ResponseID), nullIfEmpty(in.RequestID), durMS,
			nullIfEmpty(in.ErrClass), nullIfEmpty(in.ErrMessage), in.Result); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_periods SET spent_micro_usd = spent_micro_usd + $2,
			reserved_micro_usd = GREATEST(reserved_micro_usd - $3, 0) WHERE id=$1`, periodID, actual, reserved); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_allocations SET spent_micro_usd = spent_micro_usd + $3,
			reserved_micro_usd = GREATEST(reserved_micro_usd - $4, 0) WHERE period_id=$1 AND category=$2`, periodID, category, actual, reserved); err != nil {
			return err
		}
		limit, spentAfter = lp.TotalLimit, lp.Spent+actual
		if limit > 0 {
			pct := spentAfter * 100 / limit
			for _, t := range Thresholds {
				if int(pct) >= t && !slices.Contains(lp.Notified, int32(t)) {
					crossed = append(crossed, t)
				}
			}
		}
		if len(crossed) > 0 {
			arr := append([]int32{}, lp.Notified...)
			for _, t := range crossed {
				arr = append(arr, int32(t))
			}
			if _, err := q.Exec(ctx, `UPDATE ai_budget_periods SET thresholds_notified=$2 WHERE id=$1`, periodID, arr); err != nil {
				return err
			}
			return s.notifyThreshold(ctx, periodID, crossed[len(crossed)-1], spentAfter, limit)
		}
		return nil
	})
	return actual, err
}

var thresholdText = map[int]string{
	50:  "Информационное уведомление: использовано 50% месячного AI-бюджета.",
	70:  "Предупреждение о расходах: использовано 70% месячного AI-бюджета.",
	80:  "Использовано 80%: необязательные запросы к Opus и P3-запросы ограничены.",
	90:  "Использовано 90%: остаток сохраняется только для приоритетных (P1) задач.",
	100: "Бюджет исчерпан: новые платные AI-запросы заблокированы. Система работает в Fallback Mode.",
}

func (s *Service) notifyThreshold(ctx context.Context, periodID uuid.UUID, t int, spent, limit int64) error {
	recipients, err := s.budgetManagers(ctx)
	if err != nil {
		return err
	}
	ev := notifications.BudgetWarning
	if t >= 100 {
		ev = notifications.BudgetExceeded
	}
	return s.notify.NotifyMany(ctx, recipients, notifications.Message{EventType: ev,
		Title: fmt.Sprintf("AI-бюджет: %d%% ($%.2f из $%.2f)", t, USD(spent), USD(limit)),
		Body:  thresholdText[t], Path: "/ai", DedupKey: fmt.Sprintf("ai_budget:%s:%d", periodID, t)})
}

// budgetManagers are the OWNER plus users with the global can_manage_ai_budget permission.
func (s *Service) budgetManagers(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id FROM users WHERE status='ACTIVE' AND (role='OWNER' OR id IN
		(SELECT user_id FROM user_permissions WHERE permission_code=$1))`, permissions.ManageAIBudget)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ExpireReservations releases reservations of runs that never finished (crash, lost worker).
func (s *Service) ExpireReservations(ctx context.Context) error {
	rows, err := s.db.Pool.Query(ctx, `SELECT id FROM ai_runs WHERE status IN ('RESERVED','RUNNING') AND created_at < now() - interval '30 minutes'`)
	if err != nil {
		return err
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.settle(ctx, id, settleInput{Status: "STALE_RESERVATION", ErrClass: "STALE", ErrMessage: "reservation expired without result"}); err != nil {
			s.log.Error("ai: release stale reservation", "run_id", id, "err", err)
		}
	}
	return nil
}

// ---------- budget view & management ----------

type BudgetView struct {
	Period       Period            `json:"period"`
	Remaining    int64             `json:"remaining_micro_usd"`
	UsedPercent  float64           `json:"used_percent"`
	Allocations  []Allocation      `json:"allocations"`
	Settings     Settings          `json:"settings"`
	Thresholds   []int             `json:"thresholds"`
	Projects     []ProjectBudget   `json:"project_budgets"`
	Users        []UserBudget      `json:"user_budgets"`
	Exceptions   []BudgetException `json:"exceptions"`
	DefaultLimit int64             `json:"default_limit_micro_usd"`
}

type ProjectBudget struct {
	ProjectID uuid.UUID `db:"project_id" json:"project_id"`
	Name      string    `db:"name" json:"name"`
	Limit     int64     `db:"limit_micro_usd" json:"limit_micro_usd"`
	Spent     int64     `db:"spent" json:"spent_micro_usd"`
}

type UserBudget struct {
	ID         uuid.UUID `db:"id" json:"id"`
	UserID     uuid.UUID `db:"user_id" json:"user_id"`
	UserName   string    `db:"user_name" json:"user_name"`
	PeriodKind string    `db:"period_kind" json:"period_kind"`
	ModelID    *string   `db:"model_id" json:"model_id"`
	Operation  *string   `db:"operation" json:"operation"`
	Limit      int64     `db:"limit_micro_usd" json:"limit_micro_usd"`
}

type BudgetException struct {
	ID        uuid.UUID  `db:"id" json:"id"`
	Operation *string    `db:"operation" json:"operation"`
	Max       int64      `db:"max_micro_usd" json:"max_micro_usd"`
	GrantedAt time.Time  `db:"granted_at" json:"granted_at"`
	UsedBy    *uuid.UUID `db:"used_by_run_id" json:"used_by_run_id"`
	ExpiresAt time.Time  `db:"expires_at" json:"expires_at"`
}

func (s *Service) Budget(ctx context.Context) (*BudgetView, error) {
	if err := s.perms.Require(ctx, permissions.ViewAIUsage, nil); err != nil {
		return nil, err
	}
	p, err := s.currentPeriod(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	q := s.db.Q(ctx)
	allocs, err := database.CollectRows[Allocation](q.Query(ctx, `SELECT category, limit_micro_usd, spent_micro_usd, reserved_micro_usd
		FROM ai_budget_allocations WHERE period_id=$1 ORDER BY array_position(ARRAY['STANDARD','COMPLEX','RESERVE'], category)`, p.ID))
	if err != nil {
		return nil, err
	}
	projects, err := database.CollectRows[ProjectBudget](q.Query(ctx, `SELECT b.project_id, p.name, b.limit_micro_usd,
		COALESCE((SELECT sum(`+runCostExpr+`) FROM ai_runs r WHERE r.period_id=$1 AND r.project_id=b.project_id),0)::bigint AS spent
		FROM ai_project_budgets b JOIN projects p ON p.id=b.project_id ORDER BY p.name`, p.ID))
	if err != nil {
		return nil, err
	}
	users, err := database.CollectRows[UserBudget](q.Query(ctx, `SELECT b.id, b.user_id, u.display_name AS user_name, b.period_kind, b.model_id, b.operation, b.limit_micro_usd
		FROM ai_user_budgets b JOIN users u ON u.id=b.user_id ORDER BY u.display_name`))
	if err != nil {
		return nil, err
	}
	ex, err := database.CollectRows[BudgetException](q.Query(ctx, `SELECT id, operation, max_micro_usd, granted_at, used_by_run_id, expires_at
		FROM ai_budget_exceptions WHERE period_id=$1 ORDER BY granted_at DESC`, p.ID))
	if err != nil {
		return nil, err
	}
	v := &BudgetView{Period: *p, Allocations: allocs, Settings: *set, Thresholds: Thresholds, Projects: projects, Users: users,
		Exceptions: ex, DefaultLimit: DefaultLimit}
	v.Remaining = max(p.TotalLimit-p.Spent-p.Reserved, 0)
	if p.TotalLimit > 0 {
		v.UsedPercent = float64(p.Spent+p.Reserved) * 100 / float64(p.TotalLimit)
	}
	return v, nil
}

type BudgetInput struct {
	TotalLimit          int64  `json:"total_limit_micro_usd"`
	Standard            int64  `json:"standard_micro_usd"`
	Complex             int64  `json:"complex_micro_usd"`
	Reserve             int64  `json:"reserve_micro_usd"`
	DailyLimit          *int64 `json:"daily_limit_micro_usd"`
	ConfirmAboveDefault bool   `json:"confirm_above_default"`
	ConfirmationPhrase  string `json:"confirmation_phrase"`
}

// UpdateBudget changes the monthly limit and allocation. Raising the total above $50 requires the
// OWNER's explicit confirmation (spec §22.11). The current period is updated too; history is kept.
func (s *Service) UpdateBudget(ctx context.Context, in BudgetInput) (*BudgetView, error) {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return nil, err
	}
	if in.TotalLimit < 0 || in.Standard < 0 || in.Complex < 0 || in.Reserve < 0 {
		return nil, apperr.Validation("limits must be >= 0")
	}
	if in.Standard+in.Complex+in.Reserve != in.TotalLimit {
		return nil, apperr.Validation("standard + complex + reserve must equal total_limit")
	}
	if in.DailyLimit != nil && *in.DailyLimit < 0 {
		return nil, apperr.Validation("daily limit must be >= 0")
	}
	above := in.TotalLimit > DefaultLimit
	if above {
		if !actor.From(ctx).IsOwner() {
			return nil, apperr.Forbidden("only the OWNER can raise the AI budget above $50")
		}
		if !in.ConfirmAboveDefault || in.ConfirmationPhrase != ConfirmationPhrase {
			return nil, apperr.Rule("confirmation_required", "raising the limit above $50 requires confirm_above_default=true and confirmation_phrase \""+ConfirmationPhrase+"\"").
				With("confirmation_phrase", ConfirmationPhrase)
		}
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		uid := actor.UserIDPtr(ctx)
		if _, err := q.Exec(ctx, `UPDATE ai_settings SET monthly_limit_micro_usd=$1, standard_share_micro_usd=$2, complex_share_micro_usd=$3,
			reserve_share_micro_usd=$4, daily_limit_micro_usd=$5,
			above_default_confirmed_by=CASE WHEN $6 THEN $7::uuid ELSE NULL END,
			above_default_confirmed_at=CASE WHEN $6 THEN now() ELSE NULL END,
			updated_by=$7, updated_at=now() WHERE id=1`, in.TotalLimit, in.Standard, in.Complex, in.Reserve, in.DailyLimit, above, uid); err != nil {
			return database.MapError(err)
		}
		p, err := s.currentPeriod(ctx)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE ai_budget_periods SET total_limit_micro_usd=$2 WHERE id=$1`, p.ID, in.TotalLimit); err != nil {
			return err
		}
		for cat, lim := range map[string]int64{TierStandard: in.Standard, TierComplex: in.Complex, CatReserve: in.Reserve} {
			if _, err := q.Exec(ctx, `INSERT INTO ai_budget_allocations (period_id, category, limit_micro_usd) VALUES ($1,$2,$3)
				ON CONFLICT (period_id, category) DO UPDATE SET limit_micro_usd=EXCLUDED.limit_micro_usd`, p.ID, cat, lim); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "ai.budget_updated", nil, "ai_budget", p.ID, map[string]any{"total": in.TotalLimit, "standard": in.Standard,
			"complex": in.Complex, "reserve": in.Reserve, "daily": in.DailyLimit, "above_default": above})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Budget(ctx)
}

type UserBudgetInput struct {
	PeriodKind string  `json:"period_kind"`
	ModelID    *string `json:"model_id"`
	Operation  *string `json:"operation"`
	Limit      *int64  `json:"limit_micro_usd"` // nil = remove
}

func (s *Service) SetUserBudget(ctx context.Context, userID uuid.UUID, in UserBudgetInput) error {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return err
	}
	if in.PeriodKind != "DAILY" && in.PeriodKind != "MONTHLY" {
		return apperr.Validation("period_kind must be DAILY or MONTHLY")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if in.Limit == nil {
			if _, err := q.Exec(ctx, `DELETE FROM ai_user_budgets WHERE user_id=$1 AND period_kind=$2 AND model_id IS NOT DISTINCT FROM $3
				AND operation IS NOT DISTINCT FROM $4`, userID, in.PeriodKind, in.ModelID, in.Operation); err != nil {
				return err
			}
		} else {
			if *in.Limit < 0 {
				return apperr.Validation("limit must be >= 0")
			}
			if _, err := q.Exec(ctx, `INSERT INTO ai_user_budgets (user_id, period_kind, model_id, operation, limit_micro_usd, set_by)
				VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (user_id, period_kind, model_id, operation)
				DO UPDATE SET limit_micro_usd=EXCLUDED.limit_micro_usd, set_by=EXCLUDED.set_by, set_at=now()`,
				userID, in.PeriodKind, in.ModelID, in.Operation, *in.Limit, actor.UserIDPtr(ctx)); err != nil {
				return database.MapError(err)
			}
		}
		_, err := s.audit.Log(ctx, "ai.user_budget_set", nil, "user", userID, map[string]any{"period": in.PeriodKind, "model": in.ModelID,
			"operation": in.Operation, "limit": in.Limit})
		return err
	})
}

func (s *Service) SetProjectBudget(ctx context.Context, projectID uuid.UUID, limit *int64) error {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if limit == nil {
			if _, err := q.Exec(ctx, `DELETE FROM ai_project_budgets WHERE project_id=$1`, projectID); err != nil {
				return err
			}
		} else {
			if *limit < 0 {
				return apperr.Validation("limit must be >= 0")
			}
			if _, err := q.Exec(ctx, `INSERT INTO ai_project_budgets (project_id, limit_micro_usd, set_by) VALUES ($1,$2,$3)
				ON CONFLICT (project_id) DO UPDATE SET limit_micro_usd=EXCLUDED.limit_micro_usd, set_by=EXCLUDED.set_by, set_at=now()`,
				projectID, *limit, actor.UserIDPtr(ctx)); err != nil {
				return database.MapError(err)
			}
		}
		_, err := s.audit.Log(ctx, "ai.project_budget_set", &projectID, "project", projectID, map[string]any{"limit": limit})
		return err
	})
}

type ExceptionInput struct {
	Operation *string `json:"operation"`
	MaxMicro  int64   `json:"max_micro_usd"`
	TTLHours  int     `json:"ttl_hours"`
}

// GrantException allows one paid request above a category soft budget; it never allows exceeding
// the total monthly limit (spec §22.11).
func (s *Service) GrantException(ctx context.Context, in ExceptionInput) (*BudgetException, error) {
	if err := s.perms.Require(ctx, permissions.ManageAIBudget, nil); err != nil {
		return nil, err
	}
	if in.MaxMicro <= 0 {
		return nil, apperr.Validation("max_micro_usd must be > 0")
	}
	if in.TTLHours <= 0 || in.TTLHours > 24*31 {
		in.TTLHours = 24
	}
	var ex BudgetException
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		p, err := s.currentPeriod(ctx)
		if err != nil {
			return err
		}
		ex, err = database.CollectOne[BudgetException](s.db.Q(ctx).Query(ctx, `INSERT INTO ai_budget_exceptions (period_id, operation, max_micro_usd, granted_by, expires_at)
			VALUES ($1,$2,$3,$4, now() + make_interval(hours => $5)) RETURNING id, operation, max_micro_usd, granted_at, used_by_run_id, expires_at`,
			p.ID, in.Operation, in.MaxMicro, actor.UserIDPtr(ctx), in.TTLHours))
		if err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "ai.budget_exception_granted", nil, "ai_budget_exception", ex.ID, map[string]any{"operation": in.Operation, "max": in.MaxMicro})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ex, nil
}

// ---------- helpers ----------

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nilIfZero(u *Usage, v int) *int {
	if u == nil {
		return nil
	}
	return &v
}

func rejectionText(d *budgetDecision) *string {
	if d == nil {
		return nil
	}
	t := d.Rejection + ": " + d.Message
	return &t
}

func manifestOrEmpty(m any) any {
	if m == nil {
		return []any{}
	}
	return m
}

type rowsLike interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close()
}

func collectIDs(rows rowsLike) ([]uuid.UUID, error) {
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
