// Package users manages users, roles, deactivation and invitation-only onboarding (spec §6).
package users

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type User struct {
	ID               uuid.UUID  `db:"id" json:"id"`
	TelegramID       *int64     `db:"telegram_id" json:"telegram_id"`
	TelegramUsername *string    `db:"telegram_username" json:"telegram_username"`
	DisplayName      string     `db:"display_name" json:"display_name"`
	Email            *string    `db:"email" json:"email"`
	Role             string     `db:"role" json:"role"`
	Status           string     `db:"status" json:"status"`
	Timezone         string     `db:"timezone" json:"timezone"`
	DeactivatedAt    *time.Time `db:"deactivated_at" json:"deactivated_at"`
	CreatedAt        time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt        time.Time  `db:"updated_at" json:"updated_at"`
}

const userCols = `id, telegram_id, telegram_username, display_name, email, role, status, timezone, deactivated_at, created_at, updated_at`

var roles = []string{actor.RoleOwner, actor.RoleAdmin, actor.RoleDeveloper, actor.RoleReporter, actor.RoleViewer}

type Service struct {
	db    *database.DB
	perms *permissions.Service
	audit *audit.Service
	// OnDeactivate is invoked inside the deactivation transaction (revoke sessions etc.).
	OnDeactivate func(ctx context.Context, userID uuid.UUID) error
}

func New(db *database.DB, p *permissions.Service, a *audit.Service) *Service {
	return &Service{db: db, perms: p, audit: a}
}

func (s *Service) get(ctx context.Context, where string, arg any) (*User, error) {
	u, err := database.CollectOne[User](s.db.Q(ctx).Query(ctx, `SELECT `+userCols+` FROM users WHERE `+where, arg))
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("user")
		}
		return nil, err
	}
	return &u, nil
}

// ByID loads a user without permission checks (internal use: auth, notifications).
func (s *Service) ByID(ctx context.Context, id uuid.UUID) (*User, error) {
	return s.get(ctx, "id=$1", id)
}

func (s *Service) ByTelegramID(ctx context.Context, tg int64) (*User, error) {
	return s.get(ctx, "telegram_id=$1", tg)
}

func (s *Service) ByTelegramUsername(ctx context.Context, username string) (*User, error) {
	return s.get(ctx, "lower(telegram_username)=lower($1)", strings.TrimPrefix(username, "@"))
}

// Get returns a user visible to the actor (self or can_manage_users).
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*User, error) {
	a := actor.From(ctx)
	if a == nil || a.UserID != id {
		if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
			return nil, err
		}
	}
	return s.ByID(ctx, id)
}

func (s *Service) List(ctx context.Context, role, status string) ([]User, error) {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return nil, err
	}
	return database.CollectRows[User](s.db.Q(ctx).Query(ctx, `SELECT `+userCols+` FROM users
		WHERE ($1='' OR role=$1) AND ($2='' OR status=$2) ORDER BY created_at`, role, status))
}

// Directory returns a minimal list of active users (id, name) for assignment pickers.
func (s *Service) Directory(ctx context.Context, projectID *uuid.UUID) ([]map[string]any, error) {
	if projectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewProject, *projectID); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT u.id, u.display_name, u.role FROM users u
		WHERE u.status='ACTIVE' AND ($1::uuid IS NULL OR u.role='OWNER' OR EXISTS(
		  SELECT 1 FROM project_members m WHERE m.project_id=$1 AND m.user_id=u.id AND m.removed_at IS NULL))
		ORDER BY u.display_name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var name, role string
		_ = rows.Scan(&id, &name, &role)
		out = append(out, map[string]any{"id": id, "display_name": name, "role": role})
	}
	return out, rows.Err()
}

