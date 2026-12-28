package ai

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

const (
	SubjectTask          = "TASK"
	SubjectRequirement   = "REQUIREMENT"
	SubjectSpecVersion   = "SPEC_VERSION"
	SubjectInvestigation = "INVESTIGATION"
)

// Operations and the subject types they accept (spec §21.2).
var operationSubjects = map[string][]string{
	"TASK_CLASSIFICATION":             {SubjectTask},
	"REQUIREMENT_EXTRACTION":          {SubjectRequirement},
	"CLARIFICATION_GENERATION":        {SubjectRequirement, SubjectSpecVersion},
	"SPEC_DRAFT":                      {SubjectSpecVersion},
	"SPEC_REVIEW":                     {SubjectSpecVersion},
	"CODEBASE_ANALYSIS":               {SubjectTask},
	"INCIDENT_TIMELINE_EXPLANATION":   {SubjectInvestigation},
	"ROOT_CAUSE_INVESTIGATION":        {SubjectInvestigation},
	"COMPLEX_ARCHITECTURE_ANALYSIS":   {SubjectTask},
	"LARGE_INTEGRATION_INVESTIGATION": {SubjectInvestigation},
	"FINAL_COMPLEX_REVIEW":            {SubjectTask, SubjectSpecVersion},
	"CODE_REVIEW":                     {SubjectTask},
	"GENERAL_CONSULTATION":            {SubjectTask},
}

func Operations() map[string][]string { return operationSubjects }

// maxContextChars bounds every AI run's context (spec §23.1: limited, verifiable data set).
const maxContextChars = 120_000

// builtContext is the task-specific context sent to the model, plus its manifest of sources.
type builtContext struct {
	ProjectID       uuid.UUID
	TaskID          *uuid.UUID
	InvestigationID *uuid.UUID
	Text            string
	Manifest        []map[string]any
	SectionKeys     []string // SPEC_DRAFT: allowed section keys
}

type ctxBuilder struct {
	sb       strings.Builder
	manifest []map[string]any
	full     bool
}

func (b *ctxBuilder) add(kind string, id any, title, body string) {
	if b.full {
		return
	}
	body = redact.Text(body)
	title = redact.Text(title)
	chunk := fmt.Sprintf("<item kind=%q id=\"%v\">\n%s\n%s\n</item>\n", kind, id, title, body)
	if b.sb.Len()+len(chunk) > maxContextChars {
		remain := maxContextChars - b.sb.Len()
		if remain > 500 {
			b.sb.WriteString(chunk[:remain])
			b.sb.WriteString("\n[...context truncated...]\n")
		}
		b.full = true
		b.manifest = append(b.manifest, map[string]any{"kind": kind, "id": fmt.Sprint(id), "truncated": true})
		return
	}
	b.sb.WriteString(chunk)
	b.manifest = append(b.manifest, map[string]any{"kind": kind, "id": fmt.Sprint(id)})
}

