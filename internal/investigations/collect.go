package investigations

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/connectors"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

type collectPayload struct {
	InvestigationID uuid.UUID `json:"investigation_id"`
	RequestedBy     uuid.UUID `json:"requested_by"`
}

// StartCollection validates access and enqueues read-only data collection (spec §14.7 steps 1–4).
func (s *Service) StartCollection(ctx context.Context, id uuid.UUID) (*Investigation, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	objs, err := s.Objects(ctx, id)
	if err != nil {
		return nil, err
	}
	var missing []string
	collectable := 0
	for _, o := range objs {
		if o.System == "INTERNAL_BACKEND" {
			continue
		}
		c, err := s.activeConnection(ctx, inv.ProjectID, o.System)
		if err != nil {
			return nil, err
		}
		if c == nil {
			missing = append(missing, fmt.Sprintf("Нет активного подключения к %s в проекте", o.System))
			continue
		}
		if ok, err := s.canUseConnection(ctx, c.ID); err != nil {
			return nil, err
		} else if !ok {
			return nil, apperr.Forbidden("you are not allowed to use the " + c.Name + " connection")
		}
		collectable++
	}
	if len(objs) == 0 {
		return nil, apperr.Rule("no_objects", "add at least one external object (system + object id) or upload logs")
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if collectable == 0 {
			if err := s.transition(ctx, inv, StWaitingForAccess, strings.Join(missing, "; ")); err != nil {
				return err
			}
			return nil
		}
		if err := s.transition(ctx, inv, StCollecting, ""); err != nil {
			return err
		}
		_, err := s.jobs.Enqueue(ctx, JobCollect, collectPayload{InvestigationID: id, RequestedBy: actor.From(ctx).UserID}, "collect:"+id.String()+":"+time.Now().UTC().Format("20060102T150405"))
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Service) activeConnection(ctx context.Context, projectID uuid.UUID, system string) (*Connection, error) {
	if system == "MOCK" {
		// the mock system works without credentials; use a configured connection if present
		c, err := database.CollectOne[Connection](s.db.Q(ctx).Query(ctx, connSelect+` WHERE project_id=$1 AND external_system_code='MOCK' AND status<>'DISABLED' LIMIT 1`, projectID))
		if err == nil {
			return &c, nil
		}
		return &Connection{ID: uuid.Nil, ProjectID: projectID, System: "MOCK", Name: "Mock", Settings: json.RawMessage("{}"), RateLimitPerSec: 100}, nil
	}
	c, err := database.CollectOne[Connection](s.db.Q(ctx).Query(ctx, connSelect+` WHERE project_id=$1 AND external_system_code=$2 AND status IN ('ACTIVE','ERROR') ORDER BY created_at LIMIT 1`, projectID, system))
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

func (s *Service) handleCollectJob(ctx context.Context, payload json.RawMessage) error {
	var p collectPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	ctx = actor.System(ctx)
	return s.Collect(ctx, p.InvestigationID)
}

// Collect runs collection synchronously (used by the job; callable directly in tests).
func (s *Service) Collect(ctx context.Context, id uuid.UUID) error {
	inv, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	objs, err := database.CollectRows[Object](s.db.Q(ctx).Query(ctx, `SELECT id, external_system_code, object_type, object_id, role, discovered_via
		FROM investigation_objects WHERE investigation_id=$1 ORDER BY role, object_type`, id))
	if err != nil {
		return err
	}
	var fatal []string
	for _, o := range objs {
		if o.System == "INTERNAL_BACKEND" {
			continue
		}
		if err := s.collectObject(ctx, inv, o); err != nil {
			fatal = append(fatal, fmt.Sprintf("%s %s/%s: %v", o.System, o.ObjectType, o.ObjectID, err))
		}
	}
	if err := s.Correlate(ctx, id); err != nil {
		return err
	}
	if err := s.systemFindings(ctx, inv); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var cur string
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT status FROM investigations WHERE id=$1`, id).Scan(&cur); err != nil {
			return err
		}
		if cur != StCollecting {
			return nil
		}
		var completed int
		_ = s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM investigation_data_sources WHERE investigation_id=$1 AND status IN ('COMPLETED','PARTIAL')`, id).Scan(&completed)
		if completed == 0 && len(fatal) > 0 {
			return s.transition(ctx, inv, StFailed, strings.Join(fatal, "; "))
		}
		return s.transition(ctx, inv, StCollected, strings.Join(fatal, "; "))
	})
}

