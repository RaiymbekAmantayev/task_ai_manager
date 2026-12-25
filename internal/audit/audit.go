// Package audit writes the append-only, hash-chained audit log and the access-denied log.
package audit

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

type Service struct {
	db *database.DB
}

func New(db *database.DB) *Service { return &Service{db: db} }

type Entry struct {
	ID           int64           `db:"id" json:"id"`
	OccurredAt   time.Time       `db:"occurred_at" json:"occurred_at"`
	ActorKind    string          `db:"actor_kind" json:"actor_kind"`
	ActorID      *uuid.UUID      `db:"actor_id" json:"actor_id"`
	ActorName    *string         `db:"actor_name" json:"actor_name"`
	Channel      string          `db:"channel" json:"channel"`
	Action       string          `db:"action" json:"action"`
	ProjectID    *uuid.UUID      `db:"project_id" json:"project_id"`
	ResourceType *string         `db:"resource_type" json:"resource_type"`
	ResourceID   *string         `db:"resource_id" json:"resource_id"`
	Details      json.RawMessage `db:"details" json:"details"`
	RequestID    *string         `db:"request_id" json:"request_id"`
}

// Log appends an audit entry in the transaction bound to ctx (if any). The entry is hash-chained:
// hash = sha256(prev_hash || canonical(entry)). Writers are serialized by an advisory xact lock.
func (s *Service) Log(ctx context.Context, action string, projectID *uuid.UUID, resourceType string, resourceID any, details map[string]any) (int64, error) {
	a := actor.From(ctx)
	kind, channel := actor.KindSystem, actor.ChannelSystem
	var actorID *uuid.UUID
	var reqID, ip string
	if a != nil {
		kind, channel, reqID, ip = a.Kind, a.Channel, a.RequestID, a.IP
		if a.Kind == actor.KindUser {
			id := a.UserID
			actorID = &id
		}
	}
	if details == nil {
		details = map[string]any{}
	}
	clean, _ := redact.Value(toGeneric(details))
	resID := ""
	if resourceID != nil {
		resID = toString(resourceID)
	}
	var id int64
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(424242)`); err != nil {
			return err
		}
		var prev []byte
		err := q.QueryRow(ctx, `SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&prev)
		if err != nil && !database.IsNoRows(err) {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		body := map[string]any{
			"occurred_at": now.Format(time.RFC3339Nano), "actor_kind": kind, "actor_id": actorID, "channel": channel,
			"action": action, "project_id": projectID, "resource_type": resourceType, "resource_id": resID, "details": clean,
		}
		canon, err := crypto.CanonicalJSON(body)
		if err != nil {
			return err
		}
		hash := crypto.SHA256(append(append([]byte{}, prev...), canon...))
		detailsJSON, _ := json.Marshal(clean)
		return q.QueryRow(ctx, `INSERT INTO audit_logs
			(occurred_at, actor_kind, actor_id, channel, action, project_id, resource_type, resource_id, details, request_id, ip, prev_hash, hash)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`,
			now, kind, actorID, channel, action, projectID, nullStr(resourceType), nullStr(resID), detailsJSON,
			nullStr(reqID), nullStr(ip), prev, hash).Scan(&id)
	})
	return id, err
}

