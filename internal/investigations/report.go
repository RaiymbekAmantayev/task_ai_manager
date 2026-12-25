package investigations

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

// ReportContent mirrors the 20 report sections of spec §14.12.
type ReportContent struct {
	Format             string           `json:"format"`
	Summary            string           `json:"summary"`
	ReportID           string           `json:"report_id"`
	InvestigationKey   string           `json:"investigation_key"`
	ExternalSystem     string           `json:"external_system"`
	Objects            []Object         `json:"investigated_objects"`
	ProblemDescription string           `json:"problem_description"`
	Period             map[string]any   `json:"investigation_period"`
	DataSources        []DataSource     `json:"data_sources"`
	CollectionResults  map[string]any   `json:"collection_results"`
	Timeline           []TimelineEntry  `json:"event_timeline"`
	ConfirmedFacts     []FindingEntry   `json:"confirmed_facts"`
	DetectedErrors     []FindingEntry   `json:"detected_errors"`
	RootCause          map[string]any   `json:"root_cause"`
	Hypotheses         []Hypothesis     `json:"hypotheses"`
	BusinessImpact     []FindingEntry   `json:"business_impact"`
	TechnicalImpact    []FindingEntry   `json:"technical_impact"`
	MissingEvidence    []FindingEntry   `json:"missing_evidence"`
	Recommendations    []FindingEntry   `json:"recommendations"`
	ProposedFix        string           `json:"proposed_fix"`
	RelatedTasks       []map[string]any `json:"related_tasks"`
	EvidenceRefs       []EvidenceRef    `json:"evidence_references"`
	GeneratedAt        time.Time        `json:"generated_at"`
	Method             string           `json:"method"`
}

type TimelineEntry struct {
	Time       time.Time `json:"time"`
	Basis      string    `json:"basis"`
	System     string    `json:"system"`
	EventType  string    `json:"event_type"`
	Object     string    `json:"object"`
	Actor      string    `json:"actor"`
	EvidenceID uuid.UUID `json:"evidence_id"`
	Links      []string  `json:"links"`
}

type FindingEntry struct {
	Classification string      `json:"classification"`
	Category       string      `json:"category"`
	Statement      string      `json:"statement"`
	EvidenceIDs    []uuid.UUID `json:"evidence_ids"`
	AIGenerated    bool        `json:"ai_generated"`
}

type EvidenceRef struct {
	ID     uuid.UUID `json:"id"`
	Kind   string    `json:"kind"`
	Source string    `json:"source"`
	SHA256 string    `json:"sha256"`
}

type Report struct {
	ID          uuid.UUID       `db:"id" json:"id"`
	Version     int             `db:"version" json:"version"`
	Status      string          `db:"status" json:"status"`
	Content     json.RawMessage `db:"content" json:"content"`
	Markdown    string          `db:"rendered_markdown" json:"markdown"`
	ContentHash []byte          `db:"content_hash" json:"-"`
	HashHex     string          `db:"-" json:"content_hash"`
	GeneratedBy string          `db:"generated_by_kind" json:"generated_by_kind"`
	CreatedAt   time.Time       `db:"created_at" json:"created_at"`
}

const reportCols = `id, version, status, content, rendered_markdown, content_hash, generated_by_kind, created_at`

func (s *Service) Reports(ctx context.Context, id uuid.UUID) ([]Report, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	rs, err := database.CollectRows[Report](s.db.Q(ctx).Query(ctx, `SELECT `+reportCols+` FROM investigation_reports WHERE investigation_id=$1 ORDER BY version DESC`, id))
	for i := range rs {
		rs[i].HashHex = crypto.Hex(rs[i].ContentHash)
	}
	return rs, err
}

func (s *Service) LatestReport(ctx context.Context, id uuid.UUID) (*Report, error) {
	rs, err := s.Reports(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rs) == 0 {
		return nil, apperr.NotFound("report")
	}
	return &rs[0], nil
}

func entries(fs []Finding, pred func(Finding) bool) []FindingEntry {
	out := []FindingEntry{}
	for _, f := range fs {
		if f.SupersededBy == nil && pred(f) {
			out = append(out, FindingEntry{f.Classification, f.Category, f.Statement, f.EvidenceIDs, f.AIGenerated})
		}
	}
	return out
}