func (s *Service) collectObject(ctx context.Context, inv *Investigation, o Object) error {
	c, err := s.activeConnection(ctx, inv.ProjectID, o.System)
	if err != nil {
		return err
	}
	var connID *uuid.UUID
	if c != nil && c.ID != uuid.Nil {
		connID = &c.ID
	}
	var dsID uuid.UUID
	if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO investigation_data_sources (investigation_id, connection_id, source_kind, object_type, object_id, status, started_at)
		VALUES ($1,$2,'CONNECTOR',$3,$4,'COLLECTING',now()) RETURNING id`, inv.ID, connID, o.ObjectType, o.ObjectID).Scan(&dsID); err != nil {
		return err
	}
	finish := func(status string, requests, items int, errMsg string, missing []string) error {
		if missing == nil {
			missing = []string{}
		}
		_, err := s.db.Q(ctx).Exec(ctx, `UPDATE investigation_data_sources SET status=$2, requests_made=$3, items_collected=$4, error=$5, missing_info=$6, finished_at=now() WHERE id=$1`,
			dsID, status, requests, items, nullStr(errMsg), missing)
		return err
	}
	if c == nil {
		return finish("NO_ACCESS", 0, 0, "no active connection", []string{"Нет активного подключения к " + o.System})
	}
	conn, err := s.connectorFor(ctx, c)
	if err != nil {
		_ = finish("FAILED", 0, 0, err.Error(), []string{"Подключение не настроено: " + err.Error()})
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	requests, items := 0, 0
	var missing []string

	obj, objErr := conn.GetObject(cctx, connectors.ObjectRequest{ObjectType: o.ObjectType, ObjectID: o.ObjectID})
	if obj != nil {
		for _, r := range obj.Responses {
			requests++
			if _, err := s.storeEvidence(ctx, inv, dsID, r); err != nil {
				return err
			}
		}
	}
	switch {
	case errors.Is(objErr, connectors.ErrNotFound):
		return finish("FAILED", requests, 0, "object not found", []string{fmt.Sprintf("Объект %s %s не найден в %s", o.ObjectType, o.ObjectID, o.System)})
	case errors.Is(objErr, connectors.ErrUnauthorized), errors.Is(objErr, connectors.ErrForbidden):
		if c.ID != uuid.Nil && errors.Is(objErr, connectors.ErrUnauthorized) {
			_, _ = s.db.Q(ctx).Exec(ctx, `UPDATE external_connections SET status='NEEDS_REAUTH' WHERE id=$1`, c.ID)
		}
		return finish("NO_ACCESS", requests, 0, objErr.Error(), []string{"Нет доступа к объекту: " + objErr.Error()})
	case errors.Is(objErr, connectors.ErrUnsupported):
		return finish("FAILED", requests, 0, objErr.Error(), []string{fmt.Sprintf("Тип объекта %q не поддерживается коннектором %s (доступны: %s)", o.ObjectType, o.System, strings.Join(conn.ObjectTypes(), ", "))})
	case objErr != nil:
		_ = finish("FAILED", requests, 0, objErr.Error(), []string{"Ошибка запроса к API: " + objErr.Error()})
		return objErr
	}

	hist, histErr := conn.GetHistory(cctx, connectors.HistoryRequest{ObjectType: o.ObjectType, ObjectID: o.ObjectID, From: inv.TimeFrom, To: inv.TimeTo})
	if hist != nil {
		evIDs := make([]uuid.UUID, len(hist.Responses))
		for i, r := range hist.Responses {
			requests++
			id, err := s.storeEvidence(ctx, inv, dsID, r)
			if err != nil {
				return err
			}
			evIDs[i] = id
		}
		for _, e := range hist.Events {
			if e.ResponseIndex < 0 || e.ResponseIndex >= len(evIDs) {
				continue
			}
			if e.ObjectType == "" {
				e.ObjectType = o.ObjectType
			}
			if e.ObjectID == "" {
				e.ObjectID = o.ObjectID
			}
			inserted, err := s.insertEvent(ctx, inv.ID, o.System, e, evIDs[e.ResponseIndex])
			if err != nil {
				return err
			}
			if inserted {
				items++
			}
		}
		if !hist.Complete {
			missing = append(missing, hist.Notes...)
		} else if len(hist.Notes) > 0 {
			missing = append(missing, hist.Notes...)
		}
	}
	status := "COMPLETED"
	errMsg := ""
	if histErr != nil {
		status = "PARTIAL"
		errMsg = histErr.Error()
		missing = append(missing, "История недоступна: "+histErr.Error())
	} else if hist != nil && !hist.Complete {
		status = "PARTIAL"
	}
	if o.Role == "PRIMARY" {
		related, err := conn.GetRelatedObjects(cctx, connectors.RelatedObjectsRequest{ObjectType: o.ObjectType, ObjectID: o.ObjectID})
		if err == nil {
			for _, r := range related {
				for _, resp := range r.Responses {
					requests++
					if _, err := s.storeEvidence(ctx, inv, dsID, resp); err != nil {
						return err
					}
				}
				if err := s.addObject(ctx, inv.ID, o.System, r.Type, r.ID, "RELATED", "CONNECTOR"); err != nil {
					return err
				}
			}
		} else {
			missing = append(missing, "Связанные объекты не получены: "+err.Error())
		}
	}
	if inv.TimeFrom == nil || inv.TimeTo == nil {
		missing = append(missing, "Временной интервал задан не полностью — собрана вся доступная история.")
	}
	return finish(status, requests, items, errMsg, missing)
}

// storeEvidence saves an API response (redacted) as immutable evidence.
func (s *Service) storeEvidence(ctx context.Context, inv *Investigation, dsID uuid.UUID, r connectors.RawResponse) (uuid.UUID, error) {
	body, found := redact.String(string(r.Body))
	content := []byte(body)
	if found == nil {
		found = []string{}
	}
	red, _ := json.Marshal(found)
	ct := r.ContentType
	if ct == "" {
		ct = "application/json"
	}
	collected := r.FetchedAt
	if collected.IsZero() {
		collected = time.Now().UTC()
	}
	var id uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO evidence (project_id, owner_kind, owner_id, data_source_id, kind, request_method, request_url_sanitized,
		response_status, collected_at, content_type, content, sha256, redactions, created_by) VALUES ($1,'INVESTIGATION',$2,$3,'API_RESPONSE',$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		inv.ProjectID, inv.ID, dsID, r.Method, connectors.SanitizeURL(r.URL), r.Status, collected, ct, content, crypto.SHA256(content), red, actor.UserIDPtr(ctx)).Scan(&id)
	return id, err
}

// normalize picks the timeline sort time: the actual event time when known; otherwise sent/received/processed —
// explicitly labelled so delivery time is never presented as the change time (spec §14.8).
func normalize(e connectors.ExternalEvent) (time.Time, string, bool) {
	switch {
	case e.OccurredAt != nil:
		return *e.OccurredAt, "OCCURRED", true
	case e.SentAt != nil:
		return *e.SentAt, "SENT", true
	case e.ReceivedAt != nil:
		return *e.ReceivedAt, "RECEIVED", true
	case e.ProcessedAt != nil:
		return *e.ProcessedAt, "PROCESSED", true
	}
	return time.Time{}, "", false
}

func (s *Service) insertEvent(ctx context.Context, invID uuid.UUID, system string, e connectors.ExternalEvent, evidenceID uuid.UUID) (bool, error) {
	sortAt, basis, ok := normalize(e)
	if !ok {
		return false, nil // events without any timestamp cannot be placed on the timeline; the raw response stays as evidence
	}
	data, _ := redact.Value(toAny(e.Data))
	dj, _ := json.Marshal(data)
	if len(dj) == 0 || string(dj) == "null" {
		dj = []byte("{}")
	}
	utc := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		u := t.UTC()
		return &u
	}
	tag, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_events (investigation_id, external_system_code, source_event_id, event_type, object_type, object_id,
		actor, occurred_at, sent_at, received_at, processed_at, sort_at, sort_basis, request_id, correlation_id, webhook_id, source_reference, evidence_id, normalized_data)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT (investigation_id, external_system_code, source_event_id) WHERE source_event_id IS NOT NULL DO NOTHING`,
		invID, system, nullStr(e.SourceEventID), orDefault(e.EventType, "event"), nullStr(e.ObjectType), nullStr(e.ObjectID), nullStr(e.Actor),
		utc(e.OccurredAt), utc(e.SentAt), utc(e.ReceivedAt), utc(e.ProcessedAt), sortAt.UTC(), basis, nullStr(e.RequestID), nullStr(e.CorrelationID),
		nullStr(e.WebhookID), e.SourceRef, evidenceID, dj)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func toAny(m map[string]any) any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// ---- backend log upload (spec §14.10) ----

