// Package customerapproval implements the Customer Approval Manager (spec §13). It is deliberately separate
// from technical approvals (package approvals). The OWNER can never approve on behalf of the customer:
// decisions are accepted only from an authorized customer contact identified by a review link (+ Telegram code),
// their Telegram ID, or their own dashboard account.
package customerapproval

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
)

const (
	ChannelLink      = "CUSTOMER_LINK"
	ChannelTelegram  = "TELEGRAM"
	ChannelDashboard = "DASHBOARD_USER"
	ChannelExternal  = "RECORDED_EXTERNAL"

	DecisionApprove        = "APPROVE"
	DecisionRequestChanges = "REQUEST_CHANGES"
	DecisionReject         = "REJECT"

	codeTTL         = 10 * time.Minute
	maxCodeAttempts = 5
	maxCodesPerAppr = 5
)

// Messenger delivers messages to customer contacts over Telegram (implemented by package telegram).
type Messenger interface {
	SendText(ctx context.Context, chatID int64, text string) error
	SendApprovalRequest(ctx context.Context, chatID int64, approvalID uuid.UUID, text string) error
}

type Approval struct {
	ID                uuid.UUID       `db:"id" json:"id"`
	ProjectID         uuid.UUID       `db:"project_id" json:"project_id"`
	SpecID            uuid.UUID       `db:"spec_id" json:"spec_id"`
	SpecVersionID     uuid.UUID       `db:"spec_version_id" json:"spec_version_id"`
	VersionNumber     int             `db:"version_number" json:"version_number"`
	SpecTitle         string          `db:"spec_title" json:"spec_title"`
	CustomerID        uuid.UUID       `db:"customer_id" json:"customer_id"`
	CustomerName      string          `db:"customer_name" json:"customer_name"`
	ContactID         uuid.UUID       `db:"contact_id" json:"contact_id"`
	ContactName       string          `db:"contact_name" json:"contact_name"`
	Channel           string          `db:"channel" json:"channel"`
	DocumentHash      []byte          `db:"document_hash" json:"-"`
	DocumentHashHex   string          `db:"-" json:"document_hash"`
	TokenExpiresAt    *time.Time      `db:"token_expires_at" json:"token_expires_at"`
	VerificationLevel string          `db:"verification_level" json:"verification_level"`
	Status            string          `db:"status" json:"status"`
	SubmittedBy       uuid.UUID       `db:"submitted_by" json:"submitted_by"`
	SubmittedByName   string          `db:"submitted_by_name" json:"submitted_by_name"`
	SubmittedAt       time.Time       `db:"submitted_at" json:"submitted_at"`
	DecidedAt         *time.Time      `db:"decided_at" json:"decided_at"`
	ApproverContactID *uuid.UUID      `db:"approver_contact_id" json:"approver_contact_id"`
	ApproverUserID    *uuid.UUID      `db:"approver_user_id" json:"approver_user_id"`
	DecisionComment   *string         `db:"decision_comment" json:"decision_comment"`
	CustomerRemarks   json.RawMessage `db:"customer_remarks" json:"customer_remarks"`
	DecisionIP        *string         `db:"decision_ip" json:"decision_ip"`
	ExternalEvidence  *uuid.UUID      `db:"external_evidence_id" json:"external_evidence_id"`
	AuditLogID        *int64          `db:"audit_log_id" json:"audit_log_id"`
	ReviewURL         string          `db:"-" json:"review_url,omitempty"`
}

const approvalSelect = `SELECT a.id, a.project_id, a.spec_id, a.spec_version_id, v.version_number, fs.title AS spec_title, a.customer_id, c.name AS customer_name,
	a.contact_id, cc.full_name AS contact_name, a.channel, a.document_hash, a.token_expires_at, a.verification_level, a.status, a.submitted_by,
	u.display_name AS submitted_by_name, a.submitted_at, a.decided_at, a.approver_contact_id, a.approver_user_id, a.decision_comment,
	a.customer_remarks, a.decision_ip, a.external_evidence_id, a.audit_log_id
	FROM customer_approvals a JOIN spec_versions v ON v.id=a.spec_version_id JOIN feature_specs fs ON fs.id=a.spec_id
	JOIN customers c ON c.id=a.customer_id JOIN customer_contacts cc ON cc.id=a.contact_id JOIN users u ON u.id=a.submitted_by`

type Event struct {
	EventType  string          `db:"event_type" json:"event_type"`
	ActorKind  string          `db:"actor_kind" json:"actor_kind"`
	ActorID    *uuid.UUID      `db:"actor_id" json:"actor_id"`
	Channel    string          `db:"channel" json:"channel"`
	OccurredAt time.Time       `db:"occurred_at" json:"occurred_at"`
	IP         *string         `db:"ip" json:"ip"`
	UserAgent  *string         `db:"user_agent" json:"user_agent"`
	Details    json.RawMessage `db:"details" json:"details"`
}

type Service struct {
	db        *database.DB
	log       *slog.Logger
	perms     *permissions.Service
	audit     *audit.Service
	notify    *notifications.Service
	specs     *specifications.Service
	customers *customers.Service
	baseURL   string
	messenger Messenger
	// RecordTaskEvent appends to task history (wired to tasks.Service.RecordEvent).
	RecordTaskEvent func(ctx context.Context, taskID uuid.UUID, typ string, to any, reason string) error
	Now             func() time.Time
}

