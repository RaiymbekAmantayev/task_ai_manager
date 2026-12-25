// Package notifications is a transactional outbox of user notifications delivered to Telegram
// (short text + Dashboard link, spec §25) and listed in the Dashboard.
package notifications

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

// Event types (spec §25).
const (
	TaskCreated              = "TASK_CREATED"
	TaskAssigned             = "TASK_ASSIGNED"
	TaskStatusChanged        = "TASK_STATUS_CHANGED"
	ClarificationRequired    = "CLARIFICATION_REQUIRED"
	SpecReady                = "SPEC_READY"
	CustomerApprovalRequired = "CUSTOMER_APPROVAL_REQUIRED"
	CustomerChangesRequested = "CUSTOMER_CHANGES_REQUESTED"
	SpecApproved             = "SPEC_APPROVED"
	InvestigationCompleted   = "INVESTIGATION_COMPLETED"
	RootCauseNotConfirmed    = "ROOT_CAUSE_NOT_CONFIRMED"
	ApprovalRequired         = "APPROVAL_REQUIRED"
	ChangeCompleted          = "CHANGE_COMPLETED"
	ChangeFailed             = "CHANGE_FAILED"
	AIProviderUnavailable    = "AI_PROVIDER_UNAVAILABLE"
	BudgetWarning            = "BUDGET_WARNING"
	BudgetExceeded           = "BUDGET_EXCEEDED"
	SupportNeedsReply        = "SUPPORT_NEEDS_REPLY"
)

var EventTypes = []string{TaskCreated, TaskAssigned, TaskStatusChanged, ClarificationRequired, SpecReady,
	CustomerApprovalRequired, CustomerChangesRequested, SpecApproved, InvestigationCompleted, RootCauseNotConfirmed,
	ApprovalRequired, ChangeCompleted, ChangeFailed, AIProviderUnavailable, BudgetWarning, BudgetExceeded, SupportNeedsReply}

type Sender interface {
	SendNotification(ctx context.Context, chatID int64, title, body, link string) error
}

type Service struct {
	db      *database.DB
	log     *slog.Logger
	baseURL string
	sender  Sender
}

func New(db *database.DB, log *slog.Logger, baseURL string) *Service {
	return &Service{db: db, log: log, baseURL: baseURL}
}

func (s *Service) SetSender(snd Sender) { s.sender = snd }

type Message struct {
	UserID    uuid.UUID
	EventType string
	Title     string
	Body      string
	Path      string // dashboard path, e.g. /tasks/<id>
	DedupKey  string
}

