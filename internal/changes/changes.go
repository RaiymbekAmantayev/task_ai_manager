// Package changes is the Change Manager (spec §17): every change has a Change ID and a Task ID; AI changes also
// need an AI run. Changes needing approval go through the technical Approval Manager.
package changes

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/approvals"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
)

var Types = []string{"CODE_CHANGE", "DATABASE_CHANGE", "API_CHANGE", "CONFIGURATION_CHANGE", "DEVOPS_CHANGE", "DOCUMENTATION_CHANGE", "REFACTOR"}

// transitions after approval (PROPOSED → WAITING_APPROVAL/APPROVED/REJECTED are handled by dedicated methods)
var transitions = map[string][]string{
	"PROPOSED":            {"REJECTED", "COMPLETED", "FAILED"},
	"APPROVED":            {"EXECUTING", "COMPLETED", "FAILED", "PARTIALLY_COMPLETED"},
	"EXECUTING":           {"COMPLETED", "FAILED", "PARTIALLY_COMPLETED"},
	"COMPLETED":           {"REVERTED"},
	"FAILED":              {"REVERTED", "PROPOSED"},
	"PARTIALLY_COMPLETED": {"REVERTED", "COMPLETED"},
}

type Change struct {
	ID                  uuid.UUID       `db:"id" json:"id"`
	Number              int64           `db:"number" json:"number"`
	Key                 string          `db:"key" json:"key"`
	ProjectID           uuid.UUID       `db:"project_id" json:"project_id"`
	TaskID              uuid.UUID       `db:"task_id" json:"task_id"`
	TaskKey             string          `db:"task_key" json:"task_key"`
	AuthorID            *uuid.UUID      `db:"author_id" json:"author_id"`
	AuthorName          *string         `db:"author_name" json:"author_name"`
	AuthorKind          string          `db:"author_kind" json:"author_kind"`
	AIRunID             *uuid.UUID      `db:"ai_run_id" json:"ai_run_id"`
	ChangeType          string          `db:"change_type" json:"change_type"`
	Description         string          `db:"description" json:"description"`
	Reason              string          `db:"reason" json:"reason"`
	BeforeRefs          json.RawMessage `db:"before_refs" json:"before_refs"`
	AfterRefs           json.RawMessage `db:"after_refs" json:"after_refs"`
	Diff                string          `db:"diff" json:"diff"`
	CommitSHA           *string         `db:"commit_sha" json:"commit_sha"`
	ApprovalID          *uuid.UUID      `db:"approval_id" json:"approval_id"`
	VerificationResults json.RawMessage `db:"verification_results" json:"verification_results"`
	RiskLevel           string          `db:"risk_level" json:"risk_level"`
	Status              string          `db:"status" json:"status"`
	CreatedAt           time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt           time.Time       `db:"updated_at" json:"updated_at"`
	Files               []File          `db:"-" json:"files,omitempty"`
	Reports             []Report        `db:"-" json:"reports,omitempty"`
}

type File struct {
	Path      string  `db:"path" json:"path"`
	Operation string  `db:"operation" json:"operation"`
	OldPath   *string `db:"old_path" json:"old_path"`
	BeforeSHA *string `db:"before_sha" json:"before_sha"`
	AfterSHA  *string `db:"after_sha" json:"after_sha"`
}

type Report struct {
	ID        uuid.UUID       `db:"id" json:"id"`
	Kind      string          `db:"kind" json:"kind"`
	Content   json.RawMessage `db:"content" json:"content"`
	CreatedAt time.Time       `db:"created_at" json:"created_at"`
}

const sel = `SELECT c.id, c.number, 'CHG-' || lpad(c.number::text, 4, '0') AS key, c.project_id, c.task_id, p.key || '-' || t.number AS task_key, c.author_id,
	u.display_name AS author_name, c.author_kind, c.ai_run_id, c.change_type, c.description, c.reason, c.before_refs, c.after_refs, c.diff, c.commit_sha,
	c.approval_id, c.verification_results, c.risk_level, c.status, c.created_at, c.updated_at
	FROM changes c JOIN tasks t ON t.id=c.task_id JOIN projects p ON p.id=c.project_id LEFT JOIN users u ON u.id=c.author_id`

