// Package auth implements Dashboard login (one-time code via Telegram, one-time login links),
// server-side sessions, CSRF protection and the authentication middleware (SECURITY_DESIGN §2).
package auth

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/httpx"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

const CookieName = "pam_session"

// Messenger delivers login codes (implemented by the Telegram client).
type Messenger interface {
	SendText(ctx context.Context, chatID int64, text string) error
}

type Service struct {
	db           *database.DB
	users        *users.Service
	audit        *audit.Service
	messenger    Messenger
	sessionTTL   time.Duration
	cookieSecure bool
	baseURL      string
	codeLimiter  *httpx.RateLimiter
	// OwnerOnly closes the dashboard to everyone but the OWNER; others work through Telegram.
	OwnerOnly bool
}

var errOwnerOnly = apperr.Forbidden("панель доступна только владельцу системы")

func New(db *database.DB, u *users.Service, a *audit.Service, m Messenger, ttl time.Duration, cookieSecure bool, baseURL string) *Service {
	s := &Service{db: db, users: u, audit: a, messenger: m, sessionTTL: ttl, cookieSecure: cookieSecure, baseURL: baseURL,
		codeLimiter: httpx.NewRateLimiter(5, 5)}
	u.OnDeactivate = s.RevokeAllSessions
	return s
}

func (s *Service) SetMessenger(m Messenger) { s.messenger = m }

type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	CSRFToken string
	ExpiresAt time.Time
}

// RequestCode sends a one-time login code to the user's Telegram. The response never reveals
// whether the user exists (no user enumeration).
func (s *Service) RequestCode(ctx context.Context, telegram, ip string) error {
	telegram = strings.TrimSpace(telegram)
	if telegram == "" {
		return apperr.Validation("telegram username or id is required")
	}
	if !s.codeLimiter.Allow("ip:"+ip) || !s.codeLimiter.Allow("tg:"+strings.ToLower(telegram)) {
		return apperr.RateLimited("too many login attempts, try again later")
	}
	var u *users.User
	var err error
	if id, perr := strconv.ParseInt(telegram, 10, 64); perr == nil {
		u, err = s.users.ByTelegramID(ctx, id)
	} else {
		u, err = s.users.ByTelegramUsername(ctx, telegram)
	}
	if err != nil || u.Status != "ACTIVE" || u.TelegramID == nil || (s.OwnerOnly && u.Role != actor.RoleOwner) {
		s.audit.DeniedTelegram(ctx, 0, "login.request_code:unknown")
		return nil
	}
	if s.messenger == nil {
		return apperr.Unavailable("telegram_unavailable", "Telegram is not configured; use `server login-link` on the server")
	}
	code := crypto.RandomDigits(6)
	if _, err := s.db.Pool.Exec(ctx, `INSERT INTO login_codes (user_id, kind, code_hash, expires_at, requested_ip) VALUES ($1,'CODE',$2, now() + interval '5 minutes', $3)`,
		u.ID, crypto.HashToken(u.ID.String()+":"+code), ip); err != nil {
		return err
	}
	return s.messenger.SendText(ctx, *u.TelegramID, fmt.Sprintf("Код входа в Personal AI Manager: %s\nДействует 5 минут. Никому не сообщайте его.\nЕсли вы не запрашивали вход — проигнорируйте сообщение.", code))
}

// VerifyCode checks a code (max 5 attempts per code) and creates a session.
func (s *Service) VerifyCode(ctx context.Context, telegram, code, ip, ua string) (*Session, string, *users.User, error) {
	var u *users.User
	var err error
	if id, perr := strconv.ParseInt(strings.TrimSpace(telegram), 10, 64); perr == nil {
		u, err = s.users.ByTelegramID(ctx, id)
	} else {
		u, err = s.users.ByTelegramUsername(ctx, strings.TrimSpace(telegram))
	}
	invalid := apperr.Unauthenticated("invalid or expired code")
	if err != nil || u.Status != "ACTIVE" {
		return nil, "", nil, invalid
	}
	var sess *Session
	var token string
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var id uuid.UUID
		var hash []byte
		var attempts int
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT id, code_hash, attempts FROM login_codes
			WHERE user_id=$1 AND kind='CODE' AND consumed_at IS NULL AND expires_at > now()
			ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, u.ID).Scan(&id, &hash, &attempts)
		if err != nil {
			return invalid
		}
		if attempts >= 5 {
			return invalid
		}
		if !crypto.EqualHash(hash, crypto.HashToken(u.ID.String()+":"+strings.TrimSpace(code))) {
			_, _ = s.db.Q(ctx).Exec(ctx, `UPDATE login_codes SET attempts=attempts+1 WHERE id=$1`, id)
			return errAttempt
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE login_codes SET consumed_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		sess, token, err = s.createSession(ctx, u, ip, ua)
		return err
	})
	if err == errAttempt {
		return nil, "", nil, invalid
	}
	if err != nil {
		return nil, "", nil, err
	}
	return sess, token, u, nil
}

