// Package support is customer support through the Telegram bot: a log of every conversation
// (visible to the OWNER), a knowledge base about the services the company works with, and AI
// answers to customer questions grounded only in that knowledge base.
package support

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// Sender delivers a text message to a Telegram chat without logging it (the support service logs).
type Sender interface {
	Deliver(ctx context.Context, chatID int64, text string) (int64, error)
}

type Service struct {
	db     *database.DB
	log    *slog.Logger
	perms  *permissions.Service
	audit  *audit.Service
	notify *notifications.Service
	ai     *ai.Service
	sender Sender
}

func New(db *database.DB, log *slog.Logger, p *permissions.Service, a *audit.Service, n *notifications.Service, aiSvc *ai.Service) *Service {
	return &Service{db: db, log: log, perms: p, audit: a, notify: n, ai: aiSvc}
}

// SetSender connects the Telegram bot (nil when Telegram is disabled).
func (s *Service) SetSender(snd Sender) { s.sender = snd }

// ---------- settings ----------

const (
	ModeOff      = "OFF"      // AI does not answer anyone
	ModeContacts = "CONTACTS" // staff and known customer contacts
	ModeEveryone = "EVERYONE" // anyone who writes to the bot
)

type Settings struct {
	Mode              string `json:"mode"`
	AutoAnswer        bool   `json:"auto_answer"`
	DailyLimitPerChat int    `json:"daily_limit_per_chat"`
}

func (s *Service) settings(ctx context.Context) Settings {
	st := Settings{Mode: ModeContacts, AutoAnswer: true, DailyLimitPerChat: 20}
	rows, err := s.db.Pool.Query(ctx, `SELECT key, value FROM system_settings WHERE key LIKE 'support.%'`)
	if err != nil {
		return st
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v []byte
		if rows.Scan(&k, &v) != nil {
			continue
		}
		switch k {
		case "support.mode":
			_ = json.Unmarshal(v, &st.Mode)
		case "support.auto_answer":
			_ = json.Unmarshal(v, &st.AutoAnswer)
		case "support.daily_limit_per_chat":
			_ = json.Unmarshal(v, &st.DailyLimitPerChat)
		}
	}
	return st
}

func (s *Service) Settings(ctx context.Context) (*Settings, error) {
	if err := s.perms.RequireOwner(ctx, "support.settings"); err != nil {
		return nil, err
	}
	st := s.settings(ctx)
	return &st, nil
}

type SettingsInput struct {
	Mode              *string `json:"mode"`
	AutoAnswer        *bool   `json:"auto_answer"`
	DailyLimitPerChat *int    `json:"daily_limit_per_chat"`
}