// Denied records an unauthorized access attempt (spec §6.3).
func (s *Service) Denied(ctx context.Context, result, action, permission string, projectID *uuid.UUID, resourceType, resourceID string) {
	a := actor.From(ctx)
	var uid *uuid.UUID
	var tg *int64
	channel, ip, ua, req := actor.ChannelSystem, "", "", ""
	if a != nil {
		channel, ip, ua, req = a.Channel, a.IP, a.UserAgent, a.RequestID
		if a.Kind == actor.KindUser {
			id := a.UserID
			uid = &id
		}
		if a.TelegramID != 0 {
			t := a.TelegramID
			tg = &t
		}
	}
	// Use the pool directly: the denial must be recorded even if the business transaction rolls back.
	_, _ = s.db.Pool.Exec(context.WithoutCancel(ctx), `INSERT INTO access_audit_logs
		(actor_user_id, telegram_id, channel, action, permission_code, project_id, resource_type, resource_id, result, ip, user_agent, request_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		uid, tg, channel, action, nullStr(permission), projectID, nullStr(resourceType), nullStr(resourceID), result, nullStr(ip), nullStr(ua), nullStr(req))
}

// DeniedTelegram records a rejected Telegram user (not registered / deactivated).
func (s *Service) DeniedTelegram(ctx context.Context, telegramID int64, action string) {
	_, _ = s.db.Pool.Exec(context.WithoutCancel(ctx), `INSERT INTO access_audit_logs (telegram_id, channel, action, result)
		VALUES ($1, 'TELEGRAM', $2, 'UNAUTHENTICATED')`, telegramID, action)
}

type ListFilter struct {
	ProjectIDs []uuid.UUID // nil = all
	ActorID    *uuid.UUID
	Action     string
	Limit      int
	Offset     int
}

func (s *Service) List(ctx context.Context, f ListFilter) ([]Entry, error) {
	return database.CollectRows[Entry](s.db.Q(ctx).Query(ctx, `
		SELECT a.id, a.occurred_at, a.actor_kind, a.actor_id, u.display_name AS actor_name, a.channel, a.action,
		       a.project_id, a.resource_type, a.resource_id, a.details, a.request_id
		FROM audit_logs a LEFT JOIN users u ON u.id = a.actor_id
		WHERE ($1::uuid[] IS NULL OR a.project_id = ANY($1))
		  AND ($2::uuid IS NULL OR a.actor_id = $2)
		  AND ($3 = '' OR a.action LIKE $3 || '%')
		ORDER BY a.id DESC LIMIT $4 OFFSET $5`, f.ProjectIDs, f.ActorID, f.Action, f.Limit, f.Offset))
}

type DeniedEntry struct {
	ID             int64      `db:"id" json:"id"`
	OccurredAt     time.Time  `db:"occurred_at" json:"occurred_at"`
	ActorUserID    *uuid.UUID `db:"actor_user_id" json:"actor_user_id"`
	TelegramID     *int64     `db:"telegram_id" json:"telegram_id"`
	Channel        string     `db:"channel" json:"channel"`
	Action         string     `db:"action" json:"action"`
	PermissionCode *string    `db:"permission_code" json:"permission_code"`
	ProjectID      *uuid.UUID `db:"project_id" json:"project_id"`
	Result         string     `db:"result" json:"result"`
	IP             *string    `db:"ip" json:"ip"`
}

func (s *Service) ListDenied(ctx context.Context, limit, offset int) ([]DeniedEntry, error) {
	return database.CollectRows[DeniedEntry](s.db.Q(ctx).Query(ctx, `
		SELECT id, occurred_at, actor_user_id, telegram_id, channel, action, permission_code, project_id, result, ip
		FROM access_audit_logs ORDER BY id DESC LIMIT $1 OFFSET $2`, limit, offset))
}

// VerifyChain recomputes the hash chain. Returns the id of the first broken entry, or 0 if intact.
func (s *Service) VerifyChain(ctx context.Context) (checked int64, brokenAt int64, err error) {
	rows, err := s.db.Pool.Query(ctx, `SELECT id, occurred_at, actor_kind, actor_id, channel, action, project_id,
		coalesce(resource_type,''), coalesce(resource_id,''), details, prev_hash, hash FROM audit_logs ORDER BY id`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var prev []byte
	for rows.Next() {
		var (
			id                                int64
			at                                time.Time
			kind, channel, action, rtype, rid string
			actorID, projectID                *uuid.UUID
			details                           []byte
			prevHash, hash                    []byte
		)
		if err := rows.Scan(&id, &at, &kind, &actorID, &channel, &action, &projectID, &rtype, &rid, &details, &prevHash, &hash); err != nil {
			return checked, 0, err
		}
		var d any
		_ = json.Unmarshal(details, &d)
		body := map[string]any{
			"occurred_at": at.UTC().Format(time.RFC3339Nano), "actor_kind": kind, "actor_id": actorID, "channel": channel,
			"action": action, "project_id": projectID, "resource_type": rtype, "resource_id": rid, "details": d,
		}
		canon, err := crypto.CanonicalJSON(body)
		if err != nil {
			return checked, id, nil
		}
		want := crypto.SHA256(append(append([]byte{}, prev...), canon...))
		if !crypto.EqualHash(prevHash, prev) || !crypto.EqualHash(want, hash) {
			return checked, id, nil
		}
		prev = hash
		checked++
	}
	return checked, 0, rows.Err()
}

func toGeneric(m map[string]any) any {
	b, err := json.Marshal(m)
	if err != nil {
		return map[string]any{"marshal_error": err.Error()}
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case uuid.UUID:
		return t.String()
	case *uuid.UUID:
		if t == nil {
			return ""
		}
		return t.String()
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
