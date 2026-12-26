package telegram

// Free-form messages: the bot works like a chat. It recognises a task, shows where it belongs and
// creates it only after the sender presses a button. Staff get a task; customer contacts get a
// customer request in one of their own projects.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intake"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/requirements"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

const (
	draftTTL          = 30 * time.Minute
	minTaskRunes      = 15 // shorter messages are never offered as a task without AI
	contactDailyLimit = 30 // AI classifications per customer contact per day
	maxClarifyRounds  = 3  // after this the sender may create with the questions still open
)

// draft is a proposal waiting for the sender's button. Kept in memory: after a restart the sender
// just sends the message again.
type draft struct {
	ID        string
	Text      string
	Result    intake.Result
	Projects  []intake.Project
	ContactID *uuid.UUID // set for a customer request
	Expires   time.Time
	Asking    bool // waiting for answers: the next message is added to this draft
	Round     int  // answered rounds of questions
	Choosing  bool // the sender asked for the list of other projects
	Plan      *intake.Plan
	UserID    *uuid.UUID // staff sender
	// Investigated marks a case the bot has already looked into: it can also be recorded as resolved.
	Investigated bool
	Images       []ai.Image // screenshots to keep with the task
}

var typeNames = map[string]string{"BUG": "ошибка", "FEATURE": "новая функция", "MAINTENANCE": "общая задача"}

// staffProjects returns the active projects the user may create tasks in.
func (b *Bot) staffProjects(ctx context.Context) ([]intake.Project, error) {
	all, err := b.d.Projects.List(ctx, "ACTIVE")
	if err != nil {
		return nil, err
	}
	var out []intake.Project
	for _, p := range all {
		if ok, _ := b.d.Perms.Has(ctx, permissions.CreateTasks, &p.ID); ok {
			out = append(out, intake.Project{ID: p.ID, Key: p.Key, Name: p.Name, Description: p.Description, Stack: p.TechStack})
		}
	}
	return out, nil
}