func New(db *database.DB, log *slog.Logger, p *permissions.Service, a *audit.Service, n *notifications.Service, sp *specifications.Service,
	c *customers.Service, baseURL string) *Service {
	s := &Service{db: db, log: log, perms: p, audit: a, notify: n, specs: sp, customers: c, baseURL: baseURL, Now: time.Now}
	sp.OnPendingSuperseded = s.supersedePending
	return s
}

func (s *Service) SetMessenger(m Messenger) { s.messenger = m }

func (s *Service) load(ctx context.Context, where string, arg any) (*Approval, error) {
	a, err := database.CollectOne[Approval](s.db.Q(ctx).Query(ctx, approvalSelect+" WHERE "+where, arg))
	if err != nil {
		return nil, database.MapError(err)
	}
	a.DocumentHashHex = crypto.Hex(a.DocumentHash)
	return &a, nil
}

func (s *Service) event(ctx context.Context, approvalID uuid.UUID, typ, actorKind string, actorID *uuid.UUID, channel, ip, ua string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	d, _ := json.Marshal(details)
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO customer_approval_events (customer_approval_id, event_type, actor_kind, actor_id, channel, ip, user_agent, details)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, approvalID, typ, actorKind, actorID, channel, nullStr(ip), nullStr(ua), d)
	return err
}

// RecordedExternalEnabled reads the system setting (disabled by default, OQ-5).
func (s *Service) RecordedExternalEnabled(ctx context.Context) bool {
	var v bool
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT coalesce((value)::text::boolean, false) FROM system_settings WHERE key='customer_approval.recorded_external_enabled'`).Scan(&v); err != nil {
		return false
	}
	return v
}

type SubmitInput struct {
	VersionID  uuid.UUID   `json:"version_id"`
	ContactIDs []uuid.UUID `json:"contact_ids"`
	Channel    string      `json:"channel"`
	TTLHours   int         `json:"ttl_hours"`
	Message    string      `json:"message"`
}

// Submit freezes the version (if not frozen yet) and sends it to authorized customer contacts.
// Review URLs (with one-time tokens) are returned only in this response.
func (s *Service) Submit(ctx context.Context, in SubmitInput) ([]Approval, error) {
	v, err := s.specs.VersionInternal(ctx, in.VersionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.SubmitCustomerApproval, v.ProjectID); err != nil {
		return nil, err
	}
	if in.Channel == "" {
		in.Channel = ChannelLink
	}
	if !slices.Contains([]string{ChannelLink, ChannelTelegram, ChannelDashboard}, in.Channel) {
		return nil, apperr.Validation("channel must be CUSTOMER_LINK, TELEGRAM or DASHBOARD_USER (RECORDED_EXTERNAL uses its own endpoint)")
	}
	if len(in.ContactIDs) == 0 {
		return nil, apperr.Validation("at least one authorized customer contact is required")
	}
	if in.TTLHours <= 0 {
		in.TTLHours = 72
	}
	if in.TTLHours > 24*30 {
		return nil, apperr.Validation("ttl_hours must be at most 720")
	}
	switch v.Status {
	case specifications.StatusInternalReview:
		if err := s.specs.PreSubmitCheck(ctx, v.ID); err != nil {
			return nil, err
		}
	case specifications.StatusPendingCustomer:
		// already frozen; sending to additional contacts or re-sending after expiry
	default:
		return nil, apperr.Rule("not_submittable", "version must be in INTERNAL_REVIEW (approved internally) or already pending customer approval")
	}
	sp, err := s.specs.GetInternal(ctx, v.SpecID)
	if err != nil {
		return nil, err
	}
	var ownerTG *int64
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT telegram_id FROM users WHERE role='OWNER'`).Scan(&ownerTG)

	type delivery struct {
		approvalID  uuid.UUID
		chatID      int64
		text        string
		withButtons bool
	}
	var out []Approval
	var deliveries []delivery
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		hash, err := s.specs.Freeze(ctx, v.ID, specifications.StatusPendingCustomer)
		if err != nil {
			return err
		}
		uid := actor.From(ctx).UserID
		for _, cid := range in.ContactIDs {
			c, err := s.customers.Contact(ctx, cid)
			if err != nil {
				return err
			}
			ok, err := s.customers.IsAuthorizedApprover(ctx, cid, v.ProjectID)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Rule("contact_not_authorized", fmt.Sprintf("%s is not an authorized approver for this project", c.FullName))
			}
			if c.UserID != nil {
				var role string
				_ = s.db.Q(ctx).QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, *c.UserID).Scan(&role)
				if role == actor.RoleOwner {
					return apperr.Rule("owner_cannot_approve", "the OWNER cannot act as the customer's approver (spec §13.4)")
				}
			}
			if c.TelegramID != nil && ownerTG != nil && *c.TelegramID == *ownerTG {
				return apperr.Rule("owner_cannot_approve", "the contact's Telegram account belongs to the OWNER (spec §13.4)")
			}
			level := "LINK_ONLY"
			switch in.Channel {
			case ChannelLink:
				if c.TelegramID != nil {
					level = "LINK_AND_CODE"
				}
			case ChannelTelegram:
				if c.TelegramID == nil {
					return apperr.Rule("contact_no_telegram", c.FullName+" has no Telegram ID")
				}
				level = "TELEGRAM_ID"
			case ChannelDashboard:
				if c.UserID == nil {
					return apperr.Rule("contact_no_account", c.FullName+" has no dashboard account")
				}
				level = "ACCOUNT"
			}
			var token string
			var tokenHash []byte
			var expires *time.Time
			exp := s.Now().Add(time.Duration(in.TTLHours) * time.Hour)
			expires = &exp
			if in.Channel == ChannelLink || in.Channel == ChannelTelegram {
				token = crypto.RandomToken(32)
				tokenHash = crypto.HashToken(token)
			}
			var id uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO customer_approvals (project_id, spec_id, spec_version_id, customer_id, contact_id, channel, document_hash,
				review_token_hash, token_expires_at, verification_level, submitted_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
				v.ProjectID, v.SpecID, v.ID, c.CustomerID, cid, in.Channel, hash, tokenHash, expires, level, uid).Scan(&id); err != nil {
				if apperr.Is(database.MapError(err), "duplicate") {
					return apperr.Conflict("conflict", "a pending approval for this contact and version already exists")
				}
				return database.MapError(err)
			}
			if err := s.event(ctx, id, "SUBMITTED", "USER", &uid, in.Channel, "", "", map[string]any{"verification_level": level, "document_hash": crypto.Hex(hash)}); err != nil {
				return err
			}
			a, err := s.load(ctx, "a.id=$1", id)
			if err != nil {
				return err
			}
			if token != "" {
				a.ReviewURL = s.baseURL + "/review/" + token
			}
			out = append(out, *a)
			if c.TelegramID != nil && in.Channel != ChannelDashboard {
				text := fmt.Sprintf("Здравствуйте, %s!\n\nНа согласование отправлено техническое задание:\n«%s» (%s, версия %d)\n\nКонтрольная сумма документа (SHA-256):\n%s\n",
					c.FullName, sp.Title, sp.Key, v.VersionNumber, crypto.Hex(hash))
				if strings.TrimSpace(in.Message) != "" {
					text += "\nКомментарий: " + strings.TrimSpace(in.Message) + "\n"
				}
				if a.ReviewURL != "" {
					text += "\nОткрыть документ: " + a.ReviewURL + "\n"
				}
				text += fmt.Sprintf("\nСрок: до %s", exp.In(almaty()).Format("02.01.2006 15:04"))
				deliveries = append(deliveries, delivery{approvalID: id, chatID: *c.TelegramID, text: text, withButtons: in.Channel == ChannelTelegram})
			}
		}
		if sp.TaskID != nil && s.RecordTaskEvent != nil {
			if err := s.RecordTaskEvent(ctx, *sp.TaskID, "CUSTOMER_APPROVAL_SUBMITTED", map[string]any{"spec_id": sp.ID, "version": v.VersionNumber, "contacts": len(in.ContactIDs)}, ""); err != nil {
				return err
			}
		}
		recips, _ := s.notify.ProjectManagers(ctx, v.ProjectID)
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.CustomerApprovalRequired,
			Title: "ТЗ отправлено заказчику: " + sp.Title, Body: fmt.Sprintf("%s v%d, получателей: %d", sp.Key, v.VersionNumber, len(in.ContactIDs)),
			Path: "/specs/" + sp.ID.String(), DedupKey: fmt.Sprintf("ca-submitted:%s:%d", v.ID, s.Now().Unix())})
		_, err = s.audit.Log(ctx, "customer_approval.submitted", &v.ProjectID, "spec_version", v.ID,
			map[string]any{"channel": in.Channel, "contacts": in.ContactIDs, "document_hash": crypto.Hex(hash)})
		return err
	})
	if err != nil {
		return nil, err
	}
	// deliver after commit (best effort; failures are visible in the event log)
	for _, d := range deliveries {
		if s.messenger == nil {
			continue
		}
		var sendErr error
		if d.withButtons {
			sendErr = s.messenger.SendApprovalRequest(ctx, d.chatID, d.approvalID, d.text)
		} else {
			sendErr = s.messenger.SendText(ctx, d.chatID, d.text)
		}
		details := map[string]any{"ok": sendErr == nil}
		if sendErr != nil {
			details["error"] = sendErr.Error()
			s.log.Warn("customer approval delivery failed", "approval_id", d.approvalID, "err", sendErr)
		}
		_ = s.event(actor.System(context.Background()), d.approvalID, "NOTIFIED", "SYSTEM", nil, ChannelTelegram, "", "", details)
	}
	return out, nil
}