func (s *Service) UpdateSettings(ctx context.Context, in SettingsInput) (*Settings, error) {
	if err := s.perms.RequireOwner(ctx, "support.settings"); err != nil {
		return nil, err
	}
	if in.Mode != nil && !slices.Contains([]string{ModeOff, ModeContacts, ModeEveryone}, *in.Mode) {
		return nil, apperr.Validation("mode must be OFF, CONTACTS or EVERYONE")
	}
	if in.DailyLimitPerChat != nil && (*in.DailyLimitPerChat < 1 || *in.DailyLimitPerChat > 500) {
		return nil, apperr.Validation("daily_limit_per_chat must be between 1 and 500")
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		set := func(key string, v any) error {
			b, _ := json.Marshal(v)
			_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO system_settings (key, value, updated_by, updated_at) VALUES ($1,$2,$3,now())
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_by=EXCLUDED.updated_by, updated_at=now()`, key, b, actor.UserIDPtr(ctx))
			return err
		}
		if in.Mode != nil {
			if err := set("support.mode", *in.Mode); err != nil {
				return err
			}
		}
		if in.AutoAnswer != nil {
			if err := set("support.auto_answer", *in.AutoAnswer); err != nil {
				return err
			}
		}
		if in.DailyLimitPerChat != nil {
			if err := set("support.daily_limit_per_chat", *in.DailyLimitPerChat); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "support.settings_updated", nil, "system_settings", "support",
			map[string]any{"mode": in.Mode, "auto_answer": in.AutoAnswer, "daily_limit_per_chat": in.DailyLimitPerChat})
		return err
	})
	if err != nil {
		return nil, err
	}
	st := s.settings(ctx)
	return &st, nil
}

// ---------- services knowledge base ----------

type SupportService struct {
	ID            uuid.UUID  `db:"id" json:"id"`
	Name          string     `db:"name" json:"name"`
	Summary       string     `db:"summary" json:"summary"`
	Website       *string    `db:"website" json:"website"`
	Status        string     `db:"status" json:"status"`
	AIOverview    *string    `db:"ai_overview" json:"ai_overview"`
	AIGaps        []string   `db:"ai_gaps" json:"ai_gaps"`
	AIStudiedAt   *time.Time `db:"ai_studied_at" json:"ai_studied_at"`
	AIStudyStatus *string    `db:"ai_study_status" json:"ai_study_status"`
	AIStudyError  *string    `db:"ai_study_error" json:"ai_study_error"`
	CreatedAt     time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt     time.Time  `db:"updated_at" json:"updated_at"`
	DocCount      int        `db:"doc_count" json:"doc_count"`
	Chars         int        `db:"chars" json:"chars"`
	Documents     []Document `db:"-" json:"documents,omitempty"`
}

const serviceCols = `s.id, s.name, s.summary, s.website, s.status, s.ai_overview, s.ai_gaps, s.ai_studied_at, s.ai_study_status, s.ai_study_error,
	s.created_at, s.updated_at,
	(SELECT count(*) FROM support_documents d WHERE d.service_id=s.id)::int AS doc_count,
	(SELECT coalesce(sum(length(d.content)),0) FROM support_documents d WHERE d.service_id=s.id)::int AS chars`

type Document struct {
	ID        uuid.UUID `db:"id" json:"id"`
	ServiceID uuid.UUID `db:"service_id" json:"service_id"`
	Title     string    `db:"title" json:"title"`
	Content   string    `db:"content" json:"content"`
	Source    *string   `db:"source" json:"source"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

const docCols = `id, service_id, title, content, source, created_at, updated_at`

func (s *Service) ListServices(ctx context.Context, includeArchived bool) ([]SupportService, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	where := "s.status='ACTIVE'"
	if includeArchived {
		where = "true"
	}
	return database.CollectRows[SupportService](s.db.Q(ctx).Query(ctx, `SELECT `+serviceCols+` FROM support_services s WHERE `+where+
		` ORDER BY s.status, lower(s.name)`))
}

func (s *Service) service(ctx context.Context, id uuid.UUID) (*SupportService, error) {
	sv, err := database.CollectOne[SupportService](s.db.Q(ctx).Query(ctx, `SELECT `+serviceCols+` FROM support_services s WHERE s.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &sv, nil
}

func (s *Service) GetService(ctx context.Context, id uuid.UUID) (*SupportService, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	sv, err := s.service(ctx, id)
	if err != nil {
		return nil, err
	}
	docs, err := database.CollectRows[Document](s.db.Q(ctx).Query(ctx, `SELECT `+docCols+` FROM support_documents WHERE service_id=$1 ORDER BY created_at`, id))
	if err != nil {
		return nil, err
	}
	sv.Documents = docs
	if sv.Documents == nil {
		sv.Documents = []Document{}
	}
	return sv, nil
}

type ServiceInput struct {
	Name       *string `json:"name"`
	Summary    *string `json:"summary"`
	Website    *string `json:"website"`
	Status     *string `json:"status"`
	AIOverview *string `json:"ai_overview"`
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	return &t
}

func (s *Service) CreateService(ctx context.Context, in ServiceInput) (*SupportService, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	name := trimPtr(in.Name)
	if name == nil || *name == "" || len(*name) > 200 {
		return nil, apperr.Validation("name is required (up to 200 characters)")
	}
	summary := ""
	if in.Summary != nil {
		summary = strings.TrimSpace(*in.Summary)
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO support_services (name, summary, website, created_by) VALUES ($1,$2,$3,$4) RETURNING id`,
			*name, summary, nullIfBlank(in.Website), actor.UserIDPtr(ctx)).Scan(&id); err != nil {
			return mapNameConflict(err)
		}
		_, err := s.audit.Log(ctx, "support.service_created", nil, "support_service", id, map[string]any{"name": *name})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetService(ctx, id)
}

func (s *Service) UpdateService(ctx context.Context, id uuid.UUID, in ServiceInput) (*SupportService, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	name := trimPtr(in.Name)
	if name != nil && (*name == "" || len(*name) > 200) {
		return nil, apperr.Validation("name is required (up to 200 characters)")
	}
	if in.Status != nil && *in.Status != "ACTIVE" && *in.Status != "ARCHIVED" {
		return nil, apperr.Validation("status must be ACTIVE or ARCHIVED")
	}
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var website any
		if in.Website != nil {
			website = nullIfBlank(in.Website)
		}
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE support_services SET name=COALESCE($2,name), summary=COALESCE($3,summary),
			website=CASE WHEN $4::boolean THEN $5 ELSE website END, status=COALESCE($6,status),
			ai_overview=CASE WHEN $7::boolean THEN $8 ELSE ai_overview END WHERE id=$1`,
			id, name, trimPtr(in.Summary), in.Website != nil, website, in.Status, in.AIOverview != nil, nullIfBlank(in.AIOverview))
		if err != nil {
			return mapNameConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("service")
		}
		_, err = s.audit.Log(ctx, "support.service_updated", nil, "support_service", id,
			map[string]any{"name": name, "status": in.Status, "overview_edited": in.AIOverview != nil})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetService(ctx, id)
}

func mapNameConflict(err error) error {
	if strings.Contains(err.Error(), "ux_support_services_name") {
		return apperr.Conflict("service_exists", "Сервис с таким названием уже есть")
	}
	return database.MapError(err)
}

type DocumentInput struct {
	Title   *string `json:"title"`
	Content *string `json:"content"`
	Source  *string `json:"source"`
}

const maxDocChars = 400_000

var tagRe = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>|<[^>]+>`)

// cleanContent normalises pasted or uploaded text; HTML files are reduced to their text.
func cleanContent(content, source string) string {
	c := strings.ReplaceAll(content, "\r\n", "\n")
	if strings.HasSuffix(strings.ToLower(source), ".html") || strings.HasSuffix(strings.ToLower(source), ".htm") {
		c = tagRe.ReplaceAllString(c, " ")
		c = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`).Replace(c)
	}
	c = strings.ToValidUTF8(c, "")
	return strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(c, "\n\n"))
}

func (s *Service) AddDocument(ctx context.Context, serviceID uuid.UUID, in DocumentInput) (*Document, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	title, content, source := strings.TrimSpace(deref(in.Title)), deref(in.Content), strings.TrimSpace(deref(in.Source))
	content = cleanContent(content, source)
	if title == "" {
		title = source
	}
	if title == "" || content == "" {
		return nil, apperr.Validation("title and content are required")
	}
	if len(content) > maxDocChars {
		return nil, apperr.Validation(fmt.Sprintf("document is too long (max %d characters): split it into several documents", maxDocChars))
	}
	if _, err := s.service(ctx, serviceID); err != nil {
		return nil, err
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO support_documents (service_id, title, content, source, created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			serviceID, title, content, nullIfBlank(&source), actor.UserIDPtr(ctx)).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if err := s.rechunk(ctx, id, serviceID, content); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "support.document_added", nil, "support_document", id, map[string]any{"service_id": serviceID, "title": title, "chars": len(content)})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.document(ctx, id)
}

func (s *Service) document(ctx context.Context, id uuid.UUID) (*Document, error) {
	d, err := database.CollectOne[Document](s.db.Q(ctx).Query(ctx, `SELECT `+docCols+` FROM support_documents WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &d, nil
}

func (s *Service) UpdateDocument(ctx context.Context, id uuid.UUID, in DocumentInput) (*Document, error) {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return nil, err
	}
	d, err := s.document(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Title != nil {
		if t := strings.TrimSpace(*in.Title); t != "" {
			d.Title = t
		}
	}
	if in.Content != nil {
		d.Content = cleanContent(*in.Content, deref(d.Source))
		if d.Content == "" {
			return nil, apperr.Validation("content is required")
		}
		if len(d.Content) > maxDocChars {
			return nil, apperr.Validation(fmt.Sprintf("document is too long (max %d characters)", maxDocChars))
		}
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE support_documents SET title=$2, content=$3 WHERE id=$1`, id, d.Title, d.Content); err != nil {
			return err
		}
		if in.Content != nil {
			if err := s.rechunk(ctx, id, d.ServiceID, d.Content); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "support.document_updated", nil, "support_document", id, map[string]any{"title": d.Title, "chars": len(d.Content)})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.document(ctx, id)
}

func (s *Service) DeleteDocument(ctx context.Context, id uuid.UUID) error {
	if err := s.perms.RequireOwner(ctx, "support.services"); err != nil {
		return err
	}
	d, err := s.document(ctx, id)
	if err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM support_documents WHERE id=$1`, id); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "support.document_deleted", nil, "support_document", id, map[string]any{"service_id": d.ServiceID, "title": d.Title})
		return err
	})
}

func (s *Service) rechunk(ctx context.Context, docID, serviceID uuid.UUID, content string) error {
	q := s.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM support_chunks WHERE document_id=$1`, docID); err != nil {
		return err
	}
	for i, c := range Chunk(content, 1500) {
		if _, err := q.Exec(ctx, `INSERT INTO support_chunks (document_id, service_id, position, content) VALUES ($1,$2,$3,$4)`, docID, serviceID, i, c); err != nil {
			return err
		}
	}
	return nil
}

// Chunk splits text into pieces of at most size bytes, preferring paragraph, then line, then
// sentence boundaries; it never cuts inside a UTF-8 character.
func Chunk(text string, size int) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			out = append(out, t)
		}
		cur.Reset()
	}
	var pieces []string
	for _, para := range strings.Split(text, "\n\n") {
		pieces = append(pieces, splitLong(para, size)...)
	}
	for _, p := range pieces {
		if cur.Len() > 0 && cur.Len()+len(p)+2 > size {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(p)
	}
	flush()
	return out
}

func splitLong(p string, size int) []string {
	if len(p) <= size {
		return []string{p}
	}
	for _, sep := range []string{"\n", ". "} {
		if strings.Contains(p, sep) {
			var out []string
			var cur strings.Builder
			for _, part := range strings.SplitAfter(p, sep) {
				if cur.Len() > 0 && cur.Len()+len(part) > size {
					out = append(out, cur.String())
					cur.Reset()
				}
				if len(part) > size {
					out = append(out, hardSplit(part, size)...)
					continue
				}
				cur.WriteString(part)
			}
			if cur.Len() > 0 {
				out = append(out, cur.String())
			}
			return out
		}
	}
	return hardSplit(p, size)
}

func hardSplit(p string, size int) []string {
	var out []string
	for len(p) > size {
		cut := size
		for cut > 0 && !utf8.RuneStart(p[cut]) {
			cut--
		}
		out = append(out, p[:cut])
		p = p[cut:]
	}
	if p != "" {
		out = append(out, p)
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nullIfBlank(p *string) *string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil
	}
	t := strings.TrimSpace(*p)
	return &t
}
