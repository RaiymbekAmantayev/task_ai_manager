package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/approvals"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/changes"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/httpx"
)

const maxUploadBytes = 20 << 20

func (a *API) opsRoutes(r chi.Router) {
	a.investigationRoutes(r)
	a.aiRoutes(r)

	// ---- changes & technical approvals ----
	r.Get("/changes", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		tid, err := httpx.QueryUUID(r, "task_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Changes.List(r.Context(), changes.ListFilter{ProjectID: pid, TaskID: tid, Status: qs(r, "status"), Limit: l, Offset: o}))
	}))
	r.Post("/changes", a.made(func(r *http.Request) (any, error) {
		in, err := decode[changes.CreateInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Changes.Create(r.Context(), in))
	}))
	r.Get("/changes/{id}", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Changes.Get(r.Context(), cid))
	}))
	r.Post("/changes/{id}/request-approval", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Changes.RequestApproval(r.Context(), cid))
	}))
	r.Post("/changes/{id}/transitions", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[changes.TransitionInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Changes.Transition(r.Context(), cid, in))
	}))
	r.Post("/changes/{id}/reports", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Kind    string         `json:"kind"`
			Content map[string]any `json:"content"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.Changes.AddReport(r.Context(), cid, in.Kind, in.Content)
	}))
	r.Get("/approvals", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Approvals.List(r.Context(), approvals.ListFilter{Status: qs(r, "status"), ProjectID: pid, Limit: l, Offset: o}))
	}))
	r.Get("/approvals/{id}", a.ok(func(r *http.Request) (any, error) {
		aid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Approvals.Get(r.Context(), aid))
	}))
	for path, approve := range map[string]bool{"/approvals/{id}/approve": true, "/approvals/{id}/reject": false} {
		r.Post(path, a.ok(func(r *http.Request) (any, error) {
			aid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				PayloadHash string `json:"payload_hash"`
				Comment     string `json:"comment"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Approvals.Decide(r.Context(), aid, approve, in.PayloadHash, in.Comment))
		}))
	}

	// ---- devops ----
	r.Get("/devops/diagnostics", a.ok(func(r *http.Request) (any, error) { return one(a.app.DevOps.Diagnostics(r.Context())) }))
	r.Get("/devops/commands", a.ok(func(r *http.Request) (any, error) { return list(a.app.DevOps.Commands(r.Context())) }))
	r.Post("/devops/commands/{command_id}/run", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[struct {
			Args       map[string]string `json:"args"`
			ApprovalID *uuid.UUID        `json:"approval_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.DevOps.Run(r.Context(), chi.URLParam(r, "command_id"), in.Args, in.ApprovalID))
	}))
	r.Get("/devops/executions", a.ok(func(r *http.Request) (any, error) {
		return list(a.app.DevOps.Executions(r.Context(), qInt(r, "limit", 50)))
	}))
	r.Get("/devops/executions/{id}", a.ok(func(r *http.Request) (any, error) {
		eid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.DevOps.Execution(r.Context(), eid))
	}))

	// ---- notifications ----
	r.Get("/notifications", a.ok(func(r *http.Request) (any, error) {
		l, o := httpx.Page(r)
		items, unread, err := a.app.Notify.List(r.Context(), qs(r, "unread") == "true", l, o)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []notifications.Notification{}
		}
		return map[string]any{"items": items, "unread": unread}, nil
	}))
	r.Post("/notifications/read-all", a.none(func(r *http.Request) error { return a.app.Notify.MarkRead(r.Context(), nil) }))
	r.Post("/notifications/{id}/read", a.none(func(r *http.Request) error {
		nid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Notify.MarkRead(r.Context(), &nid)
	}))
	r.Get("/notifications/preferences", a.ok(func(r *http.Request) (any, error) { return list(a.app.Notify.Preferences(r.Context())) }))
	r.Put("/notifications/preferences", a.none(func(r *http.Request) error {
		in, err := decode[struct {
			Items []notifications.Preference `json:"items"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.Notify.SetPreferences(r.Context(), in.Items)
	}))

	// ---- audit ----
	r.Get("/audit-logs", a.ok(func(r *http.Request) (any, error) {
		if err := a.requireAuditAccess(r.Context()); err != nil {
			return nil, err
		}
		actorID, err := httpx.QueryUUID(r, "actor_id")
		if err != nil {
			return nil, err
		}
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		f := audit.ListFilter{ActorID: actorID, Action: qs(r, "action")}
		f.Limit, f.Offset = httpx.Page(r)
		if pid != nil {
			f.ProjectIDs = []uuid.UUID{*pid}
		}
		return list(a.app.Audit.List(r.Context(), f))
	}))
	r.Get("/audit-logs/access-denied", a.ok(func(r *http.Request) (any, error) {
		if err := a.requireAuditAccess(r.Context()); err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Audit.ListDenied(r.Context(), l, o))
	}))
	r.Get("/audit-logs/verify", a.ok(func(r *http.Request) (any, error) {
		if err := a.app.Perms.RequireOwner(r.Context(), "audit.verify"); err != nil {
			return nil, err
		}
		checked, broken, err := a.app.Audit.VerifyChain(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"checked": checked, "broken_at": broken, "intact": broken == 0}, nil
	}))

	// ---- system ----
	r.Get("/system/health", a.ok(a.systemHealth))
	r.Get("/system/settings", a.ok(func(r *http.Request) (any, error) {
		if err := a.app.Perms.Require(r.Context(), permissions.ManageProjects, nil); err != nil {
			return nil, err
		}
		rows, err := a.app.DB.Pool.Query(r.Context(), `SELECT key, value, updated_at FROM system_settings ORDER BY key`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var k string
			var v json.RawMessage
			var at time.Time
			if err := rows.Scan(&k, &v, &at); err != nil {
				return nil, err
			}
			out = append(out, map[string]any{"key": k, "value": v, "updated_at": at})
		}
		return map[string]any{"items": out}, rows.Err()
	}))
	r.Put("/system/settings/{key}", a.none(func(r *http.Request) error {
		if err := a.app.Perms.RequireOwner(r.Context(), "system.settings"); err != nil {
			return err
		}
		key := chi.URLParam(r, "key")
		if !slices.Contains([]string{"customer_approval.recorded_external_enabled", "maintenance_mode"}, key) {
			return apperr.Validation("this setting cannot be changed via the API")
		}
		in, err := decode[struct {
			Value bool `json:"value"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.DB.WithTx(r.Context(), func(ctx context.Context) error {
			if _, err := a.app.DB.Q(ctx).Exec(ctx, `INSERT INTO system_settings (key, value, updated_by, updated_at) VALUES ($1, to_jsonb($2::boolean), $3, now())
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_by=EXCLUDED.updated_by, updated_at=now()`, key, in.Value, actor.UserIDPtr(ctx)); err != nil {
				return err
			}
			_, err := a.app.Audit.Log(ctx, "system.setting_changed", nil, "system_setting", key, map[string]any{"value": in.Value})
			return err
		})
	}))
}

func (a *API) requireAuditAccess(ctx context.Context) error {
	if actor.From(ctx).IsOwner() {
		return nil
	}
	return a.app.Perms.Require(ctx, permissions.ManageUsers, nil)
}

func (a *API) systemHealth(r *http.Request) (any, error) {
	ctx := r.Context()
	out := map[string]any{"version": a.version, "started_at": a.started, "uptime_seconds": int(time.Since(a.started).Seconds())}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	db := map[string]any{"status": "ok"}
	if err := a.app.DB.Pool.Ping(pctx); err != nil {
		db["status"] = "down"
	} else if v, err := a.app.DB.CurrentVersion(ctx); err == nil {
		db["migration_version"] = v
	}
	out["database"] = db
	out["ai"] = a.app.AI.Status(ctx)
	if a.bot != nil {
		out["telegram"] = a.bot.Health()
	} else {
		out["telegram"] = map[string]any{"enabled": false}
	}
	ok, _ := a.app.Perms.Has(ctx, permissions.ManageServers, nil)
	if !ok && !actor.From(ctx).IsOwner() {
		return out, nil // brief view for regular users
	}
	processed, failed, last := a.app.Jobs.Snapshot()
	out["workers"] = map[string]any{"processed": processed, "failed": failed, "last_run_at": last}
	queues := map[string]int{}
	for name, q := range map[string]string{
		"jobs_pending":          `SELECT count(*) FROM jobs WHERE status='PENDING'`,
		"jobs_failed":           `SELECT count(*) FROM jobs WHERE status='FAILED'`,
		"notifications_pending": `SELECT count(*) FROM notifications WHERE status='PENDING'`,
		"notifications_failed":  `SELECT count(*) FROM notifications WHERE status='FAILED'`,
		"ai_queue_pending":      `SELECT count(*) FROM ai_processing_queue WHERE status IN ('PENDING','WAITING_FALLBACK')`,
		"customer_approvals":    `SELECT count(*) FROM customer_approvals WHERE status='PENDING'`,
	} {
		var n int
		if err := a.app.DB.Pool.QueryRow(ctx, q).Scan(&n); err == nil {
			queues[name] = n
		} else {
			queues[name] = -1
		}
	}
	out["queues"] = queues
	conns := []map[string]any{}
	rows, err := a.app.DB.Pool.Query(ctx, `SELECT name, external_system_code, status, last_health_status, last_health_at FROM external_connections ORDER BY name`)
	if err == nil {
		for rows.Next() {
			var name, sys, st string
			var hs *string
			var at *time.Time
			if rows.Scan(&name, &sys, &st, &hs, &at) == nil {
				conns = append(conns, map[string]any{"name": name, "system": sys, "status": st, "last_health": hs, "checked_at": at})
			}
		}
		rows.Close()
	}
	out["connectors"] = conns
	var lastBackup *time.Time
	_ = a.app.DB.Pool.QueryRow(ctx, `SELECT max(updated_at) FROM system_settings WHERE key='backup.last_success'`).Scan(&lastBackup)
	out["backups"] = map[string]any{"last_success_at": lastBackup, "note": "backups are made by the backup container (pg_dump, daily)"}
	return out, nil
}

// ---------- investigations & connectors ----------

func (a *API) investigationRoutes(r chi.Router) {
	r.Get("/investigations", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Investigations.List(r.Context(), investigations.ListFilter{ProjectID: pid, Status: qs(r, "status"), Type: qs(r, "type"), Query: qs(r, "q"), Limit: l, Offset: o}))
	}))
	r.Post("/investigations", a.made(func(r *http.Request) (any, error) {
		in, err := decode[investigations.CreateInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Investigations.Create(r.Context(), in))
	}))
	r.Route("/investigations/{id}", func(r chi.Router) {
		invID := func(r *http.Request) (uuid.UUID, error) { return id(r, "id") }
		r.Get("/", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			inv, err := a.app.Investigations.Get(r.Context(), iid)
			if err != nil {
				return nil, err
			}
			objs, _ := a.app.Investigations.Objects(r.Context(), iid)
			return map[string]any{"investigation": inv, "objects": objs}, nil
		}))
		r.Post("/objects", a.none(func(r *http.Request) error {
			iid, err := invID(r)
			if err != nil {
				return err
			}
			in, err := decode[investigations.ObjectInput](r)
			if err != nil {
				return err
			}
			return a.app.Investigations.AddObject(r.Context(), iid, in)
		}))
		r.Post("/collect", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.StartCollection(r.Context(), iid))
		}))
		r.Get("/data-sources", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Investigations.DataSources(r.Context(), iid))
		}))
		r.Get("/evidence", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Investigations.Evidence(r.Context(), iid))
		}))
		r.Post("/evidence", a.made(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			r.Body = http.MaxBytesReader(nil, r.Body, maxUploadBytes)
			if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
				return nil, apperr.Validation("multipart form with a 'file' field is required (max 20 MB)")
			}
			f, hdr, err := r.FormFile("file")
			if err != nil {
				return nil, apperr.Validation("file is required")
			}
			defer f.Close()
			content, err := io.ReadAll(f)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.UploadLogs(r.Context(), iid, hdr.Filename, content, r.FormValue("system"), r.FormValue("timezone")))
		}))
		r.Get("/evidence/{evidence_id}", func(w http.ResponseWriter, r *http.Request) {
			eid, err := id(r, "evidence_id")
			if err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
			name, ctype, content, err := a.app.Investigations.EvidenceContent(r.Context(), eid)
			if err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
			if ctype == "" {
				ctype = "application/octet-stream"
			}
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(content)
		})
		r.Get("/events", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			from, err := qTime(r, "from")
			if err != nil {
				return nil, err
			}
			to, err := qTime(r, "to")
			if err != nil {
				return nil, err
			}
			evs, links, err := a.app.Investigations.Timeline(r.Context(), iid, investigations.TimelineFilter{System: qs(r, "system"),
				EventType: qs(r, "event_type"), Query: qs(r, "q"), From: from, To: to, Timezone: qs(r, "tz")})
			if err != nil {
				return nil, err
			}
			if evs == nil {
				evs = []investigations.Event{}
			}
			if links == nil {
				links = []investigations.Link{}
			}
			return map[string]any{"items": evs, "links": links}, nil
		}))
		r.Post("/correlate", a.none(func(r *http.Request) error {
			iid, err := invID(r)
			if err != nil {
				return err
			}
			return a.app.Investigations.Correlate(r.Context(), iid)
		}))
		r.Post("/links", a.none(func(r *http.Request) error {
			iid, err := invID(r)
			if err != nil {
				return err
			}
			in, err := decode[struct {
				EventA    uuid.UUID `json:"event_a"`
				EventB    uuid.UUID `json:"event_b"`
				MatchType string    `json:"match_type"`
				Value     string    `json:"value"`
			}](r)
			if err != nil {
				return err
			}
			return a.app.Investigations.AddLink(r.Context(), iid, in.EventA, in.EventB, in.MatchType, in.Value)
		}))
		r.Get("/findings", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Investigations.Findings(r.Context(), iid))
		}))
		r.Post("/findings", a.made(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[investigations.FindingInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.AddFinding(r.Context(), iid, in))
		}))
		r.Get("/hypotheses", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Investigations.Hypotheses(r.Context(), iid))
		}))
		r.Post("/hypotheses", a.made(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Statement   string `json:"statement"`
				IsRootCause bool   `json:"is_root_cause_candidate"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.AddHypothesis(r.Context(), iid, in.Statement, in.IsRootCause, false))
		}))
		r.Post("/hypotheses/{hid}/decision", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			hid, err := id(r, "hid")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Confirm     bool        `json:"confirm"`
				EvidenceIDs []uuid.UUID `json:"evidence_ids"`
				Comment     string      `json:"comment"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.DecideHypothesis(r.Context(), iid, hid, in.Confirm, in.EvidenceIDs, in.Comment))
		}))
		r.Post("/transitions", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				To     string `json:"to"`
				Reason string `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.Transition(r.Context(), iid, in.To, in.Reason))
		}))
		r.Get("/reports", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Investigations.Reports(r.Context(), iid))
		}))
		r.Post("/reports", a.made(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.GenerateReport(r.Context(), iid))
		}))
		r.Post("/reports/finalize", a.ok(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Investigations.FinalizeReport(r.Context(), iid))
		}))
		r.Get("/export", func(w http.ResponseWriter, r *http.Request) {
			iid, err := invID(r)
			if err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
			format := qs(r, "format")
			if format == "" {
				format = "md"
			}
			name, content, err := a.app.Investigations.Export(r.Context(), iid, format)
			if err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
			ctype := "text/markdown; charset=utf-8"
			if format == "json" {
				ctype = "application/json"
			}
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
			_, _ = w.Write(content)
		})
		r.Post("/tasks", a.made(func(r *http.Request) (any, error) {
			iid, err := invID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[investigations.TaskInput](r)
			if err != nil {
				return nil, err
			}
			t, existed, err := a.app.Investigations.CreateTask(r.Context(), iid, in)
			if err != nil {
				return nil, err
			}
			return map[string]any{"task": t, "already_existed": existed}, nil
		}))
	})

	r.Get("/connectors/systems", a.ok(func(r *http.Request) (any, error) {
		return map[string]any{"items": []map[string]any{
			{"code": "AMOCRM", "name": "amoCRM", "auth_kinds": []string{"API_TOKEN", "OAUTH2"}, "object_types": []string{"lead", "contact", "company"}},
			{"code": "HOLLIHOP", "name": "Hollyhop (CRM учебного центра)", "auth_kinds": []string{"API_TOKEN"}, "object_types": []string{"student", "lead", "payment", "edunit", "study_request", "company"}},
			{"code": "HH", "name": "HeadHunter (hh.ru)", "auth_kinds": []string{"OAUTH2"}, "object_types": []string{"vacancy", "resume", "negotiation", "employer"}},
			{"code": "MOCK", "name": "Mock (тестовые данные)", "auth_kinds": []string{"NONE"}, "object_types": []string{"deal", "contact"}},
		}}, nil
	}))
	r.Get("/connectors/connections", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		if pid == nil {
			return nil, apperr.Validation("project_id is required")
		}
		return list(a.app.Investigations.Connections(r.Context(), *pid))
	}))
	r.Post("/connectors/connections", a.made(func(r *http.Request) (any, error) {
		in, err := decode[investigations.ConnectionInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Investigations.CreateConnection(r.Context(), in))
	}))
	r.Patch("/connectors/connections/{id}", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[investigations.ConnectionInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Investigations.UpdateConnection(r.Context(), cid, in))
	}))
	r.Post("/connectors/connections/{id}/health-check", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		st, err := a.app.Investigations.HealthCheck(r.Context(), cid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": st}, nil
	}))
}