var errAttempt = fmt.Errorf("wrong code")

// CreateLoginLink returns a one-time login URL (CLI fallback and Telegram /login command).
func (s *Service) CreateLoginLink(ctx context.Context, userID uuid.UUID, ttl time.Duration) (string, error) {
	if s.OwnerOnly {
		if u, err := s.users.ByID(actor.System(ctx), userID); err != nil || u.Role != actor.RoleOwner {
			return "", errOwnerOnly
		}
	}
	token := crypto.RandomToken(24)
	if _, err := s.db.Pool.Exec(ctx, `INSERT INTO login_codes (user_id, kind, code_hash, expires_at) VALUES ($1,'LINK',$2, now() + make_interval(secs => $3))`,
		userID, crypto.HashToken(token), ttl.Seconds()); err != nil {
		return "", err
	}
	return s.baseURL + "/api/v1/auth/login/link?token=" + token, nil
}

// ConsumeLoginLink validates a one-time link token and creates a session.
func (s *Service) ConsumeLoginLink(ctx context.Context, token, ip, ua string) (*Session, string, error) {
	var sess *Session
	var stoken string
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var id, userID uuid.UUID
		err := s.db.Q(ctx).QueryRow(ctx, `UPDATE login_codes SET consumed_at=now()
			WHERE code_hash=$1 AND kind='LINK' AND consumed_at IS NULL AND expires_at > now() RETURNING id, user_id`,
			crypto.HashToken(token)).Scan(&id, &userID)
		if err != nil {
			return apperr.Unauthenticated("login link is invalid or expired")
		}
		u, err := s.users.ByID(ctx, userID)
		if err != nil || u.Status != "ACTIVE" {
			return apperr.Unauthenticated("user is not active")
		}
		sess, stoken, err = s.createSession(ctx, u, ip, ua)
		return err
	})
	return sess, stoken, err
}

func (s *Service) createSession(ctx context.Context, u *users.User, ip, ua string) (*Session, string, error) {
	if s.OwnerOnly && u.Role != actor.RoleOwner {
		return nil, "", errOwnerOnly
	}
	token := crypto.RandomToken(32)
	csrf := crypto.RandomToken(24)
	sess := &Session{UserID: u.ID, CSRFToken: csrf, ExpiresAt: time.Now().Add(s.sessionTTL)}
	if len(ua) > 300 {
		ua = ua[:300]
	}
	if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO user_sessions (user_id, token_hash, csrf_token, expires_at, ip, user_agent)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, u.ID, crypto.HashToken(token), csrf, sess.ExpiresAt, ip, ua).Scan(&sess.ID); err != nil {
		return nil, "", err
	}
	actx := actor.With(ctx, &actor.Actor{Kind: actor.KindUser, UserID: u.ID, Role: u.Role, Channel: actor.ChannelWeb, IP: ip})
	if _, err := s.audit.Log(actx, "auth.login", nil, "session", sess.ID, nil); err != nil {
		return nil, "", err
	}
	return sess, token, nil
}

// RevokeAllSessions is called when a user is deactivated.
func (s *Service) RevokeAllSessions(ctx context.Context, userID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return err
}

