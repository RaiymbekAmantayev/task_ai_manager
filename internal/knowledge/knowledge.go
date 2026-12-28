// Package knowledge is the per-project Knowledge Base (spec §9) with PostgreSQL full-text search.
package knowledge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

var Types = []string{"ARCHITECTURE", "BUSINESS_RULES", "DATABASE", "API", "INTEGRATIONS", "DEPLOYMENT", "TECHNICAL_DECISIONS", "KNOWN_ISSUES",
	"TECHNICAL_DEBT", "SPECIFICATIONS", "INCIDENT_HISTORY", "CHANGE_HISTORY"}

type Entry struct {
	ID                 uuid.UUID `db:"id" json:"id"`
	ProjectID          uuid.UUID `db:"project_id" json:"project_id"`
	Type               string    `db:"knowledge_type" json:"knowledge_type"`
	Title              string    `db:"title" json:"title"`
	Content            string    `db:"content" json:"content"`
	SourceType         *string   `db:"source_type" json:"source_type"`
	SourceRef          *string   `db:"source_ref" json:"source_ref"`
	SourceVersion      *string   `db:"source_version" json:"source_version"`
	Confidence         string    `db:"confidence" json:"confidence"`
	VerificationStatus string    `db:"verification_status" json:"verification_status"`
	AIGenerated        bool      `db:"ai_generated" json:"ai_generated"`
	CreatedAt          time.Time `db:"created_at" json:"created_at"`
	UpdatedAt          time.Time `db:"updated_at" json:"updated_at"`
	Rank               float64   `db:"rank" json:"rank,omitempty"`
	Snippet            string    `db:"snippet" json:"snippet,omitempty"`
}

const cols = `id, project_id, knowledge_type, title, content, source_type, source_ref, source_version, confidence, verification_status, ai_generated, created_at, updated_at`

type Service struct {
	db    *database.DB
	perms *permissions.Service
	audit *audit.Service
}

func New(db *database.DB, p *permissions.Service, a *audit.Service) *Service {
	return &Service{db: db, perms: p, audit: a}
}

type ListFilter struct {
	ProjectID uuid.UUID
	Type      string
	Query     string
	Limit     int
	Offset    int
}

