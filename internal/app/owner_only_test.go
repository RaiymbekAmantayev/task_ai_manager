package app

import (
	"testing"
	"time"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

func TestOwnerOnlyDashboard(t *testing.T) {
	e := newEnv(t)
	e.app.Auth.OwnerOnly = true
	ctx := e.ownerCtx()
	owner := actor.From(ctx).UserID

	signIn := func(link string, err error) error {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		_, _, cerr := e.app.Auth.ConsumeLoginLink(ctx, link[len(link)-32:], "127.0.0.1", "test")
		return cerr
	}
	if err := signIn(e.app.Auth.CreateLoginLink(ctx, owner, time.Minute)); err != nil {
		t.Fatalf("the owner must get in: %v", err)
	}
	_, invToken, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: "ADMIN", DisplayName: "Colleague"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.app.Users.Redeem(actor.System(ctx), invToken, 4242, "colleague", "Colleague")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Auth.CreateLoginLink(ctx, other.ID, time.Minute); err == nil {
		t.Fatal("a colleague, even an administrator, must not get a login link")
	}
}
