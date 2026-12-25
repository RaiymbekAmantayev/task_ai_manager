// Package specifications implements the Technical Specification Manager (spec §12): specs with versioned
// sections, internal review, freezing (canonical content + SHA-256) and immutable approved versions.
// Customer approval itself lives in package customerapproval.
package specifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// Version statuses (spec §13.1).
const (
	StatusDraft            = "DRAFT"
	StatusAnalysis         = "ANALYSIS"
	StatusClarification    = "CLARIFICATION"
	StatusInternalReview   = "INTERNAL_REVIEW"
	StatusPendingCustomer  = "PENDING_CUSTOMER_APPROVAL"
	StatusChangesRequested = "CHANGES_REQUESTED"
	StatusApproved         = "APPROVED"
	StatusRejected         = "REJECTED"
	StatusSuperseded       = "SUPERSEDED"
)

var SpecTypes = []string{"BUG", "FEATURE", "IMPROVEMENT", "GENERAL", "POST_INCIDENT"}

// editable statuses: sections can be changed only here.
var editable = []string{StatusDraft, StatusAnalysis, StatusClarification}

// manual transitions between working statuses (customer-facing transitions belong to customerapproval).
var manualTransitions = map[string][]string{
	StatusDraft:          {StatusAnalysis, StatusClarification, StatusInternalReview},
	StatusAnalysis:       {StatusDraft, StatusClarification, StatusInternalReview},
	StatusClarification:  {StatusDraft, StatusAnalysis, StatusInternalReview},
	StatusInternalReview: {StatusDraft},
}

const maxSectionLen = 200_000

type Spec struct {
	ID                uuid.UUID  `db:"id" json:"id"`
	ProjectID         uuid.UUID  `db:"project_id" json:"project_id"`
	ProjectKey        string     `db:"project_key" json:"project_key"`
	Number            int64      `db:"number" json:"number"`
	Key               string     `db:"key" json:"key"`
	Title             string     `db:"title" json:"title"`
	SpecType          string     `db:"spec_type" json:"spec_type"`
	RequestID         *uuid.UUID `db:"request_id" json:"request_id"`
	TaskID            *uuid.UUID `db:"task_id" json:"task_id"`
	CurrentVersionID  *uuid.UUID `db:"current_version_id" json:"current_version_id"`
	ApprovedVersionID *uuid.UUID `db:"approved_version_id" json:"approved_version_id"`
	Status            string     `db:"status" json:"status"`
	CurrentVersionNo  *int       `db:"current_version_number" json:"current_version_number"`
	CreatedBy         uuid.UUID  `db:"created_by" json:"created_by"`
	CreatedByName     string     `db:"created_by_name" json:"created_by_name"`
	CreatedAt         time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt         time.Time  `db:"updated_at" json:"updated_at"`
}

type Version struct {
	ID               uuid.UUID       `db:"id" json:"id"`
	SpecID           uuid.UUID       `db:"spec_id" json:"spec_id"`
	ProjectID        uuid.UUID       `db:"project_id" json:"project_id"`
	VersionNumber    int             `db:"version_number" json:"version_number"`
	Status           string          `db:"status" json:"status"`
	BasedOnVersionID *uuid.UUID      `db:"based_on_version_id" json:"based_on_version_id"`
	ChangeSummary    *string         `db:"change_summary" json:"change_summary"`
	FrozenAt         *time.Time      `db:"frozen_at" json:"frozen_at"`
	ContentHash      []byte          `db:"content_hash" json:"-"`
	ContentHashHex   string          `db:"-" json:"content_hash"`
	CanonicalContent json.RawMessage `db:"canonical_content" json:"-"`
	CreatedBy        uuid.UUID       `db:"created_by" json:"created_by"`
	CreatedAt        time.Time       `db:"created_at" json:"created_at"`
	Sections         []Section       `db:"-" json:"sections,omitempty"`
	Reviews          []Review        `db:"-" json:"reviews,omitempty"`
	ReadyToSubmit    bool            `db:"-" json:"ready_to_submit"`
}

type Section struct {
	ID          uuid.UUID       `db:"id" json:"id"`
	Key         string          `db:"section_key" json:"key"`
	Position    int             `db:"position" json:"position"`
	Title       string          `db:"title" json:"title"`
	Content     string          `db:"content" json:"content"`
	SourceRefs  json.RawMessage `db:"source_refs" json:"source_refs"`
	AIGenerated bool            `db:"ai_generated" json:"ai_generated"`
	UpdatedAt   time.Time       `db:"updated_at" json:"updated_at"`
}

