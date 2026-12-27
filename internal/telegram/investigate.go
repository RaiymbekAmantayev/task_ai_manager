package telegram

// Questions about a concrete case ("why is this deal in failed cases?") are investigated instead of
// being turned into a task: the bot reads the deal through the project's read-only connection and
// answers. Staff only.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/connectors"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intake"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/serverdb"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

var (
	amoLeadRe   = regexp.MustCompile(`https?://([a-z0-9\-]+\.amocrm\.(?:ru|com))/leads/detail/(\d+)`)
	longDigits  = regexp.MustCompile(`\+?\d[\d \-()]{9,}\d`) // phones, personal ids
	emailRe     = regexp.MustCompile(`[\w.+\-]+@[\w\-]+\.[\w.]+`)
	privateName = regexp.MustCompile(`(?i)иин|телефон|phone|адрес|уд\. ?лич|кем выдано|дата выдачи|дата рождения|email|почта`)
)

func maskPersonal(s string) string {
	return emailRe.ReplaceAllString(longDigits.ReplaceAllString(s, "[скрыто]"), "[скрыто]")
}

// describeLead turns the deal and its history into compact text without personal identifiers.
func describeLead(obj *connectors.ExternalObject, h *connectors.EventHistory) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Сделка %s: %s\nВоронка ID: %v, этап ID: %v, ответственный ID: %v, бюджет: %v\n",
		obj.ID, maskPersonal(obj.Name), num(obj.Data["pipeline_id"]), num(obj.Data["status_id"]), num(obj.Data["responsible_user_id"]), num(obj.Data["price"])))
	if fields, ok := obj.Data["custom_fields_values"].([]any); ok {
		sb.WriteString("Поля:\n")
		for _, f := range fields {
			m, _ := f.(map[string]any)
			name, _ := m["field_name"].(string)
			if name == "" || privateName.MatchString(name) {
				continue
			}
			var vals []string
			list, _ := m["values"].([]any)
			for _, v := range list {
				if vm, ok := v.(map[string]any); ok {
					vals = append(vals, fmt.Sprint(num(vm["value"])))
				}
			}
			sb.WriteString("- " + name + ": " + maskPersonal(strings.Join(vals, ", ")) + "\n")
		}
	}
	events := append([]connectors.ExternalEvent(nil), h.Events...)
	sort.SliceStable(events, func(i, j int) bool { return at(events[i]).Before(at(events[j])) })
	if len(events) > 60 {
		events = events[len(events)-60:]
	}
	sb.WriteString("История (время Астаны):\n")
	loc := time.FixedZone("Asia/Almaty", 5*3600)
	for _, e := range events {
		data, _ := json.Marshal(e.Data)
		text := string(data)
		if r := []rune(text); len(r) > 400 {
			text = string(r[:400]) + "…"
		}
		who := "сотрудник " + e.Actor
		if e.Actor == "0" {
			who = "автоматически"
		}
		sb.WriteString(fmt.Sprintf("- %s %s (%s): %s\n", at(e).In(loc).Format("02.01.2006 15:04"), e.EventType, who, maskPersonal(text)))
	}
	if !h.Complete {
		sb.WriteString("История неполная.\n")
	}
	return sb.String()
}

func at(e connectors.ExternalEvent) time.Time {
	if e.OccurredAt == nil {
		return time.Time{}
	}
	return *e.OccurredAt
}

// num prints JSON numbers without an exponent.
func num(v any) any {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return int64(f)
	}
	return v
}

