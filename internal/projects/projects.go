// Package projects manages manually connected projects, members, project permissions, settings,
// execution policies and the repository registry (spec §2, §7, §15).
package projects

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/sshutil"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/secrets"
)

var (
	ExecutionPolicies = []string{"SELF_SERVICE", "AI_PREPARE", "AI_EXECUTE", "BLOCKED"}
	TaskTypes         = []string{"BUG", "FEATURE", "IMPROVEMENT", "TECHNICAL_DEBT", "REFACTOR", "DEVOPS", "INVESTIGATION", "DOCUMENTATION", "MAINTENANCE"}
	keyRe             = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
)

type Project struct {
	ID          uuid.UUID  `db:"id" json:"id"`
	Key         string     `db:"key" json:"key"`
	Name        string     `db:"name" json:"name"`
	Description string     `db:"description" json:"description"`
	TechStack   []string   `db:"tech_stack" json:"tech_stack"`
	Environment string     `db:"environment" json:"environment"`
	Status      string     `db:"status" json:"status"`
	CreatedBy   uuid.UUID  `db:"created_by" json:"created_by"`
	CreatedAt   time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at" json:"updated_at"`
	ArchivedAt  *time.Time `db:"archived_at" json:"archived_at"`
}

const projectCols = `id, key, name, description, tech_stack, environment, status, created_by, created_at, updated_at, archived_at`

type Settings struct {
	ProjectID              uuid.UUID       `db:"project_id" json:"project_id"`
	DefaultExecutionPolicy string          `db:"default_execution_policy" json:"default_execution_policy"`
	SpecRequiredTaskTypes  []string        `db:"spec_required_task_types" json:"spec_required_task_types"`
	AIEnabled              bool            `db:"ai_enabled" json:"ai_enabled"`
	Settings               json.RawMessage `db:"settings" json:"settings"`
	Version                int             `db:"version" json:"version"`
	UpdatedAt              time.Time       `db:"updated_at" json:"updated_at"`
}

type Member struct {
	UserID      uuid.UUID `db:"user_id" json:"user_id"`
	DisplayName string    `db:"display_name" json:"display_name"`
	UserRole    string    `db:"user_role" json:"user_role"`
	ProjectRole string    `db:"project_role" json:"project_role"`
	AddedAt     time.Time `db:"added_at" json:"added_at"`
	Permissions []string  `db:"permissions" json:"permissions"`
}

type Service struct {
	db      *database.DB
	perms   *permissions.Service
	audit   *audit.Service
	secrets *secrets.Store
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, s *secrets.Store) *Service {
	return &Service{db: db, perms: p, audit: a, secrets: s}
}

