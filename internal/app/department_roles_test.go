package app

import (
	"testing"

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
	}
}
