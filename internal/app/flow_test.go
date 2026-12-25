package app

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customerapproval"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/requirements"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

func ptr[T any](v T) *T { return &v }

// TestRequestToApprovedSpecUnblocksTask covers MVP criteria: request → spec → internal review → customer
// approval by link+code → approved-spec gate opens; OWNER cannot approve; frozen versions are immutable.
func TestRequestToApprovedSpecUnblocksTask(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("CRM")

	cust := must[*customers.Customer](t)(e.app.Customers.Create(ctx, customers.Input{Name: "ACME", ProjectID: &p.ID}))
	contact := must[*customers.Contact](t)(e.app.Customers.AddContact(ctx, cust.ID, customers.ContactInput{FullName: "Ivan Customer", TelegramID: ptr[int64](5555)}))
	check(t, e.app.Customers.SetApprovalRight(ctx, cust.ID, contact.ID, p.ID, true))

	req := must[*requirements.Request](t)(e.app.Requirements.Create(ctx, requirements.CreateInput{ProjectID: p.ID, CustomerID: &cust.ID,
		RequestType: "FEATURE", Title: "Экспорт сделок в Excel", Description: "Нужно выгружать сделки из воронки в Excel с фильтрами по дате."}))
	if req.Status != "ANALYZING" || len(req.Analysis) == 0 {
		t.Fatalf("analysis not run: %s", req.Status)
	}
	must[*requirements.Requirement](t)(e.app.Requirements.AddRequirement(ctx, req.ID, requirements.RequirementInput{Statement: "Выгрузка содержит колонки: название, сумма, этап"}))
	res := must[*requirements.ConvertResult](t)(e.app.Requirements.Convert(ctx, req.ID, requirements.ConvertInput{CreateTask: true}))
	if res.TaskID == nil {
		t.Fatal("task not created")
	}

	// gate: task with unapproved spec cannot move to work statuses
	task := must[*tasks.Task](t)(e.app.Tasks.Get(ctx, *res.TaskID))
	if _, err := e.app.Tasks.Transition(ctx, task.ID, "READY", ""); !apperr.Is(err, "spec_not_approved") {
		t.Fatalf("expected spec_not_approved, got %v", err)
	}

	sp := must[*specifications.Spec](t)(e.app.Specs.Get(ctx, res.SpecID))
	vid := *sp.CurrentVersionID
	for k, c := range map[string]string{"goal": "Выгрузка сделок", "acceptance_criteria": "Файл открывается в Excel", "scope": "Только сделки", "expected_behavior": "Кнопка Экспорт"} {
		must[*specifications.Section](t)(e.app.Specs.UpdateSection(ctx, vid, k, c, nil))
	}
	must[*specifications.Version](t)(e.app.Specs.Transition(ctx, vid, specifications.StatusInternalReview))

	// submission without internal approval is refused
	if _, err := e.app.CustomerApproval.Submit(ctx, customerapproval.SubmitInput{VersionID: vid, ContactIDs: []uuid.UUID{contact.ID}}); !apperr.Is(err, "internal_review_required") {
		t.Fatalf("expected internal_review_required, got %v", err)
	}
	must[*specifications.Version](t)(e.app.Specs.Review(ctx, vid, "APPROVED_INTERNALLY", "ok"))
	approvals := must[[]customerapproval.Approval](t)(e.app.CustomerApproval.Submit(ctx, customerapproval.SubmitInput{VersionID: vid, ContactIDs: []uuid.UUID{contact.ID}}))
	if len(approvals) != 1 || approvals[0].ReviewURL == "" || approvals[0].VerificationLevel != "LINK_AND_CODE" {
		t.Fatalf("unexpected approval: %+v", approvals)
	}
	token := approvals[0].ReviewURL[strings.LastIndex(approvals[0].ReviewURL, "/")+1:]

	// frozen: editing is refused by the service and by the database
	if _, err := e.app.Specs.UpdateSection(ctx, vid, "goal", "hack", nil); !apperr.Is(err, "version_not_editable") {
		t.Fatalf("expected version_not_editable, got %v", err)
	}
	if _, err := e.app.DB.Pool.Exec(e.bg, `UPDATE specification_sections SET content='x' WHERE spec_version_id=$1`, vid); err == nil {
		t.Fatal("db allowed editing a frozen section")
	}
	if _, err := e.app.DB.Pool.Exec(e.bg, `UPDATE spec_versions SET canonical_content='{}' WHERE id=$1`, vid); err == nil {
		t.Fatal("db allowed editing frozen canonical content")
	}

	// OWNER cannot approve on behalf of the customer
	if _, err := e.app.CustomerApproval.DecideByUser(ctx, approvals[0].ID, customerapproval.DecisionInput{Decision: "APPROVE", DocumentHash: approvals[0].DocumentHashHex}); err == nil {
		t.Fatal("owner was able to approve")
	}

	// link requires the Telegram code; use a capturing messenger
	m := &capMessenger{}
	e.app.CustomerApproval.SetMessenger(m)
	view := must[*customerapproval.ReviewView](t)(e.app.CustomerApproval.Review(e.bg, token, "1.2.3.4", "ua"))
	if !view.CodeRequired || len(view.Sections) == 0 {
		t.Fatalf("bad view: %+v", view)
	}
	if _, err := e.app.CustomerApproval.DecideByToken(e.bg, token, customerapproval.DecisionInput{Decision: "APPROVE", DocumentHash: view.DocumentHash}, "1.2.3.4", "ua"); !apperr.Is(err, "code_required") {
		t.Fatalf("expected code_required, got %v", err)
	}
	check(t, e.app.CustomerApproval.RequestCode(e.bg, token, "1.2.3.4", "ua"))
	code := m.lastCode()
	if err := e.app.CustomerApproval.VerifyCode(e.bg, token, "000000x", "1.2.3.4", "ua"); err == nil {
		t.Fatal("wrong code accepted")
	}
	check(t, e.app.CustomerApproval.VerifyCode(e.bg, token, code, "1.2.3.4", "ua"))
	// a wrong hash (stale document) is refused
	if _, err := e.app.CustomerApproval.DecideByToken(e.bg, token, customerapproval.DecisionInput{Decision: "APPROVE", DocumentHash: strings.Repeat("0", 64)}, "1.2.3.4", "ua"); err == nil {
		t.Fatal("stale hash accepted")
	}
	dec := must[*customerapproval.Approval](t)(e.app.CustomerApproval.DecideByToken(e.bg, token, customerapproval.DecisionInput{Decision: "APPROVE", DocumentHash: view.DocumentHash}, "1.2.3.4", "ua"))
	if dec.Status != "APPROVED" || dec.AuditLogID == nil {
		t.Fatalf("not approved: %+v", dec)
	}
	// second decision is refused
	if _, err := e.app.CustomerApproval.DecideByToken(e.bg, token, customerapproval.DecisionInput{Decision: "REJECT", Comment: "no", DocumentHash: view.DocumentHash}, "", ""); err == nil {
		t.Fatal("second decision accepted")
	}
	// decided approval is immutable in the DB
	if _, err := e.app.DB.Pool.Exec(e.bg, `UPDATE customer_approvals SET decision_comment='forged' WHERE id=$1`, dec.ID); err == nil {
		t.Fatal("db allowed changing a decided approval")
	}
	ok := must[bool](t)(e.app.Specs.VerifyHash(ctx, vid))
	if !ok {
		t.Fatal("hash verification failed")
	}

	// gate opens
	if _, err := e.app.Tasks.Transition(ctx, task.ID, "READY", ""); err != nil {
		t.Fatalf("gate should be open: %v", err)
	}

	// change after approval → new version, previous APPROVED kept until the new one is approved
	v2 := must[*specifications.Version](t)(e.app.Specs.NewVersion(ctx, sp.ID, "Добавить колонку менеджер"))
	if v2.VersionNumber != 2 || v2.Status != specifications.StatusDraft {
		t.Fatalf("bad v2: %+v", v2)
	}
	sp = must[*specifications.Spec](t)(e.app.Specs.Get(ctx, sp.ID))
	if sp.ApprovedVersionID == nil || *sp.ApprovedVersionID != vid {
		t.Fatal("approved version must stay until re-approval")
	}
	diff := must[[]specifications.SectionDiff](t)(e.app.Specs.Diff(ctx, vid, v2.ID))
	if len(diff) == 0 {
		t.Fatal("empty diff")
	}
	md := must[string](t)(e.app.Specs.Markdown(ctx, vid))
	if !strings.Contains(md, "SHA-256") {
		t.Fatal("markdown missing hash")
	}
}

func transitionChain(ctx context.Context, e *env, id uuid.UUID, statuses ...string) error {
	for _, s := range statuses {
		if _, err := e.app.Tasks.Transition(ctx, id, s, ""); err != nil {
			return err
		}
	}
	return nil
}

type capMessenger struct{ texts []string }

func (m *capMessenger) SendText(_ context.Context, _ int64, text string) error {
	m.texts = append(m.texts, text)
	return nil
}
func (m *capMessenger) SendApprovalRequest(_ context.Context, _ int64, _ uuid.UUID, text string) error {
	m.texts = append(m.texts, text)
	return nil
}
func (m *capMessenger) lastCode() string {
	re := regexp.MustCompile(`: (\d{6})\n`)
	for i := len(m.texts) - 1; i >= 0; i-- {
		if mm := re.FindStringSubmatch(m.texts[i]); mm != nil {
			return mm[1]
		}
	}
	return ""
}