type Service struct {
	db        *database.DB
	perms     *permissions.Service
	audit     *audit.Service
	notify    *notifications.Service
	approvals *approvals.Service
	projects  *projects.Service
	// RecordTaskEvent appends to task history (wired to tasks.Service.RecordEvent).
	RecordTaskEvent func(ctx context.Context, taskID uuid.UUID, typ string, to any, reason string) error
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, n *notifications.Service, ap *approvals.Service, pr *projects.Service) *Service {
	return &Service{db: db, perms: p, audit: a, notify: n, approvals: ap, projects: pr}
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (*Change, error) {
	c, err := database.CollectOne[Change](s.db.Q(ctx).Query(ctx, sel+` WHERE c.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &c, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Change, error) {
	c, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, c.ProjectID); err != nil {
		return nil, err
	}
	if c.Files, err = database.CollectRows[File](s.db.Q(ctx).Query(ctx, `SELECT path, operation, old_path, before_sha, after_sha FROM change_files WHERE change_id=$1 ORDER BY path`, id)); err != nil {
		return nil, err
	}
	if c.Reports, err = database.CollectRows[Report](s.db.Q(ctx).Query(ctx, `SELECT id, kind, content, created_at FROM change_reports WHERE change_id=$1 ORDER BY created_at`, id)); err != nil {
		return nil, err
	}
	return c, nil
}

type ListFilter struct {
	ProjectID *uuid.UUID
	TaskID    *uuid.UUID
	Status    string
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Change, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewProject, *f.ProjectID); err != nil {
			return nil, err
		}
		args = append(args, *f.ProjectID)
		where = append(where, fmt.Sprintf("c.project_id=$%d", len(args)))
	} else {
		ids, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		if ids != nil {
			args = append(args, ids)
			where = append(where, fmt.Sprintf("c.project_id = ANY($%d)", len(args)))
		}
	}
	if f.TaskID != nil {
		args = append(args, *f.TaskID)
		where = append(where, fmt.Sprintf("c.task_id=$%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("c.status=$%d", len(args)))
	}
	q := sel
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	q += fmt.Sprintf(" ORDER BY c.created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	return database.CollectRows[Change](s.db.Q(ctx).Query(ctx, q, args...))
}

type FileInput struct {
	Path      string  `json:"path"`
	Operation string  `json:"operation"`
	OldPath   *string `json:"old_path"`
	BeforeSHA *string `json:"before_sha"`
	AfterSHA  *string `json:"after_sha"`
}

type CreateInput struct {
	TaskID      uuid.UUID   `json:"task_id"`
	ChangeType  string      `json:"change_type"`
	Description string      `json:"description"`
	Reason      string      `json:"reason"`
	Files       []FileInput `json:"affected_files"`
	BeforeRefs  []any       `json:"before_refs"`
	AfterRefs   []any       `json:"after_refs"`
	Diff        string      `json:"diff"`
	CommitSHA   string      `json:"commit_sha"`
	RiskLevel   string      `json:"risk_level"`
	AIRunID     *uuid.UUID  `json:"-"`
}

// Create registers a change. A Task ID is mandatory (FK); AI-authored changes must carry an AI run (DB check).
func (s *Service) Create(ctx context.Context, in CreateInput) (*Change, error) {
	var projectID uuid.UUID
	var taskStatus string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id, status FROM tasks WHERE id=$1`, in.TaskID).Scan(&projectID, &taskStatus); err != nil {
		return nil, apperr.Validation("task_id is required and must exist")
	}
	if err := s.perms.RequireProject(ctx, permissions.PrepareChanges, projectID); err != nil {
		return nil, err
	}
	if !slices.Contains(Types, in.ChangeType) {
		return nil, apperr.Validation("unknown change_type")
	}
	if strings.TrimSpace(in.Description) == "" {
		return nil, apperr.Validation("description is required")
	}
	if taskStatus == "CANCELLED" {
		return nil, apperr.Rule("task_cancelled", "cannot register changes for a cancelled task")
	}
	policy, err := s.projects.EffectivePolicy(ctx, projectID, "change."+strings.ToLower(in.ChangeType))
	if err != nil {
		return nil, err
	}
	if policy == "BLOCKED" {
		return nil, apperr.Rule("policy_blocked", "execution policy blocks this type of change in the project")
	}
	authorKind := "USER"
	if in.AIRunID != nil {
		authorKind = "AI"
		if policy == "SELF_SERVICE" {
			return nil, apperr.Rule("policy_self_service", "execution policy SELF_SERVICE: AI may only give instructions, not prepare changes")
		}
	}
	risk := approvals.ClassifyRisk("change."+strings.ToLower(strings.TrimSuffix(in.ChangeType, "_CHANGE")), in.RiskLevel, false)
	before, _ := json.Marshal(orEmpty(in.BeforeRefs))
	after, _ := json.Marshal(orEmpty(in.AfterRefs))
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		n, err := s.db.NextGlobalCounter(ctx, "change")
		if err != nil {
			return err
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO changes (number, project_id, task_id, author_id, author_kind, ai_run_id, change_type, description, reason,
			before_refs, after_refs, diff, commit_sha, risk_level) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
			n, projectID, in.TaskID, actor.UserIDPtr(ctx), authorKind, in.AIRunID, in.ChangeType, strings.TrimSpace(in.Description), in.Reason, before, after,
			in.Diff, nullStr(in.CommitSHA), risk).Scan(&id); err != nil {
			return database.MapError(err)
		}
		for _, f := range in.Files {
			op := f.Operation
			if op == "" {
				op = "MODIFY"
			}
			if strings.TrimSpace(f.Path) == "" || !slices.Contains([]string{"ADD", "MODIFY", "DELETE", "RENAME"}, op) {
				return apperr.Validation("invalid affected file")
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO change_files (change_id, path, operation, old_path, before_sha, after_sha) VALUES ($1,$2,$3,$4,$5,$6)`,
				id, f.Path, op, f.OldPath, f.BeforeSHA, f.AfterSHA); err != nil {
				return err
			}
		}
		if s.RecordTaskEvent != nil {
			if err := s.RecordTaskEvent(ctx, in.TaskID, "CHANGE_REGISTERED", map[string]any{"change_id": id, "number": n, "type": in.ChangeType}, ""); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "change.created", &projectID, "change", id, map[string]any{"type": in.ChangeType, "risk": risk, "task_id": in.TaskID, "author_kind": authorKind})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func orEmpty(x []any) []any {
	if x == nil {
		return []any{}
	}
	return x
}

// payload is the canonical, immutable description of a change used for approval hashing.
func payload(c *Change, files []File) map[string]any {
	fs := make([]map[string]any, len(files))
	for i, f := range files {
		fs[i] = map[string]any{"path": f.Path, "operation": f.Operation, "after_sha": f.AfterSHA}
	}
	return map[string]any{"change_id": c.ID.String(), "task_id": c.TaskID.String(), "type": c.ChangeType, "description": c.Description,
		"diff": c.Diff, "commit_sha": c.CommitSHA, "files": fs, "risk": c.RiskLevel}
}

// RequestApproval creates a technical approval for the change payload.
func (s *Service) RequestApproval(ctx context.Context, id uuid.UUID) (*Change, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.PrepareChanges, c.ProjectID); err != nil {
		return nil, err
	}
	if c.Status != "PROPOSED" && c.Status != "FAILED" {
		return nil, apperr.Rule("invalid_state", "approval can be requested only for PROPOSED or FAILED changes")
	}
	var env string
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT environment FROM projects WHERE id=$1`, c.ProjectID).Scan(&env)
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.approvals.InvalidateForChange(ctx, id); err != nil {
			return err
		}
		a, err := s.approvals.Request(ctx, approvals.RequestInput{ProjectID: &c.ProjectID, ChangeID: &c.ID, ActionType: "change." + strings.ToLower(c.ChangeType),
			RiskLevel: c.RiskLevel, Payload: payload(c, c.Files), Summary: fmt.Sprintf("%s (%s) для %s: %s", c.Key, c.ChangeType, c.TaskKey, c.Description),
			Production: strings.EqualFold(env, "production")})
		if err != nil {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE changes SET status='WAITING_APPROVAL', approval_id=$2, risk_level=$3 WHERE id=$1`, id, a.ID, a.RiskLevel); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "change.approval_requested", &c.ProjectID, "change", id, map[string]any{"approval_id": a.ID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

type TransitionInput struct {
	Status              string         `json:"status"`
	CommitSHA           string         `json:"commit_sha"`
	VerificationResults map[string]any `json:"verification_results"`
	Report              map[string]any `json:"report"`
}

// Transition records execution results. Starting execution of an approved change consumes its approval (single use).
func (s *Service) Transition(ctx context.Context, id uuid.UUID, in TransitionInput) (*Change, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	perm := permissions.PrepareChanges
	if slices.Contains([]string{"EXECUTING", "COMPLETED", "PARTIALLY_COMPLETED", "REVERTED"}, in.Status) && c.ApprovalID != nil {
		perm = permissions.ExecuteChanges
	}
	if err := s.perms.RequireProject(ctx, perm, c.ProjectID); err != nil {
		return nil, err
	}
	if !slices.Contains(transitions[c.Status], in.Status) {
		return nil, apperr.Rule("invalid_transition", fmt.Sprintf("cannot move change from %s to %s", c.Status, in.Status))
	}
	if c.Status == "PROPOSED" && in.Status == "COMPLETED" && c.RiskLevel != "LOW" {
		return nil, apperr.Rule("approval_required", "only LOW-risk changes can be completed without approval")
	}
	var vr []byte
	if in.VerificationResults != nil {
		vr, _ = json.Marshal(in.VerificationResults)
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if c.Status == "APPROVED" && c.ApprovalID != nil && slices.Contains([]string{"EXECUTING", "COMPLETED", "PARTIALLY_COMPLETED"}, in.Status) {
			if err := s.approvals.Consume(ctx, *c.ApprovalID, payload(c, c.Files), id, permissions.ExecuteChanges); err != nil {
				return err
			}
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE changes SET status=$2, commit_sha=coalesce($3, commit_sha), verification_results=coalesce($4, verification_results) WHERE id=$1`,
			id, in.Status, nullStr(in.CommitSHA), vr); err != nil {
			return err
		}
		if in.Report != nil {
			kind := "EXECUTION"
			if in.Status == "REVERTED" {
				kind = "ROLLBACK"
			}
			rb, _ := json.Marshal(in.Report)
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO change_reports (change_id, kind, content, created_by) VALUES ($1,$2,$3,$4)`, id, kind, rb, actor.UserIDPtr(ctx)); err != nil {
				return err
			}
		}
		if s.RecordTaskEvent != nil {
			if err := s.RecordTaskEvent(ctx, c.TaskID, "CHANGE_"+in.Status, map[string]any{"change_id": id, "commit_sha": in.CommitSHA}, ""); err != nil {
				return err
			}
		}
		if in.Status == "COMPLETED" || in.Status == "FAILED" {
			ev := notifications.ChangeCompleted
			if in.Status == "FAILED" {
				ev = notifications.ChangeFailed
			}
			recips, _ := s.notify.ProjectManagers(ctx, c.ProjectID)
			_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: ev, Title: fmt.Sprintf("%s: %s", c.Key, in.Status), Body: c.Description,
				Path: "/changes/" + id.String(), DedupKey: fmt.Sprintf("change:%s:%s", id, in.Status)})
		}
		_, err := s.audit.Log(ctx, "change.status_changed", &c.ProjectID, "change", id, map[string]any{"from": c.Status, "to": in.Status})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// AddReport attaches a verification report.
func (s *Service) AddReport(ctx context.Context, id uuid.UUID, kind string, content map[string]any) error {
	c, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.PrepareChanges, c.ProjectID); err != nil {
		return err
	}
	if kind == "" {
		kind = "VERIFICATION"
	}
	if !slices.Contains([]string{"EXECUTION", "VERIFICATION", "ROLLBACK"}, kind) {
		return apperr.Validation("kind must be EXECUTION, VERIFICATION or ROLLBACK")
	}
	b, _ := json.Marshal(content)
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO change_reports (change_id, kind, content, created_by) VALUES ($1,$2,$3,$4)`, id, kind, b, actor.UserIDPtr(ctx)); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "change.report_added", &c.ProjectID, "change", id, map[string]any{"kind": kind})
		return err
	})
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
