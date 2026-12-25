// Package requirements implements Customer Requirements Management (spec §11): customer requests,
// deterministic analysis (works without AI), structured requirements with history, clarifications,
// and conversion of a request into a specification + task.
package requirements

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

var RequestTypes = []string{"BUG", "FEATURE", "IMPROVEMENT", "GENERAL"}
var BusinessPriorities = []string{"LOW", "MEDIUM", "HIGH", "CRITICAL"}
var RequirementKinds = []string{"FUNCTIONAL", "NON_FUNCTIONAL", "BUSINESS_RULE", "CONSTRAINT"}
var RequirementStatuses = []string{"DRAFT", "NEEDS_CLARIFICATION", "CONFIRMED", "CONFLICT", "OBSOLETE"}

type Request struct {
	ID               uuid.UUID       `db:"id" json:"id"`
	ProjectID        uuid.UUID       `db:"project_id" json:"project_id"`
	ProjectKey       string          `db:"project_key" json:"project_key"`
	Number           int64           `db:"number" json:"number"`
	Key              string          `db:"key" json:"key"`
	CustomerID       *uuid.UUID      `db:"customer_id" json:"customer_id"`
	CustomerName     *string         `db:"customer_name" json:"customer_name"`
	ContactID        *uuid.UUID      `db:"contact_id" json:"contact_id"`
	RequestType      string          `db:"request_type" json:"request_type"`
	Title            string          `db:"title" json:"title"`
	Description      string          `db:"description" json:"description"`
	ExpectedResult   *string         `db:"expected_result" json:"expected_result"`
	ActualResult     *string         `db:"actual_result" json:"actual_result"`
	BusinessPriority *string         `db:"business_priority" json:"business_priority"`
	SourceChannel    string          `db:"source_channel" json:"source_channel"`
	RelatedObjects   json.RawMessage `db:"related_objects" json:"related_objects"`
	Status           string          `db:"status" json:"status"`
	DuplicateOf      *uuid.UUID      `db:"duplicate_of" json:"duplicate_of"`
	Analysis         json.RawMessage `db:"analysis" json:"analysis"`
	CreatedBy        uuid.UUID       `db:"created_by" json:"created_by"`
	CreatedByName    string          `db:"created_by_name" json:"created_by_name"`
	CreatedAt        time.Time       `db:"created_at" json:"created_at"`
}

const requestSelect = `SELECT r.id, r.project_id, p.key AS project_key, r.number, p.key || '-REQ-' || r.number AS key, r.customer_id, c.name AS customer_name,
	r.contact_id, r.request_type, r.title, r.description, r.expected_result, r.actual_result, r.business_priority, r.source_channel,
	r.related_objects, r.status, r.duplicate_of, r.analysis, r.created_by, u.display_name AS created_by_name, r.created_at
	FROM customer_requests r JOIN projects p ON p.id=r.project_id JOIN users u ON u.id=r.created_by LEFT JOIN customers c ON c.id=r.customer_id`

