package app

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

func TestInvestigationTimelineCorrelationAndReport(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("HRM")
	from := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	inv := must[*investigations.Investigation](t)(e.app.Investigations.Create(ctx, investigations.CreateInput{ProjectID: p.ID, Type: "INTEGRATION_FAILURE",
		Title: "Сделка не перешла в оплату во внутренней системе", ExternalSystem: "MOCK", ObjectType: "deal", ObjectID: "1001", TimeFrom: &from, TimeTo: &to}))
	inv = must[*investigations.Investigation](t)(e.app.Investigations.StartCollection(ctx, inv.ID))
	if inv.Status != investigations.StCollecting {
		t.Fatalf("status %s", inv.Status)
	}
	check(t, e.app.Investigations.Collect(e.bg, inv.ID)) // run the job synchronously
	inv = must[*investigations.Investigation](t)(e.app.Investigations.Get(ctx, inv.ID))
	if inv.Status != investigations.StCollected {
		t.Fatalf("status after collect %s", inv.Status)
	}
	logs := `{"timestamp":"2026-03-10T09:30:03Z","level":"info","event":"webhook_received","webhook_id":"wh-777","request_id":"req-1"}
{"timestamp":"2026-03-10T09:30:04Z","level":"error","event":"deal_update_failed","request_id":"req-1","message":"pq: duplicate key value","token":"sk-ant-api03-SECRETSECRETSECRETSECRET"}
2026-03-10 14:31:00 ERROR request_id=req-2 status=500 payment sync failed`
	res := must[*investigations.UploadResult](t)(e.app.Investigations.UploadLogs(ctx, inv.ID, "app.log", []byte(logs), "", "Asia/Almaty"))
	if res.Events != 3 || len(res.Redactions) == 0 {
		t.Fatalf("upload result %+v", res)
	}
	evs, links := must2(t)(e.app.Investigations.Timeline(ctx, inv.ID, investigations.TimelineFilter{}))
	if len(evs) < 5 {
		t.Fatalf("expected events, got %d", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].SortAt.Before(evs[i-1].SortAt) {
			t.Fatal("timeline not sorted")
		}
	}
	var exactWebhook, exactReq, proximity bool
	for _, l := range links {
		switch {
		case l.MatchType == "WEBHOOK_ID" && l.Certainty == "EXACT":
			exactWebhook = true
		case l.MatchType == "REQUEST_ID" && l.Certainty == "EXACT":
			exactReq = true
		case l.MatchType == "TIME_PROXIMITY":
			proximity = true
			if l.Certainty != "HYPOTHESIS" {
				t.Fatal("time proximity must be a hypothesis")
			}
		}
	}
	if !exactWebhook || !exactReq || !proximity {
		t.Fatalf("links: webhook=%v req=%v prox=%v", exactWebhook, exactReq, proximity)
	}
	// text log time without zone is interpreted in Asia/Almaty (UTC+5)
	var found bool
	for _, ev := range evs {
		if ev.RequestID != nil && *ev.RequestID == "req-2" {
			found = ev.SortAt.Equal(time.Date(2026, 3, 10, 9, 31, 0, 0, time.UTC)) && ev.SortBasis == "PROCESSED"
		}
	}
	if !found {
		t.Fatal("timezone conversion of text log failed")
	}
	// secrets never reach evidence
	evid := must[[]investigations.EvidenceMeta](t)(e.app.Investigations.Evidence(ctx, inv.ID))
	for _, m := range evid {
		_, _, content, err := e.app.Investigations.EvidenceContent(ctx, m.ID)
		check(t, err)
		if strings.Contains(string(content), "SECRETSECRET") {
			t.Fatal("secret stored in evidence")
		}
	}
	// evidence is immutable
	if _, err := e.app.DB.Pool.Exec(e.bg, `UPDATE evidence SET content='x' WHERE id=$1`, evid[0].ID); err == nil {
		t.Fatal("evidence updated")
	}
	// FACT without evidence is rejected; AI cannot assert FACT
	if _, err := e.app.Investigations.AddFinding(ctx, inv.ID, investigations.FindingInput{Classification: "FACT", Category: "WHAT", Statement: "x"}); !apperr.Is(err, "fact_requires_evidence") {
		t.Fatalf("expected fact_requires_evidence, got %v", err)
	}
	if _, err := e.app.Investigations.AddFinding(ctx, inv.ID, investigations.FindingInput{Classification: "FACT", Category: "WHAT", Statement: "x", EvidenceIDs: []uuid.UUID{evid[0].ID}, AIGenerated: true}); err == nil {
		t.Fatal("AI fact accepted")
	}
	fs := must[[]investigations.Finding](t)(e.app.Investigations.Findings(ctx, inv.ID))
	var errFinding *investigations.Finding
	for i := range fs {
		if fs[i].Category == "ERROR" && fs[i].Classification == "FACT" {
			errFinding = &fs[i]
		}
	}
	if errFinding == nil {
		t.Fatal("no system ERROR finding")
	}
	rep := must[*investigations.Report](t)(e.app.Investigations.GenerateReport(ctx, inv.ID))
	if !strings.Contains(rep.Markdown, "Первопричина не подтверждена") || !strings.Contains(rep.Markdown, "## 20. Evidence References") {
		t.Fatal("report content")
	}
	// cannot claim root cause without a confirmed hypothesis
	if _, err := e.app.Investigations.Transition(ctx, inv.ID, investigations.StRootCauseConfirmed, ""); !apperr.Is(err, "root_cause_not_confirmed") {
		t.Fatalf("expected root_cause_not_confirmed, got %v", err)
	}
	h := must[*investigations.Hypothesis](t)(e.app.Investigations.AddHypothesis(ctx, inv.ID, "Дубликат ключа при обновлении сделки", true, false))
	if _, err := e.app.Investigations.DecideHypothesis(ctx, inv.ID, h.ID, true, nil, ""); err == nil {
		t.Fatal("confirmation without evidence accepted")
	}
	must[*investigations.Hypothesis](t)(e.app.Investigations.DecideHypothesis(ctx, inv.ID, h.ID, true, errFinding.EvidenceIDs, "по логам"))
	must[*investigations.Investigation](t)(e.app.Investigations.Transition(ctx, inv.ID, investigations.StRootCauseConfirmed, ""))
	rep = must[*investigations.Report](t)(e.app.Investigations.GenerateReport(ctx, inv.ID))
	if rep.Version != 2 || !strings.Contains(rep.Markdown, "**[FACT]** Дубликат ключа") {
		t.Fatalf("report v2: %s", rep.Markdown[:200])
	}
	must[*investigations.Investigation](t)(e.app.Investigations.Transition(ctx, inv.ID, investigations.StRootCauseConfirmed, ""))
	fin := must[*investigations.Report](t)(e.app.Investigations.FinalizeReport(ctx, inv.ID))
	if fin.Status != "FINAL" {
		t.Fatal("not final")
	}
	if _, err := e.app.DB.Pool.Exec(e.bg, `UPDATE investigation_reports SET rendered_markdown='x' WHERE id=$1`, fin.ID); err == nil {
		t.Fatal("final report changed")
	}
	// task from finding, no duplicates
	t1, created := must3(t)(e.app.Investigations.CreateTask(ctx, inv.ID, investigations.TaskInput{FindingID: &errFinding.ID, Type: "BUG"}))
	if !created || t1.InvestigationID == nil {
		t.Fatal("task not created")
	}
	t2, created2 := must3(t)(e.app.Investigations.CreateTask(ctx, inv.ID, investigations.TaskInput{FindingID: &errFinding.ID, Type: "BUG"}))
	if created2 || t2.ID != t1.ID {
		t.Fatal("duplicate task created")
	}
}

func must2(t *testing.T) func([]investigations.Event, []investigations.Link, error) ([]investigations.Event, []investigations.Link) {
	return func(a []investigations.Event, b []investigations.Link, err error) ([]investigations.Event, []investigations.Link) {
		t.Helper()
		check(t, err)
		return a, b
	}
}

func must3(t *testing.T) func(*tasks.Task, bool, error) (*tasks.Task, bool) {
	return func(a *tasks.Task, b bool, err error) (*tasks.Task, bool) {
		t.Helper()
		check(t, err)
		return a, b
	}
}
