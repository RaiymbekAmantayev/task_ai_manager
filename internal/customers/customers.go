// Package customers manages customers, their contacts, project links and who is authorized to approve
// specifications on behalf of the customer (spec §13.2 p.3, §13.4).
package customers

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Customer struct {
	ID         uuid.UUID   `db:"id" json:"id"`
	Name       string      `db:"name" json:"name"`
	Kind       string      `db:"kind" json:"kind"`
	Notes      string      `db:"notes" json:"notes"`
	Status     string      `db:"status" json:"status"`
	CreatedAt  time.Time   `db:"created_at" json:"created_at"`
	ProjectIDs []uuid.UUID `db:"project_ids" json:"project_ids"`
}

type Contact struct {
	ID          uuid.UUID   `db:"id" json:"id"`
	CustomerID  uuid.UUID   `db:"customer_id" json:"customer_id"`
	FullName    string      `db:"full_name" json:"full_name"`
	Position    *string     `db:"position" json:"position"`
	Email       *string     `db:"email" json:"email"`
	Phone       *string     `db:"phone" json:"phone"`
	TelegramID  *int64      `db:"telegram_id" json:"telegram_id"`
	UserID      *uuid.UUID  `db:"user_id" json:"user_id"`
	Status      string      `db:"status" json:"status"`
	ApproverFor []uuid.UUID `db:"approver_for" json:"approver_for"`
}

type Service struct {
	db    *database.DB
	perms *permissions.Service
	audit *audit.Service
}

func New(db *database.DB, p *permissions.Service, a *audit.Service) *Service {
	return &Service{db: db, perms: p, audit: a}
}

const customerSelect = `SELECT c.id, c.name, c.kind, c.notes, c.status, c.created_at,
	coalesce((SELECT array_agg(pc.project_id) FROM project_customers pc WHERE pc.customer_id=c.id), '{}') AS project_ids FROM customers c`

// List returns customers linked to projects visible to the actor (OWNER sees all).
func (s *Service) List(ctx context.Context, projectID *uuid.UUID) ([]Customer, error) {
	if projectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewProject, *projectID); err != nil {
			return nil, err
		}
		return database.CollectRows[Customer](s.db.Q(ctx).Query(ctx, customerSelect+` WHERE EXISTS(SELECT 1 FROM project_customers pc WHERE pc.customer_id=c.id AND pc.project_id=$1) ORDER BY c.name`, *projectID))
	}
	ids, err := s.perms.AccessibleProjects(ctx)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		return database.CollectRows[Customer](s.db.Q(ctx).Query(ctx, customerSelect+` ORDER BY c.name`))
	}
	return database.CollectRows[Customer](s.db.Q(ctx).Query(ctx, customerSelect+` WHERE EXISTS(SELECT 1 FROM project_customers pc WHERE pc.customer_id=c.id AND pc.project_id = ANY($1)) ORDER BY c.name`, ids))
}

func (s *Service) canAccess(ctx context.Context, customerID uuid.UUID) error {
	if actor.From(ctx).IsOwner() {
		return nil
	}
	ids, err := s.perms.AccessibleProjects(ctx)
	if err != nil {
		return err
	}
	var ok bool
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project_customers WHERE customer_id=$1 AND project_id = ANY($2))
		OR EXISTS(SELECT 1 FROM customers WHERE id=$1 AND created_by=$3 AND NOT EXISTS(SELECT 1 FROM project_customers WHERE customer_id=$1))`,
		customerID, ids, actor.From(ctx).UserID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return apperr.NotFound("customer")
	}
	return nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Customer, error) {
	if err := s.canAccess(ctx, id); err != nil {
		return nil, err
	}
	c, err := database.CollectOne[Customer](s.db.Q(ctx).Query(ctx, customerSelect+` WHERE c.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &c, nil
}

type Input struct {
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Notes     string     `json:"notes"`
	ProjectID *uuid.UUID `json:"project_id"`
}

