package app

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

func TestOwnerChangesUnusedInvitation(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	a, b, c := e.project("AAA"), e.project("BBB"), e.project("CCC")
	inv, token, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: "SALES", DisplayName: "Person",
		ProjectGrants: []users.ProjectGrant{{ProjectID: a.ID, ProjectRole: "SALES"}}})
	check(t, err)
	set := func(role string, ids ...uuid.UUID) error {
		return e.app.Users.UpdateInvitation(ctx, inv.ID, users.InvitationUpdate{Role: role, ProjectIDs: &ids})
	}
	check(t, set("SALES", a.ID, b.ID, b.ID))
	check(t, set("DEVELOPER", b.ID, c.ID))
	if set("OWNER", b.ID) == nil || set("DEVELOPER", uuid.New()) == nil {
		t.Error("a wrong role or project was accepted")
	}
	if e.app.Users.UpdateInvitation(ctx, inv.ID, users.InvitationUpdate{Role: "DEVELOPER"}) == nil {
		t.Error("a missing project list was accepted")
	}
	admin := e.as(e.invite("ADMIN", 93002, "Admin", nil))
	if e.app.Users.UpdateInvitation(admin, inv.ID, users.InvitationUpdate{Role: "ADMIN", ProjectIDs: &[]uuid.UUID{}}) == nil {
		t.Error("not only OWNER changes invitations")
	}

	u, err := e.app.Users.Redeem(e.bg, token, 93001, "", "") // the link sent before the change
	check(t, err)
	want, err := e.app.Perms.RoleTemplate(ctx, "DEVELOPER")
	check(t, err)
	g, p, err := e.app.Perms.Effective(ctx, u.ID)
	check(t, err)
	if u.Role != "DEVELOPER" || !slices.Equal(g, want) || len(p) != 2 || !slices.Equal(p[b.ID.String()], want) || !slices.Equal(p[c.ID.String()], want) {
		t.Fatalf("joined with %s %v %v", u.Role, g, p)
	}
	if set("SALES", a.ID) == nil {
		t.Error("a used invitation was changed")
	}
}
