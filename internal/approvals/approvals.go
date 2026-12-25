// Package approvals is the technical Approval Manager (spec §16): immutable payload + hash, risk classification,
// limited lifetime, single use, independent approver for HIGH/CRITICAL, revalidation at consume time.
// It is unrelated to customer approval of specifications (package customerapproval).
package approvals

import (
	"context"
	"encoding/hex"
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
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

var RiskLevels = []string{"LOW", "MEDIUM", "HIGH", "CRITICAL"}

type Approval struct {
	ID                          uuid.UUID       `db:"id" json:"id"`
	ProjectID                   *uuid.UUID      `db:"project_id" json:"project_id"`
	ChangeID                    *uuid.UUID      `db:"change_id" json:"change_id"`
	ActionType                  string          `db:"action_type" json:"action_type"`
	RiskLevel                   string          `db:"risk_level" json:"risk_level"`
	Payload                     json.RawMessage `db:"payload" json:"payload"`
	PayloadHash                 []byte          `db:"payload_hash" json:"-"`
	PayloadHashHex              string          `db:"-" json:"payload_hash"`
	Summary                     string          `db:"summary" json:"summary"`
	RequestedBy                 uuid.UUID       `db:"requested_by" json:"requested_by"`
	RequestedByName             string          `db:"requested_by_name" json:"requested_by_name"`
	RequiredApproverPermission  string          `db:"required_approver_permission" json:"required_approver_permission"`
	RequiresIndependentApprover bool            `db:"requires_independent_approver" json:"requires_independent_approver"`
	Status                      string          `db:"status" json:"status"`
	DecidedBy                   *uuid.UUID      `db:"decided_by" json:"decided_by"`
	DecidedAt                   *time.Time      `db:"decided_at" json:"decided_at"`
	DecisionComment             *string         `db:"decision_comment" json:"decision_comment"`
	ExpiresAt                   time.Time       `db:"expires_at" json:"expires_at"`
	ConsumedAt                  *time.Time      `db:"consumed_at" json:"consumed_at"`
	ConsumedExecutionID         *uuid.UUID      `db:"consumed_execution_id" json:"consumed_execution_id"`
	CreatedAt                   time.Time       `db:"created_at" json:"created_at"`
}

const sel = `SELECT a.id, a.project_id, a.change_id, a.action_type, a.risk_level, a.payload, a.payload_hash, a.summary, a.requested_by,
	u.display_name AS requested_by_name, a.required_approver_permission, a.requires_independent_approver, a.status, a.decided_by, a.decided_at,
	a.decision_comment, a.expires_at, a.consumed_at, a.consumed_execution_id, a.created_at FROM approvals a JOIN users u ON u.id=a.requested_by`

type Service struct {
	db     *database.DB
	perms  *permissions.Service
	audit  *audit.Service
	notify *notifications.Service
	Now    func() time.Time
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, n *notifications.Service) *Service {
	return &Service{db: db, perms: p, audit: a, notify: n, Now: time.Now}
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (*Approval, error) {
	a, err := database.CollectOne[Approval](s.db.Q(ctx).Query(ctx, sel+` WHERE a.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	a.PayloadHashHex = crypto.Hex(a.PayloadHash)
	return &a, nil
}

// ClassifyRisk applies deterministic rules (ARCHITECTURE §16) — callers may only raise the level, never lower it.
func ClassifyRisk(actionType string, requested string, production bool) string {
	base := "LOW"
	at := strings.ToLower(actionType)
	switch {
	case strings.Contains(at, "destructive") || strings.Contains(at, "drop") || strings.Contains(at, "delete_data"):
		base = "CRITICAL"
	case strings.HasPrefix(at, "change.database") || strings.HasPrefix(at, "devops.") || strings.Contains(at, "restart") || strings.Contains(at, "migration"):
		base = "HIGH"
	case strings.HasPrefix(at, "change.configuration") || strings.HasPrefix(at, "change.api"):
		base = "MEDIUM"
	}
	if production && base == "MEDIUM" {
		base = "HIGH"
	}
	if idx(requested) > idx(base) {
		return requested
	}
	return base
}

func idx(level string) int { return slices.Index(RiskLevels, level) }

type RequestInput struct {
	ProjectID  *uuid.UUID
	ChangeID   *uuid.UUID
	ActionType string
	RiskLevel  string
	Payload    any
	Summary    string
	Production bool
	TTL        time.Duration
}

// Request creates a pending approval for an immutable payload. Must be called in the caller's transaction when it
// accompanies another change.
func (s *Service) Request(ctx context.Context, in RequestInput) (*Approval, error) {
	a := actor.From(ctx)
	if a == nil || a.Kind != actor.KindUser {
		return nil, apperr.Forbidden("approvals can only be requested by a user")
	}
	hash, canonical, err := crypto.CanonicalHash(in.Payload)
	if err != nil {
		return nil, apperr.Validation("payload is not serializable")
	}
	risk := ClassifyRisk(in.ActionType, in.RiskLevel, in.Production)
	independent := risk == "HIGH" || risk == "CRITICAL"
	ttl := in.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
		if risk == "CRITICAL" {
			ttl = 4 * time.Hour
		}
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO approvals (project_id, change_id, action_type, risk_level, payload, payload_hash, summary, requested_by,
			requires_independent_approver, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
			in.ProjectID, in.ChangeID, in.ActionType, risk, canonical, hash, in.Summary, a.UserID, independent, s.Now().Add(ttl)).Scan(&id); err != nil {
			return database.MapError(err)
		}
		var recips []uuid.UUID
		if in.ProjectID != nil {
			recips, _ = s.notify.ProjectManagers(ctx, *in.ProjectID)
		} else if o, err := s.notify.Owner(ctx); err == nil {
			recips = []uuid.UUID{o}
		}
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.ApprovalRequired, Title: fmt.Sprintf("Требуется approval (%s): %s", risk, in.ActionType),
			Body: in.Summary, Path: "/approvals/" + id.String(), DedupKey: "approval:" + id.String()})
		_, err := s.audit.Log(ctx, "approval.requested", in.ProjectID, "approval", id, map[string]any{"action": in.ActionType, "risk": risk, "hash": crypto.Hex(hash)})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.load(ctx, id)
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Approval, error) {
	a, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	act := actor.From(ctx)
	if act.UserID == a.RequestedBy {
		return a, nil
	}
	if err := s.perms.Require(ctx, a.RequiredApproverPermission, a.ProjectID); err != nil {
		return nil, err
	}
	return a, nil
}

type ListFilter struct {
	Status    string
	ProjectID *uuid.UUID
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Approval, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewProject, *f.ProjectID); err != nil {
			return nil, err
		}
		args = append(args, *f.ProjectID)
		where = append(where, fmt.Sprintf("a.project_id=$%d", len(args)))
	} else {
		ids, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		if ids != nil {
			args = append(args, ids, actor.From(ctx).UserID)
			where = append(where, fmt.Sprintf("(a.project_id = ANY($%d) OR a.requested_by=$%d)", len(args)-1, len(args)))
		}
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("a.status=$%d", len(args)))
	}
	q := sel
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	q += fmt.Sprintf(" ORDER BY a.created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	list, err := database.CollectRows[Approval](s.db.Q(ctx).Query(ctx, q, args...))
	for i := range list {
		list[i].PayloadHashHex = crypto.Hex(list[i].PayloadHash)
	}
	return list, err
}

// Decide approves or rejects. The approver must send the payload hash they reviewed.
func (s *Service) Decide(ctx context.Context, id uuid.UUID, approve bool, payloadHash, comment string) (*Approval, error) {
	a, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	act := actor.From(ctx)
	if err := s.perms.Require(ctx, a.RequiredApproverPermission, a.ProjectID); err != nil {
		return nil, err
	}
	if a.Status != "PENDING" {
		return nil, apperr.Rule("approval_not_pending", "approval is "+a.Status)
	}
	if s.Now().After(a.ExpiresAt) {
		_ = s.expire(ctx, a)
		return nil, apperr.Rule("approval_expired", "approval has expired")
	}
	if approve {
		if a.RequiresIndependentApprover && act.UserID == a.RequestedBy {
			return nil, apperr.Rule("independent_approver_required", "a HIGH/CRITICAL action must be approved by someone other than the requester")
		}
		h, err := hex.DecodeString(strings.TrimSpace(payloadHash))
		if err != nil || !crypto.EqualHash(h, a.PayloadHash) {
			return nil, apperr.Rule("payload_hash_mismatch", "the payload you reviewed does not match the approval")
		}
	}
	status := "REJECTED"
	if approve {
		status = "APPROVED"
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE approvals SET status=$2, decided_by=$3, decided_at=now(), decision_comment=$4 WHERE id=$1 AND status='PENDING'`,
			id, status, act.UserID, nullStr(comment))
		if err != nil {
			return database.MapError(err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("conflict", "approval was decided concurrently")
		}
		if a.ChangeID != nil {
			cs := "REJECTED"
			if approve {
				cs = "APPROVED"
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE changes SET status=$2 WHERE id=$1 AND status='WAITING_APPROVAL'`, *a.ChangeID, cs); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "approval."+strings.ToLower(status), a.ProjectID, "approval", id, map[string]any{"comment": comment, "risk": a.RiskLevel})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.load(ctx, id)
}

func (s *Service) expire(ctx context.Context, a *Approval) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE approvals SET status='EXPIRED' WHERE id=$1 AND status IN ('PENDING','APPROVED')`, a.ID)
	return err
}

// Consume atomically marks an APPROVED approval as used for one execution, re-validating the payload hash,
// expiry and the executor's permission (spec §16 steps 8–10). It must run in the executing transaction.
func (s *Service) Consume(ctx context.Context, id uuid.UUID, payload any, executionID uuid.UUID, executorPermission string) error {
	hash, _, err := crypto.CanonicalHash(payload)
	if err != nil {
		return err
	}
	a, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if err := s.perms.Require(ctx, executorPermission, a.ProjectID); err != nil {
		return err
	}
	if !crypto.EqualHash(hash, a.PayloadHash) {
		// the payload changed after approval: the approval is void
		_, _ = s.db.Q(ctx).Exec(ctx, `UPDATE approvals SET status='INVALIDATED' WHERE id=$1 AND status IN ('PENDING','APPROVED')`, id)
		return apperr.Rule("payload_hash_mismatch", "payload changed after approval; the approval was invalidated")
	}
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE approvals SET status='CONSUMED', consumed_at=now(), consumed_execution_id=$2 WHERE id=$1 AND status='APPROVED' AND expires_at > now()`,
		id, executionID)
	if err != nil {
		return database.MapError(err)
	}
	if tag.RowsAffected() == 0 {
		if a.Status == "CONSUMED" {
			return apperr.Rule("approval_consumed", "approval was already used")
		}
		if s.Now().After(a.ExpiresAt) {
			return apperr.Rule("approval_expired", "approval has expired")
		}
		return apperr.Rule("approval_not_approved", "approval is "+a.Status)
	}
	_, err = s.audit.Log(ctx, "approval.consumed", a.ProjectID, "approval", id, map[string]any{"execution_id": executionID})
	return err
}

// InvalidateForChange voids open approvals of a change whose payload was modified.
func (s *Service) InvalidateForChange(ctx context.Context, changeID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE approvals SET status='INVALIDATED' WHERE change_id=$1 AND status IN ('PENDING','APPROVED')`, changeID)
	return err
}

// ExpireDue is a periodic job.
func (s *Service) ExpireDue(ctx context.Context) error {
	_, err := s.db.Pool.Exec(ctx, `UPDATE approvals SET status='EXPIRED' WHERE status IN ('PENDING','APPROVED') AND expires_at < now()`)
	return err
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