type CreateInput struct {
	Key               string   `json:"key"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	TechStack         []string `json:"tech_stack"`
	Environment       string   `json:"environment"`
	ConfirmDenylisted bool     `json:"confirm_denylisted"`
}

// denylisted checks the name against the excluded-projects list (spec §2.2).
func (s *Service) denylisted(ctx context.Context, values ...string) (string, error) {
	var raw []byte
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT value FROM system_settings WHERE key='project_denylist'`).Scan(&raw); err != nil && !database.IsNoRows(err) {
		return "", err
	}
	var list []string
	_ = json.Unmarshal(raw, &list)
	var hosts []string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT value FROM system_settings WHERE key='host_denylist'`).Scan(&raw); err == nil {
		_ = json.Unmarshal(raw, &hosts)
	}
	list = append(list, hosts...)
	for _, v := range values {
		lv := strings.ToLower(v)
		for _, d := range list {
			if d != "" && strings.Contains(lv, strings.ToLower(d)) {
				return d, nil
			}
		}
	}
	return "", nil
}

func (s *Service) Create(ctx context.Context, in CreateInput) (*Project, error) {
	if err := s.perms.Require(ctx, permissions.ManageProjects, nil); err != nil {
		return nil, err
	}
	a := actor.From(ctx)
	in.Key = strings.ToUpper(strings.TrimSpace(in.Key))
	in.Name = strings.TrimSpace(in.Name)
	if !keyRe.MatchString(in.Key) {
		return nil, apperr.Validation("key must be 2-10 chars: A-Z first, then A-Z0-9")
	}
	if in.Name == "" {
		return nil, apperr.Validation("name is required")
	}
	if in.Environment == "" {
		in.Environment = "PRODUCTION"
	}
	if in.TechStack == nil {
		in.TechStack = []string{}
	}
	if d, err := s.denylisted(ctx, in.Name, in.Key, in.Description); err != nil {
		return nil, err
	} else if d != "" {
		if !a.IsOwner() || !in.ConfirmDenylisted {
			return nil, apperr.Rule("project_denylisted", "project matches the excluded-projects list ("+d+"); only OWNER can connect it with explicit confirmation").With("match", d)
		}
	}
	var p Project
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var err error
		p, err = database.CollectOne[Project](s.db.Q(ctx).Query(ctx, `INSERT INTO projects (key, name, description, tech_stack, environment, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+projectCols, in.Key, in.Name, in.Description, in.TechStack, in.Environment, a.UserID))
		if err != nil {
			return database.MapError(err)
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO project_settings (project_id, updated_by) VALUES ($1,$2)`, p.ID, a.UserID); err != nil {
			return err
		}
		if !a.IsOwner() {
			if err := s.addMemberTx(ctx, p.ID, a.UserID, "ADMIN", nil); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "project.created", &p.ID, "project", p.ID, map[string]any{"key": p.Key, "name": p.Name, "denylist_confirmed": in.ConfirmDenylisted})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Service) List(ctx context.Context, status string) ([]Project, error) {
	ids, err := s.perms.AccessibleProjects(ctx)
	if err != nil {
		return nil, err
	}
	return database.CollectRows[Project](s.db.Q(ctx).Query(ctx, `SELECT `+projectCols+` FROM projects
		WHERE ($1::uuid[] IS NULL OR id = ANY($1)) AND ($2='' OR status=$2) ORDER BY name`, nullIDs(ids), status))
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Project, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, id); err != nil {
		return nil, err
	}
	p, err := database.CollectOne[Project](s.db.Q(ctx).Query(ctx, `SELECT `+projectCols+` FROM projects WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &p, nil
}

// ByKey resolves a project key (used by Telegram).
func (s *Service) ByKey(ctx context.Context, key string) (*Project, error) {
	var id uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM projects WHERE key=$1`, strings.ToUpper(key)).Scan(&id); err != nil {
		return nil, apperr.NotFound("project")
	}
	return s.Get(ctx, id)
}

type UpdateInput struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	TechStack   *[]string `json:"tech_stack"`
	Environment *string   `json:"environment"`
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in UpdateInput) (*Project, error) {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return nil, err
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var ts []string
		if in.TechStack != nil {
			ts = *in.TechStack
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE projects SET name=coalesce($2,name), description=coalesce($3,description),
			tech_stack=coalesce($4,tech_stack), environment=coalesce($5,environment) WHERE id=$1 AND status='ACTIVE'`,
			id, in.Name, in.Description, ts, in.Environment); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "project.updated", &id, "project", id, map[string]any{"name": in.Name, "environment": in.Environment})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) SetArchived(ctx context.Context, id uuid.UUID, archived bool) error {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		status, action := "ACTIVE", "project.unarchived"
		if archived {
			status, action = "ARCHIVED", "project.archived"
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE projects SET status=$2, archived_at=CASE WHEN $2='ARCHIVED' THEN now() ELSE NULL END WHERE id=$1`, id, status); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, action, &id, "project", id, nil)
		return err
	})
}

func (s *Service) GetSettings(ctx context.Context, id uuid.UUID) (*Settings, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, id); err != nil {
		return nil, err
	}
	return s.SettingsInternal(ctx, id)
}

// SettingsInternal loads settings without permission checks (used by other services after their own checks).
func (s *Service) SettingsInternal(ctx context.Context, id uuid.UUID) (*Settings, error) {
	st, err := database.CollectOne[Settings](s.db.Q(ctx).Query(ctx, `SELECT project_id, default_execution_policy, spec_required_task_types,
		ai_enabled, settings, version, updated_at FROM project_settings WHERE project_id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &st, nil
}

type SettingsInput struct {
	SpecRequiredTaskTypes *[]string        `json:"spec_required_task_types"`
	AIEnabled             *bool            `json:"ai_enabled"`
	Settings              *json.RawMessage `json:"settings"`
	Version               int              `json:"version"`
}

func (s *Service) UpdateSettings(ctx context.Context, id uuid.UUID, in SettingsInput) (*Settings, error) {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return nil, err
	}
	if in.SpecRequiredTaskTypes != nil {
		for _, t := range *in.SpecRequiredTaskTypes {
			if !slices.Contains(TaskTypes, t) {
				return nil, apperr.Validation("unknown task type " + t)
			}
		}
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var types []string
		if in.SpecRequiredTaskTypes != nil {
			types = *in.SpecRequiredTaskTypes
		}
		var settingsJSON []byte
		if in.Settings != nil {
			settingsJSON = *in.Settings
		}
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE project_settings SET spec_required_task_types=coalesce($2, spec_required_task_types),
			ai_enabled=coalesce($3, ai_enabled), settings=coalesce($4, settings), version=version+1, updated_by=$5, updated_at=now()
			WHERE project_id=$1 AND ($6=0 OR version=$6)`, id, types, in.AIEnabled, settingsJSON, actor.From(ctx).UserID, in.Version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("version_conflict", "settings were changed by someone else")
		}
		_, err = s.audit.Log(ctx, "project.settings_updated", &id, "project", id, map[string]any{"spec_required_task_types": in.SpecRequiredTaskTypes, "ai_enabled": in.AIEnabled})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.SettingsInternal(ctx, id)
}

type Policy struct {
	ActionType string    `db:"action_type" json:"action_type"`
	Policy     string    `db:"policy" json:"policy"`
	UpdatedAt  time.Time `db:"updated_at" json:"updated_at"`
}

func (s *Service) Policies(ctx context.Context, id uuid.UUID) (string, []Policy, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, id); err != nil {
		return "", nil, err
	}
	st, err := s.SettingsInternal(ctx, id)
	if err != nil {
		return "", nil, err
	}
	list, err := database.CollectRows[Policy](s.db.Q(ctx).Query(ctx, `SELECT action_type, policy, updated_at FROM project_execution_policies WHERE project_id=$1 ORDER BY action_type`, id))
	return st.DefaultExecutionPolicy, list, err
}

// EffectivePolicy returns the execution policy for an action type (default SELF_SERVICE, spec §15).
func (s *Service) EffectivePolicy(ctx context.Context, projectID uuid.UUID, actionType string) (string, error) {
	var p string
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT coalesce(
		(SELECT policy FROM project_execution_policies WHERE project_id=$1 AND action_type=$2),
		(SELECT default_execution_policy FROM project_settings WHERE project_id=$1), 'SELF_SERVICE')`, projectID, actionType).Scan(&p)
	return p, err
}

