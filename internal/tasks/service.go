// Package tasks implements the Task Manager (spec §10): CRUD, state machine with the
// Customer-Approved Specification gate, history, comments, checklist, dependencies, kanban.
package tasks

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
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
)

type Task struct {
	ID                       uuid.UUID  `db:"id" json:"id"`
	ProjectID                uuid.UUID  `db:"project_id" json:"project_id"`
	ProjectKey               string     `db:"project_key" json:"project_key"`
	Number                   int64      `db:"number" json:"number"`
	Key                      string     `db:"key" json:"key"`
	Title                    string     `db:"title" json:"title"`
	Description              string     `db:"description" json:"description"`
	Type                     string     `db:"type" json:"type"`
	Priority                 string     `db:"priority" json:"priority"`
	Status                   string     `db:"status" json:"status"`
	StatusBeforeBlock        *string    `db:"status_before_block" json:"status_before_block"`
	CreatorID                uuid.UUID  `db:"creator_id" json:"creator_id"`
	CreatorName              string     `db:"creator_name" json:"creator_name"`
	AssigneeID               *uuid.UUID `db:"assignee_id" json:"assignee_id"`
	AssigneeName             *string    `db:"assignee_name" json:"assignee_name"`
	ExecutionMode            string     `db:"execution_mode" json:"execution_mode"`
	ParentTaskID             *uuid.UUID `db:"parent_task_id" json:"parent_task_id"`
	SpecificationID          *uuid.UUID `db:"specification_id" json:"specification_id"`
	SpecApproved             bool       `db:"spec_approved" json:"spec_approved"`
	InvestigationID          *uuid.UUID `db:"investigation_id" json:"investigation_id"`
	CustomerRequestID        *uuid.UUID `db:"customer_request_id" json:"customer_request_id"`
	EmergencyAuthorizationID *uuid.UUID `db:"emergency_authorization_id" json:"emergency_authorization_id"`
	GitBranch                *string    `db:"git_branch" json:"git_branch"`
	CommitSHA                *string    `db:"commit_sha" json:"commit_sha"`
	PullRequestURL           *string    `db:"pull_request_url" json:"pull_request_url"`
	SourceChannel            string     `db:"source_channel" json:"source_channel"`
	Version                  int        `db:"version" json:"version"`
	CreatedAt                time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt                time.Time  `db:"updated_at" json:"updated_at"`
	ClosedAt                 *time.Time `db:"closed_at" json:"closed_at"`
	SpecRequired             bool       `db:"spec_required" json:"spec_required"`
}

const taskSelect = `SELECT t.id, t.project_id, p.key AS project_key, t.number, p.key || '-' || t.number AS key, t.title, t.description,
	t.type, t.priority, t.status, t.status_before_block, t.creator_id, cu.display_name AS creator_name, t.assignee_id,
	au.display_name AS assignee_name, t.execution_mode, t.parent_task_id, t.specification_id,
	coalesce(fs.approved_version_id IS NOT NULL, false) AS spec_approved, t.investigation_id, t.customer_request_id,
	t.emergency_authorization_id, t.git_branch, t.commit_sha, t.pull_request_url, t.source_channel, t.version,
	t.created_at, t.updated_at, t.closed_at, (t.type = ANY(ps.spec_required_task_types)
		AND (t.customer_request_id IS NOT NULL OR t.specification_id IS NOT NULL)) AS spec_required
	FROM tasks t JOIN projects p ON p.id=t.project_id JOIN users cu ON cu.id=t.creator_id
	LEFT JOIN users au ON au.id=t.assignee_id LEFT JOIN feature_specs fs ON fs.id=t.specification_id
	LEFT JOIN project_settings ps ON ps.project_id=t.project_id`

type Service struct {
	db       *database.DB
	perms    *permissions.Service
	audit    *audit.Service
	projects *projects.Service
	notify   *notifications.Service
	// AIAvailable reports whether AI review is possible (Fallback Mode otherwise). Optional.
	AIAvailable func(ctx context.Context) bool
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, pr *projects.Service, n *notifications.Service) *Service {
	return &Service{db: db, perms: p, audit: a, projects: pr, notify: n}
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (*Task, error) {
	t, err := database.CollectOne[Task](s.db.Q(ctx).Query(ctx, taskSelect+` WHERE t.id=$1`, id))
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("task")
		}
		return nil, err
	}
	return &t, nil
}