func almaty() *time.Location {
	if l, err := time.LoadLocation("Asia/Almaty"); err == nil {
		return l
	}
	return time.UTC
}

// supersedePending marks pending approvals of a version as SUPERSEDED (a newer version replaced it).
func (s *Service) supersedePending(ctx context.Context, versionID uuid.UUID) error {
	rows, err := s.db.Q(ctx).Query(ctx, `UPDATE customer_approvals SET status='SUPERSEDED' WHERE spec_version_id=$1 AND status='PENDING' RETURNING id`, versionID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.event(ctx, id, "SUPERSEDED", actorKind(ctx), actor.UserIDPtr(ctx), channelOf(ctx), "", "", map[string]any{"reason": "new version created"}); err != nil {
			return err
		}
	}
	return nil
}

func actorKind(ctx context.Context) string {
	if a := actor.From(ctx); a != nil && a.Kind == actor.KindUser {
		return "USER"
	}
	return "SYSTEM"
}

func channelOf(ctx context.Context) string {
	if a := actor.From(ctx); a != nil && a.Channel != "" {
		return a.Channel
	}
	return "SYSTEM"
}

// ---- reading ----

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Approval, []Event, error) {
	a, err := s.load(ctx, "a.id=$1", id)
	if err != nil {
		return nil, nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewTasks, a.ProjectID); err != nil {
		return nil, nil, err
	}
	ev, err := s.events(ctx, id)
	return a, ev, err
}