// SetPolicy changes the execution policy; OWNER only (spec §6.2).
func (s *Service) SetPolicy(ctx context.Context, id uuid.UUID, actionType, policy string) error {
	if err := s.perms.RequireOwner(ctx, "project.set_execution_policy"); err != nil {
		return err
	}
	if !slices.Contains(ExecutionPolicies, policy) {
		return apperr.Validation("policy must be one of SELF_SERVICE, AI_PREPARE, AI_EXECUTE, BLOCKED")
	}
	actionType = strings.TrimSpace(actionType)
	if actionType == "" {
		return apperr.Validation("action_type is required")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		var err error
		if actionType == "default" {
			_, err = q.Exec(ctx, `UPDATE project_settings SET default_execution_policy=$2, updated_at=now() WHERE project_id=$1`, id, policy)
		} else {
			_, err = q.Exec(ctx, `INSERT INTO project_execution_policies (project_id, action_type, policy, updated_by) VALUES ($1,$2,$3,$4)
				ON CONFLICT (project_id, action_type) DO UPDATE SET policy=EXCLUDED.policy, updated_by=EXCLUDED.updated_by, updated_at=now()`,
				id, actionType, policy, actor.From(ctx).UserID)
		}
		if err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "project.execution_policy_set", &id, "project", id, map[string]any{"action_type": actionType, "policy": policy})
		return err
	})
}

// Members ----------------------------------------------------------------------

func (s *Service) Members(ctx context.Context, id uuid.UUID) ([]Member, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Member](s.db.Q(ctx).Query(ctx, `SELECT m.user_id, u.display_name, u.role AS user_role, m.project_role, m.added_at,
		coalesce((SELECT array_agg(permission_code ORDER BY permission_code) FROM project_permissions p WHERE p.project_id=m.project_id AND p.user_id=m.user_id), '{}') AS permissions
		FROM project_members m JOIN users u ON u.id=m.user_id
		WHERE m.project_id=$1 AND m.removed_at IS NULL ORDER BY u.display_name`, id))
}

