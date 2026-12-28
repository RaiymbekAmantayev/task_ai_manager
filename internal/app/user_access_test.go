package app

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
)

func TestOwnerChangesRoleAndProjects(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	a, b, c := e.project("AAA"), e.project("BBB"), e.project("CCC")
	u := e.invite("REPORTER", 92001, "Person", &a.ID)
	set := func(role string, ids ...uuid.UUID) error {
		if ids == nil {
			ids = []uuid.UUID{}
		}
		return e.app.Projects.SetUserAccess(ctx, u.ID, projects.AccessInput{Role: role, ProjectIDs: &ids})
	}
	rights := func() ([]string, map[string][]string) {
		g, p, err := e.app.Perms.Effective(ctx, u.ID)
		check(t, err)
		return g, p
	}
	template := func(role string) []string {
		r, err := e.app.Perms.RoleTemplate(ctx, role)
		check(t, err)
		return r
	}

	// Same role: projects change, rights set by hand stay.
	custom := []string{permissions.ViewProject}
	check(t, e.app.Projects.SetMemberPermissions(ctx, a.ID, u.ID, custom))
	check(t, set("REPORTER", a.ID, b.ID, b.ID))
	if _, p := rights(); len(p) != 2 || !slices.Equal(p[a.ID.String()], custom) || !slices.Equal(p[b.ID.String()], template("REPORTER")) {
		t.Fatalf("after adding a project: %v", p)
	}

	// New role: every right follows it, the dropped project is closed, archived membership survives.
	archived := e.project("OLD")
	check(t, set("REPORTER", a.ID, b.ID, archived.ID))
	_, err := e.app.DB.Pool.Exec(ctx, `UPDATE projects SET status='ARCHIVED' WHERE id=$1`, archived.ID)
	check(t, err)
	check(t, set("DEVELOPER", b.ID, c.ID))
	g, p := rights()
	want := template("DEVELOPER")
	if len(p) != 3 || !slices.Equal(g, want) || !slices.Equal(p[b.ID.String()], want) || !slices.Equal(p[c.ID.String()], want) || !slices.Equal(p[archived.ID.String()], want) {
		t.Fatalf("after changing the role: %v %v", g, p)
	}
	if got, err := e.app.Users.ByID(ctx, u.ID); err != nil || got.Role != "DEVELOPER" {
		t.Fatalf("role: %+v %v", got, err)
	}
	if ok, _ := e.app.Projects.IsMember(ctx, a.ID, u.ID); ok {
		t.Error("still a member of the removed project")
	}
	if m, err := e.app.Projects.Memberships(ctx); err != nil || len(m) != 2 {
		t.Errorf("memberships: %v %v", m, err)
	}

	// Refusals leave everything as it was.
	if set("OWNER", b.ID) == nil || set("NOPE", b.ID) == nil || set("VIEWER", uuid.New()) == nil {
		t.Error("a wrong role or project was accepted")
	}
	if e.app.Projects.SetUserAccess(ctx, u.ID, projects.AccessInput{Role: "VIEWER"}) == nil {
		t.Error("a missing project list was accepted")
	}
	if _, p2 := rights(); len(p2) != 3 {
		t.Errorf("a refused change was partly saved: %v", p2)
	}
	admin := e.as(e.invite("ADMIN", 92002, "Admin", &b.ID))
	ids := []uuid.UUID{b.ID}
	if e.app.Projects.SetUserAccess(admin, u.ID, projects.AccessInput{Role: "ADMIN", ProjectIDs: &ids}) == nil {
		t.Error("not only OWNER changes access")
	}

	check(t, set("DEVELOPER"))
	if ok, _ := e.app.Projects.IsMember(ctx, b.ID, u.ID); ok {
		t.Error("an empty list must close every active project")
	}
}
