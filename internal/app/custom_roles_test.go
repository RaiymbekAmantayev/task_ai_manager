package app

import (
	"testing"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

func TestOwnerAddsRole(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("CRM")
	_, _, err := e.app.Tasks.Create(ctx, tasks.CreateInput{ProjectID: p.ID, Title: "Чужая задача", Type: "BUG", Priority: "P3"})
	check(t, err)

	role, err := e.app.Perms.CreateRole(ctx, permissions.RoleInput{Name: " Бухгалтер ", Base: "REPORTER"})
	check(t, err)
	if role.Name != "Бухгалтер" || role.Builtin || len(role.Permissions) != 3 {
		t.Fatalf("role: %+v", role)
	}
	u := e.invite(role.Code, 91001, "Accountant", &p.ID)
	uctx := e.as(u)
	if _, _, err := e.app.Tasks.Create(uctx, tasks.CreateInput{ProjectID: p.ID, Title: "Не сходится отчёт", Type: "BUG", Priority: "P3"}); err != nil {
		t.Fatal(err)
	}
	if list, err := e.app.Tasks.List(uctx, tasks.ListFilter{}); err != nil || len(list) != 1 {
		t.Fatalf("must see only the own task: %d, %v", len(list), err)
	}

	for name, in := range map[string]permissions.RoleInput{
		"duplicate name":  {Name: "бухгалтер", Base: "REPORTER"},
		"built-in name":   {Name: "учебка", Base: "REPORTER"},
		"empty name":      {Name: "  ", Base: "REPORTER"},
		"admin base":      {Name: "Супер", Base: "ADMIN"},
		"owner base":      {Name: "Супер", Base: "OWNER"},
		"dangerous right": {Name: "Супер", Base: "DEVELOPER", Permissions: []string{permissions.ManageUsers}},
	} {
		if _, err := e.app.Perms.CreateRole(ctx, in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	admin := e.as(e.invite("ADMIN", 91002, "Admin", nil))
	if _, err := e.app.Perms.CreateRole(admin, permissions.RoleInput{Name: "Другая", Base: "REPORTER"}); err == nil {
		t.Error("not only OWNER adds roles")
	}
	if _, err := e.app.Perms.UpdateRole(ctx, "ADMIN", permissions.RoleUpdate{Permissions: []string{}}); err == nil {
		t.Error("a built-in role was changed")
	}

	yes, no, name := true, false, "Финансы"
	_, err = e.app.Perms.UpdateRole(ctx, role.Code, permissions.RoleUpdate{Name: &name, Archived: &yes})
	check(t, err)
	if _, _, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: role.Code, DisplayName: "X"}); err == nil {
		t.Error("a removed role was given to a new person")
	}
	newName := "Accountant 2" // the edit form sends the current role together with the name
	if _, err := e.app.Users.Update(ctx, u.ID, users.UpdateInput{DisplayName: &newName, Role: &role.Code}); err != nil {
		t.Errorf("a person with a removed role cannot be edited: %v", err)
	}
	_, err = e.app.Perms.UpdateRole(ctx, role.Code, permissions.RoleUpdate{Archived: &no})
	check(t, err)
	if _, _, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: role.Code, DisplayName: "X"}); err != nil {
		t.Error(err)
	}
}