func (s *Service) events(ctx context.Context, id uuid.UUID) ([]Event, error) {
	return database.CollectRows[Event](s.db.Q(ctx).Query(ctx, `SELECT event_type, actor_kind, actor_id, channel, occurred_at, ip, user_agent, details
		FROM customer_approval_events WHERE customer_approval_id=$1 ORDER BY occurred_at, id`, id))
}

type ListFilter struct {
	ProjectID *uuid.UUID
	SpecID    *uuid.UUID
	Status    string
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Approval, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewTasks, *f.ProjectID); err != nil {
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
			args = append(args, ids)
			where = append(where, fmt.Sprintf("a.project_id = ANY($%d)", len(args)))
		}
	}
	if f.SpecID != nil {
		args = append(args, *f.SpecID)
		where = append(where, fmt.Sprintf("a.spec_id=$%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("a.status=$%d", len(args)))
	}
	sql := approvalSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	sql += fmt.Sprintf(" ORDER BY a.submitted_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	list, err := database.CollectRows[Approval](s.db.Q(ctx).Query(ctx, sql, args...))
	for i := range list {
		list[i].DocumentHashHex = crypto.Hex(list[i].DocumentHash)
	}
	return list, err
}

// Evidence returns the full approval evidence package (spec §13.3) including a fresh hash verification.
func (s *Service) Evidence(ctx context.Context, id uuid.UUID) (map[string]any, error) {
	a, ev, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	hashOK, err := s.specs.VerifyHash(ctx, a.SpecVersionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"approval": a, "events": ev, "document_hash_verified": hashOK,
		"notes": "document_hash is SHA-256 of the canonical JSON of the frozen specification version",
	}, nil
}

// Cancel cancels a pending approval request.
func (s *Service) Cancel(ctx context.Context, id uuid.UUID, reason string) error {
	a, err := s.load(ctx, "a.id=$1", id)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.SubmitCustomerApproval, a.ProjectID); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_approvals SET status='CANCELLED' WHERE id=$1 AND status='PENDING'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Rule("not_pending", "approval is not pending")
		}
		if err := s.event(ctx, id, "CANCELLED", "USER", actor.UserIDPtr(ctx), channelOf(ctx), "", "", map[string]any{"reason": reason}); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "customer_approval.cancelled", &a.ProjectID, "customer_approval", id, map[string]any{"reason": reason})
		return err
	})
}