// Notify enqueues a notification in the transaction bound to ctx. Duplicate dedup keys are ignored.
// The actor who caused the event is not notified about their own action.
func (s *Service) Notify(ctx context.Context, m Message) error {
	if a := actor.From(ctx); a != nil && a.Kind == actor.KindUser && a.UserID == m.UserID && m.EventType != BudgetExceeded && m.EventType != BudgetWarning {
		return nil
	}
	link := ""
	if m.Path != "" {
		link = s.baseURL + m.Path
	}
	if m.DedupKey == "" {
		m.DedupKey = m.EventType + ":" + m.UserID.String() + ":" + time.Now().Format(time.RFC3339Nano)
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO notifications (user_id, event_type, title, body, link_url, dedup_key)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (dedup_key) DO NOTHING`,
		m.UserID, m.EventType, redact.Text(m.Title), redact.Text(truncate(m.Body, 1500)), link, m.DedupKey+":"+m.UserID.String())
	return err
}

// NotifyMany sends the same message to several users (deduplicated per user).
func (s *Service) NotifyMany(ctx context.Context, userIDs []uuid.UUID, m Message) error {
	seen := map[uuid.UUID]bool{}
	for _, id := range userIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		m.UserID = id
		if err := s.Notify(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// ProjectManagers returns OWNER + active project ADMIN members (default recipients of project events).
func (s *Service) ProjectManagers(ctx context.Context, projectID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id FROM users WHERE role='OWNER' AND status='ACTIVE'
		UNION SELECT m.user_id FROM project_members m JOIN users u ON u.id=m.user_id
		WHERE m.project_id=$1 AND m.removed_at IS NULL AND m.project_role='ADMIN' AND u.status='ACTIVE'`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out, rows.Err()
}

// Owner returns the active OWNER id.
func (s *Service) Owner(ctx context.Context) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE role='OWNER' AND status='ACTIVE'`).Scan(&id)
	return id, err
}

// Dispatch sends pending notifications through the Telegram sender (at-least-once, with retries).
func (s *Service) Dispatch(ctx context.Context) error {
	rows, err := s.db.Pool.Query(ctx, `SELECT n.id, n.user_id, n.event_type, n.title, n.body, coalesce(n.link_url,''), n.attempts, u.telegram_id, u.status,
		coalesce((SELECT enabled FROM notification_preferences p WHERE p.user_id=n.user_id AND p.event_type=n.event_type AND p.channel='TELEGRAM'), true)
		FROM notifications n JOIN users u ON u.id=n.user_id
		WHERE n.status='PENDING' AND n.next_attempt_at <= now() ORDER BY n.created_at LIMIT 50`)
	if err != nil {
		return err
	}
	type item struct {
		id, userID               uuid.UUID
		event, title, body, link string
		attempts                 int
		tg                       *int64
		status                   string
		enabled                  bool
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.userID, &it.event, &it.title, &it.body, &it.link, &it.attempts, &it.tg, &it.status, &it.enabled); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	for _, it := range items {
		if it.tg == nil || it.status != "ACTIVE" || !it.enabled || s.sender == nil {
			_, _ = s.db.Pool.Exec(ctx, `UPDATE notifications SET status='SKIPPED' WHERE id=$1`, it.id)
			continue
		}
		if err := s.sender.SendNotification(ctx, *it.tg, it.title, it.body, it.link); err != nil {
			next := time.Duration(30*(1<<min(it.attempts, 6))) * time.Second
			status := "PENDING"
			if it.attempts+1 >= 8 {
				status = "FAILED"
			}
			_, _ = s.db.Pool.Exec(ctx, `UPDATE notifications SET attempts=attempts+1, last_error=$2, status=$3, next_attempt_at=now()+make_interval(secs=>$4) WHERE id=$1`,
				it.id, redact.Text(err.Error()), status, next.Seconds())
			continue
		}
		_, _ = s.db.Pool.Exec(ctx, `UPDATE notifications SET status='SENT', sent_at=now(), attempts=attempts+1 WHERE id=$1`, it.id)
	}
	return nil
}

type Notification struct {
	ID        uuid.UUID  `db:"id" json:"id"`
	EventType string     `db:"event_type" json:"event_type"`
	Title     string     `db:"title" json:"title"`
	Body      string     `db:"body" json:"body"`
	LinkURL   *string    `db:"link_url" json:"link_url"`
	Status    string     `db:"status" json:"status"`
	CreatedAt time.Time  `db:"created_at" json:"created_at"`
	ReadAt    *time.Time `db:"read_at" json:"read_at"`
}

func (s *Service) List(ctx context.Context, unreadOnly bool, limit, offset int) ([]Notification, int, error) {
	a := actor.From(ctx)
	list, err := database.CollectRows[Notification](s.db.Q(ctx).Query(ctx, `SELECT id, event_type, title, body, link_url, status, created_at, read_at
		FROM notifications WHERE user_id=$1 AND (NOT $2 OR read_at IS NULL) ORDER BY created_at DESC LIMIT $3 OFFSET $4`, a.UserID, unreadOnly, limit, offset))
	if err != nil {
		return nil, 0, err
	}
	var unread int
	_ = s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND read_at IS NULL`, a.UserID).Scan(&unread)
	return list, unread, nil
}

func (s *Service) MarkRead(ctx context.Context, id *uuid.UUID) error {
	a := actor.From(ctx)
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL AND ($2::uuid IS NULL OR id=$2)`, a.UserID, id)
	return err
}

type Preference struct {
	EventType string `json:"event_type"`
	Telegram  bool   `json:"telegram"`
}

func (s *Service) Preferences(ctx context.Context) ([]Preference, error) {
	a := actor.From(ctx)
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT event_type, enabled FROM notification_preferences WHERE user_id=$1 AND channel='TELEGRAM'`, a.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var e string
		var en bool
		_ = rows.Scan(&e, &en)
		set[e] = en
	}
	out := make([]Preference, 0, len(EventTypes))
	for _, e := range EventTypes {
		en, ok := set[e]
		if !ok {
			en = true
		}
		out = append(out, Preference{EventType: e, Telegram: en})
	}
	return out, nil
}

func (s *Service) SetPreferences(ctx context.Context, prefs []Preference) error {
	a := actor.From(ctx)
	for _, p := range prefs {
		if !slices.Contains(EventTypes, p.EventType) {
			return apperr.Validation("unknown event type " + p.EventType)
		}
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		for _, p := range prefs {
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO notification_preferences (user_id, event_type, channel, enabled) VALUES ($1,$2,'TELEGRAM',$3)
				ON CONFLICT (user_id, event_type, channel) DO UPDATE SET enabled=EXCLUDED.enabled`, a.UserID, p.EventType, p.Telegram); err != nil {
				return err
			}
		}
		return nil
	})
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