// canSee checks project access and the REPORTER "own tasks only" rule.
func (s *Service) canSee(ctx context.Context, t *Task) error {
	if err := s.perms.RequireProject(ctx, permissions.ViewTasks, t.ProjectID); err != nil {
		return err
	}
	a := actor.From(ctx)
	if a.Kind == actor.KindUser && a.Role == actor.RoleReporter && t.CreatorID != a.UserID {
		return apperr.NotFound("task")
	}
	return nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Task, error) {
	t, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.canSee(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// GetByKey resolves "ATT-42".
func (s *Service) GetByKey(ctx context.Context, key string) (*Task, error) {
	parts := strings.SplitN(strings.ToUpper(strings.TrimSpace(key)), "-", 2)
	if len(parts) != 2 {
		return nil, apperr.Validation("task key must look like ABC-12")
	}
	var id uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT t.id FROM tasks t JOIN projects p ON p.id=t.project_id WHERE p.key=$1 AND t.number::text=$2`, parts[0], parts[1]).Scan(&id); err != nil {
		return nil, apperr.NotFound("task")
	}
	return s.Get(ctx, id)
}

type ListFilter struct {
	ProjectID  *uuid.UUID
	Status     string
	Type       string
	AssigneeID *uuid.UUID
	Query      string
	Mine       bool
	Limit      int
	Offset     int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Task, error) {
	a := actor.From(ctx)
	var ids []uuid.UUID
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewTasks, *f.ProjectID); err != nil {
			return nil, err
		}
		ids = []uuid.UUID{*f.ProjectID}
	} else {
		acc, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		ids = acc
	}
	var creator *uuid.UUID
	if a.Role == actor.RoleReporter {
		creator = &a.UserID
	}
	var mine *uuid.UUID
	if f.Mine {
		mine = &a.UserID
	}
	if f.Limit == 0 {
		f.Limit = 200
	}
	return database.CollectRows[Task](s.db.Q(ctx).Query(ctx, taskSelect+`
		WHERE ($1::uuid[] IS NULL OR t.project_id = ANY($1))
		  AND ($2='' OR t.status=$2) AND ($3='' OR t.type=$3)
		  AND ($4::uuid IS NULL OR t.assignee_id=$4)
		  AND ($5::uuid IS NULL OR t.creator_id=$5)
		  AND ($6='' OR t.search @@ websearch_to_tsquery('russian', $6) OR t.title ILIKE '%' || $6 || '%')
		  AND ($7::uuid IS NULL OR t.assignee_id=$7 OR t.creator_id=$7)
		ORDER BY t.updated_at DESC LIMIT $8 OFFSET $9`,
		nullIDs(ids), f.Status, f.Type, f.AssigneeID, creator, strings.TrimSpace(f.Query), mine, f.Limit, f.Offset))
}

type CreateInput struct {
	ProjectID         uuid.UUID  `json:"project_id"`
	Title             string     `json:"title"`
	Description       string     `json:"description"`
	Type              string     `json:"type"`
	Priority          string     `json:"priority"`
	AssigneeID        *uuid.UUID `json:"assignee_id"`
	ParentTaskID      *uuid.UUID `json:"parent_task_id"`
	SpecificationID   *uuid.UUID `json:"specification_id"`
	InvestigationID   *uuid.UUID `json:"investigation_id"`
	CustomerRequestID *uuid.UUID `json:"customer_request_id"`
	Status            string     `json:"status"`
	IdempotencyKey    string     `json:"-"`
	SourceChannel     string     `json:"-"`
}

type Duplicate struct {
	ID     uuid.UUID `db:"id" json:"id"`
	Key    string    `db:"key" json:"key"`
	Title  string    `db:"title" json:"title"`
	Status string    `db:"status" json:"status"`
	Score  float64   `db:"score" json:"score"`
}

// PossibleDuplicates finds similar open tasks in the project (FTS + trigram similarity).
func (s *Service) PossibleDuplicates(ctx context.Context, projectID uuid.UUID, title, description string, exclude *uuid.UUID) ([]Duplicate, error) {
	q := strings.TrimSpace(title + " " + description)
	if q == "" {
		return []Duplicate{}, nil
	}
	return database.CollectRows[Duplicate](s.db.Q(ctx).Query(ctx, `
		SELECT t.id, p.key || '-' || t.number AS key, t.title, t.status,
		       greatest(ts_rank(t.search, plainto_tsquery('russian', $2)), similarity(t.title, $3))::float8 AS score
		FROM tasks t JOIN projects p ON p.id=t.project_id
		WHERE t.project_id=$1 AND t.status <> 'CANCELLED' AND ($4::uuid IS NULL OR t.id <> $4)
		  AND (t.search @@ plainto_tsquery('russian', $2) OR similarity(t.title, $3) > 0.35)
		ORDER BY score DESC LIMIT 5`, projectID, q, title, exclude))
}

// Create creates a task idempotently (spec §10.4) and records the CREATED event.
func (s *Service) Create(ctx context.Context, in CreateInput) (*Task, []Duplicate, error) {
	if err := s.perms.RequireProject(ctx, permissions.CreateTasks, in.ProjectID); err != nil {
		return nil, nil, err
	}
	a := actor.From(ctx)
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len([]rune(in.Title)) > 300 {
		return nil, nil, apperr.Validation("title is required (max 300 chars)")
	}
	if in.Type == "" {
		in.Type = "MAINTENANCE"
	}
	if !slices.Contains(Types, in.Type) {
		return nil, nil, apperr.Validation("unknown task type")
	}
	if a.Role == actor.RoleReporter && !slices.Contains(ReporterTypes, in.Type) {
		return nil, nil, apperr.Forbidden("REPORTER can create only BUG, FEATURE and general tasks")
	}
	if in.Priority == "" {
		in.Priority = "P3"
	}
	if !slices.Contains(Priorities, in.Priority) {
		return nil, nil, apperr.Validation("priority must be P1..P4")
	}
	if in.Status == "" {
		in.Status = StatusPending
	}
	if in.Status != StatusPending && in.Status != StatusBacklog {
		return nil, nil, apperr.Validation("new task status must be PENDING or BACKLOG")
	}
	if in.SourceChannel == "" {
		in.SourceChannel = a.Channel
	}
	if in.AssigneeID != nil {
		if err := s.perms.RequireProject(ctx, permissions.AssignTasks, in.ProjectID); err != nil {
			return nil, nil, err
		}
		if ok, err := s.projects.IsMember(ctx, in.ProjectID, *in.AssigneeID); err != nil {
			return nil, nil, err
		} else if !ok {
			return nil, nil, apperr.Rule("assignee_not_member", "assignee must be a member of the project")
		}
	}
	var idem *string
	if in.IdempotencyKey != "" {
		idem = &in.IdempotencyKey
		var existing uuid.UUID
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM tasks WHERE project_id=$1 AND idempotency_key=$2`, in.ProjectID, in.IdempotencyKey).Scan(&existing)
		if err == nil {
			t, err := s.Get(ctx, existing)
			return t, nil, err
		}
	}
	dups, err := s.PossibleDuplicates(ctx, in.ProjectID, in.Title, in.Description, nil)
	if err != nil {
		return nil, nil, err
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		n, err := s.db.NextProjectCounter(ctx, in.ProjectID, "task")
		if err != nil {
			return err
		}
		policy, err := s.projects.EffectivePolicy(ctx, in.ProjectID, "task."+strings.ToLower(in.Type))
		if err != nil {
			return err
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO tasks (project_id, number, title, description, type, priority, status, creator_id,
			assignee_id, execution_mode, parent_task_id, specification_id, investigation_id, customer_request_id, idempotency_key, source_channel)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING id`,
			in.ProjectID, n, in.Title, in.Description, in.Type, in.Priority, in.Status, a.UserID, in.AssigneeID, policy,
			in.ParentTaskID, in.SpecificationID, in.InvestigationID, in.CustomerRequestID, idem, in.SourceChannel).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if err := s.event(ctx, id, in.ProjectID, "CREATED", nil, map[string]any{"title": in.Title, "type": in.Type, "status": in.Status, "channel": in.SourceChannel}, ""); err != nil {
			return err
		}
		key := fmt.Sprintf("%d", n)
		recips, _ := s.notify.ProjectManagers(ctx, in.ProjectID)
		if in.AssigneeID != nil {
			recips = append(recips, *in.AssigneeID)
		}
		if err := s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.TaskCreated,
			Title: "Новая задача: " + in.Title, Body: fmt.Sprintf("Тип: %s, приоритет: %s, автор: %s (#%s)", in.Type, in.Priority, a.Name, key),
			Path: "/tasks/" + id.String(), DedupKey: "task-created:" + id.String()}); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "task.created", &in.ProjectID, "task", id, map[string]any{"type": in.Type, "title": in.Title})
		return err
	})
	if err != nil {
		if apperr.Is(err, "duplicate") && idem != nil {
			var existing uuid.UUID
			if s.db.Pool.QueryRow(ctx, `SELECT id FROM tasks WHERE project_id=$1 AND idempotency_key=$2`, in.ProjectID, *idem).Scan(&existing) == nil {
				t, err := s.Get(ctx, existing)
				return t, nil, err
			}
		}
		return nil, nil, err
	}
	t, err := s.Get(ctx, id)
	return t, dups, err
}

func (s *Service) event(ctx context.Context, taskID, projectID uuid.UUID, typ string, from, to any, reason string) error {
	a := actor.From(ctx)
	kind, req := actor.KindSystem, ""
	var uid *uuid.UUID
	if a != nil {
		kind, req = a.Kind, a.RequestID
		uid = actor.UserIDPtr(ctx)
	}
	var fj, tj []byte
	if from != nil {
		fj, _ = json.Marshal(from)
	}
	if to != nil {
		tj, _ = json.Marshal(to)
	}
	var r *string
	if reason != "" {
		r = &reason
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO task_events (task_id, project_id, event_type, actor_id, actor_kind, from_value, to_value, reason, request_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, taskID, projectID, typ, uid, kind, fj, tj, r, nullStr(req))
	return err
}

// RecordEvent lets other modules (specifications, approvals, investigations) append to task history.
func (s *Service) RecordEvent(ctx context.Context, taskID uuid.UUID, typ string, to any, reason string) error {
	var pid uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id FROM tasks WHERE id=$1`, taskID).Scan(&pid); err != nil {
		return database.MapError(err)
	}
	return s.event(ctx, taskID, pid, typ, nil, to, reason)
}

type UpdateInput struct {
	Title          *string `json:"title"`
	Description    *string `json:"description"`
	Type           *string `json:"type"`
	Priority       *string `json:"priority"`
	ExecutionMode  *string `json:"execution_mode"`
	GitBranch      *string `json:"git_branch"`
	CommitSHA      *string `json:"commit_sha"`
	PullRequestURL *string `json:"pull_request_url"`
	Version        int     `json:"version"`
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in UpdateInput) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return nil, err
	}
	if in.Version == 0 {
		return nil, apperr.New(412, "precondition_failed", "version is required (optimistic locking)")
	}
	if in.Type != nil && !slices.Contains(Types, *in.Type) {
		return nil, apperr.Validation("unknown task type")
	}
	if in.Priority != nil && !slices.Contains(Priorities, *in.Priority) {
		return nil, apperr.Validation("priority must be P1..P4")
	}
	if in.Title != nil && (strings.TrimSpace(*in.Title) == "" || len([]rune(*in.Title)) > 300) {
		return nil, apperr.Validation("title is required (max 300 chars)")
	}
	if in.ExecutionMode != nil {
		if !slices.Contains(projects.ExecutionPolicies, *in.ExecutionMode) {
			return nil, apperr.Validation("invalid execution_mode")
		}
		policy, err := s.projects.EffectivePolicy(ctx, t.ProjectID, "task."+strings.ToLower(t.Type))
		if err != nil {
			return nil, err
		}
		if rank(*in.ExecutionMode) > rank(policy) {
			return nil, apperr.Rule("execution_policy", "execution mode cannot exceed the project execution policy ("+policy+")")
		}
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET title=coalesce($3,title), description=coalesce($4,description), type=coalesce($5,type),
			priority=coalesce($6,priority), execution_mode=coalesce($7,execution_mode), git_branch=coalesce($8,git_branch),
			commit_sha=coalesce($9,commit_sha), pull_request_url=coalesce($10,pull_request_url), version=version+1
			WHERE id=$1 AND version=$2`, id, in.Version, in.Title, in.Description, in.Type, in.Priority, in.ExecutionMode, in.GitBranch, in.CommitSHA, in.PullRequestURL)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("version_conflict", "task was modified by someone else; reload and retry")
		}
		if in.Title != nil && *in.Title != t.Title || in.Description != nil && *in.Description != t.Description {
			if err := s.event(ctx, id, t.ProjectID, "DESCRIPTION_CHANGED", map[string]any{"title": t.Title, "description": t.Description},
				map[string]any{"title": in.Title, "description": in.Description}, ""); err != nil {
				return err
			}
		}
		if in.Priority != nil && *in.Priority != t.Priority {
			if err := s.event(ctx, id, t.ProjectID, "PRIORITY_CHANGED", t.Priority, *in.Priority, ""); err != nil {
				return err
			}
		}
		if in.Type != nil && *in.Type != t.Type {
			if err := s.event(ctx, id, t.ProjectID, "TYPE_CHANGED", t.Type, *in.Type, ""); err != nil {
				return err
			}
		}
		if in.ExecutionMode != nil || in.GitBranch != nil || in.CommitSHA != nil || in.PullRequestURL != nil {
			if err := s.event(ctx, id, t.ProjectID, "FIELDS_CHANGED", nil, map[string]any{"execution_mode": in.ExecutionMode, "git_branch": in.GitBranch, "commit_sha": in.CommitSHA, "pull_request_url": in.PullRequestURL}, ""); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "task.updated", &t.ProjectID, "task", id, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func rank(policy string) int {
	switch policy {
	case "BLOCKED":
		return 0
	case "SELF_SERVICE":
		return 1
	case "AI_PREPARE":
		return 2
	case "AI_EXECUTE":
		return 3
	}
	return 0
}

// Transition moves a task through the state machine and enforces the customer approval gate.
func (s *Service) Transition(ctx context.Context, id uuid.UUID, to, reason string) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return nil, err
	}
	if !slices.Contains(Statuses, to) {
		return nil, apperr.Validation("unknown status")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		// Lock and re-read inside the transaction.
		var status, typ string
		var before *string
		var specID, emergencyID, requestID *uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status, type, status_before_block, specification_id, emergency_authorization_id, customer_request_id FROM tasks WHERE id=$1 FOR UPDATE`, id).
			Scan(&status, &typ, &before, &specID, &emergencyID, &requestID); err != nil {
			return err
		}
		bb := ""
		if before != nil {
			bb = *before
		}
		if !CanTransition(status, to, bb) {
			return apperr.Conflict("invalid_transition", fmt.Sprintf("transition %s → %s is not allowed", status, to)).
				With("from", status).With("allowed", AllowedTargets(status, bb))
		}
		if to == StatusAIReview && s.AIAvailable != nil && !s.AIAvailable(ctx) {
			return apperr.Rule("ai_unavailable", "AI review is unavailable (Fallback Mode): move the task to HUMAN_REVIEW")
		}
		settings, err := s.projects.SettingsInternal(ctx, t.ProjectID)
		if err != nil {
			return err
		}
		approved := false
		if specID != nil {
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT approved_version_id IS NOT NULL FROM feature_specs WHERE id=$1`, *specID).Scan(&approved); err != nil {
				return err
			}
		}
		emergency := false
		if emergencyID != nil {
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status='ACTIVE' AND expires_at > now() FROM emergency_authorizations WHERE id=$1`, *emergencyID).Scan(&emergency); err != nil {
				return err
			}
		}
		// The gate protects work ordered by a customer. An internal task needs no specification
		// unless one was linked to it.
		required := settings.SpecRequiredTaskTypes
		if requestID == nil && specID == nil {
			required = nil
		}
		okGate, why := GateDecision(typ, to, required, approved, emergency)
		if !okGate {
			e := apperr.Rule(why, "task requires a specification APPROVED by the customer before development")
			if why == "emergency_requires_post_incident_spec" {
				e = apperr.Rule(why, "emergency fix: the post-incident specification must be approved by the customer before closing the task")
			}
			return e.With("specification_id", specID).With("spec_required", true)
		}
		var newBefore *string
		if to == StatusBlocked {
			newBefore = &status
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET status=$2, status_before_block=$3, version=version+1,
			closed_at = CASE WHEN $2 IN ('DONE','CANCELLED') THEN now() ELSE NULL END WHERE id=$1`, id, to, newBefore); err != nil {
			return err
		}
		evReason := reason
		if why == "emergency" {
			evReason = strings.TrimSpace(reason + " [emergency authorization]")
		}
		if err := s.event(ctx, id, t.ProjectID, "STATUS_CHANGED", status, to, evReason); err != nil {
			return err
		}
		recips := []uuid.UUID{t.CreatorID}
		if t.AssigneeID != nil {
			recips = append(recips, *t.AssigneeID)
		}
		if err := s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.TaskStatusChanged,
			Title: fmt.Sprintf("%s: %s → %s", t.Key, status, to), Body: t.Title, Path: "/tasks/" + id.String(),
			DedupKey: fmt.Sprintf("task-status:%s:%s:%d", id, to, t.Version)}); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "task.status_changed", &t.ProjectID, "task", id, map[string]any{"from": status, "to": to, "reason": reason})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Assign(ctx context.Context, id uuid.UUID, assignee *uuid.UUID) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.AssignTasks, t.ProjectID); err != nil {
		return nil, err
	}
	if assignee != nil {
		ok, err := s.projects.IsMember(ctx, t.ProjectID, *assignee)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.Rule("assignee_not_member", "assignee must be an active member of the project")
		}
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET assignee_id=$2, version=version+1 WHERE id=$1`, id, assignee); err != nil {
			return err
		}
		typ := "ASSIGNED"
		if assignee == nil {
			typ = "UNASSIGNED"
		}
		if err := s.event(ctx, id, t.ProjectID, typ, t.AssigneeID, assignee, ""); err != nil {
			return err
		}
		if assignee != nil {
			if err := s.notify.Notify(ctx, notifications.Message{UserID: *assignee, EventType: notifications.TaskAssigned,
				Title: "Вам назначена задача " + t.Key, Body: t.Title, Path: "/tasks/" + id.String(),
				DedupKey: fmt.Sprintf("task-assigned:%s:%s:%d", id, assignee, t.Version)}); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "task.assigned", &t.ProjectID, "task", id, map[string]any{"assignee_id": assignee})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// LinkSpecification attaches a specification of the same project (enforced by composite FK).