type Review struct {
	ID           uuid.UUID `db:"id" json:"id"`
	ReviewerID   uuid.UUID `db:"reviewer_id" json:"reviewer_id"`
	ReviewerName string    `db:"reviewer_name" json:"reviewer_name"`
	Decision     string    `db:"decision" json:"decision"`
	Comments     string    `db:"comments" json:"comments"`
	CreatedAt    time.Time `db:"created_at" json:"created_at"`
}

type Service struct {
	db     *database.DB
	perms  *permissions.Service
	audit  *audit.Service
	notify *notifications.Service
	// RecordTaskEvent appends to a task's history (wired to tasks.Service.RecordEvent). Optional.
	RecordTaskEvent func(ctx context.Context, taskID uuid.UUID, typ string, to any, reason string) error
	// OnPendingSuperseded is called inside the transaction when a pending version is replaced by a new one,
	// so pending customer approvals can be cancelled (wired by customerapproval). Optional.
	OnPendingSuperseded func(ctx context.Context, versionID uuid.UUID) error
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, n *notifications.Service) *Service {
	return &Service{db: db, perms: p, audit: a, notify: n}
}

const specSelect = `SELECT fs.id, fs.project_id, p.key AS project_key, fs.number, p.key || '-SPEC-' || fs.number AS key, fs.title, fs.spec_type,
	fs.request_id, fs.task_id, fs.current_version_id, fs.approved_version_id, coalesce(cv.status, fs.status) AS status,
	cv.version_number AS current_version_number, fs.created_by, u.display_name AS created_by_name, fs.created_at, fs.updated_at
	FROM feature_specs fs JOIN projects p ON p.id=fs.project_id JOIN users u ON u.id=fs.created_by
	LEFT JOIN spec_versions cv ON cv.id=fs.current_version_id`

const versionSelect = `SELECT id, spec_id, project_id, version_number, status, based_on_version_id, change_summary, frozen_at,
	content_hash, canonical_content, created_by, created_at FROM spec_versions`

