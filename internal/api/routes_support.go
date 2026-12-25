package api

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/support"
)

func int64Param(r *http.Request, name string) (int64, error) {
	v, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil {
		return 0, apperr.Validation(name + " must be a number")
	}
	return v, nil
}

// supportRoutes: Telegram conversations (OWNER only) and the services knowledge base.
func (a *API) supportRoutes(r chi.Router) {
	sp := a.app.Support

	r.Get("/conversations", a.ok(func(r *http.Request) (any, error) {
		return list(sp.Chats(r.Context(), support.ChatFilter{Kind: qs(r, "kind"), Query: qs(r, "q"), Limit: qInt(r, "limit", 100), Offset: qInt(r, "offset", 0)}))
	}))
	r.Get("/conversations/{chatID}", a.ok(func(r *http.Request) (any, error) {
		chatID, err := int64Param(r, "chatID")
		if err != nil {
			return nil, err
		}
		before, _ := strconv.ParseInt(qs(r, "before"), 10, 64)
		return one(sp.Conversation(r.Context(), chatID, before, qInt(r, "limit", 200)))
	}))
	r.Post("/conversations/{chatID}/messages", a.made(func(r *http.Request) (any, error) {
		chatID, err := int64Param(r, "chatID")
		if err != nil {
			return nil, err
		}
		in, err := decode[struct {
			Text string `json:"text"`
		}](r)
		if err != nil {
			return nil, err
		}
		return one(sp.Reply(r.Context(), chatID, in.Text))
	}))
	r.Post("/conversations/{chatID}/resolve", a.none(func(r *http.Request) error {
		chatID, err := int64Param(r, "chatID")
		if err != nil {
			return err
		}
		return sp.Resolve(r.Context(), chatID)
	}))
	r.Post("/conversations/messages/{msgID}/send", a.ok(func(r *http.Request) (any, error) {
		msgID, err := int64Param(r, "msgID")
		if err != nil {
			return nil, err
		}
		in, err := decode[struct {
			Text *string `json:"text"`
		}](r)
		if err != nil {
			return nil, err
		}
		return one(sp.SendDraft(r.Context(), msgID, in.Text))
	}))
	r.Post("/conversations/messages/{msgID}/discard", a.none(func(r *http.Request) error {
		msgID, err := int64Param(r, "msgID")
		if err != nil {
			return err
		}
		return sp.DiscardDraft(r.Context(), msgID)
	}))

	r.Get("/support/settings", a.ok(func(r *http.Request) (any, error) { return one(sp.Settings(r.Context())) }))
	r.Put("/support/settings", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[support.SettingsInput](r)
		if err != nil {
			return nil, err
		}
		return one(sp.UpdateSettings(r.Context(), in))
	}))
	r.Post("/support/test", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[struct {
			Question string `json:"question"`
		}](r)
		if err != nil {
			return nil, err
		}
		return one(sp.TestAnswer(r.Context(), in.Question))
	}))
	r.Get("/support/services", a.ok(func(r *http.Request) (any, error) {
		return list(sp.ListServices(r.Context(), qs(r, "archived") == "true"))
	}))
	r.Post("/support/services", a.made(func(r *http.Request) (any, error) {
		in, err := decode[support.ServiceInput](r)
		if err != nil {
			return nil, err
		}
		return one(sp.CreateService(r.Context(), in))
	}))
	r.Get("/support/services/{id}", a.ok(func(r *http.Request) (any, error) {
		sid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(sp.GetService(r.Context(), sid))
	}))
	r.Patch("/support/services/{id}", a.ok(func(r *http.Request) (any, error) {
		sid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[support.ServiceInput](r)
		if err != nil {
			return nil, err
		}
		return one(sp.UpdateService(r.Context(), sid, in))
	}))
	r.Post("/support/services/{id}/study", a.ok(func(r *http.Request) (any, error) {
		sid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(sp.Study(r.Context(), sid))
	}))
	r.Post("/support/services/{id}/documents", a.made(func(r *http.Request) (any, error) {
		sid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[support.DocumentInput](r)
		if err != nil {
			return nil, err
		}
		return one(sp.AddDocument(r.Context(), sid, in))
	}))
	r.Patch("/support/documents/{id}", a.ok(func(r *http.Request) (any, error) {
		did, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[support.DocumentInput](r)
		if err != nil {
			return nil, err
		}
		return one(sp.UpdateDocument(r.Context(), did, in))
	}))
	r.Delete("/support/documents/{id}", a.none(func(r *http.Request) error {
		did, err := id(r, "id")
		if err != nil {
			return err
		}
		return sp.DeleteDocument(r.Context(), did)
	}))
}
