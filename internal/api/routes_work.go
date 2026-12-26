package api

import (
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customerapproval"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/httpx"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/requirements"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

// reviewRoutes are the public customer review endpoints (token in the URL, rate-limited).
func (a *API) reviewRoutes(r chi.Router) {
	r.Get("/review/{token}", a.ok(func(r *http.Request) (any, error) {
		return one(a.app.CustomerApproval.Review(r.Context(), chi.URLParam(r, "token"), httpx.ClientIP(r), r.UserAgent()))
	}))
	r.Post("/review/{token}/request-code", a.none(func(r *http.Request) error {
		return a.app.CustomerApproval.RequestCode(r.Context(), chi.URLParam(r, "token"), httpx.ClientIP(r), r.UserAgent())
	}))
	r.Post("/review/{token}/verify", a.none(func(r *http.Request) error {
		in, err := decode[struct {
			Code string `json:"code"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.CustomerApproval.VerifyCode(r.Context(), chi.URLParam(r, "token"), in.Code, httpx.ClientIP(r), r.UserAgent())
	}))
	r.Post("/review/{token}/decision", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[customerapproval.DecisionInput](r)
		if err != nil {
			return nil, err
		}
		ap, err := a.app.CustomerApproval.DecideByToken(r.Context(), chi.URLParam(r, "token"), in, httpx.ClientIP(r), r.UserAgent())
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": ap.Status, "decided_at": ap.DecidedAt}, nil
	}))
}

func (a *API) workRoutes(r chi.Router) {
	// ---- requirements ----
	r.Get("/requirements/requests", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Requirements.List(r.Context(), requirements.ListFilter{ProjectID: pid, Status: qs(r, "status"), Type: qs(r, "type"), Query: qs(r, "q"), Limit: l, Offset: o}))
	}))
	r.Post("/requirements/requests", a.made(func(r *http.Request) (any, error) {
		in, err := decode[requirements.CreateInput](r)
		if err != nil {
			return nil, err
		}
		in.IdempotencyKey = r.Header.Get("Idempotency-Key")
		in.SourceChannel = "WEB"
		return one(a.app.Requirements.Create(r.Context(), in))
	}))
	r.Route("/requirements/requests/{id}", func(r chi.Router) {
		r.Get("/", a.ok(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			req, err := a.app.Requirements.Get(r.Context(), rid)
			if err != nil {
				return nil, err
			}
			reqs, err := a.app.Requirements.Requirements(r.Context(), rid)
			if err != nil {
				return nil, err
			}
			cl, err := a.app.Requirements.Clarifications(r.Context(), rid)
			if err != nil {
				return nil, err
			}
			return map[string]any{"request": req, "requirements": reqs, "clarifications": cl}, nil
		}))
		r.Post("/analyze", a.ok(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return one(a.app.Requirements.Analyze(r.Context(), rid))
		}))
		r.Post("/status", a.ok(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Status      string     `json:"status"`
				DuplicateOf *uuid.UUID `json:"duplicate_of"`
				Reason      string     `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Requirements.SetStatus(r.Context(), rid, in.Status, in.DuplicateOf, in.Reason))
		}))
		r.Post("/mark-duplicate", a.ok(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				DuplicateOf uuid.UUID `json:"duplicate_of"`
				Reason      string    `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Requirements.SetStatus(r.Context(), rid, "DUPLICATE", &in.DuplicateOf, in.Reason))
		}))
		r.Post("/requirements", a.made(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[requirements.RequirementInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Requirements.AddRequirement(r.Context(), rid, in))
		}))
		r.Post("/clarifications", a.made(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[requirements.AskInput](r)
			if err != nil {
				return nil, err
			}
			ids, err := a.app.Requirements.Ask(r.Context(), rid, in)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ids": ids}, nil
		}))
		r.Post("/convert", a.made(func(r *http.Request) (any, error) {
			rid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[requirements.ConvertInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Requirements.Convert(r.Context(), rid, in))
		}))
	})
	r.Patch("/requirements/{id}", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[requirements.RequirementInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Requirements.UpdateRequirement(r.Context(), rid, in))
	}))
	r.Get("/requirements/{id}/history", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Requirements.RequirementHistory(r.Context(), rid))
	}))
	r.Post("/requirements/clarifications/{id}/answers", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[requirements.AnswerInput](r)
		if err != nil {
			return err
		}
		return a.app.Requirements.Answer(r.Context(), cid, in)
	}))

	// ---- specifications ----
	r.Get("/specifications", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Specs.List(r.Context(), specifications.ListFilter{ProjectID: pid, Status: qs(r, "status"), Query: qs(r, "q"), Limit: l, Offset: o}))
	}))
	r.Post("/specifications", a.made(func(r *http.Request) (any, error) {
		in, err := decode[specifications.CreateInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Specs.Create(r.Context(), in))
	}))
	r.Route("/specifications/{id}", func(r chi.Router) {
		r.Get("/", a.ok(func(r *http.Request) (any, error) {
			sid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			sp, err := a.app.Specs.Get(r.Context(), sid)
			if err != nil {
				return nil, err
			}
			vs, err := a.app.Specs.Versions(r.Context(), sid)
			if err != nil {
				return nil, err
			}
			return map[string]any{"specification": sp, "versions": vs}, nil
		}))
		r.Patch("/", a.ok(func(r *http.Request) (any, error) {
			sid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Title string `json:"title"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Specs.UpdateTitle(r.Context(), sid, in.Title))
		}))
		r.Post("/versions", a.made(func(r *http.Request) (any, error) {
			sid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				ChangeSummary string `json:"change_summary"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Specs.NewVersion(r.Context(), sid, in.ChangeSummary))
		}))
		r.Get("/versions/{a}/diff/{b}", a.ok(func(r *http.Request) (any, error) {
			va, err := id(r, "a")
			if err != nil {
				return nil, err
			}
			vb, err := id(r, "b")
			if err != nil {
				return nil, err
			}
			return list(a.app.Specs.Diff(r.Context(), va, vb))
		}))
		r.Route("/versions/{version_id}", func(r chi.Router) {
			r.Get("/", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				v, err := a.app.Specs.Version(r.Context(), vid)
				if err != nil {
					return nil, err
				}
				var hashOK *bool
				if v.FrozenAt != nil {
					ok, err := a.app.Specs.VerifyHash(r.Context(), vid)
					if err == nil {
						hashOK = &ok
					}
				}
				return map[string]any{"version": v, "hash_verified": hashOK}, nil
			}))
			r.Put("/sections/{key}", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				in, err := decode[struct {
					Content    string `json:"content"`
					SourceRefs any    `json:"source_refs"`
				}](r)
				if err != nil {
					return nil, err
				}
				return one(a.app.Specs.UpdateSection(r.Context(), vid, chi.URLParam(r, "key"), in.Content, in.SourceRefs))
			}))
			r.Post("/transitions", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				in, err := decode[struct {
					To string `json:"to"`
				}](r)
				if err != nil {
					return nil, err
				}
				return one(a.app.Specs.Transition(r.Context(), vid, in.To))
			}))
			r.Post("/reviews", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				in, err := decode[struct {
					Decision string `json:"decision"`
					Comments string `json:"comments"`
				}](r)
				if err != nil {
					return nil, err
				}
				return one(a.app.Specs.Review(r.Context(), vid, in.Decision, in.Comments))
			}))
			r.Get("/pre-submit-check", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				if err := a.app.Specs.PreSubmitCheck(r.Context(), vid); err != nil {
					if e := apperr.As(err); e.Status < 500 {
						return map[string]any{"ready": false, "error": e}, nil
					}
					return nil, err
				}
				return map[string]any{"ready": true}, nil
			}))
			r.Get("/clarifications", a.ok(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				return list(a.app.Specs.Clarifications(r.Context(), vid))
			}))
			r.Post("/clarifications", a.made(func(r *http.Request) (any, error) {
				vid, err := id(r, "version_id")
				if err != nil {
					return nil, err
				}
				in, err := decode[struct {
					Question  string     `json:"question"`
					ContactID *uuid.UUID `json:"contact_id"`
				}](r)
				if err != nil {
					return nil, err
				}
				cid, err := a.app.Specs.AskClarification(r.Context(), vid, in.Question, in.ContactID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"id": cid}, nil
			}))
			r.Get("/export", func(w http.ResponseWriter, r *http.Request) {
				vid, err := id(r, "version_id")
				if err != nil {
					httpx.Error(w, r, a.log, err)
					return
				}
				md, err := a.app.Specs.Markdown(r.Context(), vid)
				if err != nil {
					httpx.Error(w, r, a.log, err)
					return
				}
				w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
				w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="spec-%s.md"`, vid))
				_, _ = w.Write([]byte(md))
			})
		})
	})
	r.Post("/specifications/clarifications/{id}/answer", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Answer    string     `json:"answer"`
			ContactID *uuid.UUID `json:"contact_id"`
			Channel   string     `json:"channel"`
		}](r)
		if err != nil {
			return err
		}
		ch := in.Channel
		if ch == "" {
			ch = "DASHBOARD"
		}
		return a.app.Specs.AnswerClarification(r.Context(), cid, in.Answer, in.ContactID, ch)
	}))
	r.Post("/specifications/clarifications/{id}/cancel", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Specs.CancelClarification(r.Context(), cid)
	}))

	// ---- customer approvals ----
	r.Post("/customer-approvals", a.made(func(r *http.Request) (any, error) {
		in, err := decode[customerapproval.SubmitInput](r)
		if err != nil {
			return nil, err
		}
		return list(a.app.CustomerApproval.Submit(r.Context(), in))
	}))
	r.Get("/customer-approvals", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		sid, err := httpx.QueryUUID(r, "spec_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.CustomerApproval.List(r.Context(), customerapproval.ListFilter{ProjectID: pid, SpecID: sid, Status: qs(r, "status"), Limit: l, Offset: o}))
	}))
	r.Get("/customer-approvals/settings", a.ok(func(r *http.Request) (any, error) {
		return map[string]any{"recorded_external_enabled": a.app.CustomerApproval.RecordedExternalEnabled(r.Context())}, nil
	}))
	r.Post("/customer-approvals/record-external", a.made(func(r *http.Request) (any, error) {
		in, err := decode[customerapproval.ExternalInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.CustomerApproval.RecordExternal(r.Context(), in))
	}))
	r.Get("/customer-approvals/{id}", a.ok(func(r *http.Request) (any, error) {
		aid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		ap, evs, err := a.app.CustomerApproval.Get(r.Context(), aid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"approval": ap, "events": evs}, nil
	}))
	r.Get("/customer-approvals/{id}/evidence", a.ok(func(r *http.Request) (any, error) {
		aid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.CustomerApproval.Evidence(r.Context(), aid))
	}))
	r.Post("/customer-approvals/{id}/cancel", a.none(func(r *http.Request) error {
		aid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Reason string `json:"reason"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.CustomerApproval.Cancel(r.Context(), aid, in.Reason)
	}))
	r.Post("/customer-approvals/{id}/decision", a.ok(func(r *http.Request) (any, error) {
		aid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[customerapproval.DecisionInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.CustomerApproval.DecideByUser(r.Context(), aid, in))
	}))

	// ---- tasks ----
	r.Get("/tasks", a.ok(func(r *http.Request) (any, error) {
		if key := qs(r, "key"); key != "" {
			t, err := a.app.Tasks.GetByKey(r.Context(), key)
			if err != nil {
				if isNotFound(err) {
					return map[string]any{"items": []any{}}, nil
				}
				return nil, err
			}
			return map[string]any{"items": []any{t}}, nil
		}
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		aid, err := httpx.QueryUUID(r, "assignee_id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Tasks.List(r.Context(), tasks.ListFilter{ProjectID: pid, Status: qs(r, "status"), Type: qs(r, "type"), AssigneeID: aid,
			Query: qs(r, "q"), Mine: qs(r, "mine") == "true", Limit: l, Offset: o}))
	}))
	r.Post("/tasks", a.made(func(r *http.Request) (any, error) {
		in, err := decode[tasks.CreateInput](r)
		if err != nil {
			return nil, err
		}
		in.IdempotencyKey = r.Header.Get("Idempotency-Key")
		in.SourceChannel = "WEB"
		t, dups, err := a.app.Tasks.Create(r.Context(), in)
		if err != nil {
			return nil, err
		}
		return map[string]any{"task": t, "possible_duplicates": dups}, nil
	}))
	r.Route("/tasks/{id}", func(r chi.Router) {
		taskID := func(r *http.Request) (uuid.UUID, error) { return id(r, "id") }
		r.Get("/", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			t, err := a.app.Tasks.Get(r.Context(), tid)
			if err != nil {
				return nil, err
			}
			checklist, _ := a.app.Tasks.Checklist(r.Context(), tid)
			deps, _ := a.app.Tasks.Dependencies(r.Context(), tid)
			return map[string]any{"task": t, "checklist": checklist, "dependencies": deps}, nil
		}))
		r.Get("/images", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			return one(a.app.TaskImages.List(r.Context(), tid))
		}))
		r.Get("/images/{image}", func(w http.ResponseWriter, r *http.Request) {
			tid, err := taskID(r)
			var img uuid.UUID
			if err == nil {
				img, err = id(r, "image")
			}
			var data []byte
			var mediaType string
			if err == nil {
				data, mediaType, err = a.app.TaskImages.Open(r.Context(), tid, img)
			}
			if err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
			w.Header().Set("Content-Type", mediaType)
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(data)
		})
		r.Patch("/", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[tasks.UpdateInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.Update(r.Context(), tid, in))
		}))
		r.Delete("/", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			res, err := a.app.Tasks.Delete(r.Context(), tid)
			if err != nil {
				return nil, err
			}
			return map[string]any{"result": res}, nil
		}))
		r.Post("/transitions", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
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
			return one(a.app.Tasks.Transition(r.Context(), tid, in.To, in.Reason))
		}))
		r.Post("/assign", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				AssigneeID *uuid.UUID `json:"assignee_id"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.Assign(r.Context(), tid, in.AssigneeID))
		}))
		r.Get("/events", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Tasks.Events(r.Context(), tid))
		}))
		r.Get("/comments", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Tasks.Comments(r.Context(), tid))
		}))
		r.Post("/comments", a.made(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Body string `json:"body"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.AddComment(r.Context(), tid, in.Body))
		}))
		r.Put("/checklist", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				Items []tasks.ChecklistItem `json:"items"`
			}](r)
			if err != nil {
				return nil, err
			}
			return list(a.app.Tasks.SetChecklist(r.Context(), tid, in.Items))
		}))
		r.Post("/dependencies", a.none(func(r *http.Request) error {
			tid, err := taskID(r)
			if err != nil {
				return err
			}
			in, err := decode[struct {
				DependsOn uuid.UUID `json:"depends_on"`
				Kind      string    `json:"kind"`
			}](r)
			if err != nil {
				return err
			}
			return a.app.Tasks.AddDependency(r.Context(), tid, in.DependsOn, in.Kind)
		}))
		r.Delete("/dependencies/{depends_on}", a.none(func(r *http.Request) error {
			tid, err := taskID(r)
			if err != nil {
				return err
			}
			dep, err := id(r, "depends_on")
			if err != nil {
				return err
			}
			return a.app.Tasks.RemoveDependency(r.Context(), tid, dep)
		}))
		r.Post("/link-specification", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[struct {
				SpecificationID uuid.UUID `json:"specification_id"`
			}](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.LinkSpecification(r.Context(), tid, in.SpecificationID))
		}))
		r.Post("/emergency-authorization", a.ok(func(r *http.Request) (any, error) {
			tid, err := taskID(r)
			if err != nil {
				return nil, err
			}
			in, err := decode[tasks.EmergencyInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.AuthorizeEmergency(r.Context(), tid, in))
		}))
	})
}