func (s *Service) loadSpec(ctx context.Context, id uuid.UUID) (*Spec, error) {
	sp, err := database.CollectOne[Spec](s.db.Q(ctx).Query(ctx, specSelect+` WHERE fs.id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &sp, nil
}

// Get returns a spec visible to the actor.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Spec, error) {
	sp, err := s.loadSpec(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewTasks, sp.ProjectID); err != nil {
		return nil, err
	}
	return sp, nil
}

// GetInternal loads a spec without permission checks (for other modules that already authorized).
func (s *Service) GetInternal(ctx context.Context, id uuid.UUID) (*Spec, error) {
	return s.loadSpec(ctx, id)
}

type ListFilter struct {
	ProjectID *uuid.UUID
	Status    string
	Query     string
	Limit     int
	Offset    int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Spec, error) {
	var args []any
	var where []string
	if f.ProjectID != nil {
		if err := s.perms.RequireProject(ctx, permissions.ViewTasks, *f.ProjectID); err != nil {
			return nil, err
		}
		args = append(args, *f.ProjectID)
		where = append(where, fmt.Sprintf("fs.project_id=$%d", len(args)))
	} else {
		ids, err := s.perms.AccessibleProjects(ctx)
		if err != nil {
			return nil, err
		}
		if ids != nil {
			args = append(args, ids)
			where = append(where, fmt.Sprintf("fs.project_id = ANY($%d)", len(args)))
		}
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("coalesce(cv.status, fs.status)=$%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+q+"%")
		where = append(where, fmt.Sprintf("fs.title ILIKE $%d", len(args)))
	}
	sql := specSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	args = append(args, f.Limit, f.Offset)
	sql += fmt.Sprintf(" ORDER BY fs.updated_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	return database.CollectRows[Spec](s.db.Q(ctx).Query(ctx, sql, args...))
}

type CreateInput struct {
	ProjectID uuid.UUID         `json:"project_id"`
	Title     string            `json:"title"`
	SpecType  string            `json:"spec_type"`
	RequestID *uuid.UUID        `json:"request_id"`
	TaskID    *uuid.UUID        `json:"task_id"`
	Sections  map[string]string `json:"sections"`
	// SourceRefs per section key (optional).
	SourceRefs map[string]any `json:"source_refs"`
}

// Create creates a spec with version 1 (DRAFT) containing every mandatory section of the template.
func (s *Service) Create(ctx context.Context, in CreateInput) (*Spec, error) {
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, in.ProjectID); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len([]rune(in.Title)) > 300 {
		return nil, apperr.Validation("title is required (max 300 chars)")
	}
	if in.SpecType == "" {
		in.SpecType = "FEATURE"
	}
	if !slices.Contains(SpecTypes, in.SpecType) {
		return nil, apperr.Validation("unknown spec_type")
	}
	if in.Sections == nil {
		in.Sections = map[string]string{}
	}
	if strings.TrimSpace(in.Sections["title"]) == "" {
		in.Sections["title"] = in.Title
	}
	var specID uuid.UUID
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		if in.TaskID != nil {
			var pid uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id FROM tasks WHERE id=$1`, *in.TaskID).Scan(&pid); err != nil || pid != in.ProjectID {
				return apperr.Rule("task_other_project", "task must belong to the same project")
			}
		}
		if in.RequestID != nil {
			var pid uuid.UUID
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT project_id FROM customer_requests WHERE id=$1`, *in.RequestID).Scan(&pid); err != nil || pid != in.ProjectID {
				return apperr.Rule("request_other_project", "request must belong to the same project")
			}
		}
		n, err := s.db.NextProjectCounter(ctx, in.ProjectID, "spec")
		if err != nil {
			return err
		}
		uid := actor.From(ctx).UserID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO feature_specs (project_id, number, title, spec_type, request_id, task_id, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, in.ProjectID, n, in.Title, in.SpecType, in.RequestID, in.TaskID, uid).Scan(&specID); err != nil {
			return database.MapError(err)
		}
		var verID uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO spec_versions (spec_id, project_id, version_number, created_by) VALUES ($1,$2,1,$3) RETURNING id`,
			specID, in.ProjectID, uid).Scan(&verID); err != nil {
			return err
		}
		for i, t := range Template(in.SpecType) {
			content := in.Sections[t.Key]
			if len(content) > maxSectionLen {
				return apperr.Validation("section " + t.Key + " is too long")
			}
			refs := []byte("[]")
			if r, ok := in.SourceRefs[t.Key]; ok {
				refs, _ = json.Marshal(r)
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO specification_sections (spec_version_id, section_key, position, title, content, source_refs, updated_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7)`, verID, t.Key, i+1, t.Title, content, refs, uid); err != nil {
				return err
			}
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET current_version_id=$2, status='DRAFT' WHERE id=$1`, specID, verID); err != nil {
			return err
		}
		if in.TaskID != nil {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE tasks SET specification_id=coalesce(specification_id,$2) WHERE id=$1`, *in.TaskID, specID); err != nil {
				return database.MapError(err)
			}
			if s.RecordTaskEvent != nil {
				if err := s.RecordTaskEvent(ctx, *in.TaskID, "SPEC_LINKED", map[string]any{"spec_id": specID}, ""); err != nil {
					return err
				}
			}
		}
		_, err = s.audit.Log(ctx, "spec.created", &in.ProjectID, "feature_spec", specID, map[string]any{"title": in.Title, "type": in.SpecType})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.loadSpec(ctx, specID)
}

// UpdateTitle renames a spec (allowed while the current version is editable).
func (s *Service) UpdateTitle(ctx context.Context, id uuid.UUID, title string) (*Spec, error) {
	sp, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, sp.ProjectID); err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, apperr.Validation("title is required")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET title=$2 WHERE id=$1`, id, title); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "spec.renamed", &sp.ProjectID, "feature_spec", id, map[string]any{"title": title})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.loadSpec(ctx, id)
}

