package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

func newAIEnv(t *testing.T) (*env, *ai.MockProvider) {
	mock := ai.NewMock()
	e := newEnvWith(t, func(o *Options) {
		o.AIProvider = mock
		o.AI = ai.Options{Enabled: true, MonthlyBudgetUSD: 50}
	})
	check(t, e.app.AI.Init(e.bg))
	return e, mock
}

func TestAIDisabledKeepsCoreWorking(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	st := e.app.AI.Status(ctx)
	if st.Mode != ai.ModeDisabled || !st.FallbackMode {
		t.Fatalf("status %+v", st)
	}
	p := e.project("CORE")
	task, _ := mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Задача без AI", Type: "MAINTENANCE"}))
	_, err := e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task.ID})
	if !apperr.Is(err, "ai_disabled") {
		t.Fatalf("expected ai_disabled, got %v", err)
	}
	check(t, e.app.AI.ProcessQueue(e.bg)) // no-op without provider
}

func TestAIQueueBudgetEscalationAndSuggestions(t *testing.T) {
	e, mock := newAIEnv(t)
	ctx := e.ownerCtx()
	if st := e.app.AI.Status(ctx); st.Mode != ai.ModeAvailable || !st.IsMock {
		t.Fatalf("status %+v", st)
	}
	p := e.project("AIP")
	task, _ := mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Не приходит уведомление об оплате", Description: "После оплаты статус не меняется", Type: "MAINTENANCE"}))

	// Enqueue → process → DONE with suggestion; actual cost recorded from usage.
	r := must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task.ID}))
	if r.Model != "mock-standard" || r.EstimatedCostUSD <= 0 {
		t.Fatalf("enqueue %+v", r)
	}
	// Same data → deduplicated, no second request.
	r2 := must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task.ID}))
	if !r2.Deduplicated || r2.QueueID != r.QueueID {
		t.Fatalf("expected dedupe, got %+v", r2)
	}
	check(t, e.app.AI.ProcessQueue(e.bg))
	q := must[*ai.QueueView](t)(e.app.AI.QueueItem(ctx, r.QueueID))
	if q.Status != "DONE" || len(q.Suggestions) != 1 || !q.Suggestions[0].IsTest {
		t.Fatalf("queue item %+v", q)
	}
	run := must[*ai.Run](t)(e.app.AI.Run(ctx, *q.RunID))
	if run.Status != "SUCCEEDED" || run.Actual == nil || *run.Actual <= 0 || run.InputTokens == nil || *run.Actual > run.Reserved {
		t.Fatalf("run %+v", run)
	}
	b := must[*ai.BudgetView](t)(e.app.AI.Budget(ctx))
	if b.Period.Spent != *run.Actual || b.Period.Reserved != 0 {
		t.Fatalf("budget spent %d reserved %d, run actual %d", b.Period.Spent, b.Period.Reserved, *run.Actual)
	}
	// Accepting a task suggestion records a task event; double decision refused.
	must[*ai.Suggestion](t)(e.app.AI.DecideSuggestion(ctx, q.Suggestions[0].ID, true))
	if _, err := e.app.AI.DecideSuggestion(ctx, q.Suggestions[0].ID, false); !apperr.Is(err, "suggestion_decided") {
		t.Fatalf("expected suggestion_decided, got %v", err)
	}

	// SPEC_DRAFT suggestion is applied to the draft only after a human accepts it.
	spec := must[*specifications.Spec](t)(e.app.Specs.Create(ctx, specifications.CreateInput{ProjectID: p.ID, Title: "Уведомления об оплате", SpecType: "FEATURE"}))
	sr := must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "SPEC_DRAFT", SubjectType: ai.SubjectSpecVersion, SubjectID: *spec.CurrentVersionID}))
	check(t, e.app.AI.ProcessQueue(e.bg))
	sq := must[*ai.QueueView](t)(e.app.AI.QueueItem(ctx, sr.QueueID))
	if sq.Status != "DONE" || len(sq.Suggestions) != 1 {
		t.Fatalf("spec queue %+v", sq)
	}
	var goal string
	check(t, e.app.DB.Pool.QueryRow(e.bg, `SELECT content FROM specification_sections WHERE spec_version_id=$1 AND section_key='goal'`, *spec.CurrentVersionID).Scan(&goal))
	if goal != "" {
		t.Fatal("AI draft applied before acceptance")
	}
	must[*ai.Suggestion](t)(e.app.AI.DecideSuggestion(ctx, sq.Suggestions[0].ID, true))
	var aiGen bool
	check(t, e.app.DB.Pool.QueryRow(e.bg, `SELECT content, ai_generated FROM specification_sections WHERE spec_version_id=$1 AND section_key='goal'`, *spec.CurrentVersionID).Scan(&goal, &aiGen))
	if goal == "" || !aiGen {
		t.Fatal("accepted AI draft not applied")
	}

	// Escalation: standard model reports unresolved → complex model run with parent + reason.
	from := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	inv := must[*investigations.Investigation](t)(e.app.Investigations.Create(ctx, investigations.CreateInput{ProjectID: p.ID, Type: "INTEGRATION_FAILURE",
		Title: "Оплата не дошла [[mock:unresolved]]", ExternalSystem: "MOCK", ObjectType: "deal", ObjectID: "1001", TimeFrom: &from, TimeTo: &to}))
	ir := must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "ROOT_CAUSE_INVESTIGATION", SubjectType: ai.SubjectInvestigation, SubjectID: inv.ID}))
	check(t, e.app.AI.ProcessQueue(e.bg))
	iq := must[*ai.QueueView](t)(e.app.AI.QueueItem(ctx, ir.QueueID))
	if iq.Status != "DONE" {
		t.Fatalf("investigation queue %+v", iq)
	}
	erun := must[*ai.Run](t)(e.app.AI.Run(ctx, *iq.RunID))
	if erun.ModelID != "mock-complex" || erun.ParentRunID == nil || erun.EscalationReason == nil {
		t.Fatalf("escalation run %+v", erun)
	}
	parent := must[*ai.Run](t)(e.app.AI.Run(ctx, *erun.ParentRunID))
	if parent.ModelID != "mock-standard" || parent.Status != "SUCCEEDED" {
		t.Fatalf("parent run %+v", parent)
	}
	var payload map[string]any
	check(t, json.Unmarshal(iq.Suggestions[0].Payload, &payload))
	if payload["escalation_reason"] == nil || payload["standard_result"] == nil {
		t.Fatalf("payload %v", payload)
	}
	// Accepting adds AI hypotheses (never confirmed facts).
	must[*ai.Suggestion](t)(e.app.AI.DecideSuggestion(ctx, iq.Suggestions[0].ID, true))
	hs := must[[]investigations.Hypothesis](t)(e.app.Investigations.Hypotheses(ctx, inv.ID))
	if len(hs) == 0 || !hs[0].AIGenerated || hs[0].Status == "CONFIRMED" {
		t.Fatalf("hypotheses %+v", hs)
	}

	// Usage report by model.
	rows := must[[]ai.UsageRow](t)(e.app.AI.Usage(ctx, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "model"))
	if len(rows) < 2 {
		t.Fatalf("usage rows %+v", rows)
	}

	// Circuit breaker: provider failures → retries with backoff → circuit opens → Fallback, core unaffected.
	task2, _ := mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Сбой [[mock:fail]]", Type: "MAINTENANCE"}))
	calls := mock.Calls.Load()
	fr := must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task2.ID}))
	for range 3 {
		check(t, e.app.AI.ProcessQueue(e.bg))
		_, err := e.app.DB.Pool.Exec(e.bg, `UPDATE ai_processing_queue SET run_at=now() WHERE id=$1 AND status='PENDING'`, fr.QueueID)
		check(t, err)
	}
	if e.app.AI.Breaker().State() != ai.CircuitOpen {
		t.Fatalf("breaker %s after %d calls", e.app.AI.Breaker().State(), mock.Calls.Load()-calls)
	}
	if st := e.app.AI.Status(ctx); st.Mode != ai.ModeUnavailable || !st.FallbackMode {
		t.Fatalf("status %+v", st)
	}
	check(t, e.app.AI.ProcessQueue(e.bg))
	fq := must[*ai.QueueView](t)(e.app.AI.QueueItem(ctx, fr.QueueID))
	if fq.Status != "WAITING_FALLBACK" {
		t.Fatalf("expected WAITING_FALLBACK, got %s (%v)", fq.Status, fq.LastError)
	}
	// Core keeps working in Fallback Mode.
	mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Задача в Fallback Mode", Type: "MAINTENANCE"}))
	var failedRuns int
	check(t, e.app.DB.Pool.QueryRow(e.bg, `SELECT count(*) FROM ai_runs WHERE status='FAILED' AND error_class='SERVER'`).Scan(&failedRuns))
	if failedRuns != 3 {
		t.Fatalf("failed runs %d", failedRuns)
	}
	b = must[*ai.BudgetView](t)(e.app.AI.Budget(ctx))
	if b.Period.Reserved != 0 {
		t.Fatalf("reservations leaked: %d", b.Period.Reserved)
	}
}

