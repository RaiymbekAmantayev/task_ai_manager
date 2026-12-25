package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/support"
)

type fakeSender struct {
	mu   sync.Mutex
	sent map[int64][]string
	next int64
}

func (f *fakeSender) Deliver(_ context.Context, chatID int64, text string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent == nil {
		f.sent = map[int64][]string{}
	}
	f.sent[chatID] = append(f.sent[chatID], text)
	f.next++
	return f.next, nil
}

func (f *fakeSender) last(chatID int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.sent[chatID]; len(l) > 0 {
		return l[len(l)-1]
	}
	return ""
}

func TestChunkKeepsTextAndLimits(t *testing.T) {
	text := strings.Repeat("Первый абзац про тарифы. ", 40) + "\n\n" + strings.Repeat("Второй абзац ", 300) + "\n\nКороткий"
	chunks := support.Chunk(text, 500)
	if len(chunks) < 3 {
		t.Fatalf("expected several chunks, got %d", len(chunks))
	}
	for _, c := range chunks {
		if len(c) > 500 {
			t.Fatalf("chunk too long: %d", len(c))
		}
		if !utf8.ValidString(c) {
			t.Fatalf("chunk cut inside a character")
		}
	}
	if !strings.Contains(chunks[len(chunks)-1], "Короткий") {
		t.Fatalf("last chunk lost text: %q", chunks[len(chunks)-1])
	}
}

func TestMaskForLogHidesCodesAndTokens(t *testing.T) {
	in := "Код входа в Personal AI Manager: 123456\nhttp://x/api/v1/auth/login/link?token=abcDEF_123-x\n/start inv_SECRETtoken"
	out := support.MaskForLog(in)
	for _, bad := range []string{"123456", "abcDEF_123-x", "SECRETtoken"} {
		if strings.Contains(out, bad) {
			t.Fatalf("%q not masked: %s", bad, out)
		}
	}
}

