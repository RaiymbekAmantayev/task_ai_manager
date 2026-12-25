package support

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

// Party identifies who is on the other side of a chat.
type Party struct {
	TelegramUserID int64
	Username       string
	DisplayName    string
	UserID         *uuid.UUID // registered user (staff)
	ContactID      *uuid.UUID // customer contact
}

func (p Party) Kind() string {
	switch {
	case p.UserID != nil:
		return "STAFF"
	case p.ContactID != nil:
		return "CUSTOMER"
	}
	return "UNKNOWN"
}

// ContactByTelegram finds the active customer contact with this Telegram id.
func (s *Service) ContactByTelegram(ctx context.Context, tgID int64) *uuid.UUID {
	var id uuid.UUID
	if err := s.db.Pool.QueryRow(ctx, `SELECT id FROM customer_contacts WHERE telegram_id=$1 AND status='ACTIVE' ORDER BY created_at LIMIT 1`, tgID).Scan(&id); err != nil {
		return nil
	}
	return &id
}

var (
	codeRe   = regexp.MustCompile(`(?i)(код[^\n:]{0,80}:\s*)\d{4,8}`)
	tokenRe  = regexp.MustCompile(`(token=)[A-Za-z0-9_\-.~%]+`)
	inviteRe = regexp.MustCompile(`(inv_)[A-Za-z0-9_\-]+`)
)

// MaskForLog hides secrets before a message is stored: known secret patterns, one-time login and
// approval codes, login-link tokens and invitation tokens. Nobody, the OWNER included, can use the
// log to sign in as someone else.
func MaskForLog(text string) string {
	t := redact.Text(text)
	t = codeRe.ReplaceAllString(t, "${1}••••••")
	t = tokenRe.ReplaceAllString(t, "${1}•••")
	t = inviteRe.ReplaceAllString(t, "${1}•••")
	if len(t) > 8000 {
		t = t[:8000] + "…"
	}
	return t
}

// RecordIncoming logs a message a person sent to the bot.
func (s *Service) RecordIncoming(ctx context.Context, chatID int64, p Party, text string, tgMsgID int64) (int64, error) {
	text = MaskForLog(text)
	var id int64
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `INSERT INTO telegram_chats (chat_id, telegram_user_id, username, display_name, user_id, contact_id, last_message_at, last_text, last_direction)
			VALUES ($1,$2,$3,$4,$5,$6,now(),$7,'IN')
			ON CONFLICT (chat_id) DO UPDATE SET telegram_user_id=EXCLUDED.telegram_user_id, username=EXCLUDED.username,
			  display_name=EXCLUDED.display_name, user_id=EXCLUDED.user_id, contact_id=EXCLUDED.contact_id,
			  last_message_at=now(), last_text=EXCLUDED.last_text, last_direction='IN'`,
			chatID, p.TelegramUserID, nullIfBlank(&p.Username), p.DisplayName, p.UserID, p.ContactID, preview(text)); err != nil {
			return err
		}
		return q.QueryRow(ctx, `INSERT INTO telegram_messages (chat_id, direction, sender, text, telegram_message_id) VALUES ($1,'IN','USER',$2,$3) RETURNING id`,
			chatID, text, tgMsgID).Scan(&id)
	})
	return id, err
}

type outgoing struct {
	Sender   string // BOT | AI | OWNER
	Status   string // SENT | DRAFT | FAILED
	Text     string
	SentBy   *uuid.UUID
	RunID    *uuid.UUID
	TgMsgID  int64
	Resolves bool // clears needs_reply
}

func (s *Service) recordOutgoing(ctx context.Context, chatID int64, o outgoing) (int64, error) {
	text := MaskForLog(o.Text)
	var id int64
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if o.Status == "SENT" {
			if _, err := q.Exec(ctx, `INSERT INTO telegram_chats (chat_id, last_message_at, last_text, last_direction) VALUES ($1, now(), $2, 'OUT')
				ON CONFLICT (chat_id) DO UPDATE SET last_message_at=now(), last_text=EXCLUDED.last_text, last_direction='OUT',
				needs_reply = CASE WHEN $3 THEN false ELSE telegram_chats.needs_reply END`, chatID, preview(text), o.Resolves); err != nil {
				return err
			}
		} else if _, err := q.Exec(ctx, `INSERT INTO telegram_chats (chat_id) VALUES ($1) ON CONFLICT DO NOTHING`, chatID); err != nil {
			return err
		}
		var tg *int64
		if o.TgMsgID != 0 {
			tg = &o.TgMsgID
		}
		return q.QueryRow(ctx, `INSERT INTO telegram_messages (chat_id, direction, sender, status, text, sent_by, ai_run_id, telegram_message_id)
			VALUES ($1,'OUT',$2,$3,$4,$5,$6,$7) RETURNING id`, chatID, o.Sender, o.Status, text, o.SentBy, o.RunID, tg).Scan(&id)
	})
	return id, err
}

