// Package permissions implements RBAC + granular permission checks used by every service method
// regardless of channel (HTTP, Telegram, workers) — SECURITY_DESIGN §3.
package permissions

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// Permission codes (spec §6.3).
const (
	ViewProject            = "can_view_project"
	ViewTasks              = "can_view_tasks"
	CreateTasks            = "can_create_tasks"
	EditTasks              = "can_edit_tasks"
	AssignTasks            = "can_assign_tasks"
	DeleteTasks            = "can_delete_tasks"
	UseAI                  = "can_use_ai"
	GenerateSpecs          = "can_generate_specs"
	ViewAIUsage            = "can_view_ai_usage"
	ViewRepository         = "can_view_repository"
	ViewCode               = "can_view_code"
	RequestCodeChanges     = "can_request_code_changes"
	PrepareChanges         = "can_prepare_changes"
	CreateInvestigation    = "can_create_investigation"
	ViewInvestigation      = "can_view_investigation"
	ManageIntegrations     = "can_manage_integrations"
	SubmitCustomerApproval = "can_submit_customer_approval"
	ApproveCustomerSpec    = "can_approve_customer_specification"
	ApproveChanges         = "can_approve_changes"
	ExecuteChanges         = "can_execute_changes"
	ManageUsers            = "can_manage_users"
	ManageProjects         = "can_manage_projects"
	ManageAIBudget         = "can_manage_ai_budget"
	ManageServers          = "can_manage_servers"
	ExecuteDevops          = "can_execute_devops"
)

var All = []string{ViewProject, ViewTasks, CreateTasks, EditTasks, AssignTasks, DeleteTasks, UseAI, GenerateSpecs,
	ViewAIUsage, ViewRepository, ViewCode, RequestCodeChanges, PrepareChanges, CreateInvestigation, ViewInvestigation,
	ManageIntegrations, SubmitCustomerApproval, ApproveCustomerSpec, ApproveChanges, ExecuteChanges, ManageUsers,
	ManageProjects, ManageAIBudget, ManageServers, ExecuteDevops}

// readOnly permissions remain usable on ARCHIVED projects.
var readOnly = []string{ViewProject, ViewTasks, ViewAIUsage, ViewRepository, ViewCode, ViewInvestigation}

// ownerExcluded: OWNER cannot substitute the customer (spec §13.4). Customer approval rights are
// derived from customer_contact_approval_rights, never from the OWNER role.
var ownerExcluded = []string{ApproveCustomerSpec}

// Valid reports whether code is a known permission.
func Valid(code string) bool { return slices.Contains(All, code) }

type Service struct {
	db    *database.DB
	audit *audit.Service
}

func New(db *database.DB, a *audit.Service) *Service { return &Service{db: db, audit: a} }

// Require returns nil if the actor in ctx has perm in the given scope (projectID nil = global).
// Denials are logged to access_audit_logs.
func (s *Service) Require(ctx context.Context, perm string, projectID *uuid.UUID) error {
	ok, err := s.Has(ctx, perm, projectID)
	if err != nil {
		return err
	}
	if !ok {
		s.audit.Denied(ctx, "DENIED", "require:"+perm, perm, projectID, "", "")
		return apperr.Forbidden("missing permission "+perm).With("permission", perm)
	}
	return nil
}

// Has evaluates the permission without logging.
func (s *Service) Has(ctx context.Context, perm string, projectID *uuid.UUID) (bool, error) {
	a := actor.From(ctx)
	if a == nil {
		return false, apperr.Unauthenticated("not authenticated")
	}
	if a.Kind == actor.KindSystem {
		return true, nil
	}
	if a.Kind != actor.KindUser {
		return false, nil
	}
	var status, role string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status, role FROM users WHERE id=$1`, a.UserID).Scan(&status, &role); err != nil {
		if database.IsNoRows(err) {
			return false, apperr.Unauthenticated("user not found")
		}
		return false, err
	}
	if status != "ACTIVE" {
		return false, apperr.Unauthenticated("user is deactivated")
	}
	if projectID != nil {
		var pstatus string
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT status FROM projects WHERE id=$1`, *projectID).Scan(&pstatus)
		if database.IsNoRows(err) {
			return false, apperr.NotFound("project")
		}
		if err != nil {
			return false, err
		}
		if pstatus == "ARCHIVED" && !slices.Contains(readOnly, perm) && perm != ManageProjects {
			return false, nil
		}
	}
	if role == actor.RoleOwner {
		return !slices.Contains(ownerExcluded, perm), nil
	}
	if projectID == nil {
		var ok bool
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_permissions WHERE user_id=$1 AND permission_code=$2)`,
			a.UserID, perm).Scan(&ok)
		return ok, err
	}
	// Project scope: must be an active member AND hold the permission in the project or globally.
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT EXISTS(
		  SELECT 1 FROM project_members m
		  WHERE m.project_id=$1 AND m.user_id=$2 AND m.removed_at IS NULL
		    AND (EXISTS(SELECT 1 FROM project_permissions p WHERE p.project_id=$1 AND p.user_id=$2 AND p.permission_code=$3)
		      OR EXISTS(SELECT 1 FROM user_permissions g WHERE g.user_id=$2 AND g.permission_code=$3)))`,
		*projectID, a.UserID, perm).Scan(&ok)
	return ok, err
}