func TestSupportConversationsAndAIAnswers(t *testing.T) {
	e, _ := newAIEnv(t)
	ctx := e.ownerCtx()
	sp := e.app.Support
	snd := &fakeSender{}
	sp.SetSender(snd)

	// Only the OWNER sees conversations and manages services.
	p := e.project("SUP")
	dev := e.invite("DEVELOPER", 2001, "Dev", &p.ID)
	if _, err := sp.Chats(e.as(dev), support.ChatFilter{}); !apperr.Is(err, "forbidden") {
		t.Fatalf("developer must not see conversations, got %v", err)
	}
	if _, err := sp.CreateService(e.as(dev), support.ServiceInput{Name: ptr("X")}); !apperr.Is(err, "forbidden") {
		t.Fatalf("developer must not manage services, got %v", err)
	}

	// Empty knowledge base: a customer question goes to the OWNER.
	cust := must[*customers.Customer](t)(e.app.Customers.Create(ctx, customers.Input{Name: "ТОО Клиент"}))
	tg := int64(5005)
	must[*customers.Contact](t)(e.app.Customers.AddContact(ctx, cust.ID, customers.ContactInput{FullName: "Айгерим", TelegramID: &tg}))
	cid := sp.ContactByTelegram(e.bg, tg)
	if cid == nil {
		t.Fatal("contact not found by telegram id")
	}
	party := support.Party{TelegramUserID: tg, DisplayName: "Айгерим", ContactID: cid}
	in1 := must[int64](t)(sp.RecordIncoming(e.bg, tg, party, "Сколько стоит тариф?", 1))
	handled := must[bool](t)(sp.HandleQuestion(actor.System(e.bg), tg, party, "Сколько стоит тариф?", in1))
	if !handled || !strings.Contains(snd.last(tg), "менеджеру") {
		t.Fatalf("expected escalation ack, handled=%v last=%q", handled, snd.last(tg))
	}

	// Add a service with a document; the document is chunked and searchable.
	sv := must[*support.SupportService](t)(sp.CreateService(ctx, support.ServiceInput{Name: ptr("Wazzup"), Summary: ptr("Интеграция WhatsApp с CRM")}))
	if _, err := sp.CreateService(ctx, support.ServiceInput{Name: ptr("wazzup")}); !apperr.Is(err, "service_exists") {
		t.Fatalf("expected duplicate name conflict, got %v", err)
	}
	doc := must[*support.Document](t)(sp.AddDocument(ctx, sv.ID, support.DocumentInput{Title: ptr("Тарифы"),
		Content: ptr("Тариф Стандарт стоит 6000 тенге в месяц.\n\nТариф Про стоит 9000 тенге в месяц.")}))
	got := must[*support.SupportService](t)(sp.GetService(ctx, sv.ID))
	if got.DocCount != 1 || len(got.Documents) != 1 || got.Documents[0].ID != doc.ID {
		t.Fatalf("service %+v", got)
	}

	// The OWNER can test an answer without Telegram.
	ans := must[*support.Answer](t)(sp.TestAnswer(ctx, "Сколько стоит тариф Про?"))
	if ans.Text == "" || !ans.IsTest {
		t.Fatalf("test answer %+v", ans)
	}

	// Auto-answer: the AI reply is delivered and logged.
	in2 := must[int64](t)(sp.RecordIncoming(e.bg, tg, party, "А тариф Про?", 2))
	must[bool](t)(sp.HandleQuestion(actor.System(e.bg), tg, party, "А тариф Про?", in2))
	if !strings.Contains(snd.last(tg), "MOCK") {
		t.Fatalf("expected AI answer, got %q", snd.last(tg))
	}

	// Unknown people are not answered in CONTACTS mode.
	stranger := support.Party{TelegramUserID: 7007, DisplayName: "Аноним"}
	if sp.CanAsk(e.bg, stranger) {
		t.Fatal("unknown users must not get AI answers in CONTACTS mode")
	}

	// Draft mode: the AI answer waits for the OWNER, the customer gets a short notice.
	must[*support.Settings](t)(sp.UpdateSettings(ctx, support.SettingsInput{AutoAnswer: ptr(false), Mode: ptr("EVERYONE")}))
	if !sp.CanAsk(e.bg, stranger) {
		t.Fatal("EVERYONE mode must allow unknown users")
	}
	in3 := must[int64](t)(sp.RecordIncoming(e.bg, tg, party, "Есть пробный период?", 3))
	must[bool](t)(sp.HandleQuestion(actor.System(e.bg), tg, party, "Есть пробный период?", in3))
	view := must[*support.ChatView](t)(sp.Conversation(ctx, tg, 0, 0))
	var draftID int64
	for _, m := range view.Messages {
		if m.Status == "DRAFT" {
			draftID = m.ID
		}
	}
	if draftID == 0 || !view.Chat.NeedsReply || view.Chat.Kind != "CUSTOMER" || view.Chat.CustomerName == nil {
		t.Fatalf("expected a draft and needs_reply, chat %+v", view.Chat)
	}
	sent := must[*support.ChatMessage](t)(sp.SendDraft(ctx, draftID, ptr("Да, 7 дней бесплатно.")))
	if sent.Status != "SENT" || snd.last(tg) != "Да, 7 дней бесплатно." {
		t.Fatalf("draft not sent: %+v last=%q", sent, snd.last(tg))
	}
	if _, err := sp.SendDraft(ctx, draftID, nil); !apperr.Is(err, "not_a_draft") {
		t.Fatalf("double send must be refused, got %v", err)
	}

	// The OWNER replies directly; the chat list shows it.
	must[*support.ChatMessage](t)(sp.Reply(ctx, tg, "Здравствуйте! Чем ещё помочь?"))
	chats := must[[]support.Chat](t)(sp.Chats(ctx, support.ChatFilter{Kind: "CUSTOMER"}))
	if len(chats) != 1 || chats[0].NeedsReply || chats[0].LastDirection != "OUT" {
		t.Fatalf("chats %+v", chats)
	}
	if found := must[[]support.Chat](t)(sp.Chats(ctx, support.ChatFilter{Query: "пробный"})); len(found) != 1 {
		t.Fatalf("search by message text: %d", len(found))
	}

	// Study runs in the background and stores an overview.
	must[*support.SupportService](t)(sp.Study(ctx, sv.ID))
	for i := 0; i < 100; i++ {
		s := must[*support.SupportService](t)(sp.GetService(ctx, sv.ID))
		if s.AIStudyStatus != nil && *s.AIStudyStatus != "RUNNING" {
			if *s.AIStudyStatus != "DONE" || s.AIOverview == nil || len(s.AIGaps) == 0 {
				t.Fatalf("study result %+v", s)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("study did not finish")
}
