package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/approvals"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/auth"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customerapproval"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intake"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/requirements"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/serverdb"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/support"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/taskimages"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

type Deps struct {
	DB               *database.DB
	Log              *slog.Logger
	Audit            *audit.Service
	Perms            *permissions.Service
	Users            *users.Service
	Auth             *auth.Service
	Projects         *projects.Service
	Tasks            *tasks.Service
	CustomerApproval *customerapproval.Service
	Approvals        *approvals.Service
	AI               *ai.Service
	Support          *support.Service // nil-safe: conversation log and AI answers
	Intake           *intake.Service  // nil: free messages are not turned into tasks
	Requirements     *requirements.Service
	Investigations   *investigations.Service // nil: no investigations from chat
	ServerDB         *serverdb.Service       // nil: server databases are not read
	TaskImages       *taskimages.Service     // nil: pictures are not kept
	BaseURL          string
}

type Bot struct {
	d        Deps
	client   *Client
	mu       sync.Mutex
	username string
	lastPoll time.Time
	lastErr  string
	running  bool
	// pendingComments: customer contacts typing a comment for "changes requested"/"reject".
	// Contacts are not users, so this short-lived state is kept in memory.
	pendingComments map[int64]pendingComment
	limiter         map[int64][]time.Time
	drafts          map[int64]*draft // task proposals by Telegram user id
	contactAI       map[string]int   // AI classifications per contact and pictures per sender, per day
	pictures        map[int64]picture
	shots           map[int64][]ai.Image // pictures of the message being handled, by sender
}

type pendingComment struct {
	ApprovalID uuid.UUID
	Decision   string
	Expires    time.Time
}

func New(client *Client, d Deps) *Bot {
	return &Bot{d: d, client: client, pendingComments: map[int64]pendingComment{}, limiter: map[int64][]time.Time{},
		drafts: map[int64]*draft{}, contactAI: map[string]int{}, pictures: map[int64]picture{}, shots: map[int64][]ai.Image{}}
}

// Username returns the bot username (after Start), used to build invite links.
func (b *Bot) Username() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.username
}

// InviteLink builds the t.me deep link that redeems an invitation token.
func (b *Bot) InviteLink(token string) string {
	if u := b.Username(); u != "" {
		return "https://t.me/" + u + "?start=inv_" + token
	}
	return ""
}

// Health reports the poller state for /system/health.
func (b *Bot) Health() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	healthy := b.running && time.Since(b.lastPoll) < 2*time.Minute
	return map[string]any{"enabled": true, "running": b.running, "healthy": healthy, "bot_username": b.username,
		"last_poll_at": b.lastPoll, "last_error": b.lastErr}
}

// Init verifies the token (getMe) and switches the bot to long polling.
func (b *Bot) Init(ctx context.Context) error {
	me, err := b.client.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("telegram getMe failed: %w", err)
	}
	b.mu.Lock()
	b.username = me.Username
	b.mu.Unlock()
	_ = b.client.DeleteWebhook(ctx)
	return nil
}

// Run polls updates until ctx is cancelled. The offset is persisted so restarts do not re-process
// updates, and each update_id is recorded once (telegram_updates) for idempotency.
func (b *Bot) Run(ctx context.Context) {
	b.mu.Lock()
	b.running = true
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.running = false; b.mu.Unlock() }()
	for ctx.Err() == nil {
		var offset int64
		if err := b.d.DB.Pool.QueryRow(ctx, `SELECT next_offset FROM telegram_state WHERE id=1`).Scan(&offset); err != nil {
			b.fail(ctx, "read offset: "+err.Error(), 5*time.Second)
			continue
		}
		ups, err := b.client.GetUpdates(ctx, offset, 25)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := 5 * time.Second
			var ae *APIError
			if errors.As(err, &ae) {
				if ae.Code == 409 {
					wait = 30 * time.Second // another poller or webhook is active
				}
				if ae.RetryAfter > 0 {
					wait = time.Duration(ae.RetryAfter) * time.Second
				}
			}
			b.fail(ctx, err.Error(), wait)
			continue
		}
		b.mu.Lock()
		b.lastPoll, b.lastErr = time.Now(), ""
		b.mu.Unlock()
		for _, u := range groupAlbums(ups) {
			b.handleUpdate(ctx, u)
			if _, err := b.d.DB.Pool.Exec(ctx, `UPDATE telegram_state SET next_offset=$1, updated_at=now() WHERE id=1 AND next_offset < $1`, u.UpdateID+1); err != nil {
				b.d.Log.Error("telegram: save offset", "err", err)
			}
		}
	}
}