func (s *Service) loadVersion(ctx context.Context, id uuid.UUID) (*Version, error) {
	v, err := database.CollectOne[Version](s.db.Q(ctx).Query(ctx, versionSelect+` WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	v.ContentHashHex = crypto.Hex(v.ContentHash)
	return &v, nil
}

func (s *Service) sections(ctx context.Context, versionID uuid.UUID) ([]Section, error) {
	return database.CollectRows[Section](s.db.Q(ctx).Query(ctx, `SELECT id, section_key, position, title, content, source_refs, ai_generated, updated_at
		FROM specification_sections WHERE spec_version_id=$1 ORDER BY position`, versionID))
}

// Versions lists all versions of a spec (without sections).
func (s *Service) Versions(ctx context.Context, specID uuid.UUID) ([]Version, error) {
	if _, err := s.Get(ctx, specID); err != nil {
		return nil, err
	}
	vs, err := database.CollectRows[Version](s.db.Q(ctx).Query(ctx, versionSelect+` WHERE spec_id=$1 ORDER BY version_number`, specID))
	for i := range vs {
		vs[i].ContentHashHex = crypto.Hex(vs[i].ContentHash)
	}
	return vs, err
}

// Version returns a version with sections and reviews. Frozen versions are served from their canonical content
// so that what is shown is byte-for-byte what was hashed.
func (s *Service) Version(ctx context.Context, versionID uuid.UUID) (*Version, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.ViewTasks, v.ProjectID); err != nil {
		return nil, err
	}
	return s.hydrate(ctx, v)
}

// VersionInternal returns a hydrated version without permission checks.
func (s *Service) VersionInternal(ctx context.Context, versionID uuid.UUID) (*Version, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	return s.hydrate(ctx, v)
}

func (s *Service) hydrate(ctx context.Context, v *Version) (*Version, error) {
	var err error
	if v.FrozenAt != nil {
		var cc CanonicalContent
		if err := json.Unmarshal(v.CanonicalContent, &cc); err != nil {
			return nil, err
		}
		v.Sections = cc.sectionsAsRows()
	} else if v.Sections, err = s.sections(ctx, v.ID); err != nil {
		return nil, err
	}
	if v.Reviews, err = database.CollectRows[Review](s.db.Q(ctx).Query(ctx, `SELECT r.id, r.reviewer_id, u.display_name AS reviewer_name, r.decision, r.comments, r.created_at
		FROM spec_reviews r JOIN users u ON u.id=r.reviewer_id WHERE r.spec_version_id=$1 ORDER BY r.created_at`, v.ID)); err != nil {
		return nil, err
	}
	if v.Status == StatusInternalReview {
		v.ReadyToSubmit, _ = s.internallyApproved(ctx, v.ID)
	}
	return v, nil
}

// UpdateSection edits a section of an editable (non-frozen) version.
func (s *Service) UpdateSection(ctx context.Context, versionID uuid.UUID, key, content string, sourceRefs any) (*Section, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return nil, err
	}
	if v.FrozenAt != nil || !slices.Contains(editable, v.Status) {
		return nil, apperr.Rule("version_not_editable", "this version cannot be edited; create a new version or move it back to DRAFT")
	}
	if len(content) > maxSectionLen {
		return nil, apperr.Validation("section is too long")
	}
	var refs []byte
	if sourceRefs != nil {
		refs, _ = json.Marshal(sourceRefs)
	}
	var sec Section
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var e error
		sec, e = database.CollectOne[Section](s.db.Q(ctx).Query(ctx, `UPDATE specification_sections SET content=$3, source_refs=coalesce($4, source_refs),
			ai_generated=false, updated_by=$5, updated_at=now() WHERE spec_version_id=$1 AND section_key=$2
			RETURNING id, section_key, position, title, content, source_refs, ai_generated, updated_at`, versionID, key, content, refs, actor.From(ctx).UserID))
		if e != nil {
			return database.MapError(e)
		}
		_, e = s.audit.Log(ctx, "spec.section_updated", &v.ProjectID, "spec_version", versionID, map[string]any{"section": key, "length": len(content)})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &sec, nil
}

// SetSectionsAI writes AI-generated drafts into an editable version (marked ai_generated; humans must review).
func (s *Service) SetSectionsAI(ctx context.Context, versionID uuid.UUID, sections map[string]string) error {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return err
	}
	if v.FrozenAt != nil || !slices.Contains(editable, v.Status) {
		return apperr.Rule("version_not_editable", "this version cannot be edited")
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		for k, c := range sections {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE specification_sections SET content=$3, ai_generated=true, updated_at=now()
				WHERE spec_version_id=$1 AND section_key=$2`, versionID, k, c); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "spec.ai_draft_applied", &v.ProjectID, "spec_version", versionID, map[string]any{"sections": len(sections)})
		return err
	})
}

// Transition moves a version between working statuses.
func (s *Service) Transition(ctx context.Context, versionID uuid.UUID, to string) (*Version, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return nil, err
	}
	if !slices.Contains(manualTransitions[v.Status], to) {
		return nil, apperr.Rule("invalid_transition", fmt.Sprintf("cannot move spec version from %s to %s", v.Status, to))
	}
	if to == StatusInternalReview {
		if missing, err := s.missingRequired(ctx, versionID); err != nil {
			return nil, err
		} else if len(missing) > 0 {
			return nil, apperr.Rule("sections_missing", "required sections are empty").With("sections", missing)
		}
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.setStatus(ctx, v, to); err != nil {
			return err
		}
		if to == StatusInternalReview {
			sp, _ := s.loadSpec(ctx, v.SpecID)
			recips, _ := s.notify.ProjectManagers(ctx, v.ProjectID)
			if sp != nil {
				_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.SpecReady,
					Title: "ТЗ готово к внутренней проверке: " + sp.Title, Body: fmt.Sprintf("%s v%d", sp.Key, v.VersionNumber),
					Path: "/specs/" + sp.ID.String(), DedupKey: fmt.Sprintf("spec-ready:%s:%d", versionID, time.Now().Unix()/60)})
			}
		}
		_, err := s.audit.Log(ctx, "spec.status_changed", &v.ProjectID, "spec_version", versionID, map[string]any{"from": v.Status, "to": to})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Version(ctx, versionID)
}