// subjectProject resolves the subject's project (used for authorization before anything else).
func (s *Service) subjectProject(ctx context.Context, subjectType string, id uuid.UUID) (uuid.UUID, error) {
	table := map[string]string{SubjectTask: "tasks", SubjectRequirement: "customer_requests",
		SubjectSpecVersion: "spec_versions", SubjectInvestigation: "investigations"}[subjectType]
	if table == "" {
		return uuid.Nil, apperr.Validation("unknown subject_type")
	}
	var pid uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id FROM `+table+` WHERE id=$1`, id).Scan(&pid)
	if database.IsNoRows(err) {
		return uuid.Nil, apperr.NotFound(strings.ToLower(subjectType))
	}
	return pid, err
}

func (s *Service) buildContext(ctx context.Context, op, subjectType string, id uuid.UUID) (*builtContext, error) {
	pid, err := s.subjectProject(ctx, subjectType, id)
	if err != nil {
		return nil, err
	}
	bc := &builtContext{ProjectID: pid}
	b := &ctxBuilder{}
	q := s.db.Q(ctx)
	var project, stack string
	_ = q.QueryRow(ctx, `SELECT name || ' — ' || description, array_to_string(tech_stack, ', ') FROM projects WHERE id=$1`, pid).Scan(&project, &stack)
	b.add("project", pid, project, "Tech stack: "+stack)

	keywords := ""
	switch subjectType {
	case SubjectTask:
		var key, title, desc, typ, prio, status string
		var specID *uuid.UUID
		if err := q.QueryRow(ctx, `SELECT p.key || '-' || t.number, t.title, t.description, t.type, t.priority, t.status, t.specification_id
			FROM tasks t JOIN projects p ON p.id=t.project_id WHERE t.id=$1`, id).Scan(&key, &title, &desc, &typ, &prio, &status, &specID); err != nil {
			return nil, err
		}
		bc.TaskID = &id
		keywords = title
		b.add("task", key, title, fmt.Sprintf("Type: %s\nPriority: %s\nStatus: %s\n\n%s", typ, prio, status, desc))
		if specID != nil {
			s.addApprovedSpec(ctx, b, *specID)
		}
		if op == "CODEBASE_ANALYSIS" || op == "COMPLEX_ARCHITECTURE_ANALYSIS" || op == "CODE_REVIEW" || op == "FINAL_COMPLEX_REVIEW" {
			s.addCode(ctx, b, pid, title+" "+desc)
		}
	case SubjectRequirement:
		var num int64
		var title, desc, exp, act, typ string
		if err := q.QueryRow(ctx, `SELECT number, title, description, COALESCE(expected_result,''), COALESCE(actual_result,''), request_type
			FROM customer_requests WHERE id=$1`, id).Scan(&num, &title, &desc, &exp, &act, &typ); err != nil {
			return nil, err
		}
		keywords = title
		b.add("customer_request", fmt.Sprintf("REQ-%d", num), title, fmt.Sprintf("Type: %s\n\n%s\n\nExpected: %s\nActual: %s", typ, desc, exp, act))
		rows, err := q.Query(ctx, `SELECT id, code || ' ' || kind || ' ' || status, statement FROM requirements WHERE request_id=$1 AND status <> 'OBSOLETE' ORDER BY code`, id)
		if err == nil {
			for rows.Next() {
				var rid uuid.UUID
				var kind, text string
				if rows.Scan(&rid, &kind, &text) == nil {
					b.add("requirement", rid, kind, text)
				}
			}
			rows.Close()
		}
	case SubjectSpecVersion:
		var title, specType string
		var reqID, taskID *uuid.UUID
		var vnum int
		if err := q.QueryRow(ctx, `SELECT f.title, f.spec_type, f.request_id, f.task_id, v.version_number FROM spec_versions v
			JOIN feature_specs f ON f.id=v.spec_id WHERE v.id=$1`, id).Scan(&title, &specType, &reqID, &taskID, &vnum); err != nil {
			return nil, err
		}
		keywords = title
		bc.TaskID = taskID
		b.add("specification", id, fmt.Sprintf("%s (v%d, %s)", title, vnum, specType), "")
		if reqID != nil {
			var rt, rd string
			if q.QueryRow(ctx, `SELECT title, description FROM customer_requests WHERE id=$1`, *reqID).Scan(&rt, &rd) == nil {
				b.add("customer_request", *reqID, rt, rd)
			}
		}
		if taskID != nil {
			var tt, td string
			if q.QueryRow(ctx, `SELECT title, description FROM tasks WHERE id=$1`, *taskID).Scan(&tt, &td) == nil {
				b.add("task", *taskID, tt, td)
			}
		}
		rows, err := q.Query(ctx, `SELECT section_key, title, content FROM specification_sections WHERE spec_version_id=$1 ORDER BY position`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k, t, c string
			if rows.Scan(&k, &t, &c) == nil {
				bc.SectionKeys = append(bc.SectionKeys, k)
				if strings.TrimSpace(c) == "" {
					c = "(пусто)"
				}
				b.add("section", k, t, c)
			}
		}
		rows.Close()
	case SubjectInvestigation:
		var num int64
		var title, desc, sys, typ, exp, act, tz string
		var from, to *time.Time
		if err := q.QueryRow(ctx, `SELECT number, title, problem_description, COALESCE(external_system_code,''), type,
			COALESCE(expected_behavior,''), COALESCE(actual_behavior,''), timezone, time_from, time_to FROM investigations WHERE id=$1`, id).
			Scan(&num, &title, &desc, &sys, &typ, &exp, &act, &tz, &from, &to); err != nil {
			return nil, err
		}
		bc.InvestigationID = &id
		keywords = title
		b.add("investigation", fmt.Sprintf("INV-%d", num), title, fmt.Sprintf("Type: %s\nSystem: %s\nTimezone: %s\nPeriod: %v – %v\n\n%s\n\nExpected: %s\nActual: %s",
			typ, sys, tz, from, to, desc, exp, act))
		s.addTimeline(ctx, b, id)
		rows, err := q.Query(ctx, `SELECT id, classification, category, statement FROM investigation_findings
			WHERE investigation_id=$1 AND superseded_by IS NULL ORDER BY created_at`, id)
		if err == nil {
			for rows.Next() {
				var fid uuid.UUID
				var cls, cat, st string
				if rows.Scan(&fid, &cls, &cat, &st) == nil {
					b.add("finding", fid, cls+" / "+cat, st)
				}
			}
			rows.Close()
		}
	}
	s.addKnowledge(ctx, b, pid, keywords)
	bc.Text = b.sb.String()
	bc.Manifest = b.manifest
	return bc, nil
}

func (s *Service) addApprovedSpec(ctx context.Context, b *ctxBuilder, specID uuid.UUID) {
	q := s.db.Q(ctx)
	var vid *uuid.UUID
	if q.QueryRow(ctx, `SELECT approved_version_id FROM feature_specs WHERE id=$1`, specID).Scan(&vid) != nil || vid == nil {
		return
	}
	rows, err := q.Query(ctx, `SELECT section_key, title, content FROM specification_sections WHERE spec_version_id=$1 AND content <> '' ORDER BY position`, *vid)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, t, c string
		if rows.Scan(&k, &t, &c) == nil {
			b.add("approved_spec_section", k, t, c)
		}
	}
}

// addCode adds code structure (file paths and symbols, not file contents) relevant to the text.
func (s *Service) addCode(ctx context.Context, b *ctxBuilder, projectID uuid.UUID, text string) {
	words := keywordsOf(text, 12)
	if len(words) == 0 {
		return
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT cs.file_path, cs.kind, cs.name, COALESCE(cs.signature,'') FROM code_symbols cs
		JOIN repositories r ON r.id=cs.repository_id WHERE r.project_id=$1
		AND (lower(cs.name) LIKE ANY($2) OR lower(cs.file_path) LIKE ANY($2)) ORDER BY cs.file_path, cs.line_start LIMIT 80`, projectID, likePatterns(words))
	if err != nil {
		return
	}
	defer rows.Close()
	var sb strings.Builder
	n := 0
	for rows.Next() {
		var path, kind, name, sig string
		if rows.Scan(&path, &kind, &name, &sig) == nil {
			fmt.Fprintf(&sb, "%s: %s %s %s\n", path, kind, name, sig)
			n++
		}
	}
	if n > 0 {
		b.add("code_symbols", projectID, "Relevant code symbols (from repository scan)", sb.String())
	}
}