// RecordBotMessage logs a message the bot itself sent (command replies, notifications).
func (s *Service) RecordBotMessage(ctx context.Context, chatID int64, text string, tgMsgID int64, failed bool) {
	st := "SENT"
	if failed {
		st = "FAILED"
	}
	if _, err := s.recordOutgoing(context.WithoutCancel(ctx), chatID, outgoing{Sender: "BOT", Status: st, Text: text, TgMsgID: tgMsgID}); err != nil {
		s.log.Warn("support: log outgoing message", "err", err)
	}
}

func preview(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return t
}

// deliver sends through the bot and logs the message.
func (s *Service) deliver(ctx context.Context, chatID int64, o outgoing) (int64, error) {
	if s.sender == nil {
		return 0, apperr.Unavailable("telegram_disabled", "Telegram-бот не подключён")
	}
	msgID, err := s.sender.Deliver(ctx, chatID, o.Text)
	if err != nil {
		o.Status = "FAILED"
		o.Resolves = false
		_, _ = s.recordOutgoing(context.WithoutCancel(ctx), chatID, o)
		return 0, apperr.Unavailable("telegram_send_failed", "Не удалось отправить сообщение в Telegram: "+err.Error())
	}
	o.TgMsgID = msgID
	o.Status = "SENT"
	return s.recordOutgoing(context.WithoutCancel(ctx), chatID, o)
}

// ---------- OWNER views ----------

type Chat struct {
	ChatID         int64      `db:"chat_id" json:"chat_id"`
	TelegramUserID *int64     `db:"telegram_user_id" json:"telegram_user_id"`
	Username       *string    `db:"username" json:"username"`
	DisplayName    string     `db:"display_name" json:"display_name"`
	UserID         *uuid.UUID `db:"user_id" json:"user_id"`
	ContactID      *uuid.UUID `db:"contact_id" json:"contact_id"`
	LastMessageAt  time.Time  `db:"last_message_at" json:"last_message_at"`
	LastText       string     `db:"last_text" json:"last_text"`
	LastDirection  string     `db:"last_direction" json:"last_direction"`
	NeedsReply     bool       `db:"needs_reply" json:"needs_reply"`
	OwnerReadAt    *time.Time `db:"owner_read_at" json:"owner_read_at"`
	CreatedAt      time.Time  `db:"created_at" json:"created_at"`
	Kind           string     `db:"kind" json:"kind"`
	UserName       *string    `db:"user_name" json:"user_name"`
	UserRole       *string    `db:"user_role" json:"user_role"`
	CustomerName   *string    `db:"customer_name" json:"customer_name"`
	ContactName    *string    `db:"contact_name" json:"contact_name"`
	Unread         int        `db:"unread" json:"unread"`
	Drafts         int        `db:"drafts" json:"drafts"`
}

const chatSelect = `SELECT c.chat_id, c.telegram_user_id, c.username, c.display_name, c.user_id, c.contact_id, c.last_message_at, c.last_text,
	c.last_direction, c.needs_reply, c.owner_read_at, c.created_at,
	CASE WHEN c.user_id IS NOT NULL THEN 'STAFF' WHEN c.contact_id IS NOT NULL THEN 'CUSTOMER' ELSE 'UNKNOWN' END AS kind,
	u.display_name AS user_name, u.role AS user_role, cu.name AS customer_name, cc.full_name AS contact_name,
	(SELECT count(*) FROM telegram_messages m WHERE m.chat_id=c.chat_id AND m.direction='IN'
	   AND (c.owner_read_at IS NULL OR m.created_at > c.owner_read_at))::int AS unread,
	(SELECT count(*) FROM telegram_messages m WHERE m.chat_id=c.chat_id AND m.status='DRAFT')::int AS drafts
	FROM telegram_chats c
	LEFT JOIN users u ON u.id=c.user_id
	LEFT JOIN customer_contacts cc ON cc.id=c.contact_id
	LEFT JOIN customers cu ON cu.id=cc.customer_id`

