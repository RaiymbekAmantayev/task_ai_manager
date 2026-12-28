package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/auth"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/knowledge"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/httpx"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

// ---------- auth (public part) ----------

func (a *API) loginRequestCode(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct {
		Telegram string `json:"telegram"`
	}](r)
	if err == nil {
		err = a.app.Auth.RequestCode(r.Context(), in.Telegram, httpx.ClientIP(r))
	}
	if err != nil {
		httpx.Error(w, r, a.log, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"status": "sent_if_exists"})
}

func (a *API) loginVerify(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct {
		Telegram string `json:"telegram"`
		Code     string `json:"code"`
	}](r)
	if err != nil {
		httpx.Error(w, r, a.log, err)
		return
	}
	sess, token, u, err := a.app.Auth.VerifyCode(r.Context(), in.Telegram, in.Code, httpx.ClientIP(r), r.UserAgent())
	if err != nil {
		httpx.Error(w, r, a.log, err)
		return
	}
	a.app.Auth.SetCookie(w, token, sess.ExpiresAt)
	httpx.JSON(w, 200, map[string]any{"user": u, "csrf_token": sess.CSRFToken})
}

func (a *API) loginLink(w http.ResponseWriter, r *http.Request) {
	sess, token, err := a.app.Auth.ConsumeLoginLink(r.Context(), r.URL.Query().Get("token"), httpx.ClientIP(r), r.UserAgent())
	if err != nil {
		http.Redirect(w, r, "/login?error=link_expired", http.StatusFound)
		return
	}
	a.app.Auth.SetCookie(w, token, sess.ExpiresAt)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (a *API) coreRoutes(r chi.Router) {
	// ---- auth ----
	r.Post("/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if act := actor.From(r.Context()); act != nil && act.SessionID != nil {
			if err := a.app.Auth.Logout(r.Context(), *act.SessionID); err != nil {
				httpx.Error(w, r, a.log, err)
				return
			}
		}
		a.app.Auth.ClearCookie(w)
		w.WriteHeader(http.StatusNoContent)
	})
	r.Get("/auth/me", a.ok(func(r *http.Request) (any, error) {
		act := actor.From(r.Context())
		u, err := a.app.Users.ByID(r.Context(), act.UserID)
		if err != nil {
			return nil, err
		}
		global, perProject, err := a.app.Perms.Effective(r.Context(), act.UserID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"user": u, "csrf_token": auth.CSRF(r.Context()), "global_permissions": global,
			"project_permissions": perProject, "is_owner": act.IsOwner()}, nil
	}))
	r.Get("/auth/sessions", a.ok(func(r *http.Request) (any, error) { return list(a.app.Auth.ListSessions(r.Context())) }))
	r.Delete("/auth/sessions/{id}", a.none(func(r *http.Request) error {
		sid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Auth.RevokeOwnSession(r.Context(), sid)
	}))

	// ---- users & invitations ----
	r.Get("/users", a.ok(func(r *http.Request) (any, error) {
		return list(a.app.Users.List(r.Context(), qs(r, "role"), qs(r, "status")))
	}))
	r.Get("/users/directory", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Users.Directory(r.Context(), pid))
	}))
	r.Get("/users/memberships", a.ok(func(r *http.Request) (any, error) { return list(a.app.Projects.Memberships(r.Context())) }))
	r.Put("/users/{id}/access", a.none(func(r *http.Request) error {
		uid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[projects.AccessInput](r)
		if err != nil {
			return err
		}
		return a.app.Projects.SetUserAccess(r.Context(), uid, in)
	}))
	r.Get("/users/{id}", a.ok(func(r *http.Request) (any, error) {
		uid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Users.Get(r.Context(), uid))
	}))
	r.Patch("/users/{id}", a.ok(func(r *http.Request) (any, error) {
		uid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[users.UpdateInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Users.Update(r.Context(), uid, in))
	}))
	r.Post("/users/{id}/deactivate", a.none(func(r *http.Request) error {
		uid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Users.Deactivate(r.Context(), uid)
	}))
	r.Post("/users/{id}/reactivate", a.none(func(r *http.Request) error {
		uid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Users.Reactivate(r.Context(), uid)
	}))
	r.Get("/users/{id}/permissions", a.ok(func(r *http.Request) (any, error) {
		uid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		if act := actor.From(r.Context()); act.UserID != uid {
			if err := a.app.Perms.Require(r.Context(), "can_manage_users", nil); err != nil {
				return nil, err
			}
		}
		g, p, err := a.app.Perms.Effective(r.Context(), uid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"global": g, "projects": p}, nil
	}))
	r.Put("/users/{id}/permissions", a.none(func(r *http.Request) error {
		uid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Permissions []string `json:"permissions"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.Users.SetGlobalPermissions(r.Context(), uid, in.Permissions)
	}))
	r.Get("/permissions", a.ok(func(r *http.Request) (any, error) {
		cat, tpl, err := a.app.Perms.Catalog(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"permissions": cat, "role_templates": tpl}, nil
	}))
	r.Get("/roles", a.ok(func(r *http.Request) (any, error) { return list(a.app.Perms.Roles(r.Context())) }))
	r.Post("/roles", a.made(func(r *http.Request) (any, error) {
		in, err := decode[permissions.RoleInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Perms.CreateRole(r.Context(), in))
	}))
	r.Patch("/roles/{code}", a.ok(func(r *http.Request) (any, error) {
		in, err := decode[permissions.RoleUpdate](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Perms.UpdateRole(r.Context(), chi.URLParam(r, "code"), in))
	}))
	r.Post("/invitations", a.made(func(r *http.Request) (any, error) {
		in, err := decode[users.InvitationInput](r)
		if err != nil {
			return nil, err
		}
		inv, token, err := a.app.Users.CreateInvitation(r.Context(), in)
		if err != nil {
			return nil, err
		}
		link := ""
		if a.bot != nil {
			link = a.bot.InviteLink(token)
		}
		return map[string]any{"invitation": inv, "invite_link": link, "start_command": "/start inv_" + token,
			"note": "Ссылка показывается один раз. Передайте её приглашённому лично."}, nil
	}))
	r.Get("/invitations", a.ok(func(r *http.Request) (any, error) { return list(a.app.Users.ListInvitations(r.Context())) }))
	r.Patch("/invitations/{id}", a.none(func(r *http.Request) error {
		iid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[users.InvitationUpdate](r)
		if err != nil {
			return err
		}
		return a.app.Users.UpdateInvitation(r.Context(), iid, in)
	}))
	r.Post("/invitations/{id}/revoke", a.none(func(r *http.Request) error {
		iid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Users.RevokeInvitation(r.Context(), iid)
	}))

	// ---- projects ----
	r.Get("/projects", a.ok(func(r *http.Request) (any, error) { return list(a.app.Projects.List(r.Context(), qs(r, "status"))) }))
	r.Post("/projects", a.made(func(r *http.Request) (any, error) {
		in, err := decode[projects.CreateInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Projects.Create(r.Context(), in))
	}))
	r.Route("/projects/{id}", func(r chi.Router) {
		r.Get("/", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return one(a.app.Projects.Get(r.Context(), pid))
		}))
		r.Patch("/", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[projects.UpdateInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Projects.Update(r.Context(), pid, in))
		}))
		for path, archived := range map[string]bool{"/archive": true, "/unarchive": false} {
			r.Post(path, a.none(func(r *http.Request) error {
				pid, err := id(r, "id")
				if err != nil {
					return err
				}
				return a.app.Projects.SetArchived(r.Context(), pid, archived)
			}))
		}
		r.Get("/settings", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return one(a.app.Projects.GetSettings(r.Context(), pid))
		}))
		r.Put("/settings", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			in, err := decode[projects.SettingsInput](r)
			if err != nil {
				return nil, err
			}
			return one(a.app.Projects.UpdateSettings(r.Context(), pid, in))
		}))
		r.Get("/execution-policies", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			def, pols, err := a.app.Projects.Policies(r.Context(), pid)
			if err != nil {
				return nil, err
			}
			return map[string]any{"default": def, "items": pols}, nil
		}))
		r.Put("/execution-policies/{action}", a.none(func(r *http.Request) error {
			pid, err := id(r, "id")
			if err != nil {
				return err
			}
			in, err := decode[struct {
				Policy string `json:"policy"`
			}](r)
			if err != nil {
				return err
			}
			return a.app.Projects.SetPolicy(r.Context(), pid, chi.URLParam(r, "action"), in.Policy)
		}))
		r.Get("/members", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return list(a.app.Projects.Members(r.Context(), pid))
		}))
		r.Post("/members", a.none(func(r *http.Request) error {
			pid, err := id(r, "id")
			if err != nil {
				return err
			}
			in, err := decode[projects.MemberInput](r)
			if err != nil {
				return err
			}
			return a.app.Projects.AddMember(r.Context(), pid, in)
		}))
		r.Put("/members/{user_id}/permissions", a.none(func(r *http.Request) error {
			pid, err := id(r, "id")
			if err != nil {
				return err
			}
			uid, err := id(r, "user_id")
			if err != nil {
				return err
			}
			in, err := decode[struct {
				Permissions []string `json:"permissions"`
			}](r)
			if err != nil {
				return err
			}
			return a.app.Projects.SetMemberPermissions(r.Context(), pid, uid, in.Permissions)
		}))
		r.Delete("/members/{user_id}", a.none(func(r *http.Request) error {
			pid, err := id(r, "id")
			if err != nil {
				return err
			}
			uid, err := id(r, "user_id")
			if err != nil {
				return err
			}
			return a.app.Projects.RemoveMember(r.Context(), pid, uid)
		}))
		r.Get("/kanban", a.ok(func(r *http.Request) (any, error) {
			pid, err := id(r, "id")
			if err != nil {
				return nil, err
			}
			return one(a.app.Tasks.Kanban(r.Context(), pid))
		}))
	})

	// ---- repositories & code intelligence ----
	r.Get("/repositories", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		if pid == nil {
			return nil, apperr.Validation("project_id is required")
		}
		return list(a.app.Projects.Repositories(r.Context(), *pid))
	}))
	r.Post("/repositories", a.made(func(r *http.Request) (any, error) {
		in, err := decode[projects.RepositoryInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Projects.AddRepository(r.Context(), in))
	}))
	r.Get("/repositories/token-sources", a.ok(func(r *http.Request) (any, error) { return list(a.app.Projects.TokenSources(r.Context())) }))
	r.Get("/repositories/{id}", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Projects.Repository(r.Context(), rid, "can_view_repository"))
	}))
	r.Patch("/repositories/{id}", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[projects.RepositoryUpdate](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Projects.UpdateRepository(r.Context(), rid, in))
	}))
	r.Delete("/repositories/{id}", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		if err := a.app.Projects.DeleteRepository(r.Context(), rid); err != nil {
			return nil, err
		}
		a.app.Intelligence.RemoveClone(rid)
		return map[string]bool{"deleted": true}, nil
	}))
	r.Post("/repositories/{id}/scans", a.made(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[struct {
			Full bool `json:"full"`
		}](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Intelligence.RequestScan(r.Context(), rid, in.Full))
	}))
	r.Get("/repositories/{id}/scans", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Intelligence.Scans(r.Context(), rid))
	}))
	r.Get("/repositories/{id}/files", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Intelligence.Files(r.Context(), rid, qs(r, "category"), qs(r, "path"), l, o))
	}))
	r.Get("/repositories/{id}/symbols", a.ok(func(r *http.Request) (any, error) {
		rid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		l, o := httpx.Page(r)
		return list(a.app.Intelligence.Symbols(r.Context(), rid, qs(r, "kind"), qs(r, "q"), l, o))
	}))

	// ---- knowledge ----
	r.Get("/knowledge", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		if pid == nil {
			return nil, apperr.Validation("project_id is required")
		}
		l, o := httpx.Page(r)
		return list(a.app.Knowledge.List(r.Context(), knowledge.ListFilter{ProjectID: *pid, Type: qs(r, "type"), Query: qs(r, "q"), Limit: l, Offset: o}))
	}))
	r.Post("/knowledge", a.made(func(r *http.Request) (any, error) {
		in, err := decode[knowledge.Input](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Knowledge.Create(r.Context(), in))
	}))
	r.Get("/knowledge/{id}", a.ok(func(r *http.Request) (any, error) {
		kid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return one(a.app.Knowledge.Get(r.Context(), kid))
	}))
	r.Patch("/knowledge/{id}", a.ok(func(r *http.Request) (any, error) {
		kid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[knowledge.Input](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Knowledge.Update(r.Context(), kid, in))
	}))
	r.Delete("/knowledge/{id}", a.none(func(r *http.Request) error {
		kid, err := id(r, "id")
		if err != nil {
			return err
		}
		return a.app.Knowledge.Delete(r.Context(), kid)
	}))

	// ---- customers ----
	r.Get("/customers", a.ok(func(r *http.Request) (any, error) {
		pid, err := httpx.QueryUUID(r, "project_id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Customers.List(r.Context(), pid))
	}))
	r.Post("/customers", a.made(func(r *http.Request) (any, error) {
		in, err := decode[customers.Input](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Customers.Create(r.Context(), in))
	}))
	r.Get("/customers/{id}", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		c, err := a.app.Customers.Get(r.Context(), cid)
		if err != nil {
			return nil, err
		}
		contacts, err := a.app.Customers.Contacts(r.Context(), cid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"customer": c, "contacts": contacts}, nil
	}))
	r.Patch("/customers/{id}", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[customers.Input](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Customers.Update(r.Context(), cid, in))
	}))
	r.Post("/customers/{id}/projects", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			ProjectID uuid.UUID `json:"project_id"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.Customers.LinkProject(r.Context(), cid, in.ProjectID)
	}))
	r.Get("/customers/{id}/contacts", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Customers.Contacts(r.Context(), cid))
	}))
	r.Post("/customers/{id}/contacts", a.made(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := decode[customers.ContactInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Customers.AddContact(r.Context(), cid, in))
	}))
	r.Patch("/customers/{id}/contacts/{contact_id}", a.ok(func(r *http.Request) (any, error) {
		cid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		ctid, err := id(r, "contact_id")
		if err != nil {
			return nil, err
		}
		in, err := decode[customers.ContactInput](r)
		if err != nil {
			return nil, err
		}
		return one(a.app.Customers.UpdateContact(r.Context(), cid, ctid, in))
	}))
	r.Put("/customers/{id}/contacts/{contact_id}/approval-rights/{project_id}", a.none(func(r *http.Request) error {
		cid, err := id(r, "id")
		if err != nil {
			return err
		}
		ctid, err := id(r, "contact_id")
		if err != nil {
			return err
		}
		pid, err := id(r, "project_id")
		if err != nil {
			return err
		}
		in, err := decode[struct {
			Grant bool `json:"grant"`
		}](r)
		if err != nil {
			return err
		}
		return a.app.Customers.SetApprovalRight(r.Context(), cid, ctid, pid, in.Grant)
	}))
	r.Get("/projects/{id}/approvers", a.ok(func(r *http.Request) (any, error) {
		pid, err := id(r, "id")
		if err != nil {
			return nil, err
		}
		return list(a.app.Customers.Approvers(r.Context(), pid))
	}))
	_ = time.Second
}