func (s *Service) Create(ctx context.Context, in Input) (*Customer, error) {
	if in.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ManageProjects, *in.ProjectID); err != nil {
			return nil, err
		}
	} else if err := s.perms.Require(ctx, permissions.ManageProjects, nil); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, apperr.Validation("name is required")
	}
	if in.Kind == "" {
		in.Kind = "COMPANY"
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO customers (name, kind, notes, created_by) VALUES ($1,$2,$3,$4) RETURNING id`,
			in.Name, in.Kind, in.Notes, actor.From(ctx).UserID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if in.ProjectID != nil {
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO project_customers (project_id, customer_id) VALUES ($1,$2)`, *in.ProjectID, id); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "customer.created", in.ProjectID, "customer", id, map[string]any{"name": in.Name})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in Input) (*Customer, error) {
	if err := s.canAccess(ctx, id); err != nil {
		return nil, err
	}
	if err := s.perms.Require(ctx, permissions.ManageProjects, nil); err != nil && !actor.From(ctx).IsOwner() {
		// project-level managers may edit customers of their projects
		if err := s.requireManageAnyLinkedProject(ctx, id); err != nil {
			return nil, err
		}
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customers SET name=coalesce(nullif($2,''),name), kind=coalesce(nullif($3,''),kind), notes=$4 WHERE id=$1`,
			id, strings.TrimSpace(in.Name), in.Kind, in.Notes); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "customer.updated", nil, "customer", id, map[string]any{"name": in.Name})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) requireManageAnyLinkedProject(ctx context.Context, customerID uuid.UUID) error {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT project_id FROM project_customers WHERE customer_id=$1`, customerID)
	if err != nil {
		return err
	}
	var pids []uuid.UUID
	for rows.Next() {
		var p uuid.UUID
		_ = rows.Scan(&p)
		pids = append(pids, p)
	}
	rows.Close()
	for _, p := range pids {
		if ok, _ := s.perms.Has(ctx, permissions.ManageProjects, &p); ok {
			return nil
		}
	}
	return apperr.Forbidden("missing permission can_manage_projects")
}

func (s *Service) LinkProject(ctx context.Context, customerID, projectID uuid.UUID) error {
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, projectID); err != nil {
		return err
	}
	if err := s.canAccess(ctx, customerID); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO project_customers (project_id, customer_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, projectID, customerID); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "customer.linked_project", &projectID, "customer", customerID, nil)
		return err
	})
}

const contactSelect = `SELECT cc.id, cc.customer_id, cc.full_name, cc.position, cc.email, cc.phone, cc.telegram_id, cc.user_id, cc.status,
	coalesce((SELECT array_agg(r.project_id) FROM customer_contact_approval_rights r WHERE r.contact_id=cc.id AND r.revoked_at IS NULL), '{}') AS approver_for
	FROM customer_contacts cc`

func (s *Service) Contacts(ctx context.Context, customerID uuid.UUID) ([]Contact, error) {
	if err := s.canAccess(ctx, customerID); err != nil {
		return nil, err
	}
	return database.CollectRows[Contact](s.db.Q(ctx).Query(ctx, contactSelect+` WHERE cc.customer_id=$1 ORDER BY cc.full_name`, customerID))
}