func TestAIBudgetLimitsAndThresholds(t *testing.T) {
	e, _ := newAIEnv(t)
	ctx := e.ownerCtx()
	p := e.project("BUD")
	task, _ := mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Бюджетная задача", Type: "MAINTENANCE"}))

	// Raising above $50 requires the OWNER's explicit confirmation.
	_, err := e.app.AI.UpdateBudget(ctx, ai.BudgetInput{TotalLimit: 60_000_000, Standard: 42_000_000, Complex: 12_000_000, Reserve: 6_000_000})
	if !apperr.Is(err, "confirmation_required") {
		t.Fatalf("expected confirmation_required, got %v", err)
	}
	must[*ai.BudgetView](t)(e.app.AI.UpdateBudget(ctx, ai.BudgetInput{TotalLimit: 60_000_000, Standard: 42_000_000, Complex: 12_000_000, Reserve: 6_000_000,
		ConfirmAboveDefault: true, ConfirmationPhrase: ai.ConfirmationPhrase}))

	// Simulate 85% spent: P3 and non-P1 Opus requests are blocked; P2 standard still allowed.
	_, err = e.app.DB.Pool.Exec(e.bg, `UPDATE ai_budget_periods SET spent_micro_usd=51000000`)
	check(t, err)
	_, err = e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "GENERAL_CONSULTATION", SubjectType: ai.SubjectTask, SubjectID: task.ID})
	if !apperr.Is(err, "ai_budget_exceeded") || apperr.As(err).Details["reason"] != "optional_blocked_80" {
		t.Fatalf("expected optional_blocked_80, got %v", err)
	}
	must[*ai.EnqueueResult](t)(e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task.ID}))
	check(t, e.app.AI.ProcessQueue(e.bg))

	// Threshold notifications were sent once (50..80) to the OWNER.
	var n int
	check(t, e.app.DB.Pool.QueryRow(e.bg, `SELECT count(*) FROM notifications WHERE event_type='BUDGET_WARNING' AND user_id=$1`, e.owner.ID).Scan(&n))
	if n != 1 {
		t.Fatalf("budget warnings %d", n)
	}

	// 100%: new paid requests are blocked, status reports AI_BUDGET_EXCEEDED, core still works.
	_, err = e.app.DB.Pool.Exec(e.bg, `UPDATE ai_budget_periods SET spent_micro_usd=total_limit_micro_usd`)
	check(t, err)
	if st := e.app.AI.Status(ctx); st.Mode != ai.ModeBudgetExceeded {
		t.Fatalf("status %+v", st)
	}
	_, err = e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "TASK_CLASSIFICATION", SubjectType: ai.SubjectTask, SubjectID: task.ID, Priority: "P1"})
	if !apperr.Is(err, "ai_budget_exceeded") {
		t.Fatalf("P1 must not exceed the total limit, got %v", err)
	}
	mkTask(t)(e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Работа без AI", Type: "MAINTENANCE"}))

	// Project limit is enforced and cannot be bypassed.
	_, err = e.app.DB.Pool.Exec(e.bg, `UPDATE ai_budget_periods SET spent_micro_usd=0`)
	check(t, err)
	zero := int64(1)
	check(t, e.app.AI.SetProjectBudget(ctx, p.ID, &zero))
	_, err = e.app.AI.Enqueue(ctx, ai.EnqueueInput{Operation: "CODE_REVIEW", SubjectType: ai.SubjectTask, SubjectID: task.ID})
	if !apperr.Is(err, "ai_budget_exceeded") || apperr.As(err).Details["reason"] != "project_limit" {
		t.Fatalf("expected project_limit, got %v", err)
	}

	// Pricing change keeps history.
	must[*ai.Pricing](t)(e.app.AI.SetPricing(ctx, "mock-standard", ai.PricingInput{InputPerMTok: 2_000_000, OutputPerMTok: 10_000_000}))
	var prices int
	check(t, e.app.DB.Pool.QueryRow(e.bg, `SELECT count(*) FROM ai_model_pricing WHERE model_id='mock-standard'`).Scan(&prices))
	if prices != 2 {
		t.Fatalf("pricing history rows %d", prices)
	}
}

func mkTask(t *testing.T) func(*tasks.Task, []tasks.Duplicate, error) (*tasks.Task, []tasks.Duplicate) {
	return func(v *tasks.Task, d []tasks.Duplicate, err error) (*tasks.Task, []tasks.Duplicate) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v, d
	}
}