func (s *Service) addTimeline(ctx context.Context, b *ctxBuilder, invID uuid.UUID) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, external_system_code, event_type, COALESCE(object_type,''), COALESCE(object_id,''),
		sort_at, sort_basis, COALESCE(request_id,''), COALESCE(correlation_id,''), COALESCE(webhook_id,''), left(normalized_data::text, 300)
		FROM investigation_events WHERE investigation_id=$1 ORDER BY sort_at, id LIMIT 400`, invID)
	if err != nil {
		return
	}
	defer rows.Close()
	var sb strings.Builder
	for rows.Next() {
		var id uuid.UUID
		var sys, typ, ot, oid, basis, rid, cid, wid, data string
		var at time.Time
		if rows.Scan(&id, &sys, &typ, &ot, &oid, &at, &basis, &rid, &cid, &wid, &data) == nil {
			fmt.Fprintf(&sb, "[%s] %s %s %s %s/%s req=%s corr=%s webhook=%s data=%s\n", id, at.UTC().Format(time.RFC3339Nano), basis, sys, typ+" "+ot, oid, rid, cid, wid, data)
		}
	}
	b.add("timeline", invID, "Normalized timeline (UTC, ordered; event ids in brackets)", sb.String())
}

func (s *Service) addKnowledge(ctx context.Context, b *ctxBuilder, projectID uuid.UUID, text string) {
	words := keywordsOf(text, 8)
	if len(words) == 0 {
		return
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, knowledge_type, title, left(content, 2000), verification_status FROM project_knowledge
		WHERE project_id=$1 AND verification_status<>'OUTDATED' AND search @@ to_tsquery('simple', $2) ORDER BY ts_rank(search, to_tsquery('simple', $2)) DESC LIMIT 5`,
		projectID, strings.Join(words, " | "))
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var typ, title, content, ver string
		if rows.Scan(&id, &typ, &title, &content, &ver) == nil {
			b.add("knowledge", id, fmt.Sprintf("%s [%s, %s]", title, typ, ver), content)
		}
	}
}

// keywordsOf extracts distinct alphanumeric words (≥4 runes) for retrieval queries.
func keywordsOf(text string, n int) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'а' && r <= 'я' || r == 'ё')
	}) {
		if len([]rune(w)) < 4 || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
		if len(out) >= n {
			break
		}
	}
	return out
}

func likePatterns(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = "%" + w + "%"
	}
	return out
}
