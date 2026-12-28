package permissions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Role struct {
	Code        string     `db:"code" json:"code"`
	Name        string     `db:"name" json:"name"`
	Base        string     `db:"base" json:"base"`
	Builtin     bool       `db:"builtin" json:"builtin"`
	ArchivedAt  *time.Time `db:"archived_at" json:"archived_at"`
	Permissions []string   `db:"permissions" json:"permissions"`
	Users       int        `db:"users" json:"users"`
}

const roleSelect = `SELECT r.code, r.name, r.base, r.builtin, r.archived_at,
	ARRAY(SELECT permission_code FROM role_permission_templates t WHERE t.role=r.code ORDER BY 1) AS permissions,
	(SELECT count(*) FROM users u WHERE u.role=r.code AND u.status='ACTIVE')::int AS users FROM roles r`

type RoleInput struct {
	Name        string   `json:"name"`
	Base        string   `json:"base"`
	Permissions []string `json:"permissions"` // nil = the rights of the base role
}

// Roles lists every role, removed ones included: people may still have them.
func (s *Service) Roles(ctx context.Context) ([]Role, error) {
	if a := actor.From(ctx); a == nil {
		return nil, apperr.Unauthenticated("not authenticated")
	}
	return database.CollectRows[Role](s.db.Q(ctx).Query(ctx, roleSelect+` ORDER BY r.sort, r.name`))
}

func (s *Service) role(ctx context.Context, code string) (*Role, error) {
	r, err := database.CollectOne[Role](s.db.Q(ctx).Query(ctx, roleSelect+` WHERE r.code=$1`, code))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &r, nil
}

// Assignable reports whether the role can be given to a person or a project member (any current role but OWNER).
func (s *Service) Assignable(ctx context.Context, code string) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE code=$1 AND code<>'OWNER' AND archived_at IS NULL)`, code).Scan(&ok)
	return ok, err
}

func (s *Service) checkRole(ctx context.Context, name string, perms []string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if n := utf8.RuneCountInString(name); n == 0 || n > 60 {
		return "", apperr.Validation("название роли: от 1 до 60 символов")
	}
	// Broader rights are given to a person, never to a whole role.
	limit, err := s.RoleTemplate(ctx, actor.RoleDeveloper)
	if err != nil {
		return "", err
	}
	for _, p := range perms {
		if !slices.Contains(limit, p) {
			return "", apperr.Validation("это право нельзя включить в роль: " + p)
		}
	}
	return name, nil
}

func roleError(err error) error {
	if e := database.MapError(err); e != nil && strings.Contains(err.Error(), "ux_roles_name") {
		return apperr.Conflict("role_exists", "роль с таким названием уже есть")
	} else {
		return e
	}
}

func (s *Service) setTemplate(ctx context.Context, code string, perms []string) error {
	if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM role_permission_templates WHERE role=$1`, code); err != nil {
		return err
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO role_permission_templates (role, permission_code)
		SELECT $1, p FROM unnest($2::text[]) AS p ON CONFLICT DO NOTHING`, code, perms)
	return err
}

// CreateRole adds a role based on a built-in one.
func (s *Service) CreateRole(ctx context.Context, in RoleInput) (*Role, error) {
	if err := s.RequireOwner(ctx, "role.create"); err != nil {
		return nil, err
	}
	if !slices.Contains(actor.CustomRoleBases, in.Base) {
		return nil, apperr.Validation("выберите, на какой роли основана новая")
	}
	if in.Permissions == nil {
		var err error
		if in.Permissions, err = s.RoleTemplate(ctx, in.Base); err != nil {
			return nil, err
		}
	}
	name, err := s.checkRole(ctx, in.Name, in.Permissions)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	code := actor.CustomRoleCode(in.Base, hex.EncodeToString(b))
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO roles (code, name, base, created_by) VALUES ($1,$2,$3,$4)`, code, name, in.Base, actor.UserIDPtr(ctx)); err != nil {
			return roleError(err)
		}
		if err := s.setTemplate(ctx, code, in.Permissions); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "role.created", nil, "role", code, map[string]any{"name": name, "base": in.Base, "permissions": in.Permissions})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.role(ctx, code)
}

type RoleUpdate struct {
	Name        *string  `json:"name"`
	Permissions []string `json:"permissions"` // nil = unchanged
	Archived    *bool    `json:"archived"`
}

// UpdateRole changes a role added in the dashboard. New rights apply to people who get the role later.
func (s *Service) UpdateRole(ctx context.Context, code string, in RoleUpdate) (*Role, error) {
	if err := s.RequireOwner(ctx, "role.update"); err != nil {
		return nil, err
	}
	cur, err := s.role(ctx, code)
	if err != nil {
		return nil, err
	}
	if cur.Builtin {
		return nil, apperr.Rule("role_builtin", "встроенную роль изменить нельзя")
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	if name, err = s.checkRole(ctx, name, in.Permissions); err != nil {
		return nil, err
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE roles SET name=$2, archived_at = CASE WHEN $3::boolean IS NULL THEN archived_at
			WHEN $3 THEN coalesce(archived_at, now()) ELSE NULL END WHERE code=$1`, code, name, in.Archived); err != nil {
			return roleError(err)
		}
		if in.Permissions != nil {
			if err := s.setTemplate(ctx, code, in.Permissions); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "role.updated", nil, "role", code, map[string]any{"name": name, "permissions": in.Permissions, "archived": in.Archived})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.role(ctx, code)
}
