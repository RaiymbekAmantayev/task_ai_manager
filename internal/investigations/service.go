// Package investigations implements Incident Investigation & Case Analysis (spec §14): read-only data collection
// through connectors, immutable evidence, a normalized event timeline, exact-ID correlation (time proximity is only
// a hypothesis), FACT/HYPOTHESIS/UNKNOWN findings, deterministic reports and links to the task manager.
// Everything here works without AI.
package investigations

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/connectors"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/jobs"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/secrets"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

var Types = []string{"INCIDENT", "BUG_INVESTIGATION", "INTEGRATION_FAILURE", "DATA_MISMATCH", "WORKFLOW_FAILURE", "USER_ACTION_REVIEW", "API_FAILURE", "HISTORICAL_CASE"}

const (
	StCreated            = "CREATED"
	StWaitingForAccess   = "WAITING_FOR_ACCESS"
	StCollecting         = "COLLECTING_DATA"
	StCollected          = "DATA_COLLECTION_COMPLETED"
	StAnalyzing          = "ANALYZING"
	StWaitingForData     = "WAITING_FOR_ADDITIONAL_DATA"
	StReportReady        = "REPORT_READY"
	StRootCauseConfirmed = "ROOT_CAUSE_CONFIRMED"
	StRootCauseNot       = "ROOT_CAUSE_NOT_CONFIRMED"
	StClosed             = "CLOSED"
	StFailed             = "FAILED"
)

// Transitions of the investigation state machine (spec §14.13).
var Transitions = map[string][]string{
	StCreated:            {StWaitingForAccess, StCollecting, StAnalyzing, StFailed, StClosed},
	StWaitingForAccess:   {StCollecting, StClosed},
	StCollecting:         {StCollected, StFailed, StWaitingForAccess},
	StCollected:          {StAnalyzing, StCollecting},
	StAnalyzing:          {StWaitingForData, StReportReady, StCollecting},
	StWaitingForData:     {StCollecting, StAnalyzing},
	StReportReady:        {StRootCauseConfirmed, StRootCauseNot, StAnalyzing},
	StRootCauseConfirmed: {StClosed, StAnalyzing},
	StRootCauseNot:       {StClosed, StAnalyzing},
	StFailed:             {StCollecting, StClosed},
	StClosed:             {},
}

const JobCollect = "investigation.collect"

type Investigation struct {
	ID                 uuid.UUID  `db:"id" json:"id"`
	Number             int64      `db:"number" json:"number"`
	Key                string     `db:"key" json:"key"`
	ProjectID          uuid.UUID  `db:"project_id" json:"project_id"`
	ProjectKey         string     `db:"project_key" json:"project_key"`
	Type               string     `db:"type" json:"type"`
	Status             string     `db:"status" json:"status"`
	Title              string     `db:"title" json:"title"`
	ProblemDescription string     `db:"problem_description" json:"problem_description"`
	ExternalSystem     *string    `db:"external_system_code" json:"external_system"`
	PrimaryObjectType  *string    `db:"primary_object_type" json:"primary_object_type"`
	PrimaryObjectID    *string    `db:"primary_object_id" json:"primary_object_id"`
	TimeFrom           *time.Time `db:"time_from" json:"time_from"`
	TimeTo             *time.Time `db:"time_to" json:"time_to"`
	Timezone           *string    `db:"timezone" json:"timezone"`
	ResponsibleUserRef *string    `db:"responsible_user_ref" json:"responsible_user_ref"`
	RequestID          *string    `db:"request_id" json:"request_id"`
	CorrelationID      *string    `db:"correlation_id" json:"correlation_id"`
	ExpectedBehavior   *string    `db:"expected_behavior" json:"expected_behavior"`
	ActualBehavior     *string    `db:"actual_behavior" json:"actual_behavior"`
	CreatedBy          uuid.UUID  `db:"created_by" json:"created_by"`
	CreatedByName      string     `db:"created_by_name" json:"created_by_name"`
	CreatedAt          time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt          time.Time  `db:"updated_at" json:"updated_at"`
	ClosedAt           *time.Time `db:"closed_at" json:"closed_at"`
}

