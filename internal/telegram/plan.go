package telegram

// Before a staff task is accepted the AI studies the affected systems: it warns about pitfalls, asks
// about edge cases and drafts a short specification that goes into the task.

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// plan refreshes the specification of the draft. Without AI the draft stays as it is.
func (b *Bot) plan(ctx context.Context, chat int64, d *draft) {
	if d.ContactID != nil || d.Result.ProjectID == nil || b.d.Intake == nil {
		return
	}
	_ = b.send(ctx, chat, "Изучаю, что это затронет…", nil)
	var userID *uuid.UUID
	b.mu.Lock()
	userID = d.UserID
	b.mu.Unlock()
	p, err := b.d.Intake.Plan(ctx, d.Text, *d.Result.ProjectID, d.Result.Files, userID)
	if err != nil {
		b.d.Log.Warn("telegram: plan", "err", err)
		d.Plan = nil
		return
	}
	d.Plan = p
	d.Result.Questions = p.Questions
}

func section(sb *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	sb.WriteString("\n\n" + title + ":")
	for _, x := range items {
		sb.WriteString("\n• " + x)
	}
}

// planText is the specification as shown in the chat and stored in the task.
func planText(d *draft) string {
	if d.Plan == nil {
		return ""
	}
	var sb strings.Builder
	section(&sb, "Что сделать", d.Plan.Do)
	section(&sb, "Не трогать", d.Plan.Dont)
	section(&sb, "Особые случаи", d.Plan.Cases)
	section(&sb, "⚠️ Учесть", d.Plan.Warnings)
	section(&sb, "Готово, когда", d.Plan.Acceptance)
	return sb.String()
}

// fit keeps a message within Telegram's limit.
func fit(s string) string {
	if r := []rune(s); len(r) > 3900 {
		return string(r[:3900]) + "…\n(полный текст будет в задаче)"
	}
	return s
}