type ChatFilter struct {
	Kind   string // STAFF | CUSTOMER | UNKNOWN | NEEDS_REPLY | ""
	Query  string
	Limit  int
	Offset int
}

// Chats lists every Telegram conversation, newest first. OWNER only.
func (s *Service) Chats(ctx context.Context, f ChatFilter) ([]Chat, error) {
	if err := s.perms.RequireOwner(ctx, "conversations.view"); err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 100
	}
	where := []string{"EXISTS (SELECT 1 FROM telegram_messages m WHERE m.chat_id=c.chat_id)"}
	args := []any{}
	switch f.Kind {
	case "STAFF":
		where = append(where, "c.user_id IS NOT NULL")
	case "CUSTOMER":
		where = append(where, "c.user_id IS NULL AND c.contact_id IS NOT NULL")
	case "UNKNOWN":
		where = append(where, "c.user_id IS NULL AND c.contact_id IS NULL")
	case "NEEDS_REPLY":
		where = append(where, "(c.needs_reply OR EXISTS (SELECT 1 FROM telegram_messages m WHERE m.chat_id=c.chat_id AND m.status='DRAFT'))")
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, q)
		where = append(where, `(c.display_name ILIKE '%'||$1||'%' OR c.username ILIKE '%'||$1||'%' OR u.display_name ILIKE '%'||$1||'%'
			OR cu.name ILIKE '%'||$1||'%' OR cc.full_name ILIKE '%'||$1||'%' OR c.chat_id::text = $1
			OR EXISTS (SELECT 1 FROM telegram_messages m WHERE m.chat_id=c.chat_id AND m.text ILIKE '%'||$1||'%'))`)
	}
	args = append(args, f.Limit, f.Offset)
	sql := chatSelect + " WHERE " + strings.Join(where, " AND ") + " ORDER BY c.needs_reply DESC, c.last_message_at DESC LIMIT $" +
		strconv.Itoa(len(args)-1) + " OFFSET $" + strconv.Itoa(len(args))
	return database.CollectRows[Chat](s.db.Q(ctx).Query(ctx, sql, args...))
}

type ChatMessage struct {
	ID         int64      `db:"id" json:"id"`
	ChatID     int64      `db:"chat_id" json:"chat_id"`
	Direction  string     `db:"direction" json:"direction"`
	Sender     string     `db:"sender" json:"sender"`
	Status     string     `db:"status" json:"status"`
	Text       string     `db:"text" json:"text"`
	SentBy     *uuid.UUID `db:"sent_by" json:"sent_by"`
	SentByName *string    `db:"sent_by_name" json:"sent_by_name"`
	AIRunID    *uuid.UUID `db:"ai_run_id" json:"ai_run_id"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
}

type ChatView struct {
	Chat     Chat          `json:"chat"`
	Messages []ChatMessage `json:"messages"`
	HasMore  bool          `json:"has_more"`
}

// Conversation returns one chat with its messages (oldest first; before pages backwards). Reading
// marks the chat as read and is recorded in the audit log.
func (s *Service) Conversation(ctx context.Context, chatID, before int64, limit int) (*ChatView, error) {
	if err := s.perms.RequireOwner(ctx, "conversations.view"); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	c, err := database.CollectOne[Chat](s.db.Q(ctx).Query(ctx, chatSelect+" WHERE c.chat_id=$1", chatID))
	if err != nil {
		return nil, database.MapError(err)
	}
	if before <= 0 {
		before = 1<<62 - 1
	}
	msgs, err := database.CollectRows[ChatMessage](s.db.Q(ctx).Query(ctx, `SELECT m.id, m.chat_id, m.direction, m.sender, m.status, m.text, m.sent_by,
		u.display_name AS sent_by_name, m.ai_run_id, m.created_at
		FROM telegram_messages m LEFT JOIN users u ON u.id=m.sent_by
		WHERE m.chat_id=$1 AND m.id < $2 ORDER BY m.id DESC LIMIT $3`, chatID, before, limit+1))
	if err != nil {
		return nil, err
	}
	v := &ChatView{Chat: c}
	if len(msgs) > limit {
		v.HasMore, msgs = true, msgs[:limit]
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	v.Messages = msgs
	if v.Messages == nil {
		v.Messages = []ChatMessage{}
	}
	if _, err := s.db.Pool.Exec(ctx, `UPDATE telegram_chats SET owner_read_at=now() WHERE chat_id=$1`, chatID); err != nil {
		return nil, err
	}
	_, _ = s.audit.Log(ctx, "conversations.viewed", nil, "telegram_chat", chatID, nil)
	return v, nil
}

// Reply sends a message from the OWNER to the chat through the bot.
func (s *Service) Reply(ctx context.Context, chatID int64, text string) (*ChatMessage, error) {
	if err := s.perms.RequireOwner(ctx, "conversations.reply"); err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 3900 {
		return nil, apperr.Validation("text is required (up to 3900 characters)")
	}
	var exists bool
	_ = s.db.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_chats WHERE chat_id=$1)`, chatID).Scan(&exists)
	if !exists {
		return nil, apperr.NotFound("chat")
	}
	id, err := s.deliver(ctx, chatID, outgoing{Sender: "OWNER", Text: text, SentBy: actor.UserIDPtr(ctx), Resolves: true})
	if err != nil {
		return nil, err
	}
	_, _ = s.audit.Log(ctx, "conversations.replied", nil, "telegram_chat", chatID, map[string]any{"message_id": id})
	return s.message(ctx, id)
}