func (s *Service) setStatus(ctx context.Context, v *Version, to string) error {
	if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE spec_versions SET status=$2 WHERE id=$1`, v.ID, to); err != nil {
		return database.MapError(err)
	}
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET status=$2 WHERE id=$1 AND current_version_id=$3`, v.SpecID, to, v.ID)
	return err
}

// SetStatusInternal is used by customerapproval within its own transaction.
func (s *Service) SetStatusInternal(ctx context.Context, versionID uuid.UUID, to string) error {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return err
	}
	return s.setStatus(ctx, v, to)
}

func (s *Service) missingRequired(ctx context.Context, versionID uuid.UUID) ([]string, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT section_key FROM specification_sections WHERE spec_version_id=$1 AND section_key = ANY($2) AND btrim(content)=''`,
		versionID, RequiredForSubmission)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Review records an internal review decision (spec §12.1 INTERNAL REVIEW).
// CHANGES_NEEDED returns the version to DRAFT.
func (s *Service) Review(ctx context.Context, versionID uuid.UUID, decision, comments string) (*Version, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return nil, err
	}
	if decision != "APPROVED_INTERNALLY" && decision != "CHANGES_NEEDED" {
		return nil, apperr.Validation("decision must be APPROVED_INTERNALLY or CHANGES_NEEDED")
	}
	if v.Status != StatusInternalReview {
		return nil, apperr.Rule("not_in_review", "version is not in INTERNAL_REVIEW")
	}
	if decision == "CHANGES_NEEDED" && strings.TrimSpace(comments) == "" {
		return nil, apperr.Validation("comments are required when changes are needed")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO spec_reviews (spec_version_id, reviewer_id, decision, comments) VALUES ($1,$2,$3,$4)`,
			versionID, actor.From(ctx).UserID, decision, comments); err != nil {
			return err
		}
		if decision == "CHANGES_NEEDED" {
			if err := s.setStatus(ctx, v, StatusDraft); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "spec.internal_review", &v.ProjectID, "spec_version", versionID, map[string]any{"decision": decision})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Version(ctx, versionID)
}

// internallyApproved: the latest internal review is APPROVED_INTERNALLY and no section changed after it.
func (s *Service) internallyApproved(ctx context.Context, versionID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `
		WITH last AS (SELECT decision, created_at FROM spec_reviews WHERE spec_version_id=$1 ORDER BY created_at DESC LIMIT 1)
		SELECT coalesce((SELECT decision='APPROVED_INTERNALLY' AND created_at >= (SELECT coalesce(max(updated_at), '-infinity') FROM specification_sections WHERE spec_version_id=$1) FROM last), false)`,
		versionID).Scan(&ok)
	return ok, err
}

// CanonicalContent is exactly what gets hashed and shown to the customer.
type CanonicalContent struct {
	Format        string             `json:"format"`
	SpecID        string             `json:"spec_id"`
	SpecKey       string             `json:"spec_key"`
	ProjectKey    string             `json:"project_key"`
	Title         string             `json:"title"`
	SpecType      string             `json:"spec_type"`
	VersionID     string             `json:"version_id"`
	VersionNumber int                `json:"version_number"`
	ChangeSummary string             `json:"change_summary"`
	Sections      []CanonicalSection `json:"sections"`
}

type CanonicalSection struct {
	Key      string `json:"key"`
	Position int    `json:"position"`
	Title    string `json:"title"`
	Content  string `json:"content"`
}

func (c CanonicalContent) sectionsAsRows() []Section {
	out := make([]Section, len(c.Sections))
	for i, s := range c.Sections {
		out[i] = Section{Key: s.Key, Position: s.Position, Title: s.Title, Content: s.Content, SourceRefs: json.RawMessage("[]")}
	}
	return out
}