func (b *Bot) fail(ctx context.Context, msg string, wait time.Duration) {
	b.mu.Lock()
	b.lastErr = msg
	b.mu.Unlock()
	b.d.Log.Warn("telegram poll error", "err", msg)
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

func (b *Bot) handleUpdate(ctx context.Context, u Update) {
	kind, tgID := "other", int64(0)
	switch {
	case u.Message != nil && u.Message.From != nil:
		kind, tgID = "message", u.Message.From.ID
	case u.CallbackQuery != nil:
		kind, tgID = "callback", u.CallbackQuery.From.ID
	}
	tag, err := b.d.DB.Pool.Exec(ctx, `INSERT INTO telegram_updates (update_id, telegram_user_id, kind) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		u.UpdateID, tgID, kind)
	if err != nil {
		b.d.Log.Error("telegram: record update", "err", err)
		return
	}
	if tag.RowsAffected() == 0 {
		return // already processed
	}
	status, errText := "PROCESSED", ""
	func() {
		defer func() {
			if r := recover(); r != nil {
				status, errText = "FAILED", fmt.Sprint("panic: ", r)
			}
		}()
		hctx, cancel := context.WithTimeout(ctx, 150*time.Second)
		defer cancel()
		var herr error
		switch kind {
		case "message":
			herr = b.onMessage(hctx, u.Message)
		case "callback":
			herr = b.onCallback(hctx, u.CallbackQuery)
		default:
			status = "IGNORED"
		}
		if herr != nil {
			status, errText = "FAILED", herr.Error()
		}
	}()
	if status == "FAILED" {
		b.d.Log.Warn("telegram: update failed", "update_id", u.UpdateID, "err", errText)
	}
	_, _ = b.d.DB.Pool.Exec(ctx, `UPDATE telegram_updates SET status=$2, error=$3, processed_at=now() WHERE update_id=$1`, u.UpdateID, status, nullStr(errText))
}

func (b *Bot) allow(tgID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	var recent []time.Time
	for _, t := range b.limiter[tgID] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= 30 {
		b.limiter[tgID] = recent
		return false
	}
	b.limiter[tgID] = append(recent, now)
	return true
}

func (b *Bot) send(ctx context.Context, chatID int64, text string, kb *InlineKeyboard) error {
	m, err := b.client.SendMessage(ctx, chatID, text, kb)
	if b.d.Support != nil {
		var id int64
		if m != nil {
			id = m.MessageID
		}
		b.d.Support.RecordBotMessage(ctx, chatID, text, id, err != nil)
	}
	return err
}

// Deliver implements support.Sender: sends without logging (the support service logs the message
// with the right sender: AI, OWNER or BOT).
func (b *Bot) Deliver(ctx context.Context, chatID int64, text string) (int64, error) {
	m, err := b.client.SendMessage(ctx, chatID, text, nil)
	if err != nil {
		return 0, err
	}
	return m.MessageID, nil
}

// ---------- Messenger interfaces ----------

// SendText implements auth.Messenger and customerapproval.Messenger.
func (b *Bot) SendText(ctx context.Context, chatID int64, text string) error {
	return b.send(ctx, chatID, text, nil)
}

// SendNotification implements notifications.Sender: short text + Dashboard link (spec §25).
func (b *Bot) SendNotification(ctx context.Context, chatID int64, title, body, link string) error {
	text := title
	if body != "" {
		text += "\n\n" + body
	}
	if link != "" {
		text += "\n\n" + link
	}
	return b.send(ctx, chatID, text, nil)
}

// SendApprovalRequest implements customerapproval.Messenger: decision buttons for the customer contact.
func (b *Bot) SendApprovalRequest(ctx context.Context, chatID int64, approvalID uuid.UUID, text string) error {
	id := approvalID.String()
	return b.send(ctx, chatID, text, &InlineKeyboard{InlineKeyboard: [][]InlineButton{
		{{Text: "✅ Утвердить", CallbackData: "ca:a:" + id}},
		{{Text: "✏️ Нужны изменения", CallbackData: "ca:c:" + id}},
		{{Text: "❌ Отклонить", CallbackData: "ca:r:" + id}},
	}})
}

// ---------- messages ----------

func displayName(u *User) string {
	n := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if n == "" {
		n = u.Username
	}
	return n
}

func (b *Bot) userCtx(ctx context.Context, u *users.User) context.Context {
	var tg int64
	if u.TelegramID != nil {
		tg = *u.TelegramID
	}
	return actor.With(ctx, &actor.Actor{Kind: actor.KindUser, UserID: u.ID, Role: u.Role, Name: u.DisplayName, TelegramID: tg, Channel: actor.ChannelTelegram})
}

func (b *Bot) onMessage(ctx context.Context, m *Message) error {
	if m.Chat.Type != "private" {
		return nil // the bot works only in private chats (no data leaks into groups)
	}
	from := m.From
	chat := m.Chat.ID
	if !b.allow(from.ID) {
		return nil
	}
	text := strings.TrimSpace(m.Text)
	cmd, arg := splitCommand(text)

	if cmd == "/start" && strings.HasPrefix(arg, "inv_") {
		return b.redeem(ctx, chat, from, strings.TrimPrefix(arg, "inv_"))
	}
	u, err := b.d.Users.ByTelegramID(ctx, from.ID)
	registered := err == nil && u.Status == "ACTIVE"

	// Every message is logged for the OWNER (secrets and one-time codes are masked).
	party := support.Party{TelegramUserID: from.ID, Username: from.Username, DisplayName: displayName(from)}
	var inMsgID int64
	if b.d.Support != nil {
		if registered {
			party.UserID = &u.ID
		} else {
			party.ContactID = b.d.Support.ContactByTelegram(ctx, from.ID)
		}
		logged := text
		if logged == "" && m.Caption != "" {
			logged = "[вложение] " + m.Caption
		} else if logged == "" {
			logged = "[вложение или стикер]"
		}
		if inMsgID, err = b.d.Support.RecordIncoming(ctx, chat, party, logged, m.MessageID); err != nil {
			b.d.Log.Warn("telegram: log incoming message", "err", err)
		}
	}

	// Customer contact typing a comment for a decision.
	if pc, ok := b.takePendingComment(from.ID); ok && cmd == "" {
		return b.decideCustomer(ctx, chat, from.ID, pc.ApprovalID, pc.Decision, text, 0)
	}
	if cmd == "/cancel" {
		b.mu.Lock()
		delete(b.pendingComments, from.ID)
		delete(b.drafts, from.ID)
		b.mu.Unlock()
	}

	// Pictures are read only for staff and known customer contacts.
	if registered || party.ContactID != nil {
		var userID *uuid.UUID
		mctx := actor.System(ctx)
		if registered {
			userID, mctx = &u.ID, b.userCtx(ctx, u)
		}
		var handled bool
		if text, handled, err = b.readMedia(mctx, m, userID, text); handled || err != nil {
			return err
		}
		if cmd == "" {
			cmd, arg = splitCommand(text)
		}
	}

	if !registered {
		// A customer (or anyone, if the OWNER allowed it) asking a question: the AI answers from the
		// services knowledge base, or the question goes to the OWNER.
		if cmd == "" && text != "" && b.d.Support != nil && party.ContactID != nil {
			if handled, err := b.answerDraft(ctx, chat, from.ID, nil, text); handled || err != nil {
				return err
			}
			if handled, err := b.contactMessage(ctx, chat, from.ID, *party.ContactID, text); handled || err != nil {
				return err
			}
		}
		if cmd == "" && text != "" && b.d.Support != nil {
			handled, err := b.d.Support.HandleQuestion(ctx, chat, party, text, inMsgID)
			if handled || err != nil {
				return err
			}
		}
		if cmd == "/start" || cmd == "/approvals" || cmd == "/help" || cmd == "" {
			n, _ := b.customerApprovals(ctx, chat, from.ID)
			if n > 0 {
				return nil
			}
		}
		if (cmd == "/start" || cmd == "/help") && b.d.Support != nil && b.d.Support.CanAsk(ctx, party) {
			return b.send(ctx, chat, "Здравствуйте! Я помощник поддержки. Напишите ваш вопрос о наших сервисах одним сообщением — я отвечу или передам его менеджеру.", nil)
		}
		if cmd != "" && cmd != "/start" {
			b.d.Audit.DeniedTelegram(ctx, from.ID, "telegram.command:"+cmd)
		}
		return b.send(ctx, chat, fmt.Sprintf("Здравствуйте! Вы не зарегистрированы в системе.\n\nВаш Telegram ID: %d\n\n"+
			"Чтобы получить доступ, попросите владельца системы отправить вам приглашение.\n"+
			"Если вы владелец: укажите OWNER_TELEGRAM_ID=%d в файле .env и перезапустите сервер.", from.ID, from.ID), nil)
	}
	uctx := b.userCtx(ctx, u)
	switch cmd {
	case "/start", "/help":
		return b.send(ctx, chat, helpText(u), nil)
	case "/bug":
		return b.startDialog(uctx, chat, u, "BUG")
	case "/feature":
		return b.startDialog(uctx, chat, u, "FEATURE")
	case "/task":
		return b.startDialog(uctx, chat, u, "MAINTENANCE")
	case "/cancel":
		if c, _ := b.activeConv(uctx, u.ID); c != nil {
			_ = b.endConv(uctx, c.ID, "CANCELLED")
			return b.send(ctx, chat, "Диалог отменён.", nil)
		}
		return b.send(ctx, chat, "Нет активного диалога.", nil)
	case "/my":
		return b.myTasks(uctx, chat)
	case "/status":
		return b.taskStatus(uctx, chat, arg)
	case "/login":
		link, err := b.d.Auth.CreateLoginLink(uctx, u.ID, 10*time.Minute)
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			return b.send(ctx, chat, "Вход закрыт: "+ae.Message+".", nil)
		}
		if err != nil {
			return err
		}
		return b.send(ctx, chat, "Одноразовая ссылка для входа в Dashboard (действует 10 минут, никому её не пересылайте):\n"+link, nil)
	case "/approvals":
		n, err := b.customerApprovals(ctx, chat, from.ID)
		if err != nil {
			return err
		}
		return b.technicalApprovals(uctx, chat, n)
	case "/budget":
		return b.budget(uctx, chat)
	case "/ask":
		if arg == "" {
			return b.send(ctx, chat, "Напишите вопрос после команды, например: /ask Сколько стоит тариф Стандарт?", nil)
		}
		if b.d.Support != nil {
			if handled, err := b.d.Support.HandleQuestion(uctx, chat, party, arg, inMsgID); handled || err != nil {
				return err
			}
		}
		return b.send(ctx, chat, "AI-ответы по сервисам выключены или база знаний пуста. Настройка: Dashboard → Сервисы.", nil)
	case "":
		if handled, err := b.addendum(uctx, m, text); handled || err != nil {
			return err
		}
		if c, _ := b.activeConv(uctx, u.ID); c != nil {
			return b.dialogInput(uctx, chat, u, c, text)
		}
		if text != "" {
			if handled, err := b.answerDraft(uctx, chat, from.ID, &u.ID, text); handled || err != nil {
				return err
			}
			if handled, err := b.staffMessage(uctx, chat, from.ID, u, text); handled || err != nil {
				return err
			}
		}
		if text != "" && b.d.Support != nil {
			if handled, err := b.d.Support.HandleQuestion(uctx, chat, party, text, inMsgID); handled || err != nil {
				return err
			}
		}
		return b.send(ctx, chat, "Не понял сообщение. Опишите, что нужно сделать, одним сообщением или используйте /help.", nil)
	default:
		return b.send(ctx, chat, "Неизвестная команда. Список команд: /help", nil)
	}
}

func splitCommand(text string) (string, string) {
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	parts := strings.SplitN(text, " ", 2)
	cmd := strings.ToLower(parts[0])
	if i := strings.Index(cmd, "@"); i > 0 {
		cmd = cmd[:i]
	}
	arg := ""
	if len(parts) == 2 {
		arg = strings.TrimSpace(parts[1])
	}
	return cmd, arg
}

func helpText(u *users.User) string {
	return "Здравствуйте, " + u.DisplayName + "!\n\nНапишите обычным сообщением, что нужно сделать: я определю проект и систему и предложу создать задачу.\n\nКоманды:\n" +
		"/bug — сообщить об ошибке\n/feature — новая функция\n/task — общая задача\n" +
		"Дополнить задачу: ответьте на сообщение о ней или начните с номера, например «CRM-2: то же самое на другом уроке».\n" +
		"/my — мои задачи\n/status KEY-42 — статус задачи\n/approvals — ожидающие согласования\n" +
		"/ask вопрос — спросить AI о наших сервисах\n/budget — AI-бюджет\n/login — ссылка для входа в Dashboard\n/cancel — прервать диалог\n/help — справка"
}

func (b *Bot) redeem(ctx context.Context, chat int64, from *User, token string) error {
	u, err := b.d.Users.Redeem(actor.System(ctx), token, from.ID, from.Username, displayName(from))
	if err != nil {
		b.d.Audit.DeniedTelegram(ctx, from.ID, "invitation.redeem")
		msg := "Приглашение недействительно или истекло. Попросите новое приглашение."
		if apperr.Is(err, "already_registered") {
			msg = "Этот Telegram уже зарегистрирован в системе, приглашение вам не нужно. Напишите /help."
		}
		return b.send(ctx, chat, msg, nil)
	}
	return b.send(ctx, chat, "Приглашение принято. Добро пожаловать!\n\n"+helpText(u), nil)
}

// ---------- customer approvals ----------

func (b *Bot) customerApprovals(ctx context.Context, chat, tgID int64) (int, error) {
	list, err := b.d.CustomerApproval.PendingForTelegram(ctx, tgID)
	if err != nil {
		return 0, err
	}
	for _, a := range list {
		text := fmt.Sprintf("Ожидает вашего решения: ТЗ «%s», версия %d\nЗаказчик: %s\nОтправлено: %s\nКонтрольная сумма документа: %s…",
			a.SpecTitle, a.VersionNumber, a.CustomerName, a.SubmittedAt.Format("02.01.2006 15:04 MST"), short(a.DocumentHashHex, 16))
		if err := b.SendApprovalRequest(ctx, chat, a.ID, text); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

func short(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (b *Bot) takePendingComment(tgID int64) (pendingComment, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pc, ok := b.pendingComments[tgID]
	if ok {
		delete(b.pendingComments, tgID)
		if time.Now().After(pc.Expires) {
			return pendingComment{}, false
		}
	}
	return pc, ok
}

func (b *Bot) decideCustomer(ctx context.Context, chat, tgID int64, approvalID uuid.UUID, decision, comment string, msgID int64) error {
	a, err := b.d.CustomerApproval.DecideByTelegram(ctx, approvalID, tgID, customerapproval.DecisionInput{Decision: decision, Comment: comment})
	if err != nil {
		msg := "Не удалось записать решение."
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			msg += " " + ae.Message
		}
		return b.send(ctx, chat, msg, nil)
	}
	if msgID != 0 {
		_ = b.client.RemoveKeyboard(ctx, chat, msgID)
	}
	txt := map[string]string{"APPROVED": "✅ ТЗ утверждено. Спасибо! Решение зафиксировано.",
		"CHANGES_REQUESTED": "✏️ Замечания переданы команде. Вы получите новую версию ТЗ.",
		"REJECTED":          "❌ ТЗ отклонено. Решение зафиксировано."}[a.Status]
	return b.send(ctx, chat, fmt.Sprintf("%s\nТЗ «%s», версия %d.", txt, a.SpecTitle, a.VersionNumber), nil)
}

// ---------- callbacks ----------

func (b *Bot) onCallback(ctx context.Context, q *CallbackQuery) error {
	if !b.allow(q.From.ID) {
		return b.client.AnswerCallback(ctx, q.ID, "Слишком много запросов")
	}
	parts := strings.SplitN(q.Data, ":", 3)
	var chat, msgID int64
	if q.Message != nil {
		chat, msgID = q.Message.Chat.ID, q.Message.MessageID
		if q.Message.Chat.Type != "private" {
			return b.client.AnswerCallback(ctx, q.ID, "")
		}
	}
	if len(parts) < 2 {
		return b.client.AnswerCallback(ctx, q.ID, "")
	}
	switch parts[0] {
	case "ca": // customer approval
		if len(parts) != 3 {
			return b.client.AnswerCallback(ctx, q.ID, "")
		}
		id, err := uuid.Parse(parts[2])
		if err != nil {
			return b.client.AnswerCallback(ctx, q.ID, "")
		}
		a, err := b.d.CustomerApproval.ForTelegram(ctx, id, q.From.ID)
		if err != nil {
			b.d.Audit.DeniedTelegram(ctx, q.From.ID, "customer_approval.callback")
			return b.client.AnswerCallback(ctx, q.ID, "Согласование не найдено")
		}
		if a.Status != "PENDING" {
			_ = b.client.AnswerCallback(ctx, q.ID, "Решение уже принято")
			return b.client.RemoveKeyboard(ctx, chat, msgID)
		}
		_ = b.client.AnswerCallback(ctx, q.ID, "")
		switch parts[1] {
		case "a": // ask for explicit confirmation of the exact version
			return b.send(ctx, chat, fmt.Sprintf("Подтвердите утверждение ТЗ «%s», версия %d (контрольная сумма %s…).\n"+
				"После утверждения документ фиксируется и передаётся в разработку.", a.SpecTitle, a.VersionNumber, short(a.DocumentHashHex, 16)),
				&InlineKeyboard{InlineKeyboard: [][]InlineButton{{{Text: "✅ Да, утверждаю", CallbackData: "ca:A:" + id.String()}, {Text: "Отмена", CallbackData: "ca:x:" + id.String()}}}})
		case "A":
			return b.decideCustomer(ctx, chat, q.From.ID, id, customerapproval.DecisionApprove, "", msgID)
		case "x":
			return b.client.RemoveKeyboard(ctx, chat, msgID)
		case "c", "r":
			dec := customerapproval.DecisionRequestChanges
			prompt := "Опишите, что нужно изменить, одним сообщением (или /cancel)."
			if parts[1] == "r" {
				dec, prompt = customerapproval.DecisionReject, "Укажите причину отклонения одним сообщением (или /cancel)."
			}
			b.mu.Lock()
			b.pendingComments[q.From.ID] = pendingComment{ApprovalID: id, Decision: dec, Expires: time.Now().Add(30 * time.Minute)}
			b.mu.Unlock()
			return b.send(ctx, chat, prompt, nil)
		}
		return nil
	case "in": // proposal from a free message
		if len(parts) != 3 {
			return b.client.AnswerCallback(ctx, q.ID, "")
		}
		_ = b.client.AnswerCallback(ctx, q.ID, "")
		return b.draftCallback(ctx, chat, msgID, q.From.ID, parts[1], parts[2])
	case "cv": // task dialog
		u, err := b.d.Users.ByTelegramID(ctx, q.From.ID)
		if err != nil || u.Status != "ACTIVE" {
			return b.client.AnswerCallback(ctx, q.ID, "Нет доступа")
		}
		_ = b.client.AnswerCallback(ctx, q.ID, "")
		uctx := b.userCtx(ctx, u)
		c, err := b.activeConv(uctx, u.ID)
		if err != nil || c == nil {
			return b.client.RemoveKeyboard(ctx, chat, msgID)
		}
		_ = b.client.RemoveKeyboard(ctx, chat, msgID)
		return b.dialogCallback(uctx, chat, u, c, parts[1:])
	}
	return b.client.AnswerCallback(ctx, q.ID, "")
}

// ---------- task dialogs (/bug, /feature, /task) ----------

type conv struct {
	ID    uuid.UUID
	State dialogState
}

type dialogState struct {
	Type        string     `json:"type"`
	Step        string     `json:"step"`
	ProjectID   *uuid.UUID `json:"project_id,omitempty"`
	ProjectName string     `json:"project_name,omitempty"`
	Title       string     `json:"title,omitempty"`
	Description string     `json:"description,omitempty"`
	Expected    string     `json:"expected,omitempty"`
	Actual      string     `json:"actual,omitempty"`
}

func (b *Bot) activeConv(ctx context.Context, userID uuid.UUID) (*conv, error) {
	q := b.d.DB.Q(ctx)
	_, _ = q.Exec(ctx, `UPDATE conversations SET status='EXPIRED' WHERE user_id=$1 AND status='ACTIVE' AND expires_at <= now()`, userID)
	var c conv
	var raw []byte
	err := q.QueryRow(ctx, `SELECT id, state FROM conversations WHERE user_id=$1 AND channel='TELEGRAM' AND status='ACTIVE'`, userID).Scan(&c.ID, &raw)
	if database.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &c.State); err != nil {
		return nil, err
	}
	return &c, nil
}

func (b *Bot) saveConv(ctx context.Context, c *conv) error {
	_, err := b.d.DB.Q(ctx).Exec(ctx, `UPDATE conversations SET state=$2, expires_at=now() + interval '30 minutes' WHERE id=$1`, c.ID, c.State)
	return err
}

func (b *Bot) endConv(ctx context.Context, id uuid.UUID, status string) error {
	_, err := b.d.DB.Q(ctx).Exec(ctx, `UPDATE conversations SET status=$2 WHERE id=$1`, id, status)
	return err
}

var dialogNames = map[string]string{"BUG": "Сообщение об ошибке", "FEATURE": "Новая функция", "MAINTENANCE": "Общая задача"}

func (b *Bot) startDialog(ctx context.Context, chat int64, u *users.User, typ string) error {
	all, err := b.d.Projects.List(ctx, "ACTIVE")
	if err != nil {
		return err
	}
	var allowed []projects.Project
	for _, p := range all {
		if ok, _ := b.d.Perms.Has(ctx, permissions.CreateTasks, &p.ID); ok {
			allowed = append(allowed, p)
		}
	}
	if len(allowed) == 0 {
		b.d.Audit.DeniedTelegram(ctx, actor.From(ctx).TelegramID, "telegram.create_task")
		return b.send(ctx, chat, "У вас нет проектов, в которых можно создавать задачи.", nil)
	}
	q := b.d.DB.Q(ctx)
	if _, err := q.Exec(ctx, `UPDATE conversations SET status='CANCELLED' WHERE user_id=$1 AND channel='TELEGRAM' AND status='ACTIVE'`, u.ID); err != nil {
		return err
	}
	c := &conv{State: dialogState{Type: typ, Step: "project"}}
	if len(allowed) == 1 {
		c.State.ProjectID, c.State.ProjectName, c.State.Step = &allowed[0].ID, allowed[0].Name, "title"
	}
	if err := q.QueryRow(ctx, `INSERT INTO conversations (user_id, chat_id, kind, state, expires_at) VALUES ($1,$2,$3,$4, now() + interval '30 minutes') RETURNING id`,
		u.ID, chat, "CREATE_"+typ, c.State).Scan(&c.ID); err != nil {
		return err
	}
	head := dialogNames[typ] + ". В любой момент: /cancel.\n\n"
	if c.State.Step == "title" {
		return b.send(ctx, chat, head+"Проект: "+c.State.ProjectName+"\nВведите краткий заголовок:", nil)
	}
	var rows [][]InlineButton
	for i, p := range allowed {
		if i >= 20 {
			break
		}
		rows = append(rows, []InlineButton{{Text: p.Key + " — " + p.Name, CallbackData: "cv:p:" + p.ID.String()}})
	}
	return b.send(ctx, chat, head+"Выберите проект:", &InlineKeyboard{InlineKeyboard: rows})
}

func (b *Bot) dialogCallback(ctx context.Context, chat int64, u *users.User, c *conv, parts []string) error {
	switch {
	case len(parts) == 2 && parts[0] == "p" && c.State.Step == "project":
		id, err := uuid.Parse(parts[1])
		if err != nil {
			return nil
		}
		p, err := b.d.Projects.Get(ctx, id)
		if err != nil {
			return b.send(ctx, chat, "Проект недоступен.", nil)
		}
		c.State.ProjectID, c.State.ProjectName, c.State.Step = &p.ID, p.Name, "title"
		if err := b.saveConv(ctx, c); err != nil {
			return err
		}
		return b.send(ctx, chat, "Проект: "+p.Name+"\nВведите краткий заголовок:", nil)
	case parts[0] == "ok" && c.State.Step == "confirm":
		return b.createTask(ctx, chat, c)
	case parts[0] == "no":
		_ = b.endConv(ctx, c.ID, "CANCELLED")
		return b.send(ctx, chat, "Создание отменено.", nil)
	}
	return nil
}

func (b *Bot) dialogInput(ctx context.Context, chat int64, u *users.User, c *conv, text string) error {
	if text == "" {
		return b.send(ctx, chat, "Пришлите текст. Файлы и скриншоты можно приложить к задаче в Dashboard.", nil)
	}
	st := &c.State
	next := ""
	switch st.Step {
	case "project":
		return b.send(ctx, chat, "Выберите проект кнопкой выше или /cancel.", nil)
	case "title":
		if len([]rune(text)) > 300 {
			return b.send(ctx, chat, "Заголовок слишком длинный (максимум 300 символов). Введите короче:", nil)
		}
		st.Title, st.Step = text, "description"
		next = map[string]string{"BUG": "Опишите проблему и шаги воспроизведения:", "FEATURE": "Опишите, что нужно сделать и зачем:",
			"MAINTENANCE": "Опишите задачу:"}[st.Type]
	case "description":
		st.Description = text
		if st.Type == "BUG" || st.Type == "FEATURE" {
			st.Step, next = "expected", "Какой результат ожидается?"
		} else {
			st.Step = "confirm"
		}
	case "expected":
		st.Expected = text
		if st.Type == "BUG" {
			st.Step, next = "actual", "Что происходит фактически?"
		} else {
			st.Step = "confirm"
		}
	case "actual":
		st.Actual, st.Step = text, "confirm"
	case "confirm":
		return b.send(ctx, chat, "Подтвердите создание кнопкой выше или /cancel.", nil)
	}
	if err := b.saveConv(ctx, c); err != nil {
		return err
	}
	if st.Step != "confirm" {
		return b.send(ctx, chat, next, nil)
	}
	summary := fmt.Sprintf("Проверьте:\n\nТип: %s\nПроект: %s\nЗаголовок: %s\n\n%s", dialogNames[st.Type], st.ProjectName, st.Title, composeDescription(st))
	return b.send(ctx, chat, summary, &InlineKeyboard{InlineKeyboard: [][]InlineButton{{{Text: "✅ Создать", CallbackData: "cv:ok"}, {Text: "Отмена", CallbackData: "cv:no"}}}})
}

func composeDescription(st *dialogState) string {
	var sb strings.Builder
	sb.WriteString(st.Description)
	if st.Expected != "" {
		sb.WriteString("\n\nОжидаемый результат:\n" + st.Expected)
	}
	if st.Actual != "" {
		sb.WriteString("\n\nФактический результат:\n" + st.Actual)
	}
	return sb.String()
}

func (b *Bot) createTask(ctx context.Context, chat int64, c *conv) error {
	st := c.State
	t, dups, err := b.d.Tasks.Create(ctx, tasks.CreateInput{ProjectID: *st.ProjectID, Title: st.Title, Description: composeDescription(&st),
		Type: st.Type, SourceChannel: "TELEGRAM", IdempotencyKey: "tg-conv:" + c.ID.String()})
	if err != nil {
		msg := "Не удалось создать задачу."
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			msg += " " + ae.Message
		}
		return b.send(ctx, chat, msg, nil)
	}
	_ = b.endConv(ctx, c.ID, "COMPLETED")
	msg := fmt.Sprintf("Задача создана: %s — %s\nСтатус: %s\n%s/tasks/%s", t.Key, t.Title, t.Status, b.d.BaseURL, t.ID)
	if len(dups) > 0 {
		msg += "\n\nПохожие задачи:"
		for i, d := range dups {
			if i >= 3 {
				break
			}
			msg += fmt.Sprintf("\n• %s — %s (%s)", d.Key, d.Title, d.Status)
		}
	}
	return b.send(ctx, chat, msg, nil)
}

// ---------- read commands ----------

func (b *Bot) myTasks(ctx context.Context, chat int64) error {
	list, err := b.d.Tasks.List(ctx, tasks.ListFilter{Mine: true, Limit: 15})
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return b.send(ctx, chat, "У вас нет задач.", nil)
	}
	var sb strings.Builder
	sb.WriteString("Ваши задачи:\n")
	for _, t := range list {
		fmt.Fprintf(&sb, "\n%s [%s] %s — %s", t.Key, t.Priority, t.Title, t.Status)
	}
	sb.WriteString("\n\n" + b.d.BaseURL + "/tasks")
	return b.send(ctx, chat, sb.String(), nil)
}

func (b *Bot) taskStatus(ctx context.Context, chat int64, key string) error {
	key = strings.ToUpper(strings.TrimSpace(key))
	if key == "" {
		return b.send(ctx, chat, "Укажите ключ задачи, например: /status ATT-42", nil)
	}
	t, err := b.d.Tasks.GetByKey(ctx, key)
	if err != nil {
		return b.send(ctx, chat, "Задача не найдена.", nil)
	}
	return b.send(ctx, chat, fmt.Sprintf("%s — %s\nТип: %s, приоритет: %s\nСтатус: %s\n%s/tasks/%s", t.Key, t.Title, t.Type, t.Priority, t.Status, b.d.BaseURL, t.ID), nil)
}

func (b *Bot) technicalApprovals(ctx context.Context, chat int64, customerCount int) error {
	ok, _ := b.d.Perms.Has(ctx, permissions.ApproveChanges, nil)
	if !ok {
		if customerCount == 0 {
			return b.send(ctx, chat, "Нет ожидающих согласований.", nil)
		}
		return nil
	}
	list, err := b.d.Approvals.List(ctx, approvals.ListFilter{Status: "PENDING", Limit: 10})
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if customerCount == 0 {
			return b.send(ctx, chat, "Нет ожидающих согласований.", nil)
		}
		return nil
	}
	var sb strings.Builder
	sb.WriteString("Технические согласования (решение — в Dashboard):\n")
	for _, a := range list {
		fmt.Fprintf(&sb, "\n[%s] %s — %s\n%s/approvals/%s\n", a.RiskLevel, a.ActionType, a.Summary, b.d.BaseURL, a.ID)
	}
	return b.send(ctx, chat, sb.String(), nil)
}

func (b *Bot) budget(ctx context.Context, chat int64) error {
	st := b.d.AI.Status(ctx)
	head := "AI: " + st.Mode
	if st.Reason != "" {
		head += " (" + st.Reason + ")"
	}
	v, err := b.d.AI.Budget(ctx)
	if err != nil {
		if apperr.As(err) != nil && apperr.As(err).Status == 403 {
			return b.send(ctx, chat, head+"\nНет права просмотра расходов AI.", nil)
		}
		return err
	}
	msg := fmt.Sprintf("%s\n\nБюджет %s: $%.2f\nИзрасходовано: $%.2f\nВ резерве: $%.4f\nОстаток: $%.2f (%.1f%% использовано)",
		head, v.Period.PeriodStart.Format("01.2006"), ai.USD(v.Period.TotalLimit), ai.USD(v.Period.Spent), ai.USD(v.Period.Reserved),
		ai.USD(v.Remaining), v.UsedPercent)
	for _, a := range v.Allocations {
		msg += fmt.Sprintf("\n• %s: $%.2f из $%.2f", a.Category, ai.USD(a.Spent), ai.USD(a.Limit))
	}
	return b.send(ctx, chat, msg+"\n\n"+b.d.BaseURL+"/ai", nil)
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