type UpdateInput struct {
	DisplayName *string `json:"display_name"`
	Role        *string `json:"role"`
	Timezone    *string `json:"timezone"`
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in UpdateInput) (*User, error) {
	a := actor.From(ctx)
	self := a != nil && a.UserID == id
	if !self || in.Role != nil {
		if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
			return nil, err
		}
	}
	target, err := s.ByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Role != nil {
		if !slices.Contains(roles, *in.Role) || *in.Role == actor.RoleOwner {
			return nil, apperr.Validation("invalid role (OWNER cannot be assigned)")
		}
		if target.Role == actor.RoleOwner {
			return nil, apperr.Rule("owner_immutable", "the OWNER role cannot be changed")
		}
		if !a.IsOwner() && (target.Role == actor.RoleAdmin || *in.Role == actor.RoleAdmin) {
			return nil, apperr.Forbidden("only OWNER can assign or change ADMIN")
		}
	}
	if in.Timezone != nil {
		if _, err := time.LoadLocation(*in.Timezone); err != nil {
			return nil, apperr.Validation("unknown timezone")
		}
	}
	if in.DisplayName != nil && strings.TrimSpace(*in.DisplayName) == "" {
		return nil, apperr.Validation("display_name must not be empty")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE users SET display_name=coalesce($2, display_name), role=coalesce($3, role),
			timezone=coalesce($4, timezone) WHERE id=$1`, id, in.DisplayName, in.Role, in.Timezone); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "user.updated", nil, "user", id, map[string]any{"display_name": in.DisplayName, "role": in.Role, "timezone": in.Timezone, "old_role": target.Role})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.ByID(ctx, id)
}

// Deactivate revokes access immediately (spec §6.3): status + all sessions in one transaction.
func (s *Service) Deactivate(ctx context.Context, id uuid.UUID) error {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return err
	}
	a := actor.From(ctx)
	target, err := s.ByID(ctx, id)
	if err != nil {
		return err
	}
	if target.Role == actor.RoleOwner {
		return apperr.Rule("owner_immutable", "OWNER cannot be deactivated")
	}
	if target.Role == actor.RoleAdmin && !a.IsOwner() {
		return apperr.Forbidden("only OWNER can deactivate ADMIN")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE users SET status='DEACTIVATED', deactivated_at=now(), deactivated_by=$2 WHERE id=$1`, id, a.UserID); err != nil {
			return err
		}
		if s.OnDeactivate != nil {
			if err := s.OnDeactivate(ctx, id); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "user.deactivated", nil, "user", id, nil)
		return err
	})
}

func (s *Service) Reactivate(ctx context.Context, id uuid.UUID) error {
	if err := s.perms.RequireOwner(ctx, "user.reactivate"); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE users SET status='ACTIVE', deactivated_at=NULL, deactivated_by=NULL WHERE id=$1 AND role<>'OWNER'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("user")
		}
		_, err = s.audit.Log(ctx, "user.reactivated", nil, "user", id, nil)
		return err
	})
}

// SetGlobalPermissions replaces the user's global permissions. Non-owners cannot grant what they lack.
func (s *Service) SetGlobalPermissions(ctx context.Context, userID uuid.UUID, perms []string) error {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return err
	}
	a := actor.From(ctx)
	target, err := s.ByID(ctx, userID)
	if err != nil {
		return err
	}
	if target.Role == actor.RoleOwner {
		return apperr.Rule("owner_immutable", "OWNER has all permissions")
	}
	if !a.IsOwner() && target.Role == actor.RoleAdmin {
		return apperr.Forbidden("only OWNER can change ADMIN permissions")
	}
	for _, p := range perms {
		if !permissions.Valid(p) {
			return apperr.Validation("unknown permission " + p)
		}
		if p == permissions.ApproveCustomerSpec {
			return apperr.Rule("customer_approval_right", "customer approval right is granted via customer contacts, not as a user permission")
		}
		if !a.IsOwner() {
			ok, err := s.perms.Has(ctx, p, nil)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Forbidden("cannot grant a permission you do not hold: " + p)
			}
			if slices.Contains([]string{permissions.ManageServers, permissions.ExecuteDevops, permissions.ExecuteChanges, permissions.ManageAIBudget}, p) {
				return apperr.Forbidden("only OWNER can grant " + p)
			}
		}
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `DELETE FROM user_permissions WHERE user_id=$1`, userID); err != nil {
			return err
		}
		for _, p := range perms {
			if _, err := q.Exec(ctx, `INSERT INTO user_permissions (user_id, permission_code, granted_by) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, userID, p, a.UserID); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "user.permissions_set", nil, "user", userID, map[string]any{"permissions": perms})
		return err
	})
}

// BootstrapOwner creates the single OWNER if none exists (CLI / OWNER_TELEGRAM_ID).
func (s *Service) BootstrapOwner(ctx context.Context, telegramID int64, name string) (*User, bool, error) {
	var existing uuid.UUID
	err := s.db.Pool.QueryRow(ctx, `SELECT id FROM users WHERE role='OWNER' AND status='ACTIVE'`).Scan(&existing)
	if err == nil {
		u, err := s.ByID(ctx, existing)
		return u, false, err
	}
	if !database.IsNoRows(err) {
		return nil, false, err
	}
	ctx = actor.With(ctx, &actor.Actor{Kind: actor.KindSystem, Channel: actor.ChannelCLI})
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO users (telegram_id, display_name, role) VALUES ($1,$2,'OWNER') RETURNING id`,
			telegramID, name).Scan(&id); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "user.owner_bootstrapped", nil, "user", id, map[string]any{"telegram_id": telegramID})
		return err
	})
	if err != nil {
		return nil, false, database.MapError(err)
	}
	u, err := s.ByID(ctx, id)
	return u, true, err
}

