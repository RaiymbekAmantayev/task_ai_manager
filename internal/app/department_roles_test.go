package app

import (
	"os"
	"testing"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

func TestDepartmentRoleWorksAsReporter(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("CRM")
	for i, role := range []string{actor.RoleSales, actor.RoleMentorLead, actor.RoleAcademic, actor.RoleMarketer} {
		// No Telegram ID in the invitation: whoever opens the link joins.
		_, token, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: role, DisplayName: role,
			ProjectGrants: []users.ProjectGrant{{ProjectID: p.ID, ProjectRole: role}}})
		check(t, err)
		u := must[*users.User](t)(e.app.Users.Redeem(actor.System(ctx), token, int64(7000+i), "", role))
		uctx := actor.With(ctx, &actor.Actor{Kind: actor.KindUser, UserID: u.ID, Role: u.Role, Channel: actor.ChannelTelegram})
		if _, _, err := e.app.Tasks.Create(uctx, tasks.CreateInput{ProjectID: p.ID, Title: "Не работает отчёт " + role, Type: "BUG", Priority: "P3"}); err != nil {
			t.Fatalf("%s must be able to file a task: %v", role, err)
		}
		list, err := e.app.Tasks.List(uctx, tasks.ListFilter{})
		check(t, err)
		if len(list) != 1 {
			t.Fatalf("%s must see only the own task, got %d", role, len(list))
		}
		if _, _, err := e.app.Tasks.Create(uctx, tasks.CreateInput{ProjectID: p.ID, Title: "Разобрать", Type: "INVESTIGATION", Priority: "P3"}); err == nil {
			t.Fatalf("%s must not create investigation tasks", role)
		}
		if ok, err := e.app.Perms.Has(uctx, permissions.CreateInvestigation, &p.ID); err != nil || !ok {
			t.Fatalf("%s must be able to look up a case: %v", role, err)
		}
		if ok, _ := e.app.Perms.Has(uctx, permissions.AssignTasks, &p.ID); ok {
			t.Fatalf("%s got more rights than asked", role)
		}
	}
}

// People and unused links created before the rights were widened get them too; other roles do not.
func TestDepartmentRightsReachExistingPeople(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("CRM")
	u := e.invite(actor.RoleAcademic, 7100, "Academic", &p.ID)
	viewer := e.invite(actor.RoleViewer, 7101, "Viewer", &p.ID)
	inv, _, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: actor.RoleSales, DisplayName: "Later"})
	check(t, err)
	for _, q := range []string{`DELETE FROM user_permissions WHERE permission_code='can_create_investigation'`,
		`DELETE FROM project_permissions WHERE permission_code='can_create_investigation'`,
		`UPDATE user_invitations SET global_permissions='{can_view_tasks}'`} {
		_, err := e.app.DB.Pool.Exec(ctx, q)
		check(t, err)
	}
	sql, err := os.ReadFile("../../migrations/0026_department_role_rights.sql")
	check(t, err)
	_, err = e.app.DB.Pool.Exec(ctx, string(sql))
	check(t, err)
	var person, project, link int
	check(t, e.app.DB.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM user_permissions WHERE user_id=$1),
		(SELECT count(*) FROM project_permissions WHERE user_id=$1), (SELECT cardinality(global_permissions) FROM user_invitations WHERE id=$2)`, u.ID, inv.ID).Scan(&person, &project, &link))
	if person != 12 || project != 12 || link != 12 {
		t.Fatalf("rights: person %d, project %d, link %d", person, project, link)
	}
	if ok, _ := e.app.Perms.Has(e.as(viewer), permissions.CreateInvestigation, &p.ID); ok {
		t.Fatal("a viewer got the rights")
	}
}