type MemberInput struct {
	UserID      uuid.UUID `json:"user_id"`
	ProjectRole string    `json:"project_role"`
	Permissions []string  `json:"permissions"`
}

func (s *Service) AddMember(ctx context.Context, id uuid.UUID, in MemberInput) error {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return err
	}
	if ok, err := s.perms.Assignable(ctx, in.ProjectRole); err != nil {
		return err
	} else if !ok {
		return apperr.Validation("unknown project_role")
	}
	if err := s.checkGrantable(ctx, id, in.Permissions); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var status string
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status FROM users WHERE id=$1`, in.UserID).Scan(&status); err != nil {
			return apperr.NotFound("user")
		}
		if status != "ACTIVE" {
			return apperr.Rule("user_inactive", "user is deactivated")
		}
		if err := s.addMemberTx(ctx, id, in.UserID, in.ProjectRole, in.Permissions); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "project.member_added", &id, "user", in.UserID, map[string]any{"project_role": in.ProjectRole, "permissions": in.Permissions})
		return err
	})
}

func (s *Service) addMemberTx(ctx context.Context, projectID, userID uuid.UUID, role string, perms []string) error {
	q := s.db.Q(ctx)
	by := userID
	if a := actor.From(ctx); a != nil && a.Kind == actor.KindUser {
		by = a.UserID
	}
	if _, err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, project_role, added_by) VALUES ($1,$2,$3,$4)
		ON CONFLICT (project_id, user_id) DO UPDATE SET project_role=EXCLUDED.project_role, removed_at=NULL, added_by=EXCLUDED.added_by, added_at=now()`,
		projectID, userID, role, by); err != nil {
		return err
	}
	if perms == nil {
		var err error
		perms, err = s.perms.RoleTemplate(ctx, role)
		if err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM project_permissions WHERE project_id=$1 AND user_id=$2`, projectID, userID); err != nil {
		return err
	}
	for _, p := range perms {
		if p == permissions.ApproveCustomerSpec {
			continue
		}
		if _, err := q.Exec(ctx, `INSERT INTO project_permissions (project_id, user_id, permission_code, granted_by) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			projectID, userID, p, by); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) checkGrantable(ctx context.Context, projectID uuid.UUID, perms []string) error {
	a := actor.From(ctx)
	for _, p := range perms {
		if !permissions.Valid(p) {
			return apperr.Validation("unknown permission " + p)
		}
		if p == permissions.ApproveCustomerSpec {
			return apperr.Rule("customer_approval_right", "customer approval right is assigned to customer contacts")
		}
		if a.IsOwner() {
			continue
		}
		ok, err := s.perms.Has(ctx, p, &projectID)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Forbidden("cannot grant a permission you do not hold: " + p)
		}
	}
	return nil
}

func (s *Service) SetMemberPermissions(ctx context.Context, id, userID uuid.UUID, perms []string) error {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return err
	}
	if err := s.checkGrantable(ctx, id, perms); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var role string
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_role FROM project_members WHERE project_id=$1 AND user_id=$2 AND removed_at IS NULL`, id, userID).Scan(&role); err != nil {
			return apperr.NotFound("member")
		}
		if err := s.addMemberTx(ctx, id, userID, role, perms); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "project.member_permissions_set", &id, "user", userID, map[string]any{"permissions": perms})
		return err
	})
}

func (s *Service) RemoveMember(ctx context.Context, id, userID uuid.UUID) error {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, id); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE project_members SET removed_at=now() WHERE project_id=$1 AND user_id=$2 AND removed_at IS NULL`, id, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("member")
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM project_permissions WHERE project_id=$1 AND user_id=$2`, id, userID); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "project.member_removed", &id, "user", userID, nil)
		return err
	})
}

// IsMember reports whether the user is an active member (OWNER counts as member everywhere).
func (s *Service) IsMember(ctx context.Context, projectID, userID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=$2 AND u.status='ACTIVE' AND (u.role='OWNER' OR EXISTS(
		SELECT 1 FROM project_members m WHERE m.project_id=$1 AND m.user_id=$2 AND m.removed_at IS NULL)))`, projectID, userID).Scan(&ok)
	return ok, err
}

// Repositories -------------------------------------------------------------------