// investigate answers a question about the deal linked in text and offers to make a task of it.
func (b *Bot) investigate(ctx context.Context, chat, tgID int64, u *users.User, text string, res intake.Result, projects []intake.Project, host, leadID string) error {
	_ = b.send(ctx, chat, "Смотрю сделку "+leadID+"…", nil)
	ids := make([]uuid.UUID, 0, len(projects))
	for _, p := range projects { // the project the AI picked goes first
		if res.ProjectID != nil && p.ID == *res.ProjectID {
			ids = append([]uuid.UUID{p.ID}, ids...)
		} else {
			ids = append(ids, p.ID)
		}
	}
	pid, obj, hist, err := b.d.Investigations.LookupAmoLead(ctx, ids, host, leadID)
	if err != nil {
		b.d.Log.Warn("telegram: lookup lead", "err", err)
		return b.send(ctx, chat, "Не смог прочитать сделку из amoCRM. Проверьте подключение: "+b.d.BaseURL+"/connections", nil)
	}
	data := describeLead(obj, hist)
	if q := personQueries(text, res.Person); len(q) > 0 {
		records, _ := b.serverData(ctx, res, ids, q)
		data = records + data
	}
	answer, err := b.d.Intake.Investigate(ctx, text, data, pid, &u.ID)
	if err != nil || answer == "" {
		b.d.Log.Warn("telegram: investigate", "err", err)
		return b.send(ctx, chat, "Сделку прочитал, но AI сейчас не смог её разобрать. Попробуйте позже.", nil)
	}
	return b.offerTask(ctx, chat, tgID, text, answer, "Разобрать сделку "+leadID, res.Priority, pid, projects)
}

var (
	phoneRe  = regexp.MustCompile(`(?:\+?[78])?[\s\-()]*7\d{2}[\s\-()]*\d{3}[\s\-()]*\d{2}[\s\-()]*\d{2}`)
	nonDigit = regexp.MustCompile(`\D`)
)

// personQueries returns what to search for: the phone first (more exact), then the name.
func personQueries(text, name string) []string {
	var out []string
	if d := nonDigit.ReplaceAllString(phoneRe.FindString(text), ""); len(d) >= 10 {
		out = append(out, d[len(d)-10:])
	}
	if len([]rune(name)) >= 5 {
		out = append(out, name)
	}
	return out
}

// describeStudent keeps only what explains a case: identifiers, status, branch and dates.
func describeStudent(o connectors.ExternalObject) string {
	d := o.Data
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Ученик HolliHop: %s; Id %v, ClientId %s, статус %v, создан %v, изменён %v\n",
		maskPersonal(o.Name), num(d["Id"]), o.ID, d["Status"], d["Created"], d["Updated"]))
	if fields, ok := d["ExtraFields"].([]any); ok {
		for _, f := range fields {
			m, _ := f.(map[string]any)
			name, _ := m["Name"].(string)
			if name != "" && !privateName.MatchString(name) {
				sb.WriteString("- " + name + ": " + maskPersonal(fmt.Sprint(m["Value"])) + "\n")
			}
		}
	}
	return sb.String()
}

// answerCase answers a question that has no deal link: it searches the systems for the person named
// in the message, or explains from the knowledge base when nobody is named.
func (b *Bot) answerCase(ctx context.Context, chat, tgID int64, u *users.User, text string, res intake.Result, projects []intake.Project) error {
	ids := projectIDs(res, projects)
	q := personQueries(text, res.Person)
	if len(q) > 0 || (b.d.ServerDB != nil && res.ProjectID != nil) {
		_ = b.send(ctx, chat, "Ищу данные в системах…", nil)
	}
	var sb strings.Builder
	pid := uuid.Nil
	var found *investigations.PersonLookup
	if len(q) > 0 && b.d.Investigations != nil {
		var err error
		if found, err = b.d.Investigations.LookupPerson(ctx, ids, q); err != nil {
			return err
		}
		pid = found.ProjectID
		sb.WriteString("Искали по телефону и ФИО из вопроса. Проверены системы: " + strings.Join(found.Checked, ", ") + "\n")
		if len(found.Failed) > 0 {
			sb.WriteString("НЕ проверены: " + strings.Join(found.Failed, "; ") + "\n")
		}
		sb.WriteString(fmt.Sprintf("Найдено сделок amoCRM: %d, учеников HolliHop: %d\n\n", len(found.Leads), len(found.Students)))
		for _, st := range found.Students {
			sb.WriteString(describeStudent(st) + "\n")
		}
	}
	records, dbProject := b.serverData(ctx, res, ids, q)
	sb.WriteString(records)
	if pid == uuid.Nil {
		pid = dbProject
	}
	if found != nil {
		for _, l := range found.Leads {
			d := describeLead(l.Object, l.History)
			if r := []rune(d); len(r) > 4500 { // keep every deal visible, with its latest history
				d = string(r[:1200]) + "\n…\n" + string(r[len(r)-3300:])
			}
			sb.WriteString(d + "\n")
		}
	}
	data := sb.String()
	if data == "" {
		data = "Данных из систем нет: в вопросе не названы человек, телефон или ссылка на сделку."
	}
	if pid == uuid.Nil && len(ids) > 0 {
		pid = ids[0]
	}
	answer, err := b.d.Intake.Investigate(ctx, text, data, pid, &u.ID)
	if err != nil || answer == "" {
		b.d.Log.Warn("telegram: answer case", "err", err)
		return b.send(ctx, chat, "AI сейчас не смог ответить. Попробуйте позже.", nil)
	}
	return b.offerTask(ctx, chat, tgID, text, answer, intake.TitleFrom(text), res.Priority, pid, projects)
}