type Service struct {
	db     *database.DB
	perms  *permissions.Service
	audit  *audit.Service
	notify *notifications.Service
	specs  *specifications.Service
	tasks  *tasks.Service
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, n *notifications.Service, sp *specifications.Service, t *tasks.Service) *Service {
	return &Service{db: db, perms: p, audit: a, notify: n, specs: sp, tasks: t}
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (*Request, error) {
	r, err := database.CollectOne[Request](s.db.Q(ctx).Query(ctx, requestSelect+` WHERE r.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &r, nil
}

// Get returns a request; REPORTERs see only their own requests.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Request, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, r.ProjectID); err != nil {
		return nil, err
	}
	a := actor.From(ctx)
	if a.Role == actor.RoleReporter && r.CreatedBy != a.UserID {
		return nil, apperr.NotFound("request")
	}
	return r, nil
}

type ListFilter struct {
	ProjectID *uuid.UUID
	Status    string
	Type      string
	Query     string
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Request, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewProject, *f.ProjectID); err != nil {
			return nil, err
		}
		args = append(args, *f.ProjectID)
		where = append(where, fmt.Sprintf("r.project_id=$%d", len(args)))
	} else {
		ids, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		if ids != nil {
			args = append(args, ids)
			where = append(where, fmt.Sprintf("r.project_id = ANY($%d)", len(args)))
		}
	}
	if a := actor.From(ctx); a.Role == actor.RoleReporter {
		args = append(args, a.UserID)
		where = append(where, fmt.Sprintf("r.created_by=$%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("r.status=$%d", len(args)))
	}
	if f.Type != "" {
		args = append(args, f.Type)
		where = append(where, fmt.Sprintf("r.request_type=$%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, q)
		where = append(where, fmt.Sprintf("(r.search @@ plainto_tsquery('russian', $%d) OR r.title ILIKE '%%' || $%d || '%%')", len(args), len(args)))
	}
	sql := requestSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	sql += fmt.Sprintf(" ORDER BY r.created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	return database.CollectRows[Request](s.db.Q(ctx).Query(ctx, sql, args...))
}

type CreateInput struct {
	ProjectID        uuid.UUID  `json:"project_id"`
	CustomerID       *uuid.UUID `json:"customer_id"`
	ContactID        *uuid.UUID `json:"contact_id"`
	RequestType      string     `json:"request_type"`
	Title            string     `json:"title"`
	Description      string     `json:"description"`
	ExpectedResult   *string    `json:"expected_result"`
	ActualResult     *string    `json:"actual_result"`
	BusinessPriority *string    `json:"business_priority"`
	RelatedObjects   []any      `json:"related_objects"`
	IdempotencyKey   string     `json:"-"`
	SourceChannel    string     `json:"-"`
}

// Create registers a customer request idempotently and runs the deterministic analysis.
func (s *Service) Create(ctx context.Context, in CreateInput) (*Request, error) {
	if err := s.perms.RequireProject(ctx, permissions.CreateTasks, in.ProjectID); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len([]rune(in.Title)) > 300 {
		return nil, apperr.Validation("title is required (max 300 chars)")
	}
	if in.RequestType == "" {
		in.RequestType = "GENERAL"
	}
	if !slices.Contains(RequestTypes, in.RequestType) {
		return nil, apperr.Validation("request_type must be BUG, FEATURE, IMPROVEMENT or GENERAL")
	}
	if in.BusinessPriority != nil && *in.BusinessPriority != "" && !slices.Contains(BusinessPriorities, *in.BusinessPriority) {
		return nil, apperr.Validation("business_priority must be LOW, MEDIUM, HIGH or CRITICAL")
	}
	if in.BusinessPriority != nil && *in.BusinessPriority == "" {
		in.BusinessPriority = nil
	}
	if in.SourceChannel == "" {
		in.SourceChannel = actor.From(ctx).Channel
	}
	if in.RelatedObjects == nil {
		in.RelatedObjects = []any{}
	}
	rel, _ := json.Marshal(in.RelatedObjects)
	var idem *string
	if in.IdempotencyKey != "" {
		idem = &in.IdempotencyKey
		var existing uuid.UUID
		if s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM customer_requests WHERE project_id=$1 AND idempotency_key=$2`, in.ProjectID, in.IdempotencyKey).Scan(&existing) == nil {
			return s.Get(ctx, existing)
		}
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if in.CustomerID != nil {
			var linked bool
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project_customers WHERE project_id=$1 AND customer_id=$2)`, in.ProjectID, *in.CustomerID).Scan(&linked); err != nil {
				return err
			}
			if !linked {
				return apperr.Rule("customer_not_linked", "customer is not linked to the project")
			}
		}
		if in.ContactID != nil {
			var cust uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT customer_id FROM customer_contacts WHERE id=$1`, *in.ContactID).Scan(&cust); err != nil {
				return apperr.Validation("unknown contact")
			}
			if in.CustomerID == nil {
				in.CustomerID = &cust
			} else if *in.CustomerID != cust {
				return apperr.Validation("contact does not belong to the customer")
			}
		}
		n, err := s.db.NextProjectCounter(ctx, in.ProjectID, "request")
		if err != nil {
			return err
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO customer_requests (project_id, number, customer_id, contact_id, request_type, title, description,
			expected_result, actual_result, business_priority, source_channel, related_objects, idempotency_key, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
			in.ProjectID, n, in.CustomerID, in.ContactID, in.RequestType, in.Title, in.Description, in.ExpectedResult, in.ActualResult,
			in.BusinessPriority, in.SourceChannel, rel, idem, actor.From(ctx).UserID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if _, err := s.analyze(ctx, id); err != nil {
			return err
		}
		recips, _ := s.notify.ProjectManagers(ctx, in.ProjectID)
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.TaskCreated, Title: "Новый запрос заказчика: " + in.Title,
			Body: "Тип: " + in.RequestType, Path: "/requests/" + id.String(), DedupKey: "request-created:" + id.String()})
		_, err = s.audit.Log(ctx, "request.created", &in.ProjectID, "customer_request", id, map[string]any{"type": in.RequestType, "title": in.Title})
		return err
	})
	if err != nil {
		if apperr.Is(err, "duplicate") && idem != nil {
			var existing uuid.UUID
			if s.db.Pool.QueryRow(ctx, `SELECT id FROM customer_requests WHERE project_id=$1 AND idempotency_key=$2`, in.ProjectID, *idem).Scan(&existing) == nil {
				return s.Get(ctx, existing)
			}
		}
		return nil, err
	}
	return s.Get(ctx, id)
}