const invSelect = `SELECT i.id, i.number, 'INV-' || i.number AS key, i.project_id, p.key AS project_key, i.type, i.status, i.title, i.problem_description,
	i.external_system_code, i.primary_object_type, i.primary_object_id, i.time_from, i.time_to, i.timezone, i.responsible_user_ref, i.request_id,
	i.correlation_id, i.expected_behavior, i.actual_behavior, i.created_by, u.display_name AS created_by_name, i.created_at, i.updated_at, i.closed_at
	FROM investigations i JOIN projects p ON p.id=i.project_id JOIN users u ON u.id=i.created_by`

type Service struct {
	db      *database.DB
	log     *slog.Logger
	perms   *permissions.Service
	audit   *audit.Service
	notify  *notifications.Service
	secrets *secrets.Store
	jobs    *jobs.Runner
	tasks   *tasks.Service
	// ConnectorFactory builds connectors (overridable in tests).
	ConnectorFactory func(cfg connectors.Config) (connectors.ExternalSystemConnector, error)
}

func New(db *database.DB, log *slog.Logger, p *permissions.Service, a *audit.Service, n *notifications.Service, s *secrets.Store, j *jobs.Runner, t *tasks.Service) *Service {
	svc := &Service{db: db, log: log, perms: p, audit: a, notify: n, secrets: s, jobs: j, tasks: t, ConnectorFactory: connectors.New}
	j.Register(JobCollect, svc.handleCollectJob)
	return svc
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (*Investigation, error) {
	inv, err := database.CollectOne[Investigation](s.db.Q(ctx).Query(ctx, invSelect+` WHERE i.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &inv, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Investigation, error) {
	inv, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewInvestigation, inv.ProjectID); err != nil {
		return nil, err
	}
	return inv, nil
}

// requireEdit: investigation editing requires can_create_investigation in the project.
func (s *Service) requireEdit(ctx context.Context, id uuid.UUID) (*Investigation, error) {
	inv, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.CreateInvestigation, inv.ProjectID); err != nil {
		return nil, err
	}
	return inv, nil
}

type ListFilter struct {
	ProjectID *uuid.UUID
	Status    string
	Type      string
	Query     string
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Investigation, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewInvestigation, *f.ProjectID); err != nil {
			return nil, err
		}
		args = append(args, *f.ProjectID)
		where = append(where, fmt.Sprintf("i.project_id=$%d", len(args)))
	} else {
		ids, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		if ids != nil {
			// only projects where the actor may view investigations
			var allowed []uuid.UUID
			for _, id := range ids {
				if ok, _ := s.perms.Has(ctx, permissions.ViewInvestigation, &id); ok {
					allowed = append(allowed, id)
				}
			}
			args = append(args, allowed)
			where = append(where, fmt.Sprintf("i.project_id = ANY($%d)", len(args)))
		}
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("i.status=$%d", len(args)))
	}
	if f.Type != "" {
		args = append(args, f.Type)
		where = append(where, fmt.Sprintf("i.type=$%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+q+"%")
		where = append(where, fmt.Sprintf("(i.title ILIKE $%d OR i.primary_object_id ILIKE $%d)", len(args), len(args)))
	}
	sql := invSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	sql += fmt.Sprintf(" ORDER BY i.created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	return database.CollectRows[Investigation](s.db.Q(ctx).Query(ctx, sql, args...))
}

type ObjectInput struct {
	System     string `json:"system"`
	ObjectType string `json:"object_type"`
	ObjectID   string `json:"object_id"`
}

type CreateInput struct {
	ProjectID          uuid.UUID     `json:"project_id"`
	Type               string        `json:"type"`
	Title              string        `json:"title"`
	ProblemDescription string        `json:"problem_description"`
	ExternalSystem     string        `json:"external_system"`
	ObjectType         string        `json:"object_type"`
	ObjectID           string        `json:"object_id"`
	TimeFrom           *time.Time    `json:"time_from"`
	TimeTo             *time.Time    `json:"time_to"`
	Timezone           string        `json:"timezone"`
	RelatedObjects     []ObjectInput `json:"related_objects"`
	ResponsibleUserRef string        `json:"responsible_user_ref"`
	RequestID          string        `json:"request_id"`
	CorrelationID      string        `json:"correlation_id"`
	ExpectedBehavior   string        `json:"expected_behavior"`
	ActualBehavior     string        `json:"actual_behavior"`
	IdempotencyKey     string        `json:"-"`
}

func (s *Service) Create(ctx context.Context, in CreateInput) (*Investigation, error) {
	if err := s.perms.RequireProject(ctx, permissions.CreateInvestigation, in.ProjectID); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		in.Title = strings.TrimSpace(in.ProblemDescription)
		if r := []rune(in.Title); len(r) > 120 {
			in.Title = string(r[:120])
		}
	}
	if in.Title == "" {
		return nil, apperr.Validation("title or problem_description is required")
	}
	if in.Type == "" {
		in.Type = "INCIDENT"
	}
	if !slices.Contains(Types, in.Type) {
		return nil, apperr.Validation("unknown investigation type")
	}
	if in.TimeFrom != nil && in.TimeTo != nil && in.TimeFrom.After(*in.TimeTo) {
		return nil, apperr.Validation("time_from must be before time_to")
	}
	if in.Timezone == "" {
		in.Timezone = "Asia/Almaty"
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return nil, apperr.Validation("unknown timezone")
	}
	sys := strings.ToUpper(strings.TrimSpace(in.ExternalSystem))
	var sysPtr *string
	if sys != "" {
		sysPtr = &sys
	}
	if in.IdempotencyKey != "" {
		var existing uuid.UUID
		if s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM investigations WHERE project_id=$1 AND idempotency_key=$2`, in.ProjectID, in.IdempotencyKey).Scan(&existing) == nil {
			return s.Get(ctx, existing)
		}
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		n, err := s.db.NextGlobalCounter(ctx, "investigation")
		if err != nil {
			return err
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO investigations (number, project_id, type, title, problem_description, external_system_code,
			primary_object_type, primary_object_id, time_from, time_to, timezone, responsible_user_ref, request_id, correlation_id, expected_behavior,
			actual_behavior, idempotency_key, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING id`,
			n, in.ProjectID, in.Type, in.Title, in.ProblemDescription, sysPtr, nullStr(in.ObjectType), nullStr(in.ObjectID), in.TimeFrom, in.TimeTo,
			in.Timezone, nullStr(in.ResponsibleUserRef), nullStr(in.RequestID), nullStr(in.CorrelationID), nullStr(in.ExpectedBehavior),
			nullStr(in.ActualBehavior), nullStr(in.IdempotencyKey), actor.From(ctx).UserID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if sys != "" && in.ObjectID != "" {
			if err := s.addObject(ctx, id, sys, in.ObjectType, in.ObjectID, "PRIMARY", "USER"); err != nil {
				return err
			}
		}
		for _, o := range in.RelatedObjects {
			if o.ObjectID == "" {
				continue
			}
			osys := strings.ToUpper(o.System)
			if osys == "" {
				osys = sys
			}
			if err := s.addObject(ctx, id, osys, o.ObjectType, o.ObjectID, "RELATED", "USER"); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "investigation.created", &in.ProjectID, "investigation", id, map[string]any{"type": in.Type, "system": sys, "object_id": in.ObjectID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) addObject(ctx context.Context, invID uuid.UUID, sys, typ, objID, role, via string) error {
	if typ == "" {
		typ = "object"
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_objects (investigation_id, external_system_code, object_type, object_id, role, discovered_via)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, invID, sys, strings.ToLower(typ), objID, role, via)
	return err
}

type Object struct {
	ID            uuid.UUID `db:"id" json:"id"`
	System        string    `db:"external_system_code" json:"system"`
	ObjectType    string    `db:"object_type" json:"object_type"`
	ObjectID      string    `db:"object_id" json:"object_id"`
	Role          string    `db:"role" json:"role"`
	DiscoveredVia string    `db:"discovered_via" json:"discovered_via"`
}

func (s *Service) Objects(ctx context.Context, id uuid.UUID) ([]Object, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Object](s.db.Q(ctx).Query(ctx, `SELECT id, external_system_code, object_type, object_id, role, discovered_via
		FROM investigation_objects WHERE investigation_id=$1 ORDER BY role, object_type, object_id`, id))
}

func (s *Service) AddObject(ctx context.Context, id uuid.UUID, in ObjectInput) error {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return err
	}
	if in.ObjectID == "" || in.System == "" {
		return apperr.Validation("system and object_id are required")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.addObject(ctx, id, strings.ToUpper(in.System), in.ObjectType, in.ObjectID, "RELATED", "USER"); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "investigation.object_added", &inv.ProjectID, "investigation", id, map[string]any{"system": in.System, "object_id": in.ObjectID})
		return err
	})
}

// Transition changes the status following the state machine.
func (s *Service) Transition(ctx context.Context, id uuid.UUID, to, reason string) (*Investigation, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.db.WithTx(ctx, func(ctx context.Context) error { return s.transition(ctx, inv, to, reason) }); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) transition(ctx context.Context, inv *Investigation, to, reason string) error {
	var cur string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status FROM investigations WHERE id=$1 FOR UPDATE`, inv.ID).Scan(&cur); err != nil {
		return err
	}
	if cur == to {
		return nil
	}
	if !slices.Contains(Transitions[cur], to) {
		return apperr.Rule("invalid_transition", fmt.Sprintf("cannot move investigation from %s to %s", cur, to))
	}
	if to == StRootCauseConfirmed {
		var n int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM investigation_hypotheses WHERE investigation_id=$1 AND status='CONFIRMED' AND is_root_cause_candidate`, inv.ID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return apperr.Rule("root_cause_not_confirmed", "confirm a root-cause hypothesis with evidence first")
		}
	}
	closed := "closed_at"
	if to == StClosed {
		closed = "now()"
	}
	if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE investigations SET status=$2, closed_at=`+closed+` WHERE id=$1`, inv.ID, to); err != nil {
		return err
	}
	if to == StRootCauseConfirmed || to == StRootCauseNot {
		ev, title := notifications.InvestigationCompleted, "Расследование завершено: "
		if to == StRootCauseNot {
			ev, title = notifications.RootCauseNotConfirmed, "Первопричина не подтверждена: "
		}
		recips, _ := s.notify.ProjectManagers(ctx, inv.ProjectID)
		recips = append(recips, inv.CreatedBy)
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: ev, Title: title + inv.Title, Body: inv.Key,
			Path: "/investigations/" + inv.ID.String(), DedupKey: fmt.Sprintf("inv-%s:%s", to, inv.ID)})
	}
	_, err := s.audit.Log(ctx, "investigation.status_changed", &inv.ProjectID, "investigation", inv.ID, map[string]any{"from": cur, "to": to, "reason": reason})
	return err
}

// ---- external connections ----

type Connection struct {
	ID               uuid.UUID       `db:"id" json:"id"`
	ProjectID        uuid.UUID       `db:"project_id" json:"project_id"`
	System           string          `db:"external_system_code" json:"system"`
	Name             string          `db:"name" json:"name"`
	BaseURL          string          `db:"base_url" json:"base_url"`
	AuthKind         string          `db:"auth_kind" json:"auth_kind"`
	HasSecret        bool            `db:"has_secret" json:"has_secret"`
	Scopes           []string        `db:"scopes" json:"scopes"`
	Status           string          `db:"status" json:"status"`
	Settings         json.RawMessage `db:"settings" json:"settings"`
	RateLimitPerSec  float64         `db:"rate_limit_per_sec" json:"rate_limit_per_sec"`
	LastHealthAt     *time.Time      `db:"last_health_at" json:"last_health_at"`
	LastHealthStatus *string         `db:"last_health_status" json:"last_health_status"`
	CreatedAt        time.Time       `db:"created_at" json:"created_at"`
}

const connSelect = `SELECT id, project_id, external_system_code, name, base_url, auth_kind, secret_id IS NOT NULL AS has_secret, scopes, status, settings,
	rate_limit_per_sec::float8 AS rate_limit_per_sec, last_health_at, last_health_status, created_at FROM external_connections`

func (s *Service) Connections(ctx context.Context, projectID uuid.UUID) ([]Connection, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewInvestigation, projectID); err != nil {
		return nil, err
	}
	return database.CollectRows[Connection](s.db.Q(ctx).Query(ctx, connSelect+` WHERE project_id=$1 ORDER BY name`, projectID))
}