func (s *Service) LinkSpecification(ctx context.Context, id, specID uuid.UUID) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return nil, err
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET specification_id=$2, version=version+1 WHERE id=$1`, id, specID); err != nil {
			return database.MapError(err)
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET task_id=coalesce(task_id, $2) WHERE id=$1`, specID, id); err != nil {
			return err
		}
		return s.event(ctx, id, t.ProjectID, "SPEC_LINKED", t.SpecificationID, specID, "")
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete never removes rows physically: task history (task_events) is append-only and must be kept
// (full auditability, spec §34.9), so "delete" cancels the task (OQ-24 resolved this way).
func (s *Service) Delete(ctx context.Context, id uuid.UUID) (string, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if err := s.perms.RequireProject(ctx, permissions.DeleteTasks, t.ProjectID); err != nil {
		return "", err
	}
	if IsTerminal(t.Status) {
		return t.Status, nil
	}
	_, err = s.Transition(ctx, id, StatusCancelled, "deleted by user")
	return StatusCancelled, err
}

// Events / comments / checklist / dependencies --------------------------------------

type Event struct {
	ID         uuid.UUID       `db:"id" json:"id"`
	EventType  string          `db:"event_type" json:"event_type"`
	ActorID    *uuid.UUID      `db:"actor_id" json:"actor_id"`
	ActorName  *string         `db:"actor_name" json:"actor_name"`
	ActorKind  string          `db:"actor_kind" json:"actor_kind"`
	FromValue  json.RawMessage `db:"from_value" json:"from_value"`
	ToValue    json.RawMessage `db:"to_value" json:"to_value"`
	Reason     *string         `db:"reason" json:"reason"`
	OccurredAt time.Time       `db:"occurred_at" json:"occurred_at"`
}