type Repository struct {
	ID             uuid.UUID  `db:"id" json:"id"`
	ProjectID      uuid.UUID  `db:"project_id" json:"project_id"`
	Provider       string     `db:"provider" json:"provider"`
	URL            string     `db:"url" json:"url"`
	DefaultBranch  string     `db:"default_branch" json:"default_branch"`
	HasCredential  bool       `db:"has_credential" json:"has_credential"`
	Status         string     `db:"status" json:"status"`
	LastError      *string    `db:"last_error" json:"last_error"`
	LastFetchedAt  *time.Time `db:"last_fetched_at" json:"last_fetched_at"`
	LastScannedSHA *string    `db:"last_scanned_sha" json:"last_scanned_sha"`
	SSHPublicKey   *string    `db:"ssh_public_key" json:"ssh_public_key"`
	SSHHostKey     *string    `db:"ssh_host_key" json:"ssh_host_key"`
	CreatedAt      time.Time  `db:"created_at" json:"created_at"`
}

const repoCols = `id, project_id, provider, url, default_branch, (credential_id IS NOT NULL) AS has_credential, status, last_error, last_fetched_at, last_scanned_sha, ssh_public_key, ssh_host_key, created_at`

type RepositoryInput struct {
	ProjectID         uuid.UUID `json:"project_id"`
	Provider          string    `json:"provider"`
	URL               string    `json:"url"`
	DefaultBranch     string    `json:"default_branch"`
	Credential        string    `json:"credential"`
	ConfirmDenylisted bool      `json:"confirm_denylisted"`
	// CredentialFrom reuses the stored token of another connected repository on the same host.
	CredentialFrom *uuid.UUID `json:"credential_from"`
}

func (s *Service) AddRepository(ctx context.Context, in RepositoryInput) (*Repository, error) {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, in.ProjectID); err != nil {
		return nil, err
	}
	a := actor.From(ctx)
	in.URL = strings.TrimSpace(in.URL)
	if in.URL == "" {
		return nil, apperr.Validation("url is required")
	}
	if in.Provider == "" {
		in.Provider = "GENERIC_GIT"
	}
	if in.DefaultBranch == "" {
		in.DefaultBranch = "main"
	}
	in.Provider = strings.ToUpper(in.Provider)
	if in.Provider == "LOCAL" {
		return nil, apperr.Validation("provider LOCAL is not available through the API")
	}
	if in.Provider == "SSH" {
		if _, err := sshutil.Parse(in.URL); err != nil {
			return nil, apperr.Validation(err.Error())
		}
		if in.Credential != "" {
			return nil, apperr.Validation("для SSH пароль или ключ не вводятся: система создаст свой ключ только для чтения")
		}
		in.DefaultBranch = "-"
	} else if err := validateRepoURL(in.URL); err != nil {
		return nil, err
	}
	if in.CredentialFrom != nil {
		if in.Provider == "SSH" || in.Credential != "" {
			return nil, apperr.Validation("выберите что-то одно: новый токен или сохранённый")
		}
		src, err := s.Repository(ctx, *in.CredentialFrom, permissions.ManageProjects)
		if err != nil {
			return nil, err
		}
		// The token must never be sent to a host it was not entered for.
		if src.Provider == "SSH" || !src.HasCredential || !sameHost(src.URL, in.URL) {
			return nil, apperr.Validation("токен этого репозитория нельзя использовать: он сохранён для другого сайта или отсутствует")
		}
		if in.Credential, err = s.RepositoryCredential(ctx, src.ID); err != nil {
			return nil, err
		}
	}
	if d, err := s.denylisted(ctx, in.URL); err != nil {
		return nil, err
	} else if d != "" && (!a.IsOwner() || !in.ConfirmDenylisted) {
		return nil, apperr.Rule("repository_denylisted", "repository matches the excluded list ("+d+"); only OWNER can connect it with explicit confirmation")
	}
	var r Repository
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var credID *uuid.UUID
		var pubKey *string
		if in.Provider == "SSH" {
			priv, pub, err := sshutil.GenerateKey("pam-readonly")
			if err != nil {
				return err
			}
			id, err := s.secrets.Put(ctx, "REPOSITORY", "repository ssh key", priv)
			if err != nil {
				return err
			}
			credID, pubKey = &id, &pub
		} else if in.Credential != "" {
			id, err := s.secrets.Put(ctx, "REPOSITORY", "repository credential", []byte(in.Credential))
			if err != nil {
				return err
			}
			credID = &id
		}
		var err error
		r, err = database.CollectOne[Repository](s.db.Q(ctx).Query(ctx, `INSERT INTO repositories (project_id, provider, url, default_branch, credential_id, ssh_public_key, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING `+repoCols, in.ProjectID, in.Provider, in.URL, in.DefaultBranch, credID, pubKey, a.UserID))
		if err != nil {
			return database.MapError(err)
		}
		_, err = s.audit.Log(ctx, "repository.connected", &in.ProjectID, "repository", r.ID, map[string]any{"url": in.URL, "provider": in.Provider, "credential_set": credID != nil, "credential_from": in.CredentialFrom})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Service) Repositories(ctx context.Context, projectID uuid.UUID) ([]Repository, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewRepository, projectID); err != nil {
		return nil, err
	}
	return database.CollectRows[Repository](s.db.Q(ctx).Query(ctx, `SELECT `+repoCols+` FROM repositories WHERE project_id=$1 ORDER BY created_at`, projectID))
}

