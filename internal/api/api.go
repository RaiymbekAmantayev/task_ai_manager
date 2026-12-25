// Package api is the HTTP transport (docs/API_SPECIFICATION.md). Handlers only decode input and call
// the service layer; every authorization decision is made inside the services.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/app"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/httpx"
)

// BotInfo is the part of the Telegram bot the API needs (nil when Telegram is disabled).
type BotInfo interface {
	InviteLink(token string) string
	Health() map[string]any
}

type API struct {
	app       *app.App
	log       *slog.Logger
	bot       BotInfo
	staticDir string
	version   string
	started   time.Time
	publicRL  *httpx.RateLimiter
	authRL    *httpx.RateLimiter
}

type Config struct {
	StaticDir string
	Version   string
	Bot       BotInfo
}

func New(a *app.App, log *slog.Logger, c Config) *API {
	return &API{app: a, log: log, bot: c.Bot, staticDir: c.StaticDir, version: c.Version, started: time.Now(),
		publicRL: httpx.NewRateLimiter(30, 10), authRL: httpx.NewRateLimiter(10, 5)}
}

// Handler builds the full HTTP handler.
func (a *API) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(httpx.RequestIDMiddleware, httpx.Recoverer(a.log), httpx.Logger(a.log), httpx.SecurityHeaders)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { httpx.JSON(w, 200, map[string]any{"status": "ok"}) })
	r.Get("/readyz", a.readyz)

	r.Route("/api/v1", func(r chi.Router) {
		// Public endpoints (rate-limited by IP).
		r.Group(func(r chi.Router) {
			r.Use(a.authRL.LimitByIP)
			r.Post("/auth/login/request-code", a.loginRequestCode)
			r.Post("/auth/login/verify", a.loginVerify)
			r.Get("/auth/login/link", a.loginLink)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.publicRL.LimitByIP)
			a.reviewRoutes(r)
		})
		// Authenticated endpoints (session cookie + CSRF for writes).
		r.Group(func(r chi.Router) {
			r.Use(a.app.Auth.Middleware(a.log))
			a.coreRoutes(r)
			a.workRoutes(r)
			a.opsRoutes(r)
			a.supportRoutes(r)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			httpx.Error(w, r, a.log, apperr.NotFound("endpoint"))
		})
	})
	if a.staticDir != "" {
		r.NotFound(a.spa)
	}
	return r
}

func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.app.DB.Pool.Ping(ctx); err != nil {
		httpx.JSON(w, 503, map[string]any{"status": "unavailable", "database": "down"})
		return
	}
	httpx.JSON(w, 200, map[string]any{"status": "ready"})
}

// spa serves the built dashboard; unknown non-API paths fall back to index.html (client routing).
func (a *API) spa(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		httpx.Error(w, r, a.log, apperr.NotFound("endpoint"))
		return
	}
	clean := filepath.Clean("/" + r.URL.Path)
	p := filepath.Join(a.staticDir, filepath.FromSlash(clean))
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		if strings.HasPrefix(clean, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFile(w, r, p)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(a.staticDir, "index.html"))
}

// ---------- handler helpers ----------

type handlerFn func(r *http.Request) (any, error)

func (a *API) ok(fn handlerFn) http.HandlerFunc   { return a.respond(200, fn) }
func (a *API) made(fn handlerFn) http.HandlerFunc { return a.respond(201, fn) }

func (a *API) respond(status int, fn handlerFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if err != nil {
			httpx.Error(w, r, a.log, err)
			return
		}
		if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		httpx.JSON(w, status, v)
	}
}

func (a *API) none(fn func(r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(r); err != nil {
			httpx.Error(w, r, a.log, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func id(r *http.Request, name string) (uuid.UUID, error) { return httpx.UUIDParam(r, name) }

func decode[T any](r *http.Request) (T, error) {
	var v T
	err := httpx.Decode(r, &v)
	return v, err
}

func qs(r *http.Request, name string) string { return strings.TrimSpace(r.URL.Query().Get(name)) }

func qInt(r *http.Request, name string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
		return v
	}
	return def
}

func qTime(r *http.Request, name string) (*time.Time, error) {
	v := qs(r, name)
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t, nil
		}
	}
	return nil, apperr.Validation(name + " must be RFC3339 or YYYY-MM-DD")
}

func list[T any](items []T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []T{}
	}
	return map[string]any{"items": items}, nil
}

func one[T any](v T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return v, nil
}

func isNotFound(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e) && e.Status == 404
}