// Analysis is the deterministic (AI-free) analysis result, spec §11.3.
type Analysis struct {
	Version             int           `json:"version"`
	AnalyzedAt          time.Time     `json:"analyzed_at"`
	Method              string        `json:"method"`
	MissingInformation  []string      `json:"missing_information"`
	SuggestedQuestions  []string      `json:"suggested_questions"`
	PossibleDuplicates  []SimilarItem `json:"possible_duplicates"`
	RelatedRequirements []SimilarItem `json:"related_requirements"`
	RelatedKnowledge    []SimilarItem `json:"related_knowledge"`
	PotentialConflicts  []SimilarItem `json:"potential_conflicts"`
	Notes               []string      `json:"notes"`
}

type SimilarItem struct {
	Kind   string    `json:"kind"`
	ID     uuid.UUID `json:"id"`
	Ref    string    `json:"ref"`
	Title  string    `json:"title"`
	Status string    `json:"status"`
	Score  float64   `json:"score"`
}

// Analyze re-runs the deterministic analysis.
func (s *Service) Analyze(ctx context.Context, id uuid.UUID) (*Request, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		_, err := s.analyze(ctx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) analyze(ctx context.Context, id uuid.UUID) (*Analysis, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	a := &Analysis{Version: 1, AnalyzedAt: time.Now().UTC(), Method: "DETERMINISTIC",
		MissingInformation: []string{}, SuggestedQuestions: []string{}, Notes: []string{}}
	desc := strings.TrimSpace(r.Description)
	empty := func(p *string) bool { return p == nil || strings.TrimSpace(*p) == "" }
	if len([]rune(desc)) < 30 {
		a.MissingInformation = append(a.MissingInformation, "description")
		a.SuggestedQuestions = append(a.SuggestedQuestions, "Опишите подробнее, что именно требуется и в каком сценарии.")
	}
	switch r.RequestType {
	case "BUG":
		if empty(r.ActualResult) {
			a.MissingInformation = append(a.MissingInformation, "actual_result")
			a.SuggestedQuestions = append(a.SuggestedQuestions, "Что происходит сейчас (фактическое поведение)? Есть ли текст ошибки или скриншот?")
		}
		if empty(r.ExpectedResult) {
			a.MissingInformation = append(a.MissingInformation, "expected_result")
			a.SuggestedQuestions = append(a.SuggestedQuestions, "Как система должна работать правильно (ожидаемое поведение)?")
		}
		lower := strings.ToLower(desc)
		if !strings.Contains(lower, "шаг") && !strings.Contains(lower, "step") && !strings.Contains(desc, "1.") {
			a.MissingInformation = append(a.MissingInformation, "reproduction_steps")
			a.SuggestedQuestions = append(a.SuggestedQuestions, "Какие шаги приводят к ошибке? Как часто она повторяется и у каких пользователей?")
		}
	case "FEATURE", "IMPROVEMENT":
		if empty(r.ExpectedResult) {
			a.MissingInformation = append(a.MissingInformation, "expected_result")
			a.SuggestedQuestions = append(a.SuggestedQuestions, "Какой результат ожидается после реализации? По каким критериям примем работу?")
		}
		a.SuggestedQuestions = append(a.SuggestedQuestions, "Кто будет пользоваться функцией и какие у них права доступа?")
	}
	if r.BusinessPriority == nil {
		a.MissingInformation = append(a.MissingInformation, "business_priority")
		a.SuggestedQuestions = append(a.SuggestedQuestions, "Насколько срочна задача для бизнеса (LOW / MEDIUM / HIGH / CRITICAL)?")
	}
	if r.CustomerID == nil {
		a.Notes = append(a.Notes, "Заказчик не указан: для утверждения ТЗ нужен уполномоченный представитель заказчика.")
	}
	q := strings.TrimSpace(r.Title + " " + desc)
	// duplicates among requests and tasks of the same project
	dups, err := database.CollectRows[SimilarItem](s.db.Q(ctx).Query(ctx, `
		SELECT 'REQUEST' AS kind, r.id, p.key || '-REQ-' || r.number AS ref, r.title, r.status,
		       greatest(ts_rank(r.search, plainto_tsquery('russian', $2)), similarity(r.title, $3))::float8 AS score
		FROM customer_requests r JOIN projects p ON p.id=r.project_id
		WHERE r.project_id=$1 AND r.id<>$4 AND r.status NOT IN ('REJECTED','DUPLICATE')
		  AND (r.search @@ plainto_tsquery('russian', $2) OR similarity(r.title, $3) > 0.35)
		UNION ALL
		SELECT 'TASK', t.id, p.key || '-' || t.number, t.title, t.status,
		       greatest(ts_rank(t.search, plainto_tsquery('russian', $2)), similarity(t.title, $3))::float8
		FROM tasks t JOIN projects p ON p.id=t.project_id
		WHERE t.project_id=$1 AND t.status <> 'CANCELLED' AND (t.customer_request_id IS NULL OR t.customer_request_id<>$4)
		  AND (t.search @@ plainto_tsquery('russian', $2) OR similarity(t.title, $3) > 0.35)
		ORDER BY score DESC LIMIT 8`, r.ProjectID, q, r.Title, r.ID))
	if err != nil {
		return nil, err
	}
	a.PossibleDuplicates = nonNil(dups)
	reqs, err := database.CollectRows[SimilarItem](s.db.Q(ctx).Query(ctx, `
		SELECT 'REQUIREMENT' AS kind, q.id, q.code AS ref, left(q.statement, 200) AS title, q.status, similarity(q.statement, $2)::float8 AS score
		FROM requirements q WHERE q.project_id=$1 AND q.request_id<>$3 AND q.status <> 'OBSOLETE' AND similarity(q.statement, $2) > 0.2
		ORDER BY score DESC LIMIT 8`, r.ProjectID, q, r.ID))
	if err != nil {
		return nil, err
	}
	a.RelatedRequirements = nonNil(reqs)
	for _, rq := range reqs {
		if rq.Status == "CONFIRMED" && rq.Score > 0.45 {
			a.PotentialConflicts = append(a.PotentialConflicts, rq)
		}
	}
	a.PotentialConflicts = nonNil(a.PotentialConflicts)
	if len(a.PotentialConflicts) > 0 {
		a.Notes = append(a.Notes, "Найдены похожие подтверждённые требования — проверьте, не противоречит ли запрос существующей логике.")
	}
	kn, err := database.CollectRows[SimilarItem](s.db.Q(ctx).Query(ctx, `
		SELECT 'KNOWLEDGE' AS kind, k.id, k.knowledge_type AS ref, k.title, k.verification_status AS status,
		       ts_rank(k.search, plainto_tsquery('russian', $2))::float8 AS score
		FROM project_knowledge k WHERE k.project_id=$1 AND k.search @@ plainto_tsquery('russian', $2)
		ORDER BY score DESC LIMIT 5`, r.ProjectID, q))
	if err != nil {
		return nil, err
	}
	a.RelatedKnowledge = nonNil(kn)
	a.Notes = append(a.Notes, "Анализ выполнен без AI: бизнес-логика не додумывается, недостающие данные требуют уточнения у заказчика.")
	b, _ := json.Marshal(a)
	status := r.Status
	if status == "NEW" {
		status = "ANALYZING"
	}
	if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_requests SET analysis=$2, status=$3 WHERE id=$1`, id, b, status); err != nil {
		return nil, err
	}
	return a, nil
}

func nonNil(x []SimilarItem) []SimilarItem {
	if x == nil {
		return []SimilarItem{}
	}
	return x
}

// SetStatus marks a request as DUPLICATE (with duplicateOf) or REJECTED, or reopens it (ANALYZING).
func (s *Service) SetStatus(ctx context.Context, id uuid.UUID, status string, duplicateOf *uuid.UUID, reason string) (*Request, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	if r.Status == "CONVERTED" {
		return nil, apperr.Rule("request_converted", "converted requests cannot change status")
	}
	switch status {
	case "DUPLICATE":
		if duplicateOf == nil || *duplicateOf == id {
			return nil, apperr.Validation("duplicate_of is required")
		}
		var pid uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id FROM customer_requests WHERE id=$1`, *duplicateOf).Scan(&pid); err != nil || pid != r.ProjectID {
			return nil, apperr.Validation("duplicate_of must be a request of the same project")
		}
	case "REJECTED", "ANALYZING":
		duplicateOf = nil
	default:
		return nil, apperr.Validation("status must be DUPLICATE, REJECTED or ANALYZING")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_requests SET status=$2, duplicate_of=$3 WHERE id=$1`, id, status, duplicateOf); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "request.status_changed", &r.ProjectID, "customer_request", id, map[string]any{"from": r.Status, "to": status, "reason": reason})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// ---- requirements ----

type Requirement struct {
	ID                  uuid.UUID `db:"id" json:"id"`
	RequestID           uuid.UUID `db:"request_id" json:"request_id"`
	Code                string    `db:"code" json:"code"`
	Statement           string    `db:"statement" json:"statement"`
	Kind                string    `db:"kind" json:"kind"`
	Status              string    `db:"status" json:"status"`
	IsAssumption        bool      `db:"is_assumption" json:"is_assumption"`
	ConfirmedByCustomer bool      `db:"confirmed_by_customer" json:"confirmed_by_customer"`
	Version             int       `db:"version" json:"version"`
	UpdatedAt           time.Time `db:"updated_at" json:"updated_at"`
}

type HistoryEntry struct {
	Version   int       `db:"version" json:"version"`
	Statement string    `db:"statement" json:"statement"`
	Status    string    `db:"status" json:"status"`
	ChangedBy string    `db:"changed_by_name" json:"changed_by"`
	ChangedAt time.Time `db:"changed_at" json:"changed_at"`
	Reason    *string   `db:"reason" json:"reason"`
}

const reqSelect = `SELECT id, request_id, code, statement, kind, status, is_assumption, confirmed_by_customer, version, updated_at FROM requirements`

func (s *Service) Requirements(ctx context.Context, requestID uuid.UUID) ([]Requirement, error) {
	if _, err := s.Get(ctx, requestID); err != nil {
		return nil, err
	}
	return database.CollectRows[Requirement](s.db.Q(ctx).Query(ctx, reqSelect+` WHERE request_id=$1 ORDER BY code`, requestID))
}

func (s *Service) RequirementHistory(ctx context.Context, requirementID uuid.UUID) ([]HistoryEntry, error) {
	var reqID uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT request_id FROM requirements WHERE id=$1`, requirementID).Scan(&reqID); err != nil {
		return nil, database.MapError(err)
	}
	if _, err := s.Get(ctx, reqID); err != nil {
		return nil, err
	}
	return database.CollectRows[HistoryEntry](s.db.Q(ctx).Query(ctx, `SELECT h.version, h.statement, h.status, u.display_name AS changed_by_name, h.changed_at, h.reason
		FROM requirement_history h JOIN users u ON u.id=h.changed_by WHERE h.requirement_id=$1 ORDER BY h.version`, requirementID))
}

