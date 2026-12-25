package app

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/testutil"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

type env struct {
	t     *testing.T
	app   *App
	owner *users.User
	bg    context.Context
}

func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

func newEnvWith(t *testing.T, mod func(*Options)) *env {
	t.Helper()
	db := testutil.NewDB(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	o := Options{BaseURL: "http://test", EncryptionKey: make([]byte, 32), EncryptionKeyID: "k1", DataDir: t.TempDir()}
	if mod != nil {
		mod(&o)
	}
	a, err := New(db, log, o)
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	owner, _, err := a.Users.BootstrapOwner(actor.System(bg), 1000, "Owner")
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, app: a, owner: owner, bg: bg}
}

func (e *env) as(u *users.User) context.Context {
	var tg int64
	if u.TelegramID != nil {
		tg = *u.TelegramID
	}
	return actor.With(e.bg, &actor.Actor{Kind: actor.KindUser, UserID: u.ID, Role: u.Role, Name: u.DisplayName, TelegramID: tg, Channel: actor.ChannelWeb})
}

func (e *env) ownerCtx() context.Context { return e.as(e.owner) }

// invite creates a user with the given role, optionally a member of a project with the role template.
func (e *env) invite(role string, tg int64, name string, project *uuid.UUID) *users.User {
	e.t.Helper()
	in := users.InvitationInput{Role: role, DisplayName: name}
	if project != nil {
		in.ProjectGrants = []users.ProjectGrant{{ProjectID: *project, ProjectRole: role}}
	}
	_, token, err := e.app.Users.CreateInvitation(e.ownerCtx(), in)
	if err != nil {
		e.t.Fatalf("invite: %v", err)
	}
	u, err := e.app.Users.Redeem(actor.System(e.bg), token, tg, "", name)
	if err != nil {
		e.t.Fatalf("redeem: %v", err)
	}
	return u
}

func (e *env) project(key string) *projects.Project {
	e.t.Helper()
	p, err := e.app.Projects.Create(e.ownerCtx(), projects.CreateInput{Key: key, Name: "Project " + key})
	if err != nil {
		e.t.Fatalf("create project: %v", err)
	}
	return p
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