func (s *Service) Events(ctx context.Context, id uuid.UUID) ([]Event, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Event](s.db.Q(ctx).Query(ctx, `SELECT e.id, e.event_type, e.actor_id, u.display_name AS actor_name, e.actor_kind,
		e.from_value, e.to_value, e.reason, e.occurred_at FROM task_events e LEFT JOIN users u ON u.id=e.actor_id
		WHERE e.task_id=$1 ORDER BY e.occurred_at`, id))
}

type Comment struct {
	ID         uuid.UUID  `db:"id" json:"id"`
	AuthorID   uuid.UUID  `db:"author_id" json:"author_id"`
	AuthorName string     `db:"author_name" json:"author_name"`
	Body       string     `db:"body" json:"body"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
	EditedAt   *time.Time `db:"edited_at" json:"edited_at"`
}

func (s *Service) Comments(ctx context.Context, id uuid.UUID) ([]Comment, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Comment](s.db.Q(ctx).Query(ctx, `SELECT c.id, c.author_id, u.display_name AS author_name, c.body, c.created_at, c.edited_at
		FROM task_comments c JOIN users u ON u.id=c.author_id WHERE c.task_id=$1 AND c.deleted_at IS NULL ORDER BY c.created_at`, id))
}

func (s *Service) AddComment(ctx context.Context, id uuid.UUID, body string) (*Comment, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	body = strings.TrimSpace(body)
	if body == "" || len(body) > 20000 {
		return nil, apperr.Validation("comment body is required (max 20000 chars)")
	}
	a := actor.From(ctx)
	var cid uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO task_comments (task_id, author_id, body) VALUES ($1,$2,$3) RETURNING id`, id, a.UserID, body).Scan(&cid); err != nil {
			return err
		}
		return s.event(ctx, id, t.ProjectID, "COMMENT_ADDED", nil, map[string]any{"comment_id": cid}, "")
	})
	if err != nil {
		return nil, err
	}
	c, err := database.CollectOne[Comment](s.db.Q(ctx).Query(ctx, `SELECT c.id, c.author_id, u.display_name AS author_name, c.body, c.created_at, c.edited_at
		FROM task_comments c JOIN users u ON u.id=c.author_id WHERE c.id=$1`, cid))
	return &c, err
}