// projectIDs lists the projects with the one the AI picked first.
func projectIDs(res intake.Result, projects []intake.Project) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(projects))
	for _, p := range projects {
		if res.ProjectID != nil && p.ID == *res.ProjectID {
			ids = append([]uuid.UUID{p.ID}, ids...)
		} else {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// serverData reads the records from the server databases: all of them when a person is named,
// otherwise only the recent problems of the project the question is about.
func (b *Bot) serverData(ctx context.Context, res intake.Result, ids []uuid.UUID, queries []string) (string, uuid.UUID) {
	if b.d.ServerDB == nil {
		return "", uuid.Nil
	}
	var q serverdb.Query
	for _, v := range queries {
		if nonDigit.MatchString(v) {
			q.Names = append(q.Names, v)
		} else {
			q.Phones = append(q.Phones, v)
		}
	}
	if len(queries) == 0 {
		if res.ProjectID == nil {
			return "", uuid.Nil
		}
		ids = []uuid.UUID{*res.ProjectID}
	}
	results, err := b.d.ServerDB.Lookup(ctx, ids, q)
	if err != nil {
		b.d.Log.Warn("telegram: server databases", "err", err)
		return "Базы серверов НЕ проверены.\n", uuid.Nil
	}
	var sb strings.Builder
	pid := uuid.Nil
	for _, r := range results {
		if r.Err != nil {
			b.d.Log.Warn("telegram: server database", "base", r.Title, "err", r.Err)
			sb.WriteString(r.Title + ": НЕ проверена, подключиться не удалось.\n\n")
			continue
		}
		if pid == uuid.Nil {
			pid = r.ProjectID
		}
		text := r.Text
		if x := []rune(text); len(x) > 6000 {
			text = string(x[:6000]) + "…\n"
		}
		sb.WriteString(r.Title + " (записи из базы):\n" + text + "\n")
	}
	return sb.String(), pid
}

// offerTask sends an answer with buttons to make a task of the case, open or already resolved.
func (b *Bot) offerTask(ctx context.Context, chat, tgID int64, text, answer, title, priority string, pid uuid.UUID, projects []intake.Project) error {
	if priority == "" {
		priority = "P3"
	}
	d := &draft{ID: uuid.NewString(), Expires: time.Now().Add(draftTTL), Projects: projects, Investigated: true, Images: b.shots[tgID],
		Text:   text + "\n\nРазбор бота:\n" + answer,
		Result: intake.Result{Intent: intake.IntentTask, ProjectID: &pid, Type: "BUG", Priority: priority, Title: title}}
	b.mu.Lock()
	b.drafts[tgID] = d
	b.mu.Unlock()
	rows := [][]InlineButton{{{Text: "📝 Создать задачу", CallbackData: "in:ok:" + d.ID}}}
	if a := actor.From(ctx); a != nil && !actor.IsReporter(a.Role) { // closing a task needs more rights
		rows = append(rows, []InlineButton{{Text: "✅ Всё решено — записать", CallbackData: "in:done:" + d.ID}})
	}
	return b.send(ctx, chat, answer, &InlineKeyboard{InlineKeyboard: rows})
}