// GenerateReport builds a deterministic structured report (new DRAFT version) and moves the investigation to REPORT_READY.
func (s *Service) GenerateReport(ctx context.Context, id uuid.UUID) (*Report, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	switch inv.Status {
	case StCollected, StAnalyzing, StWaitingForData, StReportReady, StRootCauseConfirmed, StRootCauseNot, StCreated:
	default:
		return nil, apperr.Rule("not_ready", "report can be generated after data collection (status "+inv.Status+")")
	}
	content, err := s.buildReport(ctx, inv)
	if err != nil {
		return nil, err
	}
	md := RenderReportMarkdown(inv, content)
	var rid uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var n int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT coalesce(max(version),0) FROM investigation_reports WHERE investigation_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		content.ReportID = fmt.Sprintf("%s-R%d", inv.Key, n+1)
		md = RenderReportMarkdown(inv, content)
		hash, canonical, err := crypto.CanonicalHash(content)
		if err != nil {
			return err
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO investigation_reports (investigation_id, version, content, rendered_markdown, content_hash, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, id, n+1, canonical, md, hash, actor.UserIDPtr(ctx)).Scan(&rid); err != nil {
			return err
		}
		// move along the state machine to REPORT_READY
		for _, step := range pathTo(inv.Status, StReportReady) {
			if err := s.transition(ctx, inv, step, "report generated"); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "investigation.report_generated", &inv.ProjectID, "investigation", id, map[string]any{"version": n + 1, "hash": crypto.Hex(hash)})
		return err
	})
	if err != nil {
		return nil, err
	}
	r, err := database.CollectOne[Report](s.db.Q(ctx).Query(ctx, `SELECT `+reportCols+` FROM investigation_reports WHERE id=$1`, rid))
	if err != nil {
		return nil, err
	}
	r.HashHex = crypto.Hex(r.ContentHash)
	return &r, nil
}

func pathTo(from, to string) []string {
	switch from {
	case StCreated:
		return []string{StAnalyzing, StReportReady}
	case StCollected, StWaitingForData:
		return []string{StAnalyzing, StReportReady}
	case StAnalyzing:
		return []string{StReportReady}
	case StRootCauseConfirmed, StRootCauseNot:
		return []string{StAnalyzing, StReportReady}
	}
	return nil
}