// PreSubmitCheck validates that a version may be submitted to the customer.
func (s *Service) PreSubmitCheck(ctx context.Context, versionID uuid.UUID) error {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return err
	}
	if v.Status != StatusInternalReview {
		return apperr.Rule("not_in_review", "only a version in INTERNAL_REVIEW can be submitted to the customer")
	}
	ok, err := s.internallyApproved(ctx, versionID)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.Rule("internal_review_required", "the version must be approved internally (after its last edit) before submission")
	}
	if missing, err := s.missingRequired(ctx, versionID); err != nil {
		return err
	} else if len(missing) > 0 {
		return apperr.Rule("sections_missing", "required sections are empty").With("sections", missing)
	}
	var open int
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM clarification_requests WHERE spec_version_id=$1 AND status='OPEN'`, versionID).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return apperr.Rule("open_clarifications", fmt.Sprintf("%d clarification question(s) are still open", open))
	}
	return nil
}

// Freeze computes canonical content + SHA-256 and makes the version immutable (DB triggers enforce it).
// Must run inside the caller's transaction. Returns the hash.
func (s *Service) Freeze(ctx context.Context, versionID uuid.UUID, newStatus string) ([]byte, error) {
	if !database.InTx(ctx) {
		return nil, apperr.Internal(errors.New("freeze requires a transaction"))
	}
	var v Version
	v2, err := database.CollectOne[Version](s.db.Q(ctx).Query(ctx, versionSelect+` WHERE id=$1 FOR UPDATE`, versionID))
	if err != nil {
		return nil, database.MapError(err)
	}
	v = v2
	if v.FrozenAt != nil {
		return v.ContentHash, nil
	}
	sp, err := s.loadSpec(ctx, v.SpecID)
	if err != nil {
		return nil, err
	}
	secs, err := s.sections(ctx, versionID)
	if err != nil {
		return nil, err
	}
	cc := CanonicalContent{Format: "pam-spec/1", SpecID: sp.ID.String(), SpecKey: sp.Key, ProjectKey: sp.ProjectKey, Title: sp.Title,
		SpecType: sp.SpecType, VersionID: v.ID.String(), VersionNumber: v.VersionNumber}
	if v.ChangeSummary != nil {
		cc.ChangeSummary = *v.ChangeSummary
	}
	for _, sec := range secs {
		cc.Sections = append(cc.Sections, CanonicalSection{Key: sec.Key, Position: sec.Position, Title: sec.Title, Content: sec.Content})
	}
	hash, canonical, err := crypto.CanonicalHash(cc)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE spec_versions SET frozen_at=now(), content_hash=$2, canonical_content=$3, status=$4 WHERE id=$1`,
		versionID, hash, canonical, newStatus); err != nil {
		return nil, database.MapError(err)
	}
	if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET status=$2 WHERE id=$1`, v.SpecID, newStatus); err != nil {
		return nil, err
	}
	return hash, nil
}

// VerifyHash recomputes the hash of a frozen version from its stored canonical content.
func (s *Service) VerifyHash(ctx context.Context, versionID uuid.UUID) (bool, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return false, err
	}
	if v.FrozenAt == nil {
		return false, apperr.Rule("not_frozen", "version is not frozen")
	}
	var cc CanonicalContent
	if err := json.Unmarshal(v.CanonicalContent, &cc); err != nil {
		return false, err
	}
	h, _, err := crypto.CanonicalHash(cc)
	if err != nil {
		return false, err
	}
	return crypto.EqualHash(h, v.ContentHash), nil
}

// NewVersion creates the next version copying the sections of the current one.
// Allowed when the current version is CHANGES_REQUESTED, REJECTED, APPROVED (requirements changed after approval —
// re-approval required, spec §13.3) or PENDING_CUSTOMER_APPROVAL (the pending one becomes SUPERSEDED).
func (s *Service) NewVersion(ctx context.Context, specID uuid.UUID, changeSummary string) (*Version, error) {
	sp, err := s.Get(ctx, specID)
	if err != nil {
		return nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, sp.ProjectID); err != nil {
		return nil, err
	}
	changeSummary = strings.TrimSpace(changeSummary)
	if changeSummary == "" {
		return nil, apperr.Validation("change_summary is required")
	}
	var newID uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `SELECT 1 FROM feature_specs WHERE id=$1 FOR UPDATE`, specID); err != nil {
			return err
		}
		sp, err := s.loadSpec(ctx, specID)
		if err != nil {
			return err
		}
		cur, err := s.loadVersion(ctx, *sp.CurrentVersionID)
		if err != nil {
			return err
		}
		switch cur.Status {
		case StatusChangesRequested, StatusRejected, StatusApproved:
		case StatusPendingCustomer:
			if s.OnPendingSuperseded != nil {
				if err := s.OnPendingSuperseded(ctx, cur.ID); err != nil {
					return err
				}
			}
			if err := s.setStatus(ctx, cur, StatusSuperseded); err != nil {
				return err
			}
		default:
			return apperr.Rule("version_open", "the current version is still being edited; change it instead of creating a new version")
		}
		var maxN int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT max(version_number) FROM spec_versions WHERE spec_id=$1`, specID).Scan(&maxN); err != nil {
			return err
		}
		uid := actor.From(ctx).UserID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO spec_versions (spec_id, project_id, version_number, based_on_version_id, change_summary, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, specID, sp.ProjectID, maxN+1, cur.ID, changeSummary, uid).Scan(&newID); err != nil {
			return database.MapError(err)
		}
		hydrated, err := s.hydrate(ctx, cur)
		if err != nil {
			return err
		}
		tmpl := Template(sp.SpecType)
		have := map[string]bool{}
		pos := 0
		for _, sec := range hydrated.Sections {
			pos++
			have[sec.Key] = true
			refs := sec.SourceRefs
			if len(refs) == 0 {
				refs = json.RawMessage("[]")
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO specification_sections (spec_version_id, section_key, position, title, content, source_refs, updated_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7)`, newID, sec.Key, pos, sec.Title, sec.Content, []byte(refs), uid); err != nil {
				return err
			}
		}
		for _, t := range tmpl { // template may have gained sections
			if !have[t.Key] {
				pos++
				if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO specification_sections (spec_version_id, section_key, position, title, updated_by) VALUES ($1,$2,$3,$4,$5)`,
					newID, t.Key, pos, t.Title, uid); err != nil {
					return err
				}
			}
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE feature_specs SET current_version_id=$2, status='DRAFT' WHERE id=$1`, specID, newID); err != nil {
			return err
		}
		if sp.TaskID != nil && s.RecordTaskEvent != nil {
			if err := s.RecordTaskEvent(ctx, *sp.TaskID, "SPEC_NEW_VERSION", map[string]any{"spec_id": specID, "version": maxN + 1}, changeSummary); err != nil {
				return err
			}
		}
		_, err = s.audit.Log(ctx, "spec.version_created", &sp.ProjectID, "spec_version", newID, map[string]any{"spec_id": specID, "version": maxN + 1, "based_on": cur.ID, "summary": changeSummary})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Version(ctx, newID)
}

// Diff compares two versions of the same spec.
func (s *Service) Diff(ctx context.Context, fromID, toID uuid.UUID) ([]SectionDiff, error) {
	a, err := s.Version(ctx, fromID)
	if err != nil {
		return nil, err
	}
	b, err := s.Version(ctx, toID)
	if err != nil {
		return nil, err
	}
	if a.SpecID != b.SpecID {
		return nil, apperr.Validation("versions belong to different specs")
	}
	return DiffSections(a.Sections, b.Sections), nil
}

// Markdown renders a version as a Markdown document.
func (s *Service) Markdown(ctx context.Context, versionID uuid.UUID) (string, error) {
	v, err := s.Version(ctx, versionID)
	if err != nil {
		return "", err
	}
	sp, err := s.loadSpec(ctx, v.SpecID)
	if err != nil {
		return "", err
	}
	return RenderMarkdown(sp, v), nil
}

// RenderMarkdown builds the Markdown export of a version.
func RenderMarkdown(sp *Spec, v *Version) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — %s\n\n", sp.Key, sp.Title)
	fmt.Fprintf(&b, "- Тип: %s\n- Версия: %d\n- Статус: %s\n", sp.SpecType, v.VersionNumber, v.Status)
	if v.FrozenAt != nil {
		fmt.Fprintf(&b, "- Зафиксирована: %s\n- SHA-256: `%s`\n", v.FrozenAt.UTC().Format(time.RFC3339), v.ContentHashHex)
	}
	if v.ChangeSummary != nil && *v.ChangeSummary != "" {
		fmt.Fprintf(&b, "- Изменения: %s\n", *v.ChangeSummary)
	}
	b.WriteString("\n")
	for i, sec := range v.Sections {
		fmt.Fprintf(&b, "## %d. %s\n\n", i+1, sec.Title)
		if strings.TrimSpace(sec.Content) == "" {
			b.WriteString("_Не заполнено._\n\n")
		} else {
			b.WriteString(strings.TrimRight(sec.Content, "\n") + "\n\n")
		}
	}
	return b.String()
}

// ---- clarifications on a spec version (spec §12.3) ----

type Clarification struct {
	ID         uuid.UUID  `db:"id" json:"id"`
	Question   string     `db:"question" json:"question"`
	Status     string     `db:"status" json:"status"`
	AskedBy    uuid.UUID  `db:"asked_by" json:"asked_by"`
	ContactID  *uuid.UUID `db:"addressed_to_contact_id" json:"addressed_to_contact_id"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
	Answer     *string    `db:"answer" json:"answer"`
	AnsweredAt *time.Time `db:"answered_at" json:"answered_at"`
}