type ConnectionInput struct {
	ProjectID       uuid.UUID      `json:"project_id"`
	System          string         `json:"system"`
	Name            string         `json:"name"`
	BaseURL         string         `json:"base_url"`
	AuthKind        string         `json:"auth_kind"`
	Token           string         `json:"token"`
	Scopes          []string       `json:"scopes"`
	Settings        map[string]any `json:"settings"`
	RateLimitPerSec float64        `json:"rate_limit_per_sec"`
	Status          string         `json:"status"`
}

func (s *Service) CreateConnection(ctx context.Context, in ConnectionInput) (*Connection, error) {
	if err := s.perms.RequireProject(ctx, permissions.ManageIntegrations, in.ProjectID); err != nil {
		return nil, err
	}
	in.System = strings.ToUpper(in.System)
	if !slices.Contains([]string{"AMOCRM", "HOLLIHOP", "HH", "MOCK"}, in.System) {
		return nil, apperr.Validation("system must be AMOCRM, HOLLIHOP, HH or MOCK")
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.System
	}
	base, err := normalizeBaseURL(in.System, in.BaseURL)
	if err != nil {
		return nil, err
	}
	in.BaseURL = base
	if in.AuthKind == "" {
		in.AuthKind = "NONE"
		if in.Token != "" {
			in.AuthKind = "API_TOKEN"
		}
	}
	if in.RateLimitPerSec <= 0 {
		in.RateLimitPerSec = 5
	}
	if in.Settings == nil {
		in.Settings = map[string]any{}
	}
	settings, _ := json.Marshal(in.Settings)
	if in.Scopes == nil {
		in.Scopes = []string{}
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var secretID *uuid.UUID
		if in.Token != "" {
			sid, err := s.secrets.Put(ctx, "EXTERNAL_CONNECTION", in.System+" token", []byte(in.Token))
			if err != nil {
				return err
			}
			secretID = &sid
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO external_connections (project_id, external_system_code, name, base_url, auth_kind, secret_id, scopes,
			settings, rate_limit_per_sec, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
			in.ProjectID, in.System, in.Name, strings.TrimRight(in.BaseURL, "/"), in.AuthKind, secretID, in.Scopes, settings, in.RateLimitPerSec, actor.From(ctx).UserID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "integration.connection_created", &in.ProjectID, "external_connection", id, map[string]any{"system": in.System, "name": in.Name})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.connection(ctx, id)
}

func (s *Service) connection(ctx context.Context, id uuid.UUID) (*Connection, error) {
	c, err := database.CollectOne[Connection](s.db.Q(ctx).Query(ctx, connSelect+` WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &c, nil
}

// UpdateConnection changes settings, status or rotates the token (empty token keeps the old one).
func (s *Service) UpdateConnection(ctx context.Context, id uuid.UUID, in ConnectionInput) (*Connection, error) {
	c, err := s.connection(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ManageIntegrations, c.ProjectID); err != nil {
		return nil, err
	}
	if in.Status != "" && !slices.Contains([]string{"ACTIVE", "NEEDS_REAUTH", "DISABLED", "ERROR"}, in.Status) {
		return nil, apperr.Validation("unknown status")
	}
	if in.BaseURL != "" {
		if in.BaseURL, err = normalizeBaseURL(c.System, in.BaseURL); err != nil {
			return nil, err
		}
	}
	var settings []byte
	if in.Settings != nil {
		settings, _ = json.Marshal(in.Settings)
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if in.Token != "" {
			var sid *uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT secret_id FROM external_connections WHERE id=$1`, id).Scan(&sid); err != nil {
				return err
			}
			if sid != nil {
				if err := s.secrets.Replace(ctx, *sid, []byte(in.Token)); err != nil {
					return err
				}
			} else {
				nid, err := s.secrets.Put(ctx, "EXTERNAL_CONNECTION", c.System+" token", []byte(in.Token))
				if err != nil {
					return err
				}
				if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE external_connections SET secret_id=$2, auth_kind='API_TOKEN' WHERE id=$1`, id, nid); err != nil {
					return err
				}
			}
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE external_connections SET name=coalesce(nullif($2,''),name), base_url=coalesce(nullif($3,''),base_url),
			status=coalesce(nullif($4,''),status), settings=coalesce($5,settings), rate_limit_per_sec=CASE WHEN $6 > 0 THEN $6 ELSE rate_limit_per_sec END WHERE id=$1`,
			id, in.Name, strings.TrimRight(in.BaseURL, "/"), in.Status, settings, in.RateLimitPerSec); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "integration.connection_updated", &c.ProjectID, "external_connection", id, map[string]any{"token_rotated": in.Token != "", "status": in.Status})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.connection(ctx, id)
}

// connectorFor builds a connector for a connection (decrypting its token).
func (s *Service) connectorFor(ctx context.Context, c *Connection) (connectors.ExternalSystemConnector, error) {
	token := ""
	var sid *uuid.UUID
	if c.ID != uuid.Nil {
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT secret_id FROM external_connections WHERE id=$1`, c.ID).Scan(&sid); err != nil {
			return nil, err
		}
	}
	if sid != nil {
		b, err := s.secrets.Get(ctx, *sid)
		if err != nil {
			return nil, err
		}
		token = string(b)
	}
	var settings map[string]any
	_ = json.Unmarshal(c.Settings, &settings)
	connID := c.ID
	return s.ConnectorFactory(connectors.Config{System: c.System, BaseURL: c.BaseURL, Token: token, Settings: settings, RatePerSec: c.RateLimitPerSec,
		QuotaCounter: func(ctx context.Context) {
			if connID == uuid.Nil {
				return
			}
			_, _ = s.db.Pool.Exec(context.WithoutCancel(ctx), `INSERT INTO api_quota_usage (connection_id, window_start, requests) VALUES ($1, date_trunc('minute', now()), 1)
				ON CONFLICT (connection_id, window_start) DO UPDATE SET requests=api_quota_usage.requests+1`, connID)
		}})
}

// HealthCheck tests a connection and records the result.
func (s *Service) HealthCheck(ctx context.Context, id uuid.UUID) (string, error) {
	c, err := s.connection(ctx, id)
	if err != nil {
		return "", err
	}
	if err := s.perms.RequireProject(ctx, permissions.ManageIntegrations, c.ProjectID); err != nil {
		return "", err
	}
	conn, err := s.connectorFor(ctx, c)
	status := "OK"
	if err == nil {
		hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = conn.HealthCheck(hctx)
		cancel()
	}
	newStatus := "ACTIVE"
	if err != nil {
		status = "ERROR: " + err.Error()
		newStatus = "ERROR"
		if err == connectors.ErrUnauthorized {
			newStatus = "NEEDS_REAUTH"
		}
	}
	_, _ = s.db.Q(ctx).Exec(ctx, `UPDATE external_connections SET last_health_at=now(), last_health_status=$2, status=CASE WHEN status='DISABLED' THEN status ELSE $3 END WHERE id=$1`,
		id, status, newStatus)
	return status, nil
}

// canUseConnection: if explicit per-user permissions exist for a connection, only listed users (and OWNER) may use it.
func (s *Service) canUseConnection(ctx context.Context, connID uuid.UUID) (bool, error) {
	a := actor.From(ctx)
	if a.IsOwner() || a.Kind == actor.KindSystem {
		return true, nil
	}
	var restricted, allowed bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM external_connection_permissions WHERE connection_id=$1),
		EXISTS(SELECT 1 FROM external_connection_permissions WHERE connection_id=$1 AND user_id=$2)`, connID, a.UserID).Scan(&restricted, &allowed)
	return !restricted || allowed, err
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// normalizeBaseURL checks a connection base URL. For amoCRM any link inside the account
// (e.g. a pipeline page) is reduced to the account address https://<subdomain>.amocrm.ru.
func normalizeBaseURL(system, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if redact.Text(raw) != raw {
		return "", apperr.Validation("похоже, в поле Base URL вставлен токен. Токен вставляется в поле «Токен»")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", apperr.Validation("base_url must be an https:// address")
	}
	if u.User != nil {
		return "", apperr.Validation("credentials must not be embedded in base_url")
	}
	if strings.EqualFold(system, "AMOCRM") {
		host := strings.ToLower(u.Hostname())
		if !strings.HasSuffix(host, ".amocrm.ru") && !strings.HasSuffix(host, ".amocrm.com") && !strings.HasSuffix(host, ".kommo.com") {
			return "", apperr.Validation("для amoCRM укажите адрес аккаунта вида https://<поддомен>.amocrm.ru")
		}
		return "https://" + u.Host, nil
	}
	if strings.EqualFold(system, "HOLLIHOP") {
		// API calls are built as <base>/Api/V2/<Method>: keep only the school address.
		return "https://" + u.Host, nil
	}
	return strings.TrimRight(raw, "/"), nil
}