// TokenSources lists the repositories whose stored token can be reused for a new one. The token itself is never returned.
func (s *Service) TokenSources(ctx context.Context) ([]Repository, error) {
	if !actor.From(ctx).IsOwner() {
		return nil, apperr.Forbidden("only OWNER can reuse stored tokens")
	}
	return database.CollectRows[Repository](s.db.Q(ctx).Query(ctx, `SELECT `+repoCols+` FROM repositories
		WHERE credential_id IS NOT NULL AND provider<>'SSH' ORDER BY url, created_at`))
}

func sameHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host != "" && ua.Scheme == ub.Scheme && strings.EqualFold(ua.Host, ub.Host)
}

// Repository returns a repository after checking access.
func (s *Service) Repository(ctx context.Context, id uuid.UUID, perm string) (*Repository, error) {
	r, err := database.CollectOne[Repository](s.db.Q(ctx).Query(ctx, `SELECT `+repoCols+` FROM repositories WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	if err := s.perms.RequireProject(ctx, perm, r.ProjectID); err != nil {
		return nil, err
	}
	return &r, nil
}

// RepositoryCredential decrypts the credential (internal use by the scanner only).
func (s *Service) RepositoryCredential(ctx context.Context, repoID uuid.UUID) (string, error) {
	var credID *uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT credential_id FROM repositories WHERE id=$1`, repoID).Scan(&credID); err != nil {
		return "", database.MapError(err)
	}
	if credID == nil {
		return "", nil
	}
	b, err := s.secrets.Get(ctx, *credID)
	return string(b), err
}

func nullIDs(ids []uuid.UUID) any {
	if ids == nil {
		return nil
	}
	return ids
}

// validateRepoURL accepts only https://host/path repository URLs without credentials or tokens.
func validateRepoURL(raw string) error {
	if redact.Text(raw) != raw {
		return apperr.Validation("похоже, в поле URL вставлен токен или пароль. Вставьте адрес репозитория (https://github.com/user/repo), а токен — в поле «Токен»")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return apperr.Validation("URL должен быть адресом репозитория вида https://github.com/user/repo")
	}
	if u.User != nil {
		return apperr.Validation("do not embed credentials in the URL; use the credential field")
	}
	return nil
}

type RepositoryUpdate struct {
	URL           *string `json:"url"`
	DefaultBranch *string `json:"default_branch"`
	Credential    *string `json:"credential"`     // new token; "" removes the stored token
	ResetHostKey  bool    `json:"reset_host_key"` // SSH: forget the pinned server key (after a server reinstall)
}

// UpdateRepository changes the URL, branch or token of a connected repository.
func (s *Service) UpdateRepository(ctx context.Context, id uuid.UUID, in RepositoryUpdate) (*Repository, error) {
	cur, err := s.Repository(ctx, id, permissions.ManageProjects)
	if err != nil {
		return nil, err
	}
	var r Repository
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		details := map[string]any{}
		newURL := cur.URL
		resetHost := in.ResetHostKey
		if in.URL != nil && strings.TrimSpace(*in.URL) != cur.URL {
			newURL = strings.TrimSpace(*in.URL)
			if cur.Provider == "SSH" {
				nt, err := sshutil.Parse(newURL)
				if err != nil {
					return apperr.Validation(err.Error())
				}
				if ot, err := sshutil.Parse(cur.URL); err != nil || ot.Addr() != nt.Addr() {
					resetHost = true // another server: its key must be trusted again
				}
			} else if err := validateRepoURL(newURL); err != nil {
				return err
			}
			if d, err := s.denylisted(ctx, newURL); err != nil {
				return err
			} else if d != "" {
				return apperr.Rule("repository_denylisted", "repository matches the excluded list ("+d+")")
			}
			details["url_from"], details["url_to"] = redact.Text(cur.URL), newURL
		}
		branch := cur.DefaultBranch
		if in.DefaultBranch != nil && strings.TrimSpace(*in.DefaultBranch) != "" && strings.TrimSpace(*in.DefaultBranch) != cur.DefaultBranch {
			branch = strings.TrimSpace(*in.DefaultBranch)
			details["branch_from"], details["branch_to"] = cur.DefaultBranch, branch
		}
		var credID *uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT credential_id FROM repositories WHERE id=$1 FOR UPDATE`, id).Scan(&credID); err != nil {
			return database.MapError(err)
		}
		var dropCred *uuid.UUID
		if in.Credential != nil && cur.Provider == "SSH" {
			return apperr.Validation("для SSH ключ создаёт система; пароль или ключ вводить не нужно")
		}
		if resetHost {
			details["host_key_reset"] = true
		}
		if in.Credential != nil {
			switch {
			case *in.Credential == "" && credID != nil:
				dropCred, credID = credID, nil
				details["credential"] = "removed"
			case *in.Credential != "" && credID != nil:
				if err := s.secrets.Replace(ctx, *credID, []byte(*in.Credential)); err != nil {
					return err
				}
				details["credential"] = "replaced"
			case *in.Credential != "":
				nid, err := s.secrets.Put(ctx, "REPOSITORY", "repository credential", []byte(*in.Credential))
				if err != nil {
					return err
				}
				credID = &nid
				details["credential"] = "set"
			}
		}
		if len(details) == 0 {
			r = *cur
			return nil
		}
		var err error
		// A new URL means a different repository: forget the previous scan state.
		r, err = database.CollectOne[Repository](s.db.Q(ctx).Query(ctx, `UPDATE repositories SET url=$2, default_branch=$3, credential_id=$4,
			status='CONNECTED', last_error=NULL,
			last_scanned_sha = CASE WHEN url=$2 THEN last_scanned_sha ELSE NULL END,
			last_fetched_at = CASE WHEN url=$2 THEN last_fetched_at ELSE NULL END,
			ssh_host_key = CASE WHEN $5 THEN NULL ELSE ssh_host_key END
			WHERE id=$1 RETURNING `+repoCols, id, newURL, branch, credID, resetHost))
		if err != nil {
			return database.MapError(err)
		}
		if dropCred != nil {
			if err := s.secrets.Delete(ctx, *dropCred); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "repository.updated", &cur.ProjectID, "repository", id, details)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// DeleteRepository disconnects a repository and removes its scan index and stored token.
// Knowledge entries produced by its scans are kept but marked OUTDATED.
func (s *Service) DeleteRepository(ctx context.Context, id uuid.UUID) error {
	cur, err := s.Repository(ctx, id, permissions.ManageProjects)
	if err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		var running int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM repository_scans WHERE repository_id=$1 AND status IN ('QUEUED','RUNNING')`, id).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return apperr.Conflict("scan_running", "дождитесь окончания сканирования и повторите")
		}
		var credID *uuid.UUID
		if err := q.QueryRow(ctx, `SELECT credential_id FROM repositories WHERE id=$1`, id).Scan(&credID); err != nil {
			return database.MapError(err)
		}
		for _, stmt := range []string{
			`DELETE FROM code_symbols WHERE repository_id=$1`,
			`DELETE FROM scanned_files WHERE repository_id=$1`,
			`DELETE FROM repository_scans WHERE repository_id=$1`,
			`DELETE FROM repositories WHERE id=$1`,
		} {
			if _, err := q.Exec(ctx, stmt, id); err != nil {
				return database.MapError(err)
			}
		}
		if _, err := q.Exec(ctx, `UPDATE project_knowledge SET verification_status='OUTDATED'
			WHERE (source_type='REPO_SCAN' AND source_ref=$1) OR (source_type='REPO_DOC' AND starts_with(source_ref, $1 || ':'))`, id.String()); err != nil {
			return err
		}
		if credID != nil {
			if err := s.secrets.Delete(ctx, *credID); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "repository.deleted", &cur.ProjectID, "repository", id, map[string]any{"url": redact.Text(cur.URL)})
		return err
	})
}