func (s *Service) Clarifications(ctx context.Context, versionID uuid.UUID) ([]Clarification, error) {
	if _, err := s.Version(ctx, versionID); err != nil {
		return nil, err
	}
	return database.CollectRows[Clarification](s.db.Q(ctx).Query(ctx, `SELECT c.id, c.question, c.status, c.asked_by, c.addressed_to_contact_id, c.created_at,
		a.answer, a.answered_at FROM clarification_requests c
		LEFT JOIN LATERAL (SELECT answer, answered_at FROM clarification_answers WHERE clarification_request_id=c.id ORDER BY answered_at DESC LIMIT 1) a ON true
		WHERE c.spec_version_id=$1 ORDER BY c.created_at`, versionID))
}

func (s *Service) AskClarification(ctx context.Context, versionID uuid.UUID, question string, contactID *uuid.UUID) (uuid.UUID, error) {
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return uuid.Nil, err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return uuid.Nil, err
	}
	if v.FrozenAt != nil {
		return uuid.Nil, apperr.Rule("version_frozen", "clarifications can only be asked on an editable version")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return uuid.Nil, apperr.Validation("question is required")
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO clarification_requests (spec_version_id, question, asked_by, addressed_to_contact_id) VALUES ($1,$2,$3,$4) RETURNING id`,
			versionID, question, actor.From(ctx).UserID, contactID).Scan(&id); err != nil {
			return database.MapError(err)
		}
		if slices.Contains([]string{StatusDraft, StatusAnalysis}, v.Status) {
			if err := s.setStatus(ctx, v, StatusClarification); err != nil {
				return err
			}
		}
		recips, _ := s.notify.ProjectManagers(ctx, v.ProjectID)
		_ = s.notify.NotifyMany(ctx, recips, notifications.Message{EventType: notifications.ClarificationRequired, Title: "Требуется уточнение по ТЗ",
			Body: question, Path: "/specs/" + v.SpecID.String(), DedupKey: "spec-clar:" + id.String()})
		_, err := s.audit.Log(ctx, "spec.clarification_asked", &v.ProjectID, "spec_version", versionID, map[string]any{"clarification_id": id})
		return err
	})
	return id, err
}

// AnswerClarification records an answer. contactID is set when the answer came from the customer side
// (entered by a team member on the customer's behalf, channel noted).
func (s *Service) AnswerClarification(ctx context.Context, clarificationID uuid.UUID, answer string, contactID *uuid.UUID, channel string) error {
	var versionID uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT spec_version_id FROM clarification_requests WHERE id=$1`, clarificationID).Scan(&versionID); err != nil {
		return database.MapError(err)
	}
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return err
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return apperr.Validation("answer is required")
	}
	if channel == "" {
		channel = actor.From(ctx).Channel
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO clarification_answers (clarification_request_id, answer, answered_by_user_id, answered_by_contact_id, channel)
			VALUES ($1,$2,$3,$4,$5)`, clarificationID, answer, actor.UserIDPtr(ctx), contactID, channel); err != nil {
			return database.MapError(err)
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE clarification_requests SET status='ANSWERED' WHERE id=$1`, clarificationID); err != nil {
			return err
		}
		var open int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM clarification_requests WHERE spec_version_id=$1 AND status='OPEN'`, versionID).Scan(&open); err != nil {
			return err
		}
		if open == 0 && v.Status == StatusClarification {
			if err := s.setStatus(ctx, v, StatusDraft); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "spec.clarification_answered", &v.ProjectID, "spec_version", versionID, map[string]any{"clarification_id": clarificationID, "channel": channel})
		return err
	})
}

func (s *Service) CancelClarification(ctx context.Context, clarificationID uuid.UUID) error {
	var versionID uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT spec_version_id FROM clarification_requests WHERE id=$1`, clarificationID).Scan(&versionID); err != nil {
		return database.MapError(err)
	}
	v, err := s.loadVersion(ctx, versionID)
	if err != nil {
		return err
	}
	if err := s.perms.RequireProject(ctx, permissions.GenerateSpecs, v.ProjectID); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE clarification_requests SET status='CANCELLED' WHERE id=$1 AND status='OPEN'`, clarificationID); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "spec.clarification_cancelled", &v.ProjectID, "spec_version", versionID, map[string]any{"clarification_id": clarificationID})
		return err
	})
}