func (s *Service) message(ctx context.Context, id int64) (*ChatMessage, error) {
	m, err := database.CollectOne[ChatMessage](s.db.Q(ctx).Query(ctx, `SELECT m.id, m.chat_id, m.direction, m.sender, m.status, m.text, m.sent_by,
		u.display_name AS sent_by_name, m.ai_run_id, m.created_at FROM telegram_messages m LEFT JOIN users u ON u.id=m.sent_by WHERE m.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &m, nil
}

// SendDraft sends an AI draft (optionally edited by the OWNER) to the customer.
func (s *Service) SendDraft(ctx context.Context, msgID int64, edited *string) (*ChatMessage, error) {
	if err := s.perms.RequireOwner(ctx, "conversations.reply"); err != nil {
		return nil, err
	}
	m, err := s.message(ctx, msgID)
	if err != nil {
		return nil, err
	}
	if m.Status != "DRAFT" {
		return nil, apperr.Conflict("not_a_draft", "Это сообщение уже отправлено или отклонено")
	}
	text := m.Text
	if edited != nil && strings.TrimSpace(*edited) != "" {
		text = strings.TrimSpace(*edited)
	}
	if s.sender == nil {
		return nil, apperr.Unavailable("telegram_disabled", "Telegram-бот не подключён")
	}
	tgID, err := s.sender.Deliver(ctx, m.ChatID, text)
	if err != nil {
		return nil, apperr.Unavailable("telegram_send_failed", "Не удалось отправить сообщение в Telegram: "+err.Error())
	}
	masked := MaskForLog(text)
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `UPDATE telegram_messages SET status='SENT', text=$2, sent_by=$3, telegram_message_id=$4, created_at=now() WHERE id=$1`,
			msgID, masked, actor.UserIDPtr(ctx), tgID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE telegram_chats SET last_message_at=now(), last_text=$2, last_direction='OUT',
			needs_reply = EXISTS (SELECT 1 FROM telegram_messages WHERE chat_id=$1 AND status='DRAFT') WHERE chat_id=$1`, m.ChatID, preview(masked)); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "conversations.draft_sent", nil, "telegram_chat", m.ChatID, map[string]any{"message_id": msgID, "edited": text != m.Text})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.message(ctx, msgID)
}

func (s *Service) DiscardDraft(ctx context.Context, msgID int64) error {
	if err := s.perms.RequireOwner(ctx, "conversations.reply"); err != nil {
		return err
	}
	tag, err := s.db.Pool.Exec(ctx, `UPDATE telegram_messages SET status='DISCARDED' WHERE id=$1 AND status='DRAFT'`, msgID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("not_a_draft", "Это сообщение уже отправлено или отклонено")
	}
	_, _ = s.audit.Log(ctx, "conversations.draft_discarded", nil, "telegram_message", msgID, nil)
	return nil
}

// Resolve marks a chat as handled (no reply needed).
func (s *Service) Resolve(ctx context.Context, chatID int64) error {
	if err := s.perms.RequireOwner(ctx, "conversations.reply"); err != nil {
		return err
	}
	if _, err := s.db.Pool.Exec(ctx, `UPDATE telegram_chats SET needs_reply=false WHERE chat_id=$1`, chatID); err != nil {
		return err
	}
	_, _ = s.audit.Log(ctx, "conversations.resolved", nil, "telegram_chat", chatID, nil)
	return nil
}