// RequireProject is Require for a project scope, but answers 404 (not 403) when the actor cannot even
// view the project, so the existence of foreign objects is not disclosed (SECURITY_DESIGN §3.4).
func (s *Service) RequireProject(ctx context.Context, perm string, projectID uuid.UUID) error {
	canView, err := s.Has(ctx, ViewProject, &projectID)
	if err != nil {
		return err
	}
	if !canView {
		s.audit.Denied(ctx, "DENIED", "view-project", perm, &projectID, "project", projectID.String())
		return apperr.NotFound("object")
	}
	if perm == ViewProject {
		return nil
	}
	return s.Require(ctx, perm, &projectID)
}

// AccessibleProjects returns nil (meaning: all) for OWNER/SYSTEM, otherwise the member project ids.
func (s *Service) AccessibleProjects(ctx context.Context) ([]uuid.UUID, error) {
	a := actor.From(ctx)
	if a == nil {
		return nil, apperr.Unauthenticated("not authenticated")
	}
	if a.Kind == actor.KindSystem || a.IsOwner() {
		return nil, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT project_id FROM project_members WHERE user_id=$1 AND removed_at IS NULL`, a.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Effective returns the effective permission set: global and per project.
func (s *Service) Effective(ctx context.Context, userID uuid.UUID) (global []string, projects map[string][]string, err error) {
	var role string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, userID).Scan(&role); err != nil {
		return nil, nil, database.MapError(err)
	}
	projects = map[string][]string{}
	if role == actor.RoleOwner {
		for _, p := range All {
			if !slices.Contains(ownerExcluded, p) {
				global = append(global, p)
			}
		}
		return global, projects, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT permission_code FROM user_permissions WHERE user_id=$1 ORDER BY 1`, userID)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var p string
		_ = rows.Scan(&p)
		global = append(global, p)
	}
	rows.Close()
	rows, err = s.db.Q(ctx).Query(ctx, `SELECT pp.project_id::text, pp.permission_code FROM project_permissions pp
		JOIN project_members m ON m.project_id=pp.project_id AND m.user_id=pp.user_id AND m.removed_at IS NULL
		WHERE pp.user_id=$1 ORDER BY 1,2`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid, p string
		_ = rows.Scan(&pid, &p)
		projects[pid] = append(projects[pid], p)
	}
	if global == nil {
		global = []string{}
	}
	return global, projects, rows.Err()
}

// RoleTemplate returns the template permissions of a role.
func (s *Service) RoleTemplate(ctx context.Context, role string) ([]string, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT permission_code FROM role_permission_templates WHERE role=$1 ORDER BY 1`, role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p string
		_ = rows.Scan(&p)
		out = append(out, p)
	}
	return out, rows.Err()
}

type PermissionInfo struct {
	Code        string `db:"code" json:"code"`
	ScopeKind   string `db:"scope_kind" json:"scope_kind"`
	Description string `db:"description" json:"description"`
}

func (s *Service) Catalog(ctx context.Context) ([]PermissionInfo, map[string][]string, error) {
	list, err := database.CollectRows[PermissionInfo](s.db.Q(ctx).Query(ctx, `SELECT code, scope_kind, description FROM permissions ORDER BY code`))
	if err != nil {
		return nil, nil, err
	}
	templates := map[string][]string{}
	for _, r := range []string{actor.RoleAdmin, actor.RoleDeveloper, actor.RoleReporter, actor.RoleViewer} {
		t, err := s.RoleTemplate(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		templates[r] = t
	}
	return list, templates, nil
}

// RequireOwner allows only the OWNER.
func (s *Service) RequireOwner(ctx context.Context, action string) error {
	a := actor.From(ctx)
	if a == nil {
		return apperr.Unauthenticated("not authenticated")
	}
	if !a.IsOwner() {
		s.audit.Denied(ctx, "DENIED", action, "OWNER", nil, "", "")
		return apperr.Forbidden("only OWNER can perform this action")
	}
	// re-check status
	ok, err := s.Has(ctx, ViewProject, nil)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.Forbidden("only OWNER can perform this action")
	}
	return nil
}