// ---------- AI ----------

func (a *API) aiRoutes(r chi.Router) {
	r.Get("/ai/status", a.ok(func(r *http.Request) (any, error) { return a.app.AI.Status(r.Context()), nil }))
	r.Get("/ai/operations-catalog", a.ok(func(r *http.Request) (any, error) { return ai.Operations(), nil }))
	r.Get("/ai/models", a.ok(func(r *http.Request) (any, error) { return list(a.app.AI.Models(r.Context())) }))
	r.Put("/ai/models/{model_id}/pricing", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[ai.PricingInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.SetPricing(r.Context(), chi.URLParam(r, "model_id"), in))
	}))
	r.Get("/ai/routes", a.ok(func(r *http.Request) (any, error) { return list(a.app.AI.Routes(r.Context())) }))
	r.Put("/ai/routes/{operation}", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[ai.RouteInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.UpdateRoute(r.Context(), chi.URLParam(r, "operation"), in))
	}))
	r.Get("/ai/budget", a.ok(func(r *http.Request) (any, error) { return one(a.app.AI.Budget(r.Context())) }))
	r.Put("/ai/budget", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[ai.BudgetInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.UpdateBudget(r.Context(), in))
	}))
	r.Put("/ai/budget/users/{user_id}", a.none(func(r *http.Request) error {
		uid, err := id(r, "user_id")
		if err != nil {
			return err
		}
		in, err := decode[ai.UserBudgetInput](r)
		if err != nil {
			return err
		}
		return a.app.AI.SetUserBudget(r.Context(), uid, in)
	}))
	r.Put("/ai/budget/projects/{project_id}", a.none(func(r *http.Request) error {
		pid, err := id(r, "project_id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Limit *int64 `json:"limit_micro_usd"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.AI.SetProjectBudget(r.Context(), pid, in.Limit)
	}))
	r.Post("/ai/budget/exceptions", a.made(func(r *http.Request) (any, error) {
		in, err := decode[ai.ExceptionInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.GrantException(r.Context(), in))
	}))
	r.Put("/ai/settings", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[ai.SettingsInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.UpdateSettings(r.Context(), in))
	}))
	r.Get("/ai/usage", a.ok(func(r *http.Request) (any, error) {
		from, err := qTime(r, "from")
		if err != nil {
			return nil, err
		}
		to, err := qTime(r, "to")
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if from == nil {
			f := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Add(-24 * time.Hour)
			from = &f
		}
		if to == nil {
			t := now.Add(24 * time.Hour)
			to = &t
		}
		return list(a.app.AI.Usage(r.Context(), *from, *to, qs(r, "group_by")))
	}))
	r.Get("/ai/usage/history", a.ok(func(r *http.Request) (any, error) { return list(a.app.AI.History(r.Context())) }))
	r.Get("/ai/runs", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		uid, err := httpx.QueryUUID(r, "user_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.AI.Runs(r.Context(), ai.RunFilter{ProjectID: pid, UserID: uid, Operation: qs(r, "operation"), Status: qs(r, "status"), Limit: l, Offset: o}))
	}))
	r.Get("/ai/runs/{id}", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.Run(r.Context(), rid))
	}))
	r.Get("/ai/queue", a.ok(func(r *http.Request) (any, error) {
		l, o := httpx.Page(r)
		return list(a.app.AI.Queue(r.Context(), qs(r, "status"), l, o))
	}))
	r.Post("/ai/operations", func(w http.ResponseWriter, r *http.Request) {
		in, err := decode[ai.EnqueueInput](r)
		if err == nil {
			var res *ai.EnqueueResult
			res, err = a.app.AI.Enqueue(r.Context(), in)
			if err == nil {
				httpx.JSON(w, http.StatusAccepted, res)
				return
			}
		}
		httpx.Error(w, r, a.log, err)
	})
	r.Get("/ai/operations/{id}", a.ok(func(r *http.Request) (any, error) {
		qid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.AI.QueueItem(r.Context(), qid))
	}))
	r.Get("/ai/suggestions", a.ok(func(r *http.Request) (any, error) {
		tid, err := httpx.QueryUUID(r, "target_id")
		if err != nil {
			return nil, err
		}
		if tid == nil {
			return nil, apperr.Validation("target_type and target_id are required")
		}
		return list(a.app.AI.Suggestions(r.Context(), qs(r, "target_type"), *tid))
	}))
	for path, accept := range map[string]bool{"/ai/suggestions/{id}/accept": true, "/ai/suggestions/{id}/reject": false} {
		r.Post(path, a.ok(func(r *http.Request) (any, error) {
			sid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return one(a.app.AI.DecideSuggestion(r.Context(), sid, accept))
		}))
	}
}