// Invitations ----------------------------------------------------------------

type ProjectGrant struct {
	ProjectID   uuid.UUID `json:"project_id"`
	ProjectRole string    `json:"project_role"`
	Permissions []string  `json:"permissions,omitempty"`
}

type InvitationInput struct {
	Role               string         `json:"role"`
	DisplayName        string         `json:"display_name"`
	IntendedTelegramID *int64         `json:"intended_telegram_id"`
	GlobalPermissions  []string       `json:"global_permissions"`
	ProjectGrants      []ProjectGrant `json:"project_grants"`
	TTLHours           int            `json:"ttl_hours"`
}

type Invitation struct {
	ID                 uuid.UUID       `db:"id" json:"id"`
	Role               string          `db:"role" json:"role"`
	DisplayName        *string         `db:"display_name" json:"display_name"`
	IntendedTelegramID *int64          `db:"intended_telegram_id" json:"intended_telegram_id"`
	ProjectGrants      json.RawMessage `db:"project_grants" json:"project_grants"`
	GlobalPermissions  []string        `db:"global_permissions" json:"global_permissions"`
	CreatedBy          uuid.UUID       `db:"created_by" json:"created_by"`
	CreatedAt          time.Time       `db:"created_at" json:"created_at"`
	ExpiresAt          time.Time       `db:"expires_at" json:"expires_at"`
	RedeemedAt         *time.Time      `db:"redeemed_at" json:"redeemed_at"`
	RedeemedBy         *uuid.UUID      `db:"redeemed_by" json:"redeemed_by"`
	RevokedAt          *time.Time      `db:"revoked_at" json:"revoked_at"`
}

const invCols = `id, role, display_name, intended_telegram_id, project_grants, global_permissions, created_by, created_at, expires_at, redeemed_at, redeemed_by, revoked_at`

// CreateInvitation returns the invitation and the one-time token (shown once, stored hashed).
func (s *Service) CreateInvitation(ctx context.Context, in InvitationInput) (*Invitation, string, error) {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return nil, "", err
	}
	a := actor.From(ctx)
	if !slices.Contains([]string{actor.RoleAdmin, actor.RoleDeveloper, actor.RoleReporter, actor.RoleViewer}, in.Role) {
		return nil, "", apperr.Validation("role must be ADMIN, DEVELOPER, REPORTER or VIEWER")
	}
	if in.Role == actor.RoleAdmin && !a.IsOwner() {
		return nil, "", apperr.Forbidden("only OWNER can invite ADMIN")
	}
	if in.TTLHours <= 0 || in.TTLHours > 24*14 {
		in.TTLHours = 72
	}
	if in.GlobalPermissions == nil {
		tpl, err := s.perms.RoleTemplate(ctx, in.Role)
		if err != nil {
			return nil, "", err
		}
		in.GlobalPermissions = tpl
	}
	for _, p := range in.GlobalPermissions {
		if !permissions.Valid(p) || p == permissions.ApproveCustomerSpec {
			return nil, "", apperr.Validation("invalid permission " + p)
		}
	}
	for _, g := range in.ProjectGrants {
		if !slices.Contains([]string{"ADMIN", "DEVELOPER", "REPORTER", "VIEWER"}, g.ProjectRole) {
			return nil, "", apperr.Validation("invalid project_role")
		}
		if err := s.perms.RequireProject(ctx, permissions.ManageProjects, g.ProjectID); err != nil {
			return nil, "", err
		}
	}
	grants, _ := json.Marshal(in.ProjectGrants)
	if in.ProjectGrants == nil {
		grants = []byte("[]")
	}
	token := crypto.RandomToken(24)
	var dn *string
	if strings.TrimSpace(in.DisplayName) != "" {
		v := strings.TrimSpace(in.DisplayName)
		dn = &v
	}
	var inv Invitation
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var err error
		inv, err = database.CollectOne[Invitation](s.db.Q(ctx).Query(ctx, `INSERT INTO user_invitations
			(token_hash, role, display_name, intended_telegram_id, project_grants, global_permissions, created_by, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7, now() + make_interval(hours => $8)) RETURNING `+invCols,
			crypto.HashToken(token), in.Role, dn, in.IntendedTelegramID, grants, in.GlobalPermissions, a.UserID, in.TTLHours))
		if err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "invitation.created", nil, "invitation", inv.ID, map[string]any{"role": in.Role, "intended_telegram_id": in.IntendedTelegramID})
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return &inv, token, nil
}