// ExpireDue marks pending approvals past their deadline as EXPIRED (periodic job).
func (s *Service) ExpireDue(ctx context.Context) error {
	ctx = actor.System(ctx)
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		rows, err := s.db.Q(ctx).Query(ctx, `UPDATE customer_approvals SET status='EXPIRED' WHERE status='PENDING' AND token_expires_at < now() RETURNING id, project_id`)
		if err != nil {
			return err
		}
		type pair struct {
			ID        uuid.UUID
			ProjectID uuid.UUID
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pair])
		if err != nil {
			return err
		}
		for _, p := range list {
			if err := s.event(ctx, p.ID, "EXPIRED", "SYSTEM", nil, "SYSTEM", "", "", nil); err != nil {
				return err
			}
			if _, err := s.audit.Log(ctx, "customer_approval.expired", &p.ProjectID, "customer_approval", p.ID, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- public review page (token-based, no session) ----

type ReviewView struct {
	ApprovalID        uuid.UUID                `json:"approval_id"`
	Status            string                   `json:"status"`
	ProjectName       string                   `json:"project_name"`
	CustomerName      string                   `json:"customer_name"`
	ContactName       string                   `json:"contact_name"`
	SpecKey           string                   `json:"spec_key"`
	SpecTitle         string                   `json:"spec_title"`
	VersionNumber     int                      `json:"version_number"`
	DocumentHash      string                   `json:"document_hash"`
	ExpiresAt         *time.Time               `json:"expires_at"`
	VerificationLevel string                   `json:"verification_level"`
	CodeRequired      bool                     `json:"code_required"`
	CodeVerified      bool                     `json:"code_verified"`
	Sections          []specifications.Section `json:"sections"`
	ChangeSummary     string                   `json:"change_summary"`
	DecidedAt         *time.Time               `json:"decided_at"`
}

func (s *Service) byToken(ctx context.Context, token string) (*Approval, error) {
	if len(token) < 20 || len(token) > 200 {
		return nil, apperr.NotFound("review")
	}
	a, err := s.load(ctx, "a.review_token_hash=$1", crypto.HashToken(token))
	if err != nil {
		return nil, apperr.NotFound("review")
	}
	return a, nil
}

func (s *Service) codeVerified(ctx context.Context, approvalID uuid.UUID) bool {
	var ok bool
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM review_codes WHERE customer_approval_id=$1 AND verified_at IS NOT NULL)`, approvalID).Scan(&ok)
	return ok
}

// Review returns the document for the customer. Decided approvals still show the document read-only.
func (s *Service) Review(ctx context.Context, token, ip, ua string) (*ReviewView, error) {
	a, err := s.byToken(ctx, token)
	if err != nil {
		return nil, err
	}
	v, err := s.specs.VersionInternal(ctx, a.SpecVersionID)
	if err != nil {
		return nil, err
	}
	sp, err := s.specs.GetInternal(ctx, a.SpecID)
	if err != nil {
		return nil, err
	}
	var projectName string
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT name FROM projects WHERE id=$1`, a.ProjectID).Scan(&projectName)
	status := a.Status
	if status == "PENDING" && a.TokenExpiresAt != nil && s.Now().After(*a.TokenExpiresAt) {
		status = "EXPIRED"
	}
	var recent bool
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM customer_approval_events WHERE customer_approval_id=$1 AND event_type='VIEWED' AND occurred_at > now() - interval '10 minutes')`, a.ID).Scan(&recent)
	if !recent {
		_ = s.event(ctx, a.ID, "VIEWED", "CONTACT", &a.ContactID, a.Channel, ip, ua, nil)
	}
	view := &ReviewView{ApprovalID: a.ID, Status: status, ProjectName: projectName, CustomerName: a.CustomerName, ContactName: a.ContactName,
		SpecKey: sp.Key, SpecTitle: sp.Title, VersionNumber: v.VersionNumber, DocumentHash: a.DocumentHashHex, ExpiresAt: a.TokenExpiresAt,
		VerificationLevel: a.VerificationLevel, CodeRequired: a.VerificationLevel == "LINK_AND_CODE", CodeVerified: s.codeVerified(ctx, a.ID),
		Sections: v.Sections, DecidedAt: a.DecidedAt}
	if v.ChangeSummary != nil {
		view.ChangeSummary = *v.ChangeSummary
	}
	return view, nil
}

// RequestCode sends a one-time confirmation code to the contact's Telegram.
func (s *Service) RequestCode(ctx context.Context, token, ip, ua string) error {
	a, err := s.byToken(ctx, token)
	if err != nil {
		return err
	}
	if err := s.ensurePending(a); err != nil {
		return err
	}
	if a.VerificationLevel != "LINK_AND_CODE" {
		return apperr.Rule("code_not_required", "this review does not use confirmation codes")
	}
	c, err := s.customers.Contact(ctx, a.ContactID)
	if err != nil {
		return err
	}
	if c.TelegramID == nil || s.messenger == nil {
		return apperr.Unavailable("code_delivery_unavailable", "code delivery is not available")
	}
	var count int
	var last *time.Time
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*), max(created_at) FROM review_codes WHERE customer_approval_id=$1`, a.ID).Scan(&count, &last); err != nil {
		return err
	}
	if count >= maxCodesPerAppr {
		return apperr.RateLimited("too many codes requested for this review")
	}
	if last != nil && s.Now().Sub(*last) < time.Minute {
		return apperr.RateLimited("please wait a minute before requesting another code")
	}
	code := crypto.RandomDigits(6)
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO review_codes (customer_approval_id, code_hash, expires_at) VALUES ($1,$2,$3)`,
			a.ID, crypto.HashToken(a.ID.String()+":"+code), s.Now().Add(codeTTL)); err != nil {
			return err
		}
		return s.event(ctx, a.ID, "CODE_SENT", "CONTACT", &a.ContactID, a.Channel, ip, ua, nil)
	})
	if err != nil {
		return err
	}
	return s.messenger.SendText(ctx, *c.TelegramID, fmt.Sprintf("Код подтверждения для согласования ТЗ «%s» v%d: %s\nКод действует 10 минут. Никому его не сообщайте.", a.SpecTitle, a.VersionNumber, code))
}

// VerifyCode checks a code entered on the review page.
func (s *Service) VerifyCode(ctx context.Context, token, code, ip, ua string) error {
	a, err := s.byToken(ctx, token)
	if err != nil {
		return err
	}
	if err := s.ensurePending(a); err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	invalid := false
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var id uuid.UUID
		var hash []byte
		var attempts int
		var expires time.Time
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT id, code_hash, attempts, expires_at FROM review_codes WHERE customer_approval_id=$1 AND verified_at IS NULL
			ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, a.ID).Scan(&id, &hash, &attempts, &expires)
		if err != nil {
			return apperr.Rule("no_code", "request a confirmation code first")
		}
		if s.Now().After(expires) {
			return apperr.Rule("code_expired", "the code has expired, request a new one")
		}
		if attempts >= maxCodeAttempts {
			return apperr.RateLimited("too many attempts, request a new code")
		}
		if !crypto.EqualHash(hash, crypto.HashToken(a.ID.String()+":"+code)) {
			// count the failed attempt and commit it (returning nil keeps the transaction)
			invalid = true
			_, err := s.db.Q(ctx).Exec(ctx, `UPDATE review_codes SET attempts=attempts+1 WHERE id=$1`, id)
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE review_codes SET verified_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		return s.event(ctx, a.ID, "CODE_VERIFIED", "CONTACT", &a.ContactID, a.Channel, ip, ua, nil)
	})
	if err == nil && invalid {
		return apperr.Validation("invalid code")
	}
	return err
}

func (s *Service) ensurePending(a *Approval) error {
	if a.Status != "PENDING" {
		return apperr.Rule("not_pending", "this approval request is already "+strings.ToLower(a.Status))
	}
	if a.TokenExpiresAt != nil && s.Now().After(*a.TokenExpiresAt) {
		return apperr.Rule("expired", "this approval request has expired")
	}
	return nil
}

type Remark struct {
	SectionKey string `json:"section_key"`
	Text       string `json:"text"`
}

type DecisionInput struct {
	Decision     string   `json:"decision"`
	Comment      string   `json:"comment"`
	Remarks      []Remark `json:"remarks"`
	DocumentHash string   `json:"document_hash"`
	ApproverName string   `json:"approver_name"`
}

// DecideByToken records the customer's decision from the public review page.
func (s *Service) DecideByToken(ctx context.Context, token string, in DecisionInput, ip, ua string) (*Approval, error) {
	a, err := s.byToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if a.Channel != ChannelLink && a.Channel != ChannelTelegram {
		return nil, apperr.Forbidden("this approval cannot be decided by link")
	}
	if a.VerificationLevel == "LINK_AND_CODE" && !s.codeVerified(ctx, a.ID) {
		return nil, apperr.Rule("code_required", "confirm your identity with the code sent to Telegram first")
	}
	ctx = actor.With(ctx, &actor.Actor{Kind: actor.KindContact, Name: a.ContactName, Channel: actor.ChannelCustomerLink, IP: ip, UserAgent: ua})
	return s.decide(ctx, a, in, &a.ContactID, nil, ip, ua)
}

// DecideByTelegram records a decision made through the bot by the contact's own Telegram account.
func (s *Service) DecideByTelegram(ctx context.Context, approvalID uuid.UUID, telegramID int64, in DecisionInput) (*Approval, error) {
	a, err := s.load(ctx, "a.id=$1", approvalID)
	if err != nil {
		return nil, err
	}
	c, err := s.customers.Contact(ctx, a.ContactID)
	if err != nil {
		return nil, err
	}
	if c.TelegramID == nil || *c.TelegramID != telegramID {
		s.audit.DeniedTelegram(ctx, telegramID, "customer_approval.decide")
		return nil, apperr.NotFound("approval")
	}
	if a.Channel != ChannelTelegram && a.Channel != ChannelLink {
		return nil, apperr.Forbidden("this approval cannot be decided via Telegram")
	}
	in.DocumentHash = a.DocumentHashHex // the Telegram message carried this exact hash
	ctx = actor.With(ctx, &actor.Actor{Kind: actor.KindContact, Name: c.FullName, Channel: actor.ChannelTelegram, TelegramID: telegramID})
	return s.decide(ctx, a, in, &a.ContactID, nil, "", "telegram")
}

// DecideByUser records a decision made by a customer contact logged into the dashboard with their own account.
func (s *Service) DecideByUser(ctx context.Context, approvalID uuid.UUID, in DecisionInput) (*Approval, error) {
	a, err := s.load(ctx, "a.id=$1", approvalID)
	if err != nil {
		return nil, err
	}
	act := actor.From(ctx)
	if act.IsOwner() {
		s.audit.Denied(ctx, "DENIED", "customer_approval.decide", permissions.ApproveCustomerSpec, &a.ProjectID, "customer_approval", a.ID.String())
		return nil, apperr.Forbidden("the OWNER cannot approve on behalf of the customer (spec §13.4)")
	}
	c, err := s.customers.Contact(ctx, a.ContactID)
	if err != nil {
		return nil, err
	}
	if c.UserID == nil || *c.UserID != act.UserID {
		s.audit.Denied(ctx, "DENIED", "customer_approval.decide", permissions.ApproveCustomerSpec, &a.ProjectID, "customer_approval", a.ID.String())
		return nil, apperr.Forbidden("only the designated customer contact can decide this approval")
	}
	if a.SubmittedBy == act.UserID {
		return nil, apperr.Forbidden("the person who submitted the specification cannot approve it")
	}
	return s.decide(ctx, a, in, &a.ContactID, &act.UserID, act.IP, act.UserAgent)
}

func (s *Service) decide(ctx context.Context, a *Approval, in DecisionInput, contactID, userID *uuid.UUID, ip, ua string) (*Approval, error) {
	if err := s.ensurePending(a); err != nil {
		return nil, err
	}
	in.Comment = strings.TrimSpace(in.Comment)
	if !slices.Contains([]string{DecisionApprove, DecisionRequestChanges, DecisionReject}, in.Decision) {
		return nil, apperr.Validation("decision must be APPROVE, REQUEST_CHANGES or REJECT")
	}
	if in.Decision != DecisionApprove && in.Comment == "" && len(in.Remarks) == 0 {
		return nil, apperr.Validation("please describe the requested changes or the reason for rejection")
	}
	if len(in.Comment) > 20000 || len(in.Remarks) > 200 {
		return nil, apperr.Validation("comment or remarks are too long")
	}
	submitted, err := hex.DecodeString(strings.TrimSpace(in.DocumentHash))
	if err != nil || !crypto.EqualHash(submitted, a.DocumentHash) {
		return nil, apperr.Conflict("conflict", "the document you reviewed does not match the version pending approval; reload the page")
	}
	ok, err := s.customers.IsAuthorizedApprover(ctx, a.ContactID, a.ProjectID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.Forbidden("this contact is no longer authorized to approve specifications for the project")
	}
	var remarks []byte
	if len(in.Remarks) > 0 {
		remarks, _ = json.Marshal(in.Remarks)
	}
	status := map[string]string{DecisionApprove: "APPROVED", DecisionRequestChanges: "CHANGES_REQUESTED", DecisionReject: "REJECTED"}[in.Decision]
	versionStatus := map[string]string{DecisionApprove: specifications.StatusApproved, DecisionRequestChanges: specifications.StatusChangesRequested, DecisionReject: specifications.StatusRejected}[in.Decision]
	eventType := status
	var sp *specifications.Spec
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var cur string
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status FROM customer_approvals WHERE id=$1 FOR UPDATE`, a.ID).Scan(&cur); err != nil {
			return err
		}
		if cur != "PENDING" {
			return apperr.Conflict("conflict", "this approval was already decided")
		}
		var vStatus string
		var vHash []byte
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status, content_hash FROM spec_versions WHERE id=$1 FOR UPDATE`, a.SpecVersionID).Scan(&vStatus, &vHash); err != nil {
			return err
		}
		if vStatus != specifications.StatusPendingCustomer || !crypto.EqualHash(vHash, a.DocumentHash) {
			return apperr.Conflict("conflict", "the specification version is no longer pending approval")
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `SELECT 1 FROM feature_specs WHERE id=$1 FOR UPDATE`, a.SpecID); err != nil {
			return err
		}
		var e error
		sp, e = s.specs.GetInternal(ctx, a.SpecID)
		if e != nil {
			return e
		}
		if in.Decision == DecisionApprove && sp.ApprovedVersionID != nil && *sp.ApprovedVersionID != a.SpecVersionID {
			prev := *sp.ApprovedVersionID
			// supersede the previously approved version and its approvals first (unique index: one APPROVED per spec)
			if err := s.specs.SetStatusInternal(ctx, prev, specifications.StatusSuperseded); err != nil {
				return err
			}
			rows, err := s.db.Q(ctx).Query(ctx, `UPDATE customer_approvals SET status='SUPERSEDED' WHERE spec_version_id=$1 AND status='APPROVED' RETURNING id`, prev)
			if err != nil {
				return err
			}
			prevIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			for _, id := range prevIDs {
				if err := s.event(ctx, id, "SUPERSEDED", "SYSTEM", nil, "SYSTEM", "", "", map[string]any{"superseded_by_version": a.SpecVersionID}); err != nil {
					return err
				}
			}
		}
		auditID, err := s.audit.Log(ctx, "customer_approval."+strings.ToLower(status), &a.ProjectID, "customer_approval", a.ID, map[string]any{
			"spec_id": a.SpecID, "version_id": a.SpecVersionID, "contact_id": a.ContactID, "channel": a.Channel,
			"verification_level": a.VerificationLevel, "document_hash": a.DocumentHashHex, "ip": ip})
		if err != nil {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_approvals SET status=$2, decided_at=now(), approver_contact_id=$3, approver_user_id=$4,
			decision_comment=$5, customer_remarks=$6, decision_ip=$7, decision_user_agent=$8, audit_log_id=$9 WHERE id=$1`,
			a.ID, status, contactID, userID, nullStr(in.Comment), remarks, nullStr(ip), nullStr(ua), auditID); err != nil {
			return database.MapError(err)
		}
		if err := s.event(ctx, a.ID, eventType, "CONTACT", contactID, a.Channel, ip, ua, map[string]any{"comment": in.Comment, "remarks": len(in.Remarks), "approver_name": in.ApproverName}); err != nil {
			return err
		}
		if err := s.specs.SetStatusInternal(ctx, a.SpecVersionID, versionStatus); err != nil {
			return err
		}
		if in.Decision == DecisionApprove {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET approved_version_id=$2 WHERE id=$1`, a.SpecID, a.SpecVersionID); err != nil {
				return err
			}
		}
		// other pending requests for the same version are no longer needed
		rows, err := s.db.Q(ctx).Query(ctx, `UPDATE customer_approvals SET status='CANCELLED' WHERE spec_version_id=$1 AND status='PENDING' AND id<>$2 RETURNING id`, a.SpecVersionID, a.ID)
		if err != nil {
			return err
		}
		others, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range others {
			if err := s.event(ctx, id, "CANCELLED", "SYSTEM", nil, "SYSTEM", "", "", map[string]any{"reason": "decided by another contact", "decided_approval": a.ID}); err != nil {
				return err
			}
		}
		if in.Decision == DecisionApprove {
			v, err := s.specs.VersionInternal(ctx, a.SpecVersionID)
			if err != nil {
				return err
			}
			summary := fmt.Sprintf("ТЗ %s «%s» версия %d утверждена заказчиком (%s, %s) %s.\nSHA-256: %s\n\n%s",
				sp.Key, sp.Title, v.VersionNumber, a.CustomerName, a.ContactName, s.Now().In(almaty()).Format("02.01.2006 15:04"), a.DocumentHashHex,
				truncate(specifications.RenderMarkdown(sp, v), 50000))
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO project_knowledge (project_id, knowledge_type, title, content, source_type, source_ref, source_version,
				confidence, verification_status) VALUES ($1,'SPECIFICATIONS',$2,$3,'CUSTOMER_APPROVAL',$4,$5,'HIGH','VERIFIED')`,
				a.ProjectID, fmt.Sprintf("%s v%d (утверждено)", sp.Key, v.VersionNumber), summary, a.ID.String(), fmt.Sprintf("%d", v.VersionNumber)); err != nil {
				return err
			}
		}
		if sp.TaskID != nil && s.RecordTaskEvent != nil {
			if err := s.RecordTaskEvent(ctx, *sp.TaskID, "CUSTOMER_"+status, map[string]any{"spec_id": sp.ID, "version_id": a.SpecVersionID, "approval_id": a.ID}, in.Comment); err != nil {
				return err
			}
		}
		recips, _ := s.notify.ProjectManagers(ctx, a.ProjectID)
		recips = append(recips, a.SubmittedBy)
		ev, title := notifications.SpecApproved, "ТЗ утверждено заказчиком: "
		if in.Decision == DecisionRequestChanges {
			ev, title = notifications.CustomerChangesRequested, "Заказчик запросил изменения ТЗ: "
		} else if in.Decision == DecisionReject {
			ev, title = notifications.CustomerChangesRequested, "Заказчик отклонил ТЗ: "
		}
		body := fmt.Sprintf("%s v%d — %s", sp.Key, a.VersionNumber, a.ContactName)
		if in.Comment != "" {
			body += "\n" + in.Comment
		}
		return s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: ev, Title: title + sp.Title, Body: body,
			Path: "/specs/" + sp.ID.String(), DedupKey: "ca-decided:" + a.ID.String()})
	})
	if err != nil {
		return nil, err
	}
	return s.load(ctx, "a.id=$1", a.ID)
}

