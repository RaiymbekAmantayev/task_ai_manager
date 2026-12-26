// Additions to an existing task: a reply to the bot's message about it, or a message that starts
// with its key ("ATTEND-2: the same happens to Cindy"). The text and screenshots become a comment.
package telegram

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

var (
	// "ATTEND-2: text", "attend-2 - text". Without a separator the key must be in capitals, so that
	// words like "covid-19 ..." are not taken for a task.
	typedKeyRe = regexp.MustCompile(`(?s)^(?:((?i:[a-z][a-z0-9]*-\d+))\s*[:—]|([A-Z][A-Z0-9]*-\d+)[\s,])\s*(.*)$`)
	anyKeyRe   = regexp.MustCompile(`(?:^|[\s«(])([A-Z][A-Z0-9]*-\d+)\b`)
)

// repliedKey returns the task a message answers to: the bot's message naming exactly one task.
func repliedKey(m *Message) string {
	r := m.ReplyTo
	if r == nil || r.From == nil || !r.From.IsBot {
		return ""
	}
	found := anyKeyRe.FindAllStringSubmatch(r.Text, -1)
	if len(found) == 0 {
		return ""
	}
	for _, f := range found[1:] {
		if f[1] != found[0][1] {
			return "" // a list of tasks: which one is meant is unclear
		}
	}
	return found[0][1]
}

// addendum handles a staff message that adds to a task. false means it is an ordinary message.
func (b *Bot) addendum(ctx context.Context, m *Message, text string) (bool, error) {
	chat := m.Chat.ID
	key, body, typed := repliedKey(m), text, false
	if match := typedKeyRe.FindStringSubmatch(text); match != nil {
		key, body, typed = strings.ToUpper(match[1]+match[2]), strings.TrimSpace(match[3]), true
	}
	if key == "" || body == "" {
		return false, nil
	}
	t, err := b.d.Tasks.GetByKey(ctx, key)
	if err != nil {
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			if !typed {
				return false, nil
			}
			return true, b.send(ctx, chat, "Не нашёл задачу "+key+" или у вас нет к ней доступа. Проверьте номер: /my", nil)
		}
		return false, err
	}
	if _, err := b.d.Tasks.AddComment(ctx, t.ID, body); err != nil {
		msg := "Не удалось добавить дополнение."
		if ae := apperr.As(err); ae != nil && ae.Status < 500 {
			msg += " " + ae.Message
		}
		return true, b.send(ctx, chat, msg, nil)
	}
	d := &draft{Images: b.shots[m.From.ID]}
	b.keepPictures(ctx, t.ID, d)
	msg := fmt.Sprintf("Добавил к задаче %s — %s", t.Key, t.Title)
	if n := len(d.Images); n > 0 && b.d.TaskImages != nil {
		msg += fmt.Sprintf(" (скриншотов: %d)", n)
	}
	if tasks.IsTerminal(t.Status) {
		msg += "\nЗадача уже закрыта. Если проблема повторилась, опишите её без номера — будет новая задача."
	}
	return true, b.send(ctx, chat, msg+"\n"+b.d.BaseURL+"/tasks/"+t.ID.String(), nil)
}