type UploadResult struct {
	EvidenceID   uuid.UUID `json:"evidence_id"`
	Lines        int       `json:"lines"`
	Events       int       `json:"events"`
	SkippedLines int       `json:"skipped_lines"`
	Redactions   []string  `json:"redactions"`
}

var (
	reTS     = regexp.MustCompile(`^\[?(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\]?`)
	reKV     = regexp.MustCompile(`\b(request_id|requestId|x-request-id|correlation_id|correlationId|webhook_id|webhookId|object_id|entity_id|lead_id|deal_id|status|level|event)[=:]\s*"?([\w.\-:/]+)"?`)
	reHTTPSt = regexp.MustCompile(`\b(?:HTTP|status)[ =:]+([1-5]\d\d)\b`)
	reLevel  = regexp.MustCompile(`\b(ERROR|FATAL|PANIC|WARN|WARNING|INFO|DEBUG)\b`)
)

// UploadLogs stores a backend log file (redacted) as evidence and extracts timeline events from JSON-lines or text logs.
// Log timestamps describe when the backend processed something (sort basis PROCESSED) unless the line carries explicit
// occurred/received times.
func (s *Service) UploadLogs(ctx context.Context, id uuid.UUID, fileName string, content []byte, system, defaultTZ string) (*UploadResult, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(content) == 0 || len(content) > 20<<20 {
		return nil, apperr.Validation("log file is required (max 20 MiB)")
	}
	if system == "" {
		system = "INTERNAL_BACKEND"
	}
	loc := time.UTC
	if defaultTZ == "" && inv.Timezone != nil {
		defaultTZ = *inv.Timezone
	}
	if defaultTZ != "" {
		if l, err := time.LoadLocation(defaultTZ); err == nil {
			loc = l
		}
	}
	redacted, found := redact.String(string(content))
	if found == nil {
		found = []string{}
	}
	res := &UploadResult{Redactions: found}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var dsID uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO investigation_data_sources (investigation_id, source_kind, status, started_at) VALUES ($1,'LOG_UPLOAD','COLLECTING',now()) RETURNING id`,
			id).Scan(&dsID); err != nil {
			return err
		}
		red, _ := json.Marshal(found)
		data := []byte(redacted)
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO evidence (project_id, owner_kind, owner_id, data_source_id, kind, content_type, file_name, content, sha256, redactions, created_by)
			VALUES ($1,'INVESTIGATION',$2,$3,'LOG_FILE','text/plain',$4,$5,$6,$7,$8) RETURNING id`, inv.ProjectID, id, dsID, nullStr(fileName), data, crypto.SHA256(data), red, actor.UserIDPtr(ctx)).Scan(&res.EvidenceID); err != nil {
			return err
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			res.Lines++
			if res.Events >= 50000 {
				res.SkippedLines++
				continue
			}
			ev, ok := parseLogLine(line, loc)
			if !ok {
				res.SkippedLines++
				continue
			}
			ev.SourceEventID = fmt.Sprintf("log:%s:%d", res.EvidenceID.String()[:8], lineNo)
			ev.SourceRef = fmt.Sprintf("%s:%d", orDefault(fileName, "upload"), lineNo)
			inserted, err := s.insertEvent(ctx, id, system, ev, res.EvidenceID)
			if err != nil {
				return err
			}
			if inserted {
				res.Events++
			}
		}
		if err := sc.Err(); err != nil {
			return apperr.Validation("cannot read log file: " + err.Error())
		}
		missing := []string{}
		if res.SkippedLines > 0 {
			missing = append(missing, fmt.Sprintf("%d строк(и) без распознанной метки времени пропущены", res.SkippedLines))
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE investigation_data_sources SET status='COMPLETED', items_collected=$2, requests_made=0, missing_info=$3, finished_at=now() WHERE id=$1`,
			dsID, res.Events, missing); err != nil {
			return err
		}
		if err := s.addObject(ctx, id, system, "log", orDefault(fileName, "upload"), "RELATED", "USER"); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "investigation.logs_uploaded", &inv.ProjectID, "investigation", id, map[string]any{"file": fileName, "lines": res.Lines, "events": res.Events, "redactions": len(found)})
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.Correlate(ctx, id); err != nil {
		return nil, err
	}
	if err := s.systemFindings(ctx, inv); err != nil {
		return nil, err
	}
	return res, nil
}

func parseLogLine(line string, loc *time.Location) (connectors.ExternalEvent, bool) {
	ev := connectors.ExternalEvent{Data: map[string]any{}}
	if strings.HasPrefix(line, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			get := func(keys ...string) string {
				for _, k := range keys {
					if v, ok := m[k]; ok && v != nil {
						return strings.TrimSpace(fmt.Sprint(v))
					}
				}
				return ""
			}
			ts := parseTS(get("timestamp", "time", "ts", "@timestamp", "datetime", "date"), loc)
			if ts == nil {
				return ev, false
			}
			ev.ProcessedAt = ts
			ev.OccurredAt = parseTS(get("occurred_at", "event_time"), loc)
			ev.ReceivedAt = parseTS(get("received_at"), loc)
			ev.SentAt = parseTS(get("sent_at"), loc)
			ev.RequestID = get("request_id", "requestId", "x_request_id", "req_id")
			ev.CorrelationID = get("correlation_id", "correlationId", "trace_id")
			ev.WebhookID = get("webhook_id", "webhookId")
			ev.ObjectID = get("object_id", "entity_id", "lead_id", "deal_id")
			ev.ObjectType = get("object_type", "entity_type")
			ev.Actor = get("user", "user_id", "actor")
			level := strings.ToUpper(get("level", "severity", "lvl"))
			typ := get("event", "type", "event_type")
			if typ == "" {
				typ = "log"
				if level != "" {
					typ = "log_" + strings.ToLower(level)
				}
			}
			ev.EventType = typ
			for k, v := range m {
				switch k {
				case "timestamp", "time", "ts", "@timestamp":
					continue
				}
				ev.Data[k] = v
			}
			if level != "" {
				ev.Data["level"] = level
			}
			return ev, true
		}
	}
	mm := reTS.FindStringSubmatch(line)
	if mm == nil {
		return ev, false
	}
	ts := parseTS(mm[1], loc)
	if ts == nil {
		return ev, false
	}
	ev.ProcessedAt = ts
	for _, kv := range reKV.FindAllStringSubmatch(line, -1) {
		switch strings.ToLower(kv[1]) {
		case "request_id", "requestid", "x-request-id":
			ev.RequestID = kv[2]
		case "correlation_id", "correlationid":
			ev.CorrelationID = kv[2]
		case "webhook_id", "webhookid":
			ev.WebhookID = kv[2]
		case "object_id", "entity_id", "lead_id", "deal_id":
			ev.ObjectID = kv[2]
		case "event":
			ev.EventType = kv[2]
		case "status":
			ev.Data["status"] = kv[2]
		}
	}
	if st := reHTTPSt.FindStringSubmatch(line); st != nil {
		ev.Data["http_status"] = st[1]
	}
	level := ""
	if lv := reLevel.FindStringSubmatch(line); lv != nil {
		level = lv[1]
		ev.Data["level"] = level
	}
	if ev.EventType == "" {
		ev.EventType = "log"
		if level != "" {
			ev.EventType = "log_" + strings.ToLower(level)
		}
	}
	msg := strings.TrimSpace(line[len(mm[0]):])
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	ev.Data["message"] = msg
	return ev, true
}

func parseTS(s string, loc *time.Location) *time.Time {
	s = strings.TrimSpace(strings.Replace(s, ",", ".", 1))
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999-0700", "2006-01-02 15:04:05.999999999-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

// Evidence returns metadata of all evidence of an investigation (content is downloaded separately).
type EvidenceMeta struct {
	ID          uuid.UUID       `db:"id" json:"id"`
	Kind        string          `db:"kind" json:"kind"`
	Method      *string         `db:"request_method" json:"request_method"`
	URL         *string         `db:"request_url_sanitized" json:"request_url"`
	Status      *int            `db:"response_status" json:"response_status"`
	CollectedAt time.Time       `db:"collected_at" json:"collected_at"`
	ContentType string          `db:"content_type" json:"content_type"`
	FileName    *string         `db:"file_name" json:"file_name"`
	Size        int             `db:"size" json:"size"`
	SHA256      []byte          `db:"sha256" json:"-"`
	SHA256Hex   string          `db:"-" json:"sha256"`
	Redactions  json.RawMessage `db:"redactions" json:"redactions"`
}

func (s *Service) Evidence(ctx context.Context, id uuid.UUID) ([]EvidenceMeta, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	list, err := database.CollectRows[EvidenceMeta](s.db.Q(ctx).Query(ctx, `SELECT id, kind, request_method, request_url_sanitized, response_status, collected_at,
		content_type, file_name, length(content) AS size, sha256, redactions FROM evidence WHERE owner_kind='INVESTIGATION' AND owner_id=$1 ORDER BY collected_at`, id))
	for i := range list {
		list[i].SHA256Hex = crypto.Hex(list[i].SHA256)
	}
	return list, err
}

// EvidenceContent returns the stored (redacted) content of one evidence item.
func (s *Service) EvidenceContent(ctx context.Context, evidenceID uuid.UUID) (string, string, []byte, error) {
	var ownerKind string
	var ownerID, projectID uuid.UUID
	var ct string
	var name *string
	var content []byte
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT owner_kind, owner_id, project_id, content_type, file_name, content FROM evidence WHERE id=$1`, evidenceID).
		Scan(&ownerKind, &ownerID, &projectID, &ct, &name, &content); err != nil {
		return "", "", nil, database.MapError(err)
	}
	perm := permissions.ViewInvestigation
	if ownerKind != "INVESTIGATION" {
		perm = permissions.ViewTasks
	}
	if err := s.perms.RequireProject(ctx, perm, projectID); err != nil {
		return "", "", nil, err
	}
	fn := "evidence-" + evidenceID.String()
	if name != nil {
		fn = *name
	}
	return ct, fn, content, nil
}