// RecordExternal registers a decision received outside the system with a document as evidence
// (e.g. a signed PDF). Disabled unless system setting customer_approval.recorded_external_enabled = true.
type ExternalInput struct {
	VersionID   uuid.UUID `json:"version_id"`
	ContactID   uuid.UUID `json:"contact_id"`
	Decision    string    `json:"decision"`
	Comment     string    `json:"comment"`
	FileName    string    `json:"file_name"`
	ContentType string    `json:"content_type"`
	Content     []byte    `json:"content"`
}

func (s *Service) RecordExternal(ctx context.Context, in ExternalInput) (*Approval, error) {
	if !s.RecordedExternalEnabled(ctx) {
		return nil, apperr.Rule("recorded_external_disabled", "recording external approvals is disabled in system settings")
	}
	v, err := s.specs.VersionInternal(ctx, in.VersionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.SubmitCustomerApproval, v.ProjectID); err != nil {
		return nil, err
	}
	if v.Status != specifications.StatusPendingCustomer {
		return nil, apperr.Rule("not_pending", "submit the version to the customer first; external evidence is recorded against a frozen version")
	}
	if len(in.Content) == 0 || len(in.Content) > 20<<20 {
		return nil, apperr.Validation("evidence document is required (max 20 MiB)")
	}
	ok, err := s.customers.IsAuthorizedApprover(ctx, in.ContactID, v.ProjectID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.Rule("contact_not_authorized", "contact is not an authorized approver")
	}
	c, err := s.customers.Contact(ctx, in.ContactID)
	if err != nil {
		return nil, err
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		uid := actor.From(ctx).UserID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO customer_approvals (project_id, spec_id, spec_version_id, customer_id, contact_id, channel, document_hash,
			verification_level, submitted_by) VALUES ($1,$2,$3,$4,$5,'RECORDED_EXTERNAL',$6,'EXTERNAL_DOCUMENT',$7) RETURNING id`,
			v.ProjectID, v.SpecID, v.ID, c.CustomerID, in.ContactID, v.ContentHash, uid).Scan(&id); err != nil {
			return database.MapError(err)
		}
		var evID uuid.UUID
		if in.ContentType == "" {
			in.ContentType = "application/octet-stream"
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO evidence (project_id, owner_kind, owner_id, kind, content_type, file_name, content, sha256, created_by)
			VALUES ($1,'CUSTOMER_APPROVAL',$2,'DOCUMENT',$3,$4,$5,$6,$7) RETURNING id`, v.ProjectID, id, in.ContentType, nullStr(in.FileName), in.Content,
			crypto.SHA256(in.Content), uid).Scan(&evID); err != nil {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE customer_approvals SET external_evidence_id=$2 WHERE id=$1`, id, evID); err != nil {
			return err
		}
		return s.event(ctx, id, "SUBMITTED", "USER", &uid, ChannelExternal, "", "", map[string]any{"evidence_id": evID, "evidence_sha256": crypto.Hex(crypto.SHA256(in.Content))})
	})
	if err != nil {
		return nil, err
	}
	a, err := s.load(ctx, "a.id=$1", id)
	if err != nil {
		return nil, err
	}
	ctx = actor.With(ctx, func() *actor.Actor { cp := *actor.From(ctx); cp.Channel = "RECORDED_EXTERNAL"; return &cp }())
	return s.decide(ctx, a, DecisionInput{Decision: in.Decision, Comment: in.Comment, DocumentHash: a.DocumentHashHex}, &in.ContactID, nil, "", "recorded-external")
}

// PendingForTelegram lists pending approvals addressed to a Telegram user (for the bot's /approvals command).
func (s *Service) PendingForTelegram(ctx context.Context, telegramID int64) ([]Approval, error) {
	list, err := database.CollectRows[Approval](s.db.Q(ctx).Query(ctx, approvalSelect+` WHERE a.status='PENDING' AND cc.telegram_id=$1 AND (a.token_expires_at IS NULL OR a.token_expires_at > now())
		ORDER BY a.submitted_at`, telegramID))
	for i := range list {
		list[i].DocumentHashHex = crypto.Hex(list[i].DocumentHash)
	}
	return list, err
}

// ForTelegram returns an approval for the bot if it is addressed to that Telegram user.
func (s *Service) ForTelegram(ctx context.Context, approvalID uuid.UUID, telegramID int64) (*Approval, error) {
	a, err := s.load(ctx, "a.id=$1", approvalID)
	if err != nil {
		return nil, err
	}
	c, err := s.customers.Contact(ctx, a.ContactID)
	if err != nil {
		return nil, err
	}
	if c.TelegramID == nil || *c.TelegramID != telegramID {
		return nil, apperr.NotFound("approval")
	}
	return a, nil
}

var ErrNotFound = errors.New("not found")

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…"
}
