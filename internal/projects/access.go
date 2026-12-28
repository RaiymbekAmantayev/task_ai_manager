package projects

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Membership struct {
	UserID      uuid.UUID `db:"user_id" json:"user_id"`
	ProjectID   uuid.UUID `db:"project_id" json:"project_id"`
	ProjectName string    `db:"project_name" json:"project_name"`
}

// Memberships lists who is in which active project.
func (s *Service) Memberships(ctx context.Context) ([]Membership, error) {
	if err := s.perms.RequireOwner(ctx, "user.memberships"); err != nil {
		return nil, err
	}
	return database.CollectRows[Membership](s.db.Q(ctx).Query(ctx, `SELECT m.user_id, m.project_id, p.name AS project_name
		FROM project_members m JOIN projects p ON p.id=m.project_id
		WHERE m.removed_at IS NULL AND p.status='ACTIVE' ORDER BY p.name`))
}

type AccessInput struct {
	Role       string       `json:"role"`
	ProjectIDs *[]uuid.UUID `json:"project_ids"` // every active project of the person; required, so a missing list never removes access
}

// SetUserAccess sets the role of a person and the active projects they are in.
// A new role replaces the rights of the person, global and in every project, with the rights of that role.
// With the same role only the projects change, and rights set by hand in the remaining ones stay.
func (s *Service) SetUserAccess(ctx context.Context, userID uuid.UUID, in AccessInput) error {
	if err := s.perms.RequireOwner(ctx, "user.access"); err != nil {
		return err
	}
	if in.ProjectIDs == nil {
		return apperr.Validation("project_ids is required")
	}
	want := *in.ProjectIDs
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		var oldRole string
		if err := q.QueryRow(ctx, `SELECT role FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&oldRole); err != nil {
			return database.MapError(err)
		}
		if oldRole == actor.RoleOwner {
			return apperr.Rule("owner_immutable", "the OWNER role cannot be changed")
		}
		newRole := in.Role != oldRole
		if newRole { // a person may keep a role that was removed from the list
			if ok, err := s.perms.Assignable(ctx, in.Role); err != nil {
				return err
			} else if !ok {
				return apperr.Validation("invalid role (OWNER cannot be assigned)")
			}
		}

		rows, err := q.Query(ctx, `SELECT m.project_id, p.status FROM project_members m JOIN projects p ON p.id=m.project_id
			WHERE m.user_id=$1 AND m.removed_at IS NULL`, userID)
		if err != nil {
			return err
		}
		var stay, removed []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			var status string
			if err := rows.Scan(&id, &status); err != nil {
				rows.Close()
				return err
			}
			// Archived projects are not offered in the form, so their absence means nothing.
			if status != "ACTIVE" || slices.Contains(want, id) {
				stay = append(stay, id)
			} else {
				removed = append(removed, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		if newRole {
			if _, err := q.Exec(ctx, `UPDATE users SET role=$2 WHERE id=$1`, userID, in.Role); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `DELETE FROM user_permissions WHERE user_id=$1`, userID); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `INSERT INTO user_permissions (user_id, permission_code, granted_by)
				SELECT $1, permission_code, $3 FROM role_permission_templates WHERE role=$2 AND permission_code<>$4`,
				userID, in.Role, actor.UserIDPtr(ctx), permissions.ApproveCustomerSpec); err != nil {
				return err
			}
			for _, id := range stay {
				if err := s.addMemberTx(ctx, id, userID, in.Role, nil); err != nil {
					return err
				}
			}
		}
		added := []uuid.UUID{}
		for _, id := range want {
			if slices.Contains(stay, id) || slices.Contains(added, id) {
				continue
			}
			var status string
			if err := q.QueryRow(ctx, `SELECT status FROM projects WHERE id=$1`, id).Scan(&status); err != nil {
				return database.MapError(err)
			}
			if status != "ACTIVE" {
				return apperr.Rule("project_archived", "project is archived")
			}
			if err := s.addMemberTx(ctx, id, userID, in.Role, nil); err != nil {
				return err
			}
			added = append(added, id)
		}
		if len(removed) > 0 {
			if _, err := q.Exec(ctx, `UPDATE project_members SET removed_at=now() WHERE user_id=$1 AND project_id=ANY($2)`, userID, removed); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `DELETE FROM project_permissions WHERE user_id=$1 AND project_id=ANY($2)`, userID, removed); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "user.access_set", nil, "user", userID, map[string]any{
			"old_role": oldRole, "role": in.Role, "projects_added": added, "projects_removed": removed})
		return err
	})
}