// List returns entries of a project; with Query it runs FTS (russian + english) and returns ranked snippets.
func (s *Service) List(ctx context.Context, f ListFilter) ([]Entry, error) {
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, f.ProjectID); err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args := []any{f.ProjectID}
	where := "project_id=$1"
	if f.Type != "" {
		args = append(args, f.Type)
		where += fmt.Sprintf(" AND knowledge_type=$%d", len(args))
	}
	q := strings.TrimSpace(f.Query)
	if q == "" {
		args = append(args, f.Limit, f.Offset)
		return database.CollectRows[Entry](s.db.Q(ctx).Query(ctx, fmt.Sprintf(`SELECT %s, 0::float8 AS rank, '' AS snippet FROM project_knowledge WHERE %s
			ORDER BY updated_at DESC LIMIT $%d OFFSET $%d`, cols, where, len(args)-1, len(args)), args...))
	}
	args = append(args, q)
	qi := len(args)
	args = append(args, f.Limit, f.Offset)
	return database.CollectRows[Entry](s.db.Q(ctx).Query(ctx, fmt.Sprintf(`
		WITH q AS (SELECT plainto_tsquery('russian', $%[1]d) AS ru, plainto_tsquery('english', $%[1]d) AS en)
		SELECT %[2]s, ts_rank(search, q.ru || q.en)::float8 AS rank,
		       ts_headline('russian', content, q.ru, 'MaxFragments=2, MaxWords=25, MinWords=8, StartSel=«, StopSel=»') AS snippet
		FROM project_knowledge, q WHERE %[3]s AND (search @@ q.ru OR search @@ q.en OR title ILIKE '%%' || $%[1]d || '%%')
		ORDER BY rank DESC, updated_at DESC LIMIT $%[4]d OFFSET $%[5]d`, qi, cols, where, len(args)-1, len(args)), args...))
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Entry, error) {
	e, err := database.CollectOne[Entry](s.db.Q(ctx).Query(ctx, `SELECT `+cols+`, 0::float8 AS rank, '' AS snippet FROM project_knowledge WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewProject, e.ProjectID); err != nil {
		return nil, err
	}
	return &e, nil
}

type Input struct {
	ProjectID          uuid.UUID `json:"project_id"`
	Type               string    `json:"knowledge_type"`
	Title              string    `json:"title"`
	Content            string    `json:"content"`
	SourceType         string    `json:"source_type"`
	SourceRef          string    `json:"source_ref"`
	SourceVersion      string    `json:"source_version"`
	Confidence         string    `json:"confidence"`
	VerificationStatus string    `json:"verification_status"`
	AIGenerated        bool      `json:"-"`
}

func (s *Service) validate(in *Input) error {
	if !slices.Contains(Types, in.Type) {
		return apperr.Validation("unknown knowledge_type")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || strings.TrimSpace(in.Content) == "" {
		return apperr.Validation("title and content are required")
	}
	if len(in.Content) > 500_000 {
		return apperr.Validation("content is too long")
	}
	if in.Confidence == "" {
		in.Confidence = "MEDIUM"
	}
	if !slices.Contains([]string{"HIGH", "MEDIUM", "LOW"}, in.Confidence) {
		return apperr.Validation("confidence must be HIGH, MEDIUM or LOW")
	}
	if in.VerificationStatus == "" {
		in.VerificationStatus = "UNVERIFIED"
	}
	if !slices.Contains([]string{"UNVERIFIED", "VERIFIED", "OUTDATED"}, in.VerificationStatus) {
		return apperr.Validation("verification_status must be UNVERIFIED, VERIFIED or OUTDATED")
	}
	if in.AIGenerated && in.VerificationStatus == "VERIFIED" {
		in.VerificationStatus = "UNVERIFIED" // AI output is never auto-verified
	}
	return nil
}

func (s *Service) Create(ctx context.Context, in Input) (*Entry, error) {
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, in.ProjectID); err != nil {
		return nil, err
	}
	if err := s.validate(&in); err != nil {
		return nil, err
	}
	var id uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO project_knowledge (project_id, knowledge_type, title, content, source_type, source_ref, source_version,
			confidence, verification_status, ai_generated, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
			in.ProjectID, in.Type, in.Title, in.Content, nullStr(in.SourceType), nullStr(in.SourceRef), nullStr(in.SourceVersion), in.Confidence,
			in.VerificationStatus, in.AIGenerated, actor.UserIDPtr(ctx)).Scan(&id); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "knowledge.created", &in.ProjectID, "knowledge", id, map[string]any{"type": in.Type, "title": in.Title})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in Input) (*Entry, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.EditTasks, cur.ProjectID); err != nil {
		return nil, err
	}
	in.ProjectID = cur.ProjectID
	if in.Type == "" {
		in.Type = cur.Type
	}
	if in.Title == "" {
		in.Title = cur.Title
	}
	if in.Content == "" {
		in.Content = cur.Content
	}
	if err := s.validate(&in); err != nil {
		return nil, err
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE project_knowledge SET knowledge_type=$2, title=$3, content=$4, source_type=coalesce($5,source_type),
			source_ref=coalesce($6,source_ref), source_version=coalesce($7,source_version), confidence=$8, verification_status=$9 WHERE id=$1`,
			id, in.Type, in.Title, in.Content, nullStr(in.SourceType), nullStr(in.SourceRef), nullStr(in.SourceVersion), in.Confidence, in.VerificationStatus); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "knowledge.updated", &cur.ProjectID, "knowledge", id, map[string]any{"verification_status": in.VerificationStatus})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.ManageProjects, cur.ProjectID); err != nil {
		return err
	}
	if cur.SourceType != nil && *cur.SourceType == "CUSTOMER_APPROVAL" {
		return apperr.Rule("approval_record", "records of customer approvals cannot be deleted; mark them OUTDATED instead")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM project_knowledge WHERE id=$1`, id); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "knowledge.deleted", &cur.ProjectID, "knowledge", id, map[string]any{"title": cur.Title})
		return err
	})
}

// UpsertSystem writes a system-generated entry identified by (project, source_type, source_ref), replacing the previous one.
func (s *Service) UpsertSystem(ctx context.Context, in Input) error {
	if err := s.validate(&in); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM project_knowledge WHERE project_id=$1 AND source_type=$2 AND source_ref=$3`, in.ProjectID, in.SourceType, in.SourceRef); err != nil {
			return err
		}
		_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO project_knowledge (project_id, knowledge_type, title, content, source_type, source_ref, source_version, confidence, verification_status, ai_generated)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, in.ProjectID, in.Type, in.Title, in.Content, nullStr(in.SourceType), nullStr(in.SourceRef), nullStr(in.SourceVersion),
			in.Confidence, in.VerificationStatus, in.AIGenerated)
		return err
	})
}

// DocumentSource marks entries that follow a Markdown file of a connected source. Edit the file, not the entry.
const DocumentSource = "REPO_DOC"

// ReplaceDocument stores the parts of one document (ref) in place of its previous version and reports
// whether anything changed. The same version in the same project is left untouched.
func (s *Service) ReplaceDocument(ctx context.Context, projectID uuid.UUID, ref, version string, parts []Input) (bool, error) {
	changed := false
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		var same bool
		if err := q.QueryRow(ctx, `SELECT coalesce(bool_and(project_id=$2 AND source_version IS NOT DISTINCT FROM $3), false)
			FROM project_knowledge WHERE source_type=$4 AND source_ref=$1`, ref, projectID, version, DocumentSource).Scan(&same); err != nil {
			return err
		}
		if same {
			return nil
		}
		tag, err := q.Exec(ctx, `DELETE FROM project_knowledge WHERE source_type=$2 AND source_ref=$1`, ref, DocumentSource)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 && len(parts) == 0 {
			return nil
		}
		changed = true
		for _, in := range parts {
			if err := s.validate(&in); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `INSERT INTO project_knowledge (project_id, knowledge_type, title, content, source_type, source_ref, source_version, confidence, verification_status)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, projectID, in.Type, in.Title, in.Content, DocumentSource, ref, version, in.Confidence, in.VerificationStatus); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "knowledge.document_synced", &projectID, "knowledge", ref, map[string]any{"parts": len(parts)})
		return err
	})
	return changed, err
}

// RetireDocuments marks documents whose ref starts with prefix and is not in keep as outdated.
// Their version is cleared, so a file that comes back is imported again.
func (s *Service) RetireDocuments(ctx context.Context, prefix string, keep []string) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE project_knowledge SET verification_status='OUTDATED', source_version=NULL
		WHERE source_type=$1 AND starts_with(source_ref, $2) AND NOT (source_ref = ANY($3)) AND source_version IS NOT NULL`, DocumentSource, prefix, keep)
	return err
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