type RequirementInput struct {
	Statement           string `json:"statement"`
	Kind                string `json:"kind"`
	Status              string `json:"status"`
	IsAssumption        *bool  `json:"is_assumption"`
	ConfirmedByCustomer *bool  `json:"confirmed_by_customer"`
	Reason              string `json:"reason"`
}

func (s *Service) AddRequirement(ctx context.Context, requestID uuid.UUID, in RequirementInput) (*Requirement, error) {
	r, err := s.Get(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	in.Statement = strings.TrimSpace(in.Statement)
	if in.Statement == "" {
		return nil, apperr.Validation("statement is required")
	}
	if in.Kind == "" {
		in.Kind = "FUNCTIONAL"
	}
	if !slices.Contains(RequirementKinds, in.Kind) {
		return nil, apperr.Validation("unknown requirement kind")
	}
	if in.Status == "" {
		in.Status = "DRAFT"
	}
	if !slices.Contains(RequirementStatuses, in.Status) {
		return nil, apperr.Validation("unknown requirement status")
	}
	assumption := in.IsAssumption != nil && *in.IsAssumption
	var out Requirement
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `SELECT 1 FROM customer_requests WHERE id=$1 FOR UPDATE`, requestID); err != nil {
			return err
		}
		var n int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM requirements WHERE request_id=$1`, requestID).Scan(&n); err != nil {
			return err
		}
		code := fmt.Sprintf("R-%03d", n+1)
		uid := actor.From(ctx).UserID
		var e error
		out, e = database.CollectOne[Requirement](s.db.Q(ctx).Query(ctx, `INSERT INTO requirements (project_id, request_id, code, statement, kind, status, is_assumption, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id, request_id, code, statement, kind, status, is_assumption, confirmed_by_customer, version, updated_at`,
			r.ProjectID, requestID, code, in.Statement, in.Kind, in.Status, assumption, uid))
		if e != nil {
			return database.MapError(e)
		}
		if _, e = s.db.Q(ctx).Exec(ctx, `INSERT INTO requirement_history (requirement_id, version, statement, status, changed_by, reason) VALUES ($1,1,$2,$3,$4,$5)`,
			out.ID, in.Statement, in.Status, uid, nullStr(in.Reason)); e != nil {
			return e
		}
		_, e = s.audit.Log(ctx, "requirement.created", &r.ProjectID, "requirement", out.ID, map[string]any{"code": code})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) UpdateRequirement(ctx context.Context, requirementID uuid.UUID, in RequirementInput) (*Requirement, error) {
	cur, err := database.CollectOne[Requirement](s.db.Q(ctx).Query(ctx, reqSelect+` WHERE id=$1`, requirementID))
	if err != nil {
		return nil, database.MapError(err)
	}
	r, err := s.Get(ctx, cur.RequestID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	stmt := cur.Statement
	if strings.TrimSpace(in.Statement) != "" {
		stmt = strings.TrimSpace(in.Statement)
	}
	status := cur.Status
	if in.Status != "" {
		if !slices.Contains(RequirementStatuses, in.Status) {
			return nil, apperr.Validation("unknown requirement status")
		}
		status = in.Status
	}
	kind := cur.Kind
	if in.Kind != "" {
		if !slices.Contains(RequirementKinds, in.Kind) {
			return nil, apperr.Validation("unknown requirement kind")
		}
		kind = in.Kind
	}
	assumption := cur.IsAssumption
	if in.IsAssumption != nil {
		assumption = *in.IsAssumption
	}
	confirmed := cur.ConfirmedByCustomer
	if in.ConfirmedByCustomer != nil {
		confirmed = *in.ConfirmedByCustomer
		if confirmed && strings.TrimSpace(in.Reason) == "" {
			return nil, apperr.Validation("reason is required when marking a requirement as confirmed by the customer (where/how it was confirmed)")
		}
	}
	var out Requirement
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var e error
		out, e = database.CollectOne[Requirement](s.db.Q(ctx).Query(ctx, `UPDATE requirements SET statement=$2, status=$3, kind=$4, is_assumption=$5,
			confirmed_by_customer=$6, version=version+1 WHERE id=$1
			RETURNING id, request_id, code, statement, kind, status, is_assumption, confirmed_by_customer, version, updated_at`,
			requirementID, stmt, status, kind, assumption, confirmed))
		if e != nil {
			return database.MapError(e)
		}
		if _, e = s.db.Q(ctx).Exec(ctx, `INSERT INTO requirement_history (requirement_id, version, statement, status, changed_by, reason) VALUES ($1,$2,$3,$4,$5,$6)`,
			requirementID, out.Version, stmt, status, actor.From(ctx).UserID, nullStr(in.Reason)); e != nil {
			return e
		}
		_, e = s.audit.Log(ctx, "requirement.updated", &r.ProjectID, "requirement", requirementID, map[string]any{"version": out.Version, "status": status, "confirmed_by_customer": confirmed})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ---- clarifications ----

type Clarification struct {
	ID            uuid.UUID  `db:"id" json:"id"`
	RequirementID *uuid.UUID `db:"requirement_id" json:"requirement_id"`
	Question      string     `db:"question" json:"question"`
	Status        string     `db:"status" json:"status"`
	AskedByName   string     `db:"asked_by_name" json:"asked_by"`
	ContactID     *uuid.UUID `db:"addressed_to_contact_id" json:"addressed_to_contact_id"`
	CreatedAt     time.Time  `db:"created_at" json:"created_at"`
	Answers       []Answer   `db:"-" json:"answers"`
}

type Answer struct {
	Answer     string     `db:"answer" json:"answer"`
	UserID     *uuid.UUID `db:"answered_by_user_id" json:"answered_by_user_id"`
	ContactID  *uuid.UUID `db:"answered_by_contact_id" json:"answered_by_contact_id"`
	Channel    string     `db:"channel" json:"channel"`
	AnsweredAt time.Time  `db:"answered_at" json:"answered_at"`
}

func (s *Service) Clarifications(ctx context.Context, requestID uuid.UUID) ([]Clarification, error) {
	if _, err := s.Get(ctx, requestID); err != nil {
		return nil, err
	}
	cs, err := database.CollectRows[Clarification](s.db.Q(ctx).Query(ctx, `SELECT c.id, c.requirement_id, c.question, c.status, u.display_name AS asked_by_name,
		c.addressed_to_contact_id, c.created_at FROM requirement_clarifications c JOIN users u ON u.id=c.asked_by WHERE c.request_id=$1 ORDER BY c.created_at`, requestID))
	if err != nil {
		return nil, err
	}
	for i := range cs {
		cs[i].Answers, err = database.CollectRows[Answer](s.db.Q(ctx).Query(ctx, `SELECT answer, answered_by_user_id, answered_by_contact_id, channel, answered_at
			FROM requirement_answers WHERE clarification_id=$1 ORDER BY answered_at`, cs[i].ID))
		if err != nil {
			return nil, err
		}
		if cs[i].Answers == nil {
			cs[i].Answers = []Answer{}
		}
	}
	return cs, nil
}

type AskInput struct {
	Questions     []string   `json:"questions"`
	RequirementID *uuid.UUID `json:"requirement_id"`
	ContactID     *uuid.UUID `json:"contact_id"`
}

// Ask creates one or more clarification questions; the request moves to CLARIFICATION.
func (s *Service) Ask(ctx context.Context, requestID uuid.UUID, in AskInput) ([]uuid.UUID, error) {
	r, err := s.Get(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	var qs []string
	for _, q := range in.Questions {
		if q = strings.TrimSpace(q); q != "" {
			qs = append(qs, q)
		}
	}
	if len(qs) == 0 {
		return nil, apperr.Validation("at least one question is required")
	}
	var ids []uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		for _, q := range qs {
			var id uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO requirement_clarifications (project_id, request_id, requirement_id, question, asked_by, addressed_to_contact_id)
				VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, r.ProjectID, requestID, in.RequirementID, q, actor.From(ctx).UserID, in.ContactID).Scan(&id); err != nil {
				return database.MapError(err)
			}
			ids = append(ids, id)
		}
		if in.RequirementID != nil {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE requirements SET status='NEEDS_CLARIFICATION' WHERE id=$1 AND request_id=$2 AND status='DRAFT'`, *in.RequirementID, requestID); err != nil {
				return err
			}
		}
		if r.Status == "NEW" || r.Status == "ANALYZING" {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_requests SET status='CLARIFICATION' WHERE id=$1`, requestID); err != nil {
				return err
			}
		}
		recips, _ := s.notify.ProjectManagers(ctx, r.ProjectID)
		recips = append(recips, r.CreatedBy)
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.ClarificationRequired, Title: "Нужны уточнения: " + r.Title,
			Body: strings.Join(qs, "\n"), Path: "/requests/" + requestID.String(), DedupKey: "req-clar:" + ids[0].String()})
		_, err := s.audit.Log(ctx, "request.clarification_asked", &r.ProjectID, "customer_request", requestID, map[string]any{"count": len(qs)})
		return err
	})
	return ids, err
}

type AnswerInput struct {
	Answer    string     `json:"answer"`
	ContactID *uuid.UUID `json:"contact_id"`
	Channel   string     `json:"channel"`
}

// Answer stores an answer (append-only). When no open questions remain, the request returns to ANALYZING.
func (s *Service) Answer(ctx context.Context, clarificationID uuid.UUID, in AnswerInput) error {
	var requestID uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT request_id FROM requirement_clarifications WHERE id=$1`, clarificationID).Scan(&requestID); err != nil {
		return database.MapError(err)
	}
	r, err := s.Get(ctx, requestID)
	if err != nil {
		return err
	}
	// The request author (e.g. a REPORTER relaying the customer) may answer; otherwise spec rights are needed.
	if r.CreatedBy != actor.From(ctx).UserID {
		if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
			return err
		}
	}
	in.Answer = strings.TrimSpace(in.Answer)
	if in.Answer == "" {
		return apperr.Validation("answer is required")
	}
	if in.Channel == "" {
		in.Channel = actor.From(ctx).Channel
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO requirement_answers (clarification_id, answer, answered_by_user_id, answered_by_contact_id, channel)
			VALUES ($1,$2,$3,$4,$5)`, clarificationID, in.Answer, actor.UserIDPtr(ctx), in.ContactID, in.Channel); err != nil {
			return database.MapError(err)
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE requirement_clarifications SET status='ANSWERED' WHERE id=$1`, clarificationID); err != nil {
			return err
		}
		var open int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM requirement_clarifications WHERE request_id=$1 AND status='OPEN'`, requestID).Scan(&open); err != nil {
			return err
		}
		if open == 0 && r.Status == "CLARIFICATION" {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_requests SET status='ANALYZING' WHERE id=$1`, requestID); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "request.clarification_answered", &r.ProjectID, "customer_request", requestID, map[string]any{"clarification_id": clarificationID, "channel": in.Channel})
		return err
	})
}