type ChecklistItem struct {
	ID       uuid.UUID `db:"id" json:"id"`
	Position int       `db:"position" json:"position"`
	Text     string    `db:"text" json:"text"`
	IsDone   bool      `db:"is_done" json:"is_done"`
}

func (s *Service) Checklist(ctx context.Context, id uuid.UUID) ([]ChecklistItem, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[ChecklistItem](s.db.Q(ctx).Query(ctx, `SELECT id, position, text, is_done FROM task_checklists WHERE task_id=$1 ORDER BY position`, id))
}

func (s *Service) SetChecklist(ctx context.Context, id uuid.UUID, items []ChecklistItem) ([]ChecklistItem, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return nil, err
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM task_checklists WHERE task_id=$1`, id); err != nil {
			return err
		}
		for i, it := range items {
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO task_checklists (task_id, position, text, is_done, done_by, done_at)
				VALUES ($1,$2,$3,$4, CASE WHEN $4 THEN $5::uuid END, CASE WHEN $4 THEN now() END)`, id, i, it.Text, it.IsDone, actor.From(ctx).UserID); err != nil {
				return err
			}
		}
		return s.event(ctx, id, t.ProjectID, "CHECKLIST_CHANGED", nil, map[string]any{"items": len(items)}, "")
	})
	if err != nil {
		return nil, err
	}
	return s.Checklist(ctx, id)
}