func (s *Service) buildReport(ctx context.Context, inv *Investigation) (*ReportContent, error) {
	objs, err := database.CollectRows[Object](s.db.Q(ctx).Query(ctx, `SELECT id, external_system_code, object_type, object_id, role, discovered_via FROM investigation_objects WHERE investigation_id=$1 ORDER BY role, object_type`, inv.ID))
	if err != nil {
		return nil, err
	}
	ds, err := database.CollectRows[DataSource](s.db.Q(ctx).Query(ctx, `SELECT id, source_kind, connection_id, object_type, object_id, status, requests_made,
		items_collected, started_at, finished_at, error, missing_info FROM investigation_data_sources WHERE investigation_id=$1 ORDER BY started_at NULLS LAST`, inv.ID))
	if err != nil {
		return nil, err
	}
	evs, err := s.events(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	links, err := database.CollectRows[Link](s.db.Q(ctx).Query(ctx, `SELECT id, event_a_id, event_b_id, match_type, match_value, certainty, time_delta_ms, created_by_kind
		FROM investigation_event_links WHERE investigation_id=$1`, inv.ID))
	if err != nil {
		return nil, err
	}
	fs, err := s.findings(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	hyps, err := database.CollectRows[Hypothesis](s.db.Q(ctx).Query(ctx, `SELECT `+hypCols+` FROM investigation_hypotheses WHERE investigation_id=$1 ORDER BY created_at`, inv.ID))
	if err != nil {
		return nil, err
	}
	evMeta, err := database.CollectRows[EvidenceMeta](s.db.Q(ctx).Query(ctx, `SELECT id, kind, request_method, request_url_sanitized, response_status, collected_at,
		content_type, file_name, length(content) AS size, sha256, redactions FROM evidence WHERE owner_kind='INVESTIGATION' AND owner_id=$1 ORDER BY collected_at`, inv.ID))
	if err != nil {
		return nil, err
	}
	type relTask struct {
		ID       uuid.UUID `db:"id"`
		Key      string    `db:"key"`
		Title    string    `db:"title"`
		Status   string    `db:"status"`
		Relation string    `db:"relation"`
	}
	rts, err := database.CollectRows[relTask](s.db.Q(ctx).Query(ctx, `SELECT t.id, p.key || '-' || t.number AS key, t.title, t.status, r.relation
		FROM investigation_related_tasks r JOIN tasks t ON t.id=r.task_id JOIN projects p ON p.id=t.project_id WHERE r.investigation_id=$1 ORDER BY r.created_at`, inv.ID))
	if err != nil {
		return nil, err
	}
	linkDesc := map[uuid.UUID][]string{}
	for _, l := range links {
		d := fmt.Sprintf("%s=%s (%s)", l.MatchType, deref(l.MatchValue), l.Certainty)
		if l.MatchType == "TIME_PROXIMITY" && l.TimeDeltaMs != nil {
			d = fmt.Sprintf("TIME_PROXIMITY Δ%dms (HYPOTHESIS)", *l.TimeDeltaMs)
		}
		linkDesc[l.EventA] = append(linkDesc[l.EventA], d)
		linkDesc[l.EventB] = append(linkDesc[l.EventB], d)
	}
	c := &ReportContent{Format: "pam-investigation-report/1", InvestigationKey: inv.Key, ProblemDescription: inv.ProblemDescription,
		Objects: nonNilSlice(objs), DataSources: nonNilSlice(ds), GeneratedAt: time.Now().UTC().Truncate(time.Second), Method: "DETERMINISTIC"}
	if inv.ExternalSystem != nil {
		c.ExternalSystem = *inv.ExternalSystem
	}
	c.Period = map[string]any{"from": inv.TimeFrom, "to": inv.TimeTo, "timezone": deref(inv.Timezone)}
	var requests, items int
	statusCount := map[string]int{}
	for _, d := range ds {
		requests += d.RequestsMade
		items += d.ItemsCollected
		statusCount[d.Status]++
	}
	c.CollectionResults = map[string]any{"data_sources": len(ds), "api_requests": requests, "items_collected": items, "events": len(evs),
		"evidence_items": len(evMeta), "by_status": statusCount, "exact_links": countLinks(links, "EXACT"), "hypothesis_links": countLinks(links, "HYPOTHESIS")}
	for _, e := range evs {
		obj := strings.Trim(deref(e.ObjectType)+" "+deref(e.ObjectID), " ")
		c.Timeline = append(c.Timeline, TimelineEntry{Time: e.SortAt.UTC(), Basis: e.SortBasis, System: e.System, EventType: e.EventType, Object: obj,
			Actor: deref(e.Actor), EvidenceID: e.EvidenceID, Links: nonNilStrings(linkDesc[e.ID])})
	}
	if c.Timeline == nil {
		c.Timeline = []TimelineEntry{}
	}
	c.ConfirmedFacts = entries(fs, func(f Finding) bool { return f.Classification == "FACT" && f.Category != "ERROR" })
	c.DetectedErrors = entries(fs, func(f Finding) bool { return f.Category == "ERROR" })
	c.MissingEvidence = entries(fs, func(f Finding) bool { return f.Category == "MISSING_EVIDENCE" || f.Classification == "UNKNOWN" })
	c.Recommendations = entries(fs, func(f Finding) bool { return f.Category == "RECOMMENDATION" })
	c.BusinessImpact = entries(fs, func(f Finding) bool { return f.Category == "CONSEQUENCES" })
	c.TechnicalImpact = entries(fs, func(f Finding) bool {
		return slices.Contains([]string{"FAILURE_STAGE", "EXECUTED_OPS", "NOT_EXECUTED_OPS", "DATA_CHANGED", "DATA_UNCHANGED", "PROPAGATION"}, f.Category)
	})
	c.Hypotheses = nonNilSlice(hyps)
	rootFacts := entries(fs, func(f Finding) bool { return f.Category == "ROOT_CAUSE" && f.Classification == "FACT" })
	var candidates []string
	for _, h := range hyps {
		if h.IsRootCauseCandidate && h.Status == "OPEN" {
			candidates = append(candidates, h.Statement)
		}
	}
	if len(rootFacts) > 0 {
		c.RootCause = map[string]any{"status": "CONFIRMED", "classification": "FACT", "statements": rootFacts}
	} else {
		c.RootCause = map[string]any{"status": "NOT_CONFIRMED", "classification": "UNKNOWN",
			"note": "Первопричина не подтверждена доказательствами. Кандидаты ниже — гипотезы.", "candidate_hypotheses": nonNilStrings(candidates)}
	}
	var fixes []string
	for _, r := range c.Recommendations {
		fixes = append(fixes, r.Statement)
	}
	if len(fixes) > 0 {
		c.ProposedFix = strings.Join(fixes, "\n")
	} else {
		c.ProposedFix = "Не определено: требуется подтверждённая первопричина."
	}
	for _, t := range rts {
		c.RelatedTasks = append(c.RelatedTasks, map[string]any{"id": t.ID, "key": t.Key, "title": t.Title, "status": t.Status, "relation": t.Relation})
	}
	if c.RelatedTasks == nil {
		c.RelatedTasks = []map[string]any{}
	}
	for _, e := range evMeta {
		src := deref(e.URL)
		if src == "" {
			src = deref(e.FileName)
		}
		c.EvidenceRefs = append(c.EvidenceRefs, EvidenceRef{ID: e.ID, Kind: e.Kind, Source: src, SHA256: crypto.Hex(e.SHA256)})
	}
	if c.EvidenceRefs == nil {
		c.EvidenceRefs = []EvidenceRef{}
	}
	rc := "первопричина НЕ подтверждена"
	if len(rootFacts) > 0 {
		rc = "первопричина подтверждена доказательствами"
	}
	c.Summary = fmt.Sprintf("%s: собрано %d событий из %d источников, обнаружено ошибок: %d; %s. Недостающих данных: %d.",
		inv.Key, len(evs), len(ds), len(c.DetectedErrors), rc, len(c.MissingEvidence))
	return c, nil
}

func countLinks(ls []Link, certainty string) int {
	n := 0
	for _, l := range ls {
		if l.Certainty == certainty {
			n++
		}
	}
	return n
}

func nonNilSlice[T any](x []T) []T {
	if x == nil {
		return []T{}
	}
	return x
}

func nonNilStrings(x []string) []string {
	if x == nil {
		return []string{}
	}
	return x
}

// RenderReportMarkdown renders the report sections in order.
func RenderReportMarkdown(inv *Investigation, c *ReportContent) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("# Отчёт по расследованию %s — %s\n\n", inv.Key, inv.Title)
	w("## 1. Investigation Summary\n%s\n\n", c.Summary)
	w("## 2. Report ID\n%s (сформирован %s, метод: %s)\n\n", c.ReportID, c.GeneratedAt.Format(time.RFC3339), c.Method)
	w("## 3. External System\n%s\n\n", orDefault(c.ExternalSystem, "—"))
	w("## 4. Investigated Objects\n")
	for _, o := range c.Objects {
		w("- %s %s/%s (%s, %s)\n", o.System, o.ObjectType, o.ObjectID, o.Role, o.DiscoveredVia)
	}
	w("\n## 5. Problem Description\n%s\n\n", orDefault(c.ProblemDescription, "—"))
	w("## 6. Investigation Period\nс %v по %v (%v)\n\n", fmtTime(c.Period["from"]), fmtTime(c.Period["to"]), c.Period["timezone"])
	w("## 7. Data Sources\n")
	for _, d := range c.DataSources {
		w("- %s %s %s — %s, запросов: %d, элементов: %d\n", d.SourceKind, deref(d.ObjectType), deref(d.ObjectID), d.Status, d.RequestsMade, d.ItemsCollected)
	}
	w("\n## 8. Collection Results\n")
	for _, k := range []string{"data_sources", "api_requests", "items_collected", "events", "evidence_items", "exact_links", "hypothesis_links"} {
		w("- %s: %v\n", k, c.CollectionResults[k])
	}
	w("\n## 9. Event Timeline (UTC)\n| Время | Основа | Система | Событие | Объект | Связи |\n|---|---|---|---|---|---|\n")
	for i, t := range c.Timeline {
		if i >= 500 {
			w("| … | | | ещё %d событий в JSON-версии | | |\n", len(c.Timeline)-500)
			break
		}
		w("| %s | %s | %s | %s | %s | %s |\n", t.Time.Format("2006-01-02 15:04:05"), t.Basis, t.System, mdEsc(t.EventType), mdEsc(t.Object), mdEsc(strings.Join(t.Links, "; ")))
	}
	section := func(n int, title string, list []FindingEntry) {
		w("\n## %d. %s\n", n, title)
		if len(list) == 0 {
			w("Нет данных.\n")
		}
		for _, f := range list {
			ai := ""
			if f.AIGenerated {
				ai = " _(AI)_"
			}
			w("- **[%s]** %s%s (доказательства: %d)\n", f.Classification, f.Statement, ai, len(f.EvidenceIDs))
		}
	}
	section(10, "Confirmed Facts", c.ConfirmedFacts)
	section(11, "Detected Errors", c.DetectedErrors)
	w("\n## 12. Root Cause\n")
	if c.RootCause["status"] == "CONFIRMED" {
		for _, f := range c.RootCause["statements"].([]FindingEntry) {
			w("- **[FACT]** %s\n", f.Statement)
		}
	} else {
		w("**Первопричина не подтверждена.** Ниже приведены только гипотезы.\n")
		for _, h := range c.RootCause["candidate_hypotheses"].([]string) {
			w("- [HYPOTHESIS] %s\n", h)
		}
	}
	w("\n## 13. Hypotheses\n")
	if len(c.Hypotheses) == 0 {
		w("Нет.\n")
	}
	for _, h := range c.Hypotheses {
		w("- [%s] %s\n", h.Status, h.Statement)
	}
	section(14, "Business Impact", c.BusinessImpact)
	section(15, "Technical Impact", c.TechnicalImpact)
	section(16, "Missing Evidence", c.MissingEvidence)
	section(17, "Recommendations", c.Recommendations)
	w("\n## 18. Proposed Fix\n%s\n", c.ProposedFix)
	w("\n## 19. Related Tasks\n")
	if len(c.RelatedTasks) == 0 {
		w("Нет.\n")
	}
	for _, t := range c.RelatedTasks {
		w("- %v %v (%v, %v)\n", t["key"], t["title"], t["status"], t["relation"])
	}
	w("\n## 20. Evidence References\n")
	for _, e := range c.EvidenceRefs {
		w("- `%s` %s %s sha256:%s\n", e.ID, e.Kind, e.Source, e.SHA256[:16])
	}
	return b.String()
}

func fmtTime(v any) string {
	if t, ok := v.(*time.Time); ok && t != nil {
		return t.UTC().Format(time.RFC3339)
	}
	return "—"
}

func mdEsc(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }

// FinalizeReport makes the latest report FINAL (immutable). Requires a decided root-cause status.
func (s *Service) FinalizeReport(ctx context.Context, id uuid.UUID) (*Report, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != StRootCauseConfirmed && inv.Status != StRootCauseNot && inv.Status != StClosed {
		return nil, apperr.Rule("root_cause_undecided", "mark the root cause as confirmed or not confirmed before finalizing the report")
	}
	r, err := s.LatestReport(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.Status == "FINAL" {
		return r, nil
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE investigation_reports SET status='FINAL' WHERE id=$1`, r.ID); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "investigation.report_finalized", &inv.ProjectID, "investigation", id, map[string]any{"version": r.Version, "hash": r.HashHex})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.LatestReport(ctx, id)
}

// ---- task manager link (spec §14.14) ----

type TaskInput struct {
	FindingID   *uuid.UUID `json:"finding_id"`
	Type        string     `json:"type"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Priority    string     `json:"priority"`
}

// CreateTask creates a BUG/IMPROVEMENT/FEATURE task linked to the investigation without duplicates
// (one task per finding; similar open tasks of the same investigation are reused).
func (s *Service) CreateTask(ctx context.Context, id uuid.UUID, in TaskInput) (*tasks.Task, bool, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if in.Type == "" {
		in.Type = "BUG"
	}
	if !slices.Contains([]string{"BUG", "IMPROVEMENT", "FEATURE"}, in.Type) {
		return nil, false, apperr.Validation("type must be BUG, IMPROVEMENT or FEATURE")
	}
	if in.FindingID != nil {
		var existing uuid.UUID
		if s.db.Q(ctx).QueryRow(ctx, `SELECT task_id FROM investigation_related_tasks WHERE investigation_id=$1 AND finding_id=$2`, id, *in.FindingID).Scan(&existing) == nil {
			t, err := s.tasks.Get(ctx, existing)
			return t, false, err
		}
	}
	fs, err := s.findings(ctx, id)
	if err != nil {
		return nil, false, err
	}
	var finding *Finding
	for i := range fs {
		if in.FindingID != nil && fs[i].ID == *in.FindingID {
			finding = &fs[i]
		}
	}
	if in.FindingID != nil && finding == nil {
		return nil, false, apperr.NotFound("finding")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" && finding != nil {
		title = finding.Statement
		if r := []rune(title); len(r) > 200 {
			title = string(r[:200])
		}
	}
	if title == "" {
		title = "Исправление по " + inv.Key + ": " + inv.Title
	}
	// reuse a similar open task already linked to this investigation
	var dupID uuid.UUID
	if s.db.Q(ctx).QueryRow(ctx, `SELECT t.id FROM tasks t WHERE t.investigation_id=$1 AND t.status NOT IN ('DONE','CANCELLED') AND similarity(t.title, $2) > 0.6 LIMIT 1`, id, title).Scan(&dupID) == nil {
		err := s.db.WithTx(ctx, func(ctx context.Context) error {
			_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_related_tasks (investigation_id, task_id, finding_id, relation) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
				id, dupID, in.FindingID, relationFor(in.Type))
			return err
		})
		if err != nil {
			return nil, false, err
		}
		t, err := s.tasks.Get(ctx, dupID)
		return t, false, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Создано из расследования %s «%s».\n\n", inv.Key, inv.Title)
	if strings.TrimSpace(in.Description) != "" {
		b.WriteString(strings.TrimSpace(in.Description) + "\n\n")
	}
	if finding != nil {
		fmt.Fprintf(&b, "Вывод [%s/%s]: %s\nДоказательства: %d шт. (%s)\n\n", finding.Classification, finding.Category, finding.Statement, len(finding.EvidenceIDs), joinIDs(finding.EvidenceIDs))
	}
	for _, f := range fs {
		if f.SupersededBy == nil && f.Category == "ROOT_CAUSE" && f.Classification == "FACT" {
			fmt.Fprintf(&b, "Подтверждённая первопричина: %s\n", f.Statement)
		}
	}
	for _, f := range fs {
		if f.SupersededBy == nil && f.Category == "RECOMMENDATION" {
			fmt.Fprintf(&b, "Рекомендация: %s\n", f.Statement)
		}
	}
	if in.Type == "FEATURE" {
		b.WriteString("\nНовая функциональность: требуется ТЗ, утверждённое заказчиком.\n")
	}
	var task *tasks.Task
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		t, _, err := s.tasks.Create(ctx, tasks.CreateInput{ProjectID: inv.ProjectID, Title: title, Description: b.String(), Type: in.Type, Priority: in.Priority,
			InvestigationID: &id, IdempotencyKey: idemKey(id, in.FindingID, title)})
		if err != nil {
			return err
		}
		task = t
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_related_tasks (investigation_id, task_id, finding_id, relation) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			id, t.ID, in.FindingID, relationFor(in.Type)); err != nil {
			return database.MapError(err)
		}
		_, err = s.audit.Log(ctx, "investigation.task_created", &inv.ProjectID, "investigation", id, map[string]any{"task_id": t.ID, "finding_id": in.FindingID})
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return task, true, nil
}

func relationFor(t string) string {
	switch t {
	case "IMPROVEMENT":
		return "IMPROVEMENT"
	case "FEATURE":
		return "FEATURE"
	}
	return "FIX"
}

func idemKey(id uuid.UUID, finding *uuid.UUID, title string) string {
	if finding != nil {
		return "inv:" + id.String() + ":finding:" + finding.String()
	}
	return "inv:" + id.String() + ":title:" + crypto.Hex(crypto.SHA256([]byte(title)))[:16]
}

func joinIDs(ids []uuid.UUID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = id.String()[:8]
	}
	return strings.Join(s, ", ")
}

// Export returns the latest report as Markdown or JSON.
func (s *Service) Export(ctx context.Context, id uuid.UUID, format string) (string, []byte, error) {
	r, err := s.LatestReport(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if format == "json" {
		return "application/json", r.Content, nil
	}
	return "text/markdown; charset=utf-8", []byte(r.Markdown), nil
}