// Contact loads a contact without permission checks (internal use).
func (s *Service) Contact(ctx context.Context, id uuid.UUID) (*Contact, error) {
	c, err := database.CollectOne[Contact](s.db.Q(ctx).Query(ctx, contactSelect+` WHERE cc.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &c, nil
}

type ContactInput struct {
	FullName   string     `json:"full_name"`
	Position   *string    `json:"position"`
	Email      *string    `json:"email"`
	Phone      *string    `json:"phone"`
	TelegramID *int64     `json:"telegram_id"`
	UserID     *uuid.UUID `json:"user_id"`
	Status     string     `json:"status"`
}

func (s *Service) AddContact(ctx context.Context, customerID uuid.UUID, in ContactInput) (*Contact, error) {
	if err := s.canAccess(ctx, customerID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.FullName) == "" {
		return nil, apperr.Validation("full_name is required")
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO customer_contacts (customer_id, full_name, position, email, phone, telegram_id, user_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, customerID, strings.TrimSpace(in.FullName), in.Position, in.Email, in.Phone, in.TelegramID, in.UserID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "customer.contact_added", nil, "customer_contact", id, map[string]any{"customer_id": customerID, "full_name": in.FullName})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Contact(ctx, id)
}

func (s *Service) UpdateContact(ctx context.Context, customerID, contactID uuid.UUID, in ContactInput) (*Contact, error) {
	if err := s.canAccess(ctx, customerID); err != nil {
		return nil, err
	}
	if in.Status != "" && in.Status != "ACTIVE" && in.Status != "INACTIVE" {
		return nil, apperr.Validation("status must be ACTIVE or INACTIVE")
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_contacts SET full_name=coalesce(nullif($3,''),full_name), position=$4, email=$5, phone=$6,
			telegram_id=$7, user_id=$8, status=coalesce(nullif($9,''),status) WHERE id=$2 AND customer_id=$1`,
			customerID, contactID, strings.TrimSpace(in.FullName), in.Position, in.Email, in.Phone, in.TelegramID, in.UserID, in.Status)
		if err != nil {
			return database.MapError(err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("contact")
		}
		_, err = s.audit.Log(ctx, "customer.contact_updated", nil, "customer_contact", contactID, map[string]any{"telegram_id": in.TelegramID, "user_id": in.UserID, "status": in.Status})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Contact(ctx, contactID)
}

// SetApprovalRight designates (or revokes) a customer contact as authorized approver for a project.
// OWNER only: this decides who represents the customer (spec §13.2 p.3).
func (s *Service) SetApprovalRight(ctx context.Context, customerID, contactID, projectID uuid.UUID, grant bool) error {
	if err := s.perms.RequireOwner(ctx, "customer.approval_right"); err != nil {
		return err
	}
	c, err := s.Contact(ctx, contactID)
	if err != nil {
		return err
	}
	if c.CustomerID != customerID {
		return apperr.NotFound("contact")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var linked bool
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project_customers WHERE project_id=$1 AND customer_id=$2)`, projectID, customerID).Scan(&linked); err != nil {
			return err
		}
		if !linked {
			return apperr.Rule("customer_not_linked", "customer is not linked to the project")
		}
		var err error
		if grant {
			_, err = s.db.Q(ctx).Exec(ctx, `INSERT INTO customer_contact_approval_rights (contact_id, project_id, granted_by) VALUES ($1,$2,$3)
				ON CONFLICT (contact_id, project_id) DO UPDATE SET revoked_at=NULL, granted_by=EXCLUDED.granted_by, granted_at=now()`, contactID, projectID, actor.From(ctx).UserID)
		} else {
			_, err = s.db.Q(ctx).Exec(ctx, `UPDATE customer_contact_approval_rights SET revoked_at=now() WHERE contact_id=$1 AND project_id=$2`, contactID, projectID)
		}
		if err != nil {
			return err
		}
		action := "customer.approval_right_granted"
		if !grant {
			action = "customer.approval_right_revoked"
		}
		_, err = s.audit.Log(ctx, action, &projectID, "customer_contact", contactID, nil)
		return err
	})
}

// IsAuthorizedApprover reports whether the contact may approve specifications of the project.
func (s *Service) IsAuthorizedApprover(ctx context.Context, contactID, projectID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM customer_contact_approval_rights r JOIN customer_contacts c ON c.id=r.contact_id
		JOIN project_customers pc ON pc.customer_id=c.customer_id AND pc.project_id=r.project_id
		WHERE r.contact_id=$1 AND r.project_id=$2 AND r.revoked_at IS NULL AND c.status='ACTIVE')`, contactID, projectID).Scan(&ok)
	return ok, err
}

// Approvers lists authorized approver contacts for a project.
func (s *Service) Approvers(ctx context.Context, projectID uuid.UUID) ([]Contact, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, projectID); err != nil {
		return nil, err
	}
	return database.CollectRows[Contact](s.db.Q(ctx).Query(ctx, contactSelect+`
		WHERE cc.status='ACTIVE' AND EXISTS(SELECT 1 FROM customer_contact_approval_rights r WHERE r.contact_id=cc.id AND r.project_id=$1 AND r.revoked_at IS NULL)
		ORDER BY cc.full_name`, projectID))
}