func (s *Service) ListInvitations(ctx context.Context) ([]Invitation, error) {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return nil, err
	}
	return database.CollectRows[Invitation](s.db.Q(ctx).Query(ctx, `SELECT `+invCols+` FROM user_invitations ORDER BY created_at DESC LIMIT 200`))
}

func (s *Service) RevokeInvitation(ctx context.Context, id uuid.UUID) error {
	if err := s.perms.Require(ctx, permissions.ManageUsers, nil); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE user_invitations SET revoked_at=now() WHERE id=$1 AND redeemed_at IS NULL AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Rule("invitation_not_active", "invitation is not active")
		}
		_, err = s.audit.Log(ctx, "invitation.revoked", nil, "invitation", id, nil)
		return err
	})
}

// Redeem accepts an invitation for the Telegram account that sent /start inv_<token>.
func (s *Service) Redeem(ctx context.Context, token string, telegramID int64, username, displayName string) (*User, error) {
	var userID uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		inv, err := database.CollectOne[Invitation](q.Query(ctx, `SELECT `+invCols+` FROM user_invitations WHERE token_hash=$1 FOR UPDATE`, crypto.HashToken(token)))
		if err != nil {
			if database.IsNoRows(err) {
				return apperr.Rule("invitation_invalid", "invitation is invalid")
			}
			return err
		}
		switch {
		case inv.RevokedAt != nil:
			return apperr.Rule("invitation_revoked", "invitation was revoked")
		case inv.RedeemedAt != nil:
			return apperr.Rule("invitation_used", "invitation was already used")
		case time.Now().After(inv.ExpiresAt):
			return apperr.Rule("invitation_expired", "invitation expired")
		case inv.IntendedTelegramID != nil && *inv.IntendedTelegramID != telegramID:
			return apperr.Rule("invitation_other_account", "invitation is issued for another Telegram account")
		}
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE telegram_id=$1)`, telegramID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return apperr.Rule("already_registered", "this Telegram account is already registered")
		}
		name := displayName
		if inv.DisplayName != nil {
			name = *inv.DisplayName
		}
		if strings.TrimSpace(name) == "" {
			name = "user" + time.Now().Format("150405")
		}
		var uname *string
		if username != "" {
			uname = &username
		}
		if err := q.QueryRow(ctx, `INSERT INTO users (telegram_id, telegram_username, display_name, role) VALUES ($1,$2,$3,$4) RETURNING id`,
			telegramID, uname, name, inv.Role).Scan(&userID); err != nil {
			return err
		}
		for _, p := range inv.GlobalPermissions {
			if _, err := q.Exec(ctx, `INSERT INTO user_permissions (user_id, permission_code, granted_by) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, userID, p, inv.CreatedBy); err != nil {
				return err
			}
		}
		var grants []ProjectGrant
		_ = json.Unmarshal(inv.ProjectGrants, &grants)
		for _, g := range grants {
			if _, err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, project_role, added_by) VALUES ($1,$2,$3,$4)
				ON CONFLICT (project_id, user_id) DO UPDATE SET removed_at=NULL, project_role=EXCLUDED.project_role`, g.ProjectID, userID, g.ProjectRole, inv.CreatedBy); err != nil {
				return err
			}
			perms := g.Permissions
			if len(perms) == 0 {
				perms, err = s.perms.RoleTemplate(ctx, g.ProjectRole)
				if err != nil {
					return err
				}
			}
			for _, p := range perms {
				if p == permissions.ApproveCustomerSpec {
					continue
				}
				if _, err := q.Exec(ctx, `INSERT INTO project_permissions (project_id, user_id, permission_code, granted_by) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
					g.ProjectID, userID, p, inv.CreatedBy); err != nil {
					return err
				}
			}
		}
		if _, err := q.Exec(ctx, `UPDATE user_invitations SET redeemed_at=now(), redeemed_by=$2 WHERE id=$1`, inv.ID, userID); err != nil {
			return err
		}
		actx := actor.With(ctx, &actor.Actor{Kind: actor.KindUser, UserID: userID, Role: inv.Role, Channel: actor.ChannelTelegram, TelegramID: telegramID})
		_, err = s.audit.Log(actx, "invitation.redeemed", nil, "invitation", inv.ID, map[string]any{"telegram_id": telegramID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.ByID(ctx, userID)
}