func (s *Service) Logout(ctx context.Context, sessionID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE id=$1`, sessionID)
	if err == nil {
		_, _ = s.audit.Log(ctx, "auth.logout", nil, "session", sessionID, nil)
	}
	return err
}

type SessionInfo struct {
	ID         uuid.UUID `db:"id" json:"id"`
	CreatedAt  time.Time `db:"created_at" json:"created_at"`
	LastSeenAt time.Time `db:"last_seen_at" json:"last_seen_at"`
	ExpiresAt  time.Time `db:"expires_at" json:"expires_at"`
	IP         *string   `db:"ip" json:"ip"`
	UserAgent  *string   `db:"user_agent" json:"user_agent"`
	Current    bool      `db:"current" json:"current"`
}

func (s *Service) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	a := actor.From(ctx)
	return database.CollectRows[SessionInfo](s.db.Q(ctx).Query(ctx, `SELECT id, created_at, last_seen_at, expires_at, ip, user_agent, (id = $2) AS current
		FROM user_sessions WHERE user_id=$1 AND revoked_at IS NULL AND expires_at > now() ORDER BY created_at DESC`, a.UserID, a.SessionID))
}

func (s *Service) RevokeOwnSession(ctx context.Context, id uuid.UUID) error {
	a := actor.From(ctx)
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE id=$1 AND user_id=$2`, id, a.UserID)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound("session")
	}
	return err
}

// SetCookie writes the session cookie.
func (s *Service) SetCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", Expires: expires, HttpOnly: true,
		Secure: s.cookieSecure, SameSite: http.SameSiteStrictMode})
}

func (s *Service) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteStrictMode})
}

// Middleware authenticates the session cookie, enforces CSRF on unsafe methods and puts the actor in ctx.
func (s *Service) Middleware(log interface {
	Warn(msg string, args ...any)
}) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := r.Cookie(CookieName)
			if err != nil || c.Value == "" {
				unauth(w, r, "not authenticated")
				return
			}
			var (
				sid, uid           uuid.UUID
				csrf, role, status string
				name               string
				tg                 *int64
				lastSeen           time.Time
			)
			err = s.db.Pool.QueryRow(r.Context(), `SELECT s.id, s.user_id, s.csrf_token, s.last_seen_at, u.role, u.status, u.display_name, u.telegram_id
				FROM user_sessions s JOIN users u ON u.id=s.user_id
				WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at > now()`, crypto.HashToken(c.Value)).
				Scan(&sid, &uid, &csrf, &lastSeen, &role, &status, &name, &tg)
			if err != nil {
				s.ClearCookie(w)
				unauth(w, r, "session expired")
				return
			}
			if status != "ACTIVE" {
				s.ClearCookie(w)
				unauth(w, r, "user is deactivated")
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				if !crypto.EqualHash([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) {
					httpx.JSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"code": "csrf_failed", "message": "missing or invalid CSRF token"}})
					return
				}
			}
			if time.Since(lastSeen) > time.Minute {
				_, _ = s.db.Pool.Exec(r.Context(), `UPDATE user_sessions SET last_seen_at=now() WHERE id=$1`, sid)
			}
			a := &actor.Actor{Kind: actor.KindUser, UserID: uid, Role: role, Name: name, Channel: actor.ChannelWeb, SessionID: &sid,
				RequestID: httpx.RequestID(r.Context()), IP: httpx.ClientIP(r), UserAgent: r.UserAgent()}
			if tg != nil {
				a.TelegramID = *tg
			}
			ctx := actor.With(r.Context(), a)
			ctx = context.WithValue(ctx, csrfKey{}, csrf)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type csrfKey struct{}

// CSRF returns the session CSRF token from ctx.
func CSRF(ctx context.Context) string {
	v, _ := ctx.Value(csrfKey{}).(string)
	return v
}

func unauth(w http.ResponseWriter, r *http.Request, msg string) {
	httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": "unauthenticated", "message": msg, "request_id": httpx.RequestID(r.Context())}})
}

// Cleanup deletes expired technical rows.
func (s *Service) Cleanup(ctx context.Context) error {
	_, err := s.db.Pool.Exec(ctx, `
		DELETE FROM login_codes WHERE expires_at < now() - interval '1 day';
		DELETE FROM user_sessions WHERE expires_at < now() - interval '30 days';
		DELETE FROM idempotency_keys WHERE expires_at < now();
		DELETE FROM telegram_updates WHERE received_at < now() - interval '30 days';
		DELETE FROM telegram_callbacks WHERE expires_at < now() - interval '1 day';
		DELETE FROM jobs WHERE status IN ('SUCCEEDED','CANCELLED') AND finished_at < now() - interval '30 days';`)
	return err
}