// contactProjects returns the active projects linked to the contact's customer.
func (b *Bot) contactProjects(ctx context.Context, contactID uuid.UUID) ([]intake.Project, error) {
	rows, err := b.d.DB.Pool.Query(ctx, `SELECT p.id, p.key, p.name FROM customer_contacts c
		JOIN project_customers pc ON pc.customer_id=c.customer_id JOIN projects p ON p.id=pc.project_id
		WHERE c.id=$1 AND p.status='ACTIVE' ORDER BY p.name`, contactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []intake.Project
	for rows.Next() {
		var p intake.Project
		if err := rows.Scan(&p.ID, &p.Key, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// staffMessage handles a free message from a registered user. false means "not a task": the caller
// continues with the usual question flow.
func (b *Bot) staffMessage(ctx context.Context, chat, tgID int64, u *users.User, text string) (bool, error) {
	if b.d.Intake == nil || len([]rune(text)) < minTaskRunes {
		return false, nil
	}
	projects, err := b.staffProjects(ctx)
	if err != nil {
		return false, err
	}
	if len(projects) == 0 {
		return true, b.send(ctx, chat, "Не могу оформить задачу: нет ни одного активного проекта.\n"+
			"Создайте проект или восстановите из архива: "+b.d.BaseURL+"/projects — затем пришлите сообщение ещё раз.", nil)
	}
	res, err := b.d.Intake.Analyze(ctx, text, projects, true, &u.ID)
	if err != nil {
		b.d.Log.Warn("telegram: intake without AI", "err", err)
		// Without AI: offer the message as a task, unless it looks like a question.
		if strings.HasSuffix(text, "?") {
			return false, nil
		}
		res = &intake.Result{Intent: intake.IntentTask, Type: "MAINTENANCE", Priority: "P3", Title: intake.TitleFrom(text)}
		if len(projects) == 1 {
			res.ProjectID = &projects[0].ID
		}
	}
	// Questions and cases are answered, not filed as tasks.
	if res.Intent == intake.IntentInvestigate || res.Intent == intake.IntentQuestion {
		if m := amoLeadRe.FindStringSubmatch(text); m != nil && b.d.Investigations != nil {
			return true, b.investigate(ctx, chat, tgID, u, text, *res, projects, m[1], m[2])
		}
		return true, b.answerCase(ctx, chat, tgID, u, text, *res, projects)
	}
	if res.Intent != intake.IntentTask {
		return false, nil
	}
	return true, b.propose(ctx, chat, tgID, &draft{Text: text, Result: *res, Projects: projects, UserID: &u.ID})
}

// contactMessage handles a free message from a customer contact.
func (b *Bot) contactMessage(ctx context.Context, chat, tgID int64, contactID uuid.UUID, text string) (bool, error) {
	if b.d.Intake == nil || b.d.Requirements == nil || len([]rune(text)) < minTaskRunes {
		return false, nil
	}
	projects, err := b.contactProjects(ctx, contactID)
	if err != nil || len(projects) == 0 {
		return false, err
	}
	if !b.allowContactAI(tgID) {
		return false, nil
	}
	res, err := b.d.Intake.Analyze(actor.System(ctx), text, projects, false, nil)
	if err != nil {
		b.d.Log.Warn("telegram: intake for contact without AI", "err", err)
		return false, nil // the question flow forwards the message to the OWNER
	}
	if res.Intent != intake.IntentTask {
		return false, nil
	}
	return true, b.propose(ctx, chat, tgID, &draft{Text: text, Result: *res, Projects: projects, ContactID: &contactID})
}

func (b *Bot) allowContactAI(tgID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strconv.FormatInt(tgID, 10) + time.Now().Format(":2006-01-02")
	if b.contactAI[key] >= contactDailyLimit {
		return false
	}
	b.contactAI[key]++
	return true
}

func (b *Bot) propose(ctx context.Context, chat, tgID int64, d *draft) error {
	d.ID, d.Expires = uuid.NewString(), time.Now().Add(draftTTL)
	d.Images = b.shots[tgID]
	b.mu.Lock()
	b.drafts[tgID] = d
	b.mu.Unlock()
	b.plan(ctx, chat, d)
	return b.askOrShow(ctx, chat, d)
}

// askOrShow asks the open questions first; the task can be accepted only when they are answered
// (or after maxClarifyRounds, so nobody gets stuck).
func (b *Bot) askOrShow(ctx context.Context, chat int64, d *draft) error {
	d.Asking = len(d.Result.Questions) > 0 && d.Round < maxClarifyRounds
	if !d.Asking {
		return b.showDraft(ctx, chat, d)
	}
	var sb strings.Builder
	if d.Plan != nil && len(d.Plan.Warnings) > 0 && d.Round == 0 {
		section(&sb, "⚠️ Учтите", d.Plan.Warnings)
		sb.WriteString("\n\n")
	}
	sb.WriteString("Прежде чем принять, уточните:\n")
	for _, q := range d.Result.Questions {
		sb.WriteString("\n• " + q)
	}
	sb.WriteString("\n\nОтветьте одним сообщением.")
	var rows [][]InlineButton
	if d.ContactID == nil { // staff may skip the questions, customers answer them
		rows = append(rows, []InlineButton{{Text: "Создать без уточнения", CallbackData: "in:skip:" + d.ID}})
	}
	rows = append(rows, []InlineButton{{Text: "Отмена", CallbackData: "in:no:" + d.ID}})
	return b.send(ctx, chat, fit(strings.TrimSpace(sb.String())), &InlineKeyboard{InlineKeyboard: rows})
}

// answerDraft treats a message as the answer to the open questions. false means there are none.
func (b *Bot) answerDraft(ctx context.Context, chat, tgID int64, userID *uuid.UUID, text string) (bool, error) {
	b.mu.Lock()
	d := b.drafts[tgID]
	b.mu.Unlock()
	if d == nil || !d.Asking || time.Now().After(d.Expires) || b.d.Intake == nil {
		return false, nil
	}
	if d.ContactID != nil {
		if now := b.d.Support.ContactByTelegram(ctx, tgID); now == nil || *now != *d.ContactID || !b.allowContactAI(tgID) {
			return false, nil
		}
	}
	d.Text += "\n\nВопросы: " + strings.Join(d.Result.Questions, " ") + "\nОтвет: " + text
	d.Round++
	if d.Images = append(d.Images, b.shots[tgID]...); len(d.Images) > 2*maxImages {
		d.Images = d.Images[:2*maxImages]
	}
	d.Expires = time.Now().Add(draftTTL)
	actx := ctx
	if d.ContactID != nil {
		actx = actor.System(ctx)
	}
	res, err := b.d.Intake.Analyze(actx, d.Text, d.Projects, d.ContactID == nil, userID)
	if err != nil {
		b.d.Log.Warn("telegram: clarification without AI", "err", err)
		d.Result.Questions = nil // the answer is already in the text
	} else {
		if res.ProjectID == nil {
			res.ProjectID = d.Result.ProjectID
		}
		d.Result = *res
	}
	b.plan(ctx, chat, d)
	return true, b.askOrShow(ctx, chat, d)
}

func (b *Bot) showDraft(ctx context.Context, chat int64, d *draft) error {
	r := d.Result
	var sb strings.Builder
	if d.ContactID == nil {
		sb.WriteString("Похоже на задачу. Проверьте:\n\n")
	} else {
		sb.WriteString("Похоже на заявку. Проверьте:\n\n")
	}
	sb.WriteString("Заголовок: " + r.Title + "\nТип: " + typeNames[r.Type])
	if d.ContactID == nil {
		sb.WriteString(", приоритет " + r.Priority)
	}
	project := "не определён — выберите кнопкой"
	for _, p := range d.Projects {
		if r.ProjectID != nil && p.ID == *r.ProjectID {
			project = p.Name
		}
	}
	sb.WriteString("\nПроект: " + project)
	if d.ContactID == nil {
		if r.System != "" {
			sb.WriteString("\nСистема: " + r.System)
		}
	}
	sb.WriteString(planText(d))
	if len(r.Questions) > 0 {
		sb.WriteString("\n\nОсталось не уточнено:")
		for _, q := range r.Questions {
			sb.WriteString("\n• " + q)
		}
	}

	var rows [][]InlineButton
	if r.ProjectID != nil {
		label := "✅ Создать задачу"
		if d.ContactID != nil {
			label = "✅ Отправить заявку"
		}
		rows = append(rows, []InlineButton{{Text: label, CallbackData: "in:ok:" + d.ID}})
	}
	// Other projects are listed only on request, or when the project is unknown.
	if r.ProjectID != nil && !d.Choosing {
		if len(d.Projects) > 1 {
			rows = append(rows, []InlineButton{{Text: "Другой проект", CallbackData: "in:other:" + d.ID}})
		}
	} else {
		for i, p := range d.Projects {
			if i >= 10 {
				break
			}
			if r.ProjectID == nil || p.ID != *r.ProjectID {
				// The project index keeps callback data under Telegram's 64-byte limit.
				rows = append(rows, []InlineButton{{Text: "Проект: " + p.Name, CallbackData: fmt.Sprintf("in:p%d:%s", i, d.ID)}})
			}
		}
	}
	rows = append(rows, []InlineButton{{Text: "Это не задача", CallbackData: "in:no:" + d.ID}})
	return b.send(ctx, chat, fit(sb.String()), &InlineKeyboard{InlineKeyboard: rows})
}

func analysisLines(r intake.Result) string {
	var sb strings.Builder
	if r.System != "" {
		sb.WriteString("\nСистема: " + r.System)
	}
	if len(r.Knowledge) > 0 {
		sb.WriteString("\nБаза знаний: " + strings.Join(r.Knowledge, "; "))
	}
	if len(r.Files) > 0 {
		sb.WriteString("\nГде смотреть в коде: " + strings.Join(r.Files, ", "))
	}
	return sb.String()
}

// draftCallback handles the buttons under a proposal. The draft is looked up by the sender's
// Telegram id, so nobody can confirm another person's draft.
func (b *Bot) draftCallback(ctx context.Context, chat, msgID, tgID int64, action, draftID string) error {
	b.mu.Lock()
	d := b.drafts[tgID]
	valid := d != nil && d.ID == draftID && time.Now().Before(d.Expires)
	if valid && (action == "ok" || action == "no" || action == "done") {
		delete(b.drafts, tgID) // one decision per draft: a double tap cannot create twice
	}
	b.mu.Unlock()
	_ = b.client.RemoveKeyboard(ctx, chat, msgID)
	if !valid {
		return b.send(ctx, chat, "Этот черновик устарел. Пришлите сообщение ещё раз.", nil)
	}
	switch {
	case action == "no":
		return b.send(ctx, chat, "Хорошо, задачу не создаю. Если это был вопрос, используйте /ask.", nil)
	case action == "done" && d.Investigated && d.ContactID == nil && d.Result.ProjectID != nil:
		return b.createResolved(ctx, chat, tgID, d)
	case action == "other":
		d.Choosing = true
		return b.showDraft(ctx, chat, d)
	case action == "skip" && d.ContactID == nil:
		d.Asking = false
		return b.showDraft(ctx, chat, d)
	case strings.HasPrefix(action, "p"):
		i, err := strconv.Atoi(action[1:])
		if err != nil || i < 0 || i >= len(d.Projects) {
			return nil
		}
		b.mu.Lock()
		id := d.Projects[i].ID
		d.Result.ProjectID = &id
		d.Choosing = false
		d.Plan = nil
		d.Result.Files, d.Result.Knowledge = nil, nil // they belonged to the previous project
		b.mu.Unlock()
		b.plan(ctx, chat, d)
		return b.askOrShow(ctx, chat, d)
	case action == "ok" && d.Result.ProjectID != nil:
		if d.ContactID != nil {
			return b.createRequest(ctx, chat, tgID, d)
		}
		return b.createFromDraft(ctx, chat, tgID, d)
	}
	return nil
}

func (b *Bot) createFromDraft(ctx context.Context, chat, tgID int64, d *draft) error {
	u, err := b.d.Users.ByTelegramID(ctx, tgID)
	if err != nil || u.Status != "ACTIVE" {
		return b.send(ctx, chat, "Нет доступа.", nil)
	}
	uctx := b.userCtx(ctx, u)
	r := d.Result
	desc := d.Text + planText(d)
	if a := analysisLines(r); a != "" {
		desc += "\n\n— Разбор AI (проверьте):" + a
	}
	if len(r.Questions) > 0 {
		desc += "\n\nНе уточнено:\n• " + strings.Join(r.Questions, "\n• ")
	}
	t, dups, err := b.d.Tasks.Create(uctx, tasks.CreateInput{ProjectID: *r.ProjectID, Title: r.Title, Description: desc,
		Type: r.Type, Priority: r.Priority, SourceChannel: "TELEGRAM", IdempotencyKey: "tg-draft:" + d.ID})
	if err != nil {
		msg := "Не удалось создать задачу."
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			msg += " " + ae.Message
		}
		return b.send(uctx, chat, msg, nil)
	}
	b.keepPictures(uctx, t.ID, d)
	msg := fmt.Sprintf("Задача создана: %s — %s\nСтатус: %s\n%s/tasks/%s", t.Key, t.Title, t.Status, b.d.BaseURL, t.ID)
	for i, dup := range dups {
		if i == 0 {
			msg += "\n\nПохожие задачи:"
		}
		if i < 3 {
			msg += fmt.Sprintf("\n• %s — %s (%s)", dup.Key, dup.Title, dup.Status)
		}
	}
	return b.send(uctx, chat, msg, nil)
}

// createResolved records a case that needs no more work: the task is created and closed at once.
func (b *Bot) createResolved(ctx context.Context, chat, tgID int64, d *draft) error {
	u, err := b.d.Users.ByTelegramID(ctx, tgID)
	if err != nil || u.Status != "ACTIVE" {
		return b.send(ctx, chat, "Нет доступа.", nil)
	}
	uctx := b.userCtx(ctx, u)
	t, _, err := b.d.Tasks.Create(uctx, tasks.CreateInput{ProjectID: *d.Result.ProjectID, Title: d.Result.Title, Description: d.Text,
		Type: "INVESTIGATION", Priority: d.Result.Priority, SourceChannel: "TELEGRAM", IdempotencyKey: "tg-draft:" + d.ID})
	if err != nil {
		msg := "Не удалось создать задачу."
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			msg += " " + ae.Message
		}
		return b.send(uctx, chat, msg, nil)
	}
	b.keepPictures(uctx, t.ID, d)
	link := b.d.BaseURL + "/tasks/" + t.ID.String()
	// The task states have no shortcut to DONE, so it goes through each of them.
	for _, to := range []string{tasks.StatusReady, tasks.StatusInProgress, tasks.StatusHumanReview, tasks.StatusDone} {
		if _, err := b.d.Tasks.Transition(uctx, t.ID, to, "Решено при разборе в Telegram"); err != nil {
			b.d.Log.Warn("telegram: close resolved task", "task", t.Key, "err", err)
			msg := fmt.Sprintf("Задача %s создана, но закрыть её не получилось.", t.Key)
			if ae := apperr.As(err); ae != nil && ae.Status < 500 {
				msg += " " + ae.Message
			}
			return b.send(uctx, chat, msg+"\n"+link, nil)
		}
	}
	return b.send(uctx, chat, fmt.Sprintf("Записал как решённую: %s — %s\n%s", t.Key, t.Title, link), nil)
}

func (b *Bot) createRequest(ctx context.Context, chat, tgID int64, d *draft) error {
	// The contact must still be active and the project still linked to their customer.
	contactID := b.d.Support.ContactByTelegram(ctx, tgID)
	if contactID == nil || *contactID != *d.ContactID {
		return b.send(ctx, chat, "Нет доступа.", nil)
	}
	projects, err := b.contactProjects(ctx, *contactID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(projects, func(p intake.Project) bool { return p.ID == *d.Result.ProjectID }) {
		return b.send(ctx, chat, "Проект больше недоступен.", nil)
	}
	// A contact is not a system user: the request is registered by the system on the OWNER's
	// account and keeps the contact as its author.
	var owner uuid.UUID
	if err := b.d.DB.Pool.QueryRow(ctx, `SELECT id FROM users WHERE role='OWNER' AND status='ACTIVE'`).Scan(&owner); err != nil {
		return err
	}
	sys := actor.With(ctx, &actor.Actor{Kind: actor.KindSystem, Role: "SYSTEM", UserID: owner, Name: "Telegram", Channel: actor.ChannelTelegram, TelegramID: tgID})
	reqType := map[string]string{"BUG": "BUG", "FEATURE": "FEATURE"}[d.Result.Type]
	if reqType == "" {
		reqType = "GENERAL"
	}
	req, err := b.d.Requirements.Create(sys, requirements.CreateInput{ProjectID: *d.Result.ProjectID, ContactID: contactID,
		RequestType: reqType, Title: d.Result.Title, Description: d.Text, SourceChannel: "TELEGRAM", IdempotencyKey: "tg-draft:" + d.ID})
	if err != nil {
		b.d.Log.Warn("telegram: create customer request", "err", err)
		return b.send(ctx, chat, "Не удалось отправить заявку. Попробуйте позже.", nil)
	}
	return b.send(ctx, chat, fmt.Sprintf("Заявка %s принята: %s\nМенеджер рассмотрит её и ответит вам.", req.Key, req.Title), nil)
}