// DataSources lists collection results.
type DataSource struct {
	ID             uuid.UUID  `db:"id" json:"id"`
	SourceKind     string     `db:"source_kind" json:"source_kind"`
	ConnectionID   *uuid.UUID `db:"connection_id" json:"connection_id"`
	ObjectType     *string    `db:"object_type" json:"object_type"`
	ObjectID       *string    `db:"object_id" json:"object_id"`
	Status         string     `db:"status" json:"status"`
	RequestsMade   int        `db:"requests_made" json:"requests_made"`
	ItemsCollected int        `db:"items_collected" json:"items_collected"`
	StartedAt      *time.Time `db:"started_at" json:"started_at"`
	FinishedAt     *time.Time `db:"finished_at" json:"finished_at"`
	Error          *string    `db:"error" json:"error"`
	MissingInfo    []string   `db:"missing_info" json:"missing_info"`
}

func (s *Service) DataSources(ctx context.Context, id uuid.UUID) ([]DataSource, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[DataSource](s.db.Q(ctx).Query(ctx, `SELECT id, source_kind, connection_id, object_type, object_id, status, requests_made,
		items_collected, started_at, finished_at, error, missing_info FROM investigation_data_sources WHERE investigation_id=$1 ORDER BY started_at NULLS LAST`, id))
}