// ---- conversion ----

type ConvertInput struct {
	SpecTitle  string `json:"spec_title"`
	CreateTask bool   `json:"create_task"`
	TaskType   string `json:"task_type"`
	Priority   string `json:"priority"`
}

type ConvertResult struct {
	SpecID uuid.UUID  `json:"spec_id"`
	TaskID *uuid.UUID `json:"task_id"`
}

// TaskTypeFor maps a request type to a task type (GENERAL → MAINTENANCE, OQ-7).
func TaskTypeFor(requestType string) string {
	switch requestType {
	case "BUG", "FEATURE", "IMPROVEMENT":
		return requestType
	default:
		return "MAINTENANCE"
	}
}

func priorityFor(bp *string) string {
	if bp == nil {
		return "P3"
	}
	switch *bp {
	case "CRITICAL":
		return "P1"
	case "HIGH":
		return "P2"
	case "LOW":
		return "P4"
	}
	return "P3"
}

// Convert creates a specification draft (sections prefilled only from known facts) and optionally a task.
func (s *Service) Convert(ctx context.Context, requestID uuid.UUID, in ConvertInput) (*ConvertResult, error) {
	r, err := s.Get(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, r.ProjectID); err != nil {
		return nil, err
	}
	if r.Status == "CONVERTED" || r.Status == "DUPLICATE" || r.Status == "REJECTED" {
		return nil, apperr.Rule("request_closed", "request is "+r.Status)
	}
	reqs, err := s.Requirements(ctx, requestID)
	if err != nil {
		return nil, err
	}
	clars, err := s.Clarifications(ctx, requestID)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.SpecTitle)
	if title == "" {
		title = r.Title
	}
	specType := r.RequestType
	sections := BuildSections(r, reqs, clars)
	res := &ConvertResult{}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var taskID *uuid.UUID
		if in.CreateTask {
			tt := in.TaskType
			if tt == "" {
				tt = TaskTypeFor(r.RequestType)
			}
			pr := in.Priority
			if pr == "" {
				pr = priorityFor(r.BusinessPriority)
			}
			t, _, err := s.tasks.Create(ctx, tasks.CreateInput{ProjectID: r.ProjectID, Title: title, Description: r.Description, Type: tt, Priority: pr,
				CustomerRequestID: &r.ID, IdempotencyKey: "convert:" + r.ID.String()})
			if err != nil {
				return err
			}
			taskID = &t.ID
			res.TaskID = taskID
		}
		sp, err := s.specs.Create(ctx, specifications.CreateInput{ProjectID: r.ProjectID, Title: title, SpecType: specType, RequestID: &r.ID, TaskID: taskID, Sections: sections})
		if err != nil {
			return err
		}
		res.SpecID = sp.ID
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_requests SET status='CONVERTED' WHERE id=$1`, requestID); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "request.converted", &r.ProjectID, "customer_request", requestID, map[string]any{"spec_id": sp.ID, "task_id": taskID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// BuildSections prefills spec sections strictly from facts in the request (no invented business logic).
func BuildSections(r *Request, reqs []Requirement, clars []Clarification) map[string]string {
	sec := map[string]string{}
	sec["title"] = r.Title
	src := fmt.Sprintf("- Запрос заказчика %s (канал: %s, создан %s)", r.Key, r.SourceChannel, r.CreatedAt.Format("2006-01-02"))
	sec["source_references"] = src
	if d := strings.TrimSpace(r.Description); d != "" {
		sec["business_problem"] = d
	}
	if r.ExpectedResult != nil && strings.TrimSpace(*r.ExpectedResult) != "" {
		sec["expected_behavior"] = strings.TrimSpace(*r.ExpectedResult)
	}
	if r.ActualResult != nil && strings.TrimSpace(*r.ActualResult) != "" {
		if r.RequestType == "BUG" {
			sec["actual_behavior"] = strings.TrimSpace(*r.ActualResult)
		} else {
			sec["current_state"] = strings.TrimSpace(*r.ActualResult)
		}
	}
	var fr, nfr, br, cons, assumptions []string
	for _, q := range reqs {
		if q.Status == "OBSOLETE" {
			continue
		}
		line := fmt.Sprintf("- **%s** %s", q.Code, q.Statement)
		if q.IsAssumption && !q.ConfirmedByCustomer {
			line += " _(предположение — требует подтверждения заказчиком)_"
			assumptions = append(assumptions, fmt.Sprintf("- Подтвердите предположение %s: %s", q.Code, q.Statement))
		}
		switch q.Kind {
		case "NON_FUNCTIONAL":
			nfr = append(nfr, line)
		case "BUSINESS_RULE":
			br = append(br, line)
		case "CONSTRAINT":
			cons = append(cons, line)
		default:
			fr = append(fr, line)
		}
	}
	if len(fr) > 0 {
		sec["functional_requirements"] = strings.Join(fr, "\n")
	}
	if len(nfr) > 0 {
		sec["non_functional_requirements"] = strings.Join(nfr, "\n")
	}
	if len(br) > 0 {
		sec["business_rules"] = strings.Join(br, "\n")
	}
	if len(cons) > 0 {
		sec["scope"] = "Ограничения:\n" + strings.Join(cons, "\n")
	}
	var open, answered []string
	for _, c := range clars {
		switch c.Status {
		case "OPEN":
			open = append(open, "- "+c.Question)
		case "ANSWERED":
			if n := len(c.Answers); n > 0 {
				answered = append(answered, fmt.Sprintf("- %s\n  Ответ (%s): %s", c.Question, c.Answers[n-1].Channel, c.Answers[n-1].Answer))
			}
		}
	}
	oq := append(open, assumptions...)
	if len(oq) > 0 {
		sec["open_questions"] = strings.Join(oq, "\n")
	}
	if len(answered) > 0 {
		sec["source_references"] += "\n\nИстория уточнений:\n" + strings.Join(answered, "\n")
	}
	return sec
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