type Dependency struct {
	TaskID uuid.UUID `db:"depends_on_task_id" json:"task_id"`
	Key    string    `db:"key" json:"key"`
	Title  string    `db:"title" json:"title"`
	Status string    `db:"status" json:"status"`
	Kind   string    `db:"kind" json:"kind"`
}

func (s *Service) Dependencies(ctx context.Context, id uuid.UUID) ([]Dependency, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Dependency](s.db.Q(ctx).Query(ctx, `SELECT d.depends_on_task_id, p.key || '-' || t.number AS key, t.title, t.status, d.kind
		FROM task_dependencies d JOIN tasks t ON t.id=d.depends_on_task_id JOIN projects p ON p.id=t.project_id WHERE d.task_id=$1`, id))
}

// AddDependency adds "task depends on other" and rejects cycles.
func (s *Service) AddDependency(ctx context.Context, id, dependsOn uuid.UUID, kind string) error {
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return err
	}
	if kind == "" {
		kind = "BLOCKS"
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var cycle bool
		if err := s.db.Q(ctx).QueryRow(ctx, `WITH RECURSIVE chain(id) AS (
			SELECT $2::uuid UNION SELECT d.depends_on_task_id FROM task_dependencies d JOIN chain c ON d.task_id=c.id)
			SELECT EXISTS(SELECT 1 FROM chain WHERE id=$1)`, id, dependsOn).Scan(&cycle); err != nil {
			return err
		}
		if cycle || id == dependsOn {
			return apperr.Rule("dependency_cycle", "dependency would create a cycle")
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO task_dependencies (project_id, task_id, depends_on_task_id, kind) VALUES ($1,$2,$3,$4)`,
			t.ProjectID, id, dependsOn, kind); err != nil {
			return database.MapError(err)
		}
		return s.event(ctx, id, t.ProjectID, "DEPENDENCY_ADDED", nil, map[string]any{"depends_on": dependsOn, "kind": kind}, "")
	})
}

func (s *Service) RemoveDependency(ctx context.Context, id, dependsOn uuid.UUID) error {
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, t.ProjectID); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM task_dependencies WHERE task_id=$1 AND depends_on_task_id=$2`, id, dependsOn); err != nil {
			return err
		}
		return s.event(ctx, id, t.ProjectID, "DEPENDENCY_REMOVED", map[string]any{"depends_on": dependsOn}, nil, "")
	})
}

