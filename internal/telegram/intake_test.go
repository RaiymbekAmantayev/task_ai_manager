package telegram_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/app"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/connectors"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intake"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/telegram"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/testutil"
)

type sent struct {
	Chat    int64
	Text    string
	Buttons []string // callback data
}

// fakeTelegram serves the Bot API: queued updates go out, sent messages are recorded.
type fakeTelegram struct {
	mu      sync.Mutex
	queue   []map[string]any
	nextID  int64
	replies chan sent
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChatID      int64  `json:"chat_id"`
		Text        string `json:"text"`
		ReplyMarkup struct {
			InlineKeyboard [][]struct {
				CallbackData string `json:"callback_data"`
			} `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	var result any = true
	switch {
	case strings.HasPrefix(r.URL.Path, "/file/"):
		_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2000, 900))) // larger than the limit
		return
	case strings.HasSuffix(r.URL.Path, "/getFile"):
		result = map[string]any{"file_path": "shot.png"}
	case strings.HasSuffix(r.URL.Path, "/getMe"):
		result = map[string]any{"id": 1, "username": "test_bot"}
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		f.mu.Lock()
		q := f.queue
		f.queue = nil
		f.mu.Unlock()
		if len(q) == 0 {
			time.Sleep(20 * time.Millisecond)
			q = []map[string]any{}
		}
		result = q
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		m := sent{Chat: in.ChatID, Text: in.Text}
		for _, row := range in.ReplyMarkup.InlineKeyboard {
			for _, b := range row {
				m.Buttons = append(m.Buttons, b.CallbackData)
			}
		}
		f.replies <- m
		result = map[string]any{"message_id": 1}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func (f *fakeTelegram) push(tg int64, key string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	body["from"] = map[string]any{"id": tg, "first_name": "T"}
	if key == "message" {
		body["message_id"], body["chat"] = f.nextID, map[string]any{"id": tg, "type": "private"}
	} else {
		body["id"], body["message"] = "cb", map[string]any{"message_id": 1, "chat": map[string]any{"id": tg, "type": "private"}}
	}
	f.queue = append(f.queue, map[string]any{"update_id": f.nextID, key: body})
}

// wait returns the next message sent to chat that contains part.
func (f *fakeTelegram) wait(t *testing.T, chat int64, part string) sent {
	t.Helper()
	for {
		select {
		case m := <-f.replies:
			if m.Chat == chat && strings.Contains(m.Text, part) {
				return m
			}
			t.Logf("skip %d: %s", m.Chat, m.Text)
		case <-time.After(10 * time.Second):
			t.Fatalf("no message to %d containing %q", chat, part)
		}
	}
}

func button(t *testing.T, m sent, prefix string) string {
	t.Helper()
	for _, b := range m.Buttons {
		if strings.HasPrefix(b, prefix) {
			return b
		}
	}
	t.Fatalf("no button %q in %v", prefix, m.Buttons)
	return ""
}

func TestFreeMessageBecomesTaskOrRequest(t *testing.T) {
	db := testutil.NewDB(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.New(db, log, app.Options{BaseURL: "http://test", EncryptionKey: make([]byte, 32), EncryptionKeyID: "k1", DataDir: t.TempDir(),
		AIProvider: ai.NewMock(), AI: ai.Options{Enabled: true, MonthlyBudgetUSD: 50}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.AI.Init(ctx); err != nil {
		t.Fatal(err)
	}
	owner, _, err := a.Users.BootstrapOwner(actor.System(ctx), 1000, "Owner")
	if err != nil {
		t.Fatal(err)
	}
	octx := actor.With(ctx, &actor.Actor{Kind: actor.KindUser, UserID: owner.ID, Role: owner.Role, Name: "Owner", Channel: actor.ChannelWeb})

	f := &fakeTelegram{replies: make(chan sent, 100)}
	srv := httptest.NewServer(f)
	defer srv.Close()
	bot := telegram.New(telegram.NewClient("token", srv.URL), telegram.Deps{DB: db, Log: log, Audit: a.Audit, Perms: a.Perms, Users: a.Users,
		Auth: a.Auth, Projects: a.Projects, Tasks: a.Tasks, CustomerApproval: a.CustomerApproval, Approvals: a.Approvals, AI: a.AI,
		Support: a.Support, Intake: intake.New(db, a.AI), Investigations: a.Investigations, ServerDB: a.ServerDB, TaskImages: a.TaskImages, Requirements: a.Requirements, BaseURL: "http://test"})
	if err := bot.Init(ctx); err != nil {
		t.Fatal(err)
	}
	a.Support.SetSender(bot)
	done := make(chan struct{})
	go func() { bot.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	text := "Нужно сделать выявление боли обязательным при переходе на «Встреча назначена»"
	f.push(1000, "message", map[string]any{"text": text})
	f.wait(t, 1000, "нет ни одного активного проекта")

	p, err := a.Projects.Create(octx, projects.CreateInput{Key: "CRM", Name: "CRM Астана"})
	if err != nil {
		t.Fatal(err)
	}
	f.push(1000, "message", map[string]any{"text": text})
	card := f.wait(t, 1000, "Похоже на задачу")
	if !strings.Contains(card.Text, "CRM Астана") || !strings.Contains(card.Text, "Система: MOCK") {
		t.Fatalf("card: %s", card.Text)
	}
	if strings.Contains(card.Text, "несуществующая") {
		t.Fatalf("invented knowledge entry must be dropped: %s", card.Text)
	}
	count := func(q string) (n int) {
		if err := db.Pool.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(`SELECT count(*) FROM tasks`) != 0 {
		t.Fatal("nothing may be created before the button")
	}
	if !strings.Contains(card.Text, "Не трогать") || !strings.Contains(card.Text, "Учесть") {
		t.Fatalf("no specification in the card: %s", card.Text)
	}
	ok := button(t, card, "in:ok:")
	f.push(2002, "callback_query", map[string]any{"data": ok}) // a stranger cannot confirm it
	f.wait(t, 2002, "устарел")
	f.push(1000, "callback_query", map[string]any{"data": ok})
	f.wait(t, 1000, "Задача создана")
	f.push(1000, "callback_query", map[string]any{"data": ok}) // double tap
	f.wait(t, 1000, "устарел")
	if count(`SELECT count(*) FROM tasks WHERE source_channel='TELEGRAM' AND priority='P2' AND type='FEATURE'`) != 1 {
		t.Fatal("expected exactly one task")
	}
	if count(`SELECT count(*) FROM tasks WHERE description LIKE '%Не трогать%'`) != 1 {
		t.Fatal("the specification must be stored in the task")
	}

	// Unclear requests are questioned first: no create button until the answer arrives.
	f.push(1000, "message", map[string]any{"text": "Поправьте отчёт по продажам [[mock:unclear]]"})
	q := f.wait(t, 1000, "уточните")
	for _, b := range q.Buttons {
		if strings.HasPrefix(b, "in:ok:") {
			t.Fatalf("create button offered before the answer: %v", q.Buttons)
		}
	}
	f.push(1000, "message", map[string]any{"text": "Астана"}) // short answers count too
	card = f.wait(t, 1000, "Похоже на задачу")
	f.push(1000, "callback_query", map[string]any{"data": button(t, card, "in:ok:")})
	f.wait(t, 1000, "Задача создана")
	if count(`SELECT count(*) FROM tasks WHERE description LIKE '%Ответ: Астана%'`) != 1 {
		t.Fatal("the answer must be kept in the task")
	}

	// A question about a linked deal is investigated from amoCRM, not filed as a task.
	amo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodGet:
			t.Errorf("amoCRM must be read only, got %s", r.Method)
		case strings.HasSuffix(r.URL.Path, "/contacts"):
			if r.URL.Query().Get("query") != "7011234567" {
				t.Errorf("search query %q", r.URL.Query().Get("query"))
			}
			_, _ = io.WriteString(w, `{"_embedded":{"contacts":[{"id":5,"_embedded":{"leads":[{"id":77}]}}]}}`)
		case strings.HasSuffix(r.URL.Path, "/api/v4/leads"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/leads/77"):
			_, _ = io.WriteString(w, `{"id":77,"name":"Тест","status_id":91025530,"pipeline_id":803737}`)
		case strings.HasSuffix(r.URL.Path, "/notes"):
			_, _ = io.WriteString(w, `{"_embedded":{"notes":[{"id":1,"note_type":"common","created_at":1798000000,"params":{"text":"уже создан в HH, +7 701 123 45 67"}}]}}`)
		default:
			_, _ = io.WriteString(w, `{"_embedded":{"events":[]}}`)
		}
	}))
	defer amo.Close()
	// The connection belongs to a real account address; in the test its requests go to the fake.
	a.Investigations.ConnectorFactory = func(cfg connectors.Config) (connectors.ExternalSystemConnector, error) {
		cfg.BaseURL = amo.URL
		return connectors.New(cfg)
	}
	if _, err := a.Investigations.CreateConnection(octx, investigations.ConnectionInput{ProjectID: p.ID, System: "AMOCRM", Name: "amo",
		BaseURL: "https://ltckz.amocrm.ru", AuthKind: "API_TOKEN", Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	before := count(`SELECT count(*) FROM tasks`)
	f.push(1000, "message", map[string]any{"text": "почему сделка тут? https://other.amocrm.ru/leads/detail/77 [[mock:investigate]]"})
	f.wait(t, 1000, "Не смог прочитать сделку") // no connection for that account
	if count(`SELECT count(*) FROM tasks`) != before {
		t.Fatal("an investigation must not create a task")
	}
	f.push(1000, "message", map[string]any{"text": "почему сделка тут? https://ltckz.amocrm.ru/leads/detail/77 [[mock:investigate]]"})
	found := f.wait(t, 1000, "причина найдена")
	if count(`SELECT count(*) FROM tasks`) != before {
		t.Fatal("an investigation must not create a task by itself")
	}
	f.push(1000, "callback_query", map[string]any{"data": button(t, found, "in:ok:")})
	f.wait(t, 1000, "Задача создана")

	// The project's server database is read over SSH with the key made for it.
	asked := make(chan string, 5)
	host, port, accept := fakeServerDB(t, asked)
	script, err := a.ServerDB.Add(octx, "CRM", "ltcbot", host, port)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"restrict,command=", "GRANT SELECT (", "lookup(select, phones, names, raw)"} {
		if !strings.Contains(script, part) {
			t.Fatalf("setup script lacks %q", part)
		}
	}
	if strings.Contains(script, "__") && strings.Contains(script, "__PUBKEY__") {
		t.Fatal("unfilled placeholder")
	}
	accept(script)

	// No link: the person is searched by phone; a system without a connection is reported, never "Не понял".
	f.push(1000, "message", map[string]any{"text": "почему этого ученика нет в хх? 8 701 123 45 67 [[mock:investigate]]"})
	f.wait(t, 1000, "Ищу данные")
	answer := f.wait(t, 1000, "MOCK: в HolliHop не найден")
	select {
	case in := <-asked:
		if in != `{"phones":["7011234567"]}` {
			t.Fatalf("lookup input: %s", in)
		}
	default:
		t.Fatal("the server database was not asked")
	}

	// A case that needs no more work is recorded as a finished task with one button.
	resolved := button(t, answer, "in:done:")
	f.push(1000, "callback_query", map[string]any{"data": resolved})
	f.wait(t, 1000, "Записал как решённую")
	f.push(1000, "callback_query", map[string]any{"data": resolved})
	f.wait(t, 1000, "устарел")
	if count(`SELECT count(*) FROM tasks WHERE status='DONE' AND type='INVESTIGATION' AND closed_at IS NOT NULL`) != 1 {
		t.Fatal("expected one resolved task")
	}

	// A screenshot without words is described and waits for them; the next message carries it.
	photo := []map[string]any{{"file_id": "small", "width": 320, "height": 144}, {"file_id": "big", "width": 1280, "height": 576}}
	f.push(1000, "message", map[string]any{"photo": photo})
	f.wait(t, 1000, "Что с этим сделать?")
	f.push(1000, "message", map[string]any{"text": "Исправьте эту ошибку в кабинете преподавателя"})
	card = f.wait(t, 1000, "Похоже на задачу")
	f.push(1000, "callback_query", map[string]any{"data": button(t, card, "in:ok:")})
	f.wait(t, 1000, "Задача создана")
	if count(`SELECT count(*) FROM tasks WHERE description LIKE '%На скриншоте: MOCK: на снимках (1)%'`) != 1 {
		t.Fatal("the screenshot description must be kept in the task")
	}
	// The picture is kept while the task is open and removed 10 days after it is closed.
	var taskID, imageID uuid.UUID
	if err := db.Pool.QueryRow(ctx, `SELECT task_id, id FROM task_images`).Scan(&taskID, &imageID); err != nil {
		t.Fatal(err)
	}
	if list, err := a.TaskImages.List(octx, taskID); err != nil || len(list) != 1 || list[0].DeleteAt != nil {
		t.Fatalf("open task pictures: %v %+v", err, list)
	}
	if data, kind, err := a.TaskImages.Open(octx, taskID, imageID); err != nil || kind != "image/jpeg" || len(data) == 0 {
		t.Fatalf("open: %v %s", err, kind)
	}
	if _, err := a.Tasks.Transition(octx, taskID, "CANCELLED", "test"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		age  string
		left int
	}{{"9 days", 1}, {"11 days", 0}} {
		if _, err := db.Pool.Exec(ctx, `UPDATE tasks SET closed_at = now() - $2::interval WHERE id=$1`, taskID, step.age); err != nil {
			t.Fatal(err)
		}
		if err := a.TaskImages.Cleanup(ctx); err != nil {
			t.Fatal(err)
		}
		if n := count(`SELECT count(*) FROM task_images`); n != step.left {
			t.Fatalf("after %s: %d pictures", step.age, n)
		}
	}
	if _, _, err := a.TaskImages.Open(octx, taskID, imageID); err == nil {
		t.Fatal("the archived picture must be gone")
	}
	// A message starting with the key, or a reply to the bot's message about a task, is added to it.
	var key string
	var keyTask uuid.UUID
	if err := db.Pool.QueryRow(ctx, `SELECT t.id, p.key || '-' || t.number FROM tasks t JOIN projects p ON p.id=t.project_id
		WHERE t.status<>'CANCELLED' AND t.status<>'DONE' ORDER BY t.number DESC LIMIT 1`).Scan(&keyTask, &key); err != nil {
		t.Fatal(err)
	}
	tasksBefore := count(`SELECT count(*) FROM tasks`)
	f.push(1000, "message", map[string]any{"text": strings.ToLower(key) + ": то же самое на другом уроке"})
	f.wait(t, 1000, "Добавил к задаче "+key)
	reply := map[string]any{"from": map[string]any{"id": 1, "is_bot": true}, "text": "Задача создана: " + key + " — проверка"}
	f.push(1000, "message", map[string]any{"photo": photo, "reply_to_message": reply})
	f.wait(t, 1000, "(скриншотов: 1)")
	f.push(1000, "message", map[string]any{"text": "CRM-999: такой задачи нет"})
	f.wait(t, 1000, "Не нашёл задачу CRM-999")
	var comments, pictures int
	if err := db.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM task_comments WHERE task_id=$1),
		(SELECT count(*) FROM task_images WHERE task_id=$1)`, keyTask).Scan(&comments, &pictures); err != nil {
		t.Fatal(err)
	}
	if comments != 2 || pictures != 1 || count(`SELECT count(*) FROM tasks`) != tasksBefore {
		t.Fatalf("addendum: %d comments, %d pictures", comments, pictures)
	}
	// An album is read once, at most three pictures; a file screenshot is shrunk.
	f.mu.Lock()
	for i := range 5 {
		f.nextID++
		m := map[string]any{"message_id": f.nextID, "media_group_id": "a1", "from": map[string]any{"id": 1000, "first_name": "T"},
			"chat": map[string]any{"id": 1000, "type": "private"}, "document": map[string]any{"file_id": "d", "mime_type": "image/png", "file_size": 100}}
		if i == 4 {
			m["caption"] = "Поправьте то, что на этих снимках экрана"
		}
		f.queue = append(f.queue, map[string]any{"update_id": f.nextID, "message": m})
	}
	f.mu.Unlock()
	f.wait(t, 1000, "Посмотрю только 3 из 5")
	card = f.wait(t, 1000, "Похоже на задачу")
	f.push(1000, "callback_query", map[string]any{"data": button(t, card, "in:ok:")})
	f.wait(t, 1000, "Задача создана")
	f.push(1000, "message", map[string]any{"video": map[string]any{"file_id": "v"}})
	f.wait(t, 1000, "Видео и голосовые")
	calls := count(`SELECT count(*) FROM ai_runs WHERE operation='MESSAGE_IMAGE'`)
	f.push(2002, "message", map[string]any{"photo": photo}) // a stranger's picture is never read
	f.wait(t, 2002, "не зарегистрированы")
	if count(`SELECT count(*) FROM ai_runs WHERE operation='MESSAGE_IMAGE'`) != calls || calls != 3 {
		t.Fatalf("picture calls: %d", calls)
	}

	// A customer contact gets a request in their own project, without internal details.
	cust, err := a.Customers.Create(octx, customers.Input{Name: "ТОО Клиент"})
	if err != nil {
		t.Fatal(err)
	}
	tg := int64(5005)
	if _, err := a.Customers.AddContact(octx, cust.ID, customers.ContactInput{FullName: "Айгерим", TelegramID: &tg}); err != nil {
		t.Fatal(err)
	}
	if err := a.Customers.LinkProject(octx, cust.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	f.push(tg, "message", map[string]any{"text": "Добавьте, пожалуйста, источник лида «Рефералка» в воронку"})
	card = f.wait(t, tg, "Похоже на заявку")
	if strings.Contains(card.Text, "Система:") {
		t.Fatalf("internal details shown to a customer: %s", card.Text)
	}
	f.push(tg, "callback_query", map[string]any{"data": button(t, card, "in:ok:")})
	f.wait(t, tg, "Заявка CRM-REQ-1 принята")
	if count(`SELECT count(*) FROM customer_requests WHERE source_channel='TELEGRAM' AND contact_id IS NOT NULL`) != 1 {
		t.Fatal("expected one customer request")
	}
}

// fakeServerDB is an SSH server that lets in only the key of the setup script and answers the lookup.
func fakeServerDB(t *testing.T, asked chan<- string) (string, int, func(script string)) {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	allowed := ""
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		mu.Lock()
		defer mu.Unlock()
		if c.User() != "pam-db" || !strings.Contains(allowed, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))) {
			return nil, errors.New("denied")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	serve := func(c net.Conn) {
		defer c.Close()
		_, chans, reqs, err := ssh.NewServerConn(c, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			ch, requests, err := nc.Accept()
			if err != nil {
				return
			}
			for r := range requests {
				_ = r.Reply(r.Type == "exec", nil)
				if r.Type != "exec" {
					continue
				}
				in, _ := io.ReadAll(ch)
				asked <- string(in)
				_, _ = io.WriteString(ch, `{"Ученики":[{"client_id":11,"status":"Занимается"}]}`)
				_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
				_ = ch.Close()
			}
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	addr := l.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, func(script string) {
		mu.Lock()
		defer mu.Unlock()
		allowed = script
	}
}