// Kanban returns tasks grouped by status, with allowed transitions per task.
func (s *Service) Kanban(ctx context.Context, projectID uuid.UUID) (map[string]any, error) {
	list, err := s.List(ctx, ListFilter{ProjectID: &projectID, Limit: 500})
	if err != nil {
		return nil, err
	}
	cols := map[string][]map[string]any{}
	for _, st := range Statuses {
		cols[st] = []map[string]any{}
	}
	for _, t := range list {
		bb := ""
		if t.StatusBeforeBlock != nil {
			bb = *t.StatusBeforeBlock
		}
		cols[t.Status] = append(cols[t.Status], map[string]any{"task": t, "allowed_transitions": AllowedTargets(t.Status, bb)})
	}
	return map[string]any{"statuses": Statuses, "columns": cols}, nil
}

// Emergency authorization (spec §13.5) ----------------------------------------------

type EmergencyInput struct {
	IncidentReference string    `json:"incident_reference"`
	Justification     string    `json:"justification"`
	ExpiresAt         time.Time `json:"expires_at"`
}

func (s *Service) AuthorizeEmergency(ctx context.Context, id uuid.UUID, in EmergencyInput) (*Task, error) {
	if err := s.perms.RequireOwner(ctx, "task.emergency_authorization"); err != nil {
		return nil, err
	}
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IncidentReference) == "" || strings.TrimSpace(in.Justification) == "" {
		return nil, apperr.Validation("incident_reference and justification are required")
	}
	if in.ExpiresAt.IsZero() {
		in.ExpiresAt = time.Now().Add(72 * time.Hour)
	}
	if in.ExpiresAt.Before(time.Now()) || in.ExpiresAt.After(time.Now().Add(14*24*time.Hour)) {
		return nil, apperr.Validation("expires_at must be within the next 14 days")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var eid uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO emergency_authorizations (project_id, task_id, incident_reference, justification, authorized_by, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, t.ProjectID, id, in.IncidentReference, in.Justification, actor.From(ctx).UserID, in.ExpiresAt).Scan(&eid); err != nil {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET emergency_authorization_id=$2, version=version+1 WHERE id=$1`, id, eid); err != nil {
			return err
		}
		// Mandatory follow-up: post-incident specification task (spec §13.5).
		n, err := s.db.NextProjectCounter(ctx, t.ProjectID, "task")
		if err != nil {
			return err
		}
		var fid uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO tasks (project_id, number, title, description, type, priority, status, creator_id, parent_task_id, source_channel)
			VALUES ($1,$2,$3,$4,'DOCUMENTATION','P1','BACKLOG',$5,$6,'SYSTEM') RETURNING id`, t.ProjectID, n,
			"Post-incident ТЗ для "+t.Key, "Аварийное исправление "+t.Key+" ("+in.IncidentReference+"). Подготовить post-incident specification и получить согласование заказчика (§13.5).",
			actor.From(ctx).UserID, id).Scan(&fid); err != nil {
			return err
		}
		if err := s.event(ctx, fid, t.ProjectID, "CREATED", nil, map[string]any{"reason": "post-incident follow-up", "parent": id}, ""); err != nil {
			return err
		}
		if err := s.event(ctx, id, t.ProjectID, "EMERGENCY_AUTHORIZED", nil, map[string]any{"incident_reference": in.IncidentReference, "expires_at": in.ExpiresAt, "follow_up_task_id": fid}, in.Justification); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "task.emergency_authorized", &t.ProjectID, "task", id, map[string]any{"incident_reference": in.IncidentReference, "justification": in.Justification})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func nullIDs(ids []uuid.UUID) any {
	if ids == nil {
		return nil
	}
	return ids
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
