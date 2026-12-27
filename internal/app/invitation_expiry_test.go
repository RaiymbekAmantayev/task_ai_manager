package app

import (
	"testing"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

func TestInvitationHasNoExpiryButStaysSingleUse(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	inv, token, err := e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: "REPORTER", DisplayName: "Colleague"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.ExpiresAt != nil {
		t.Fatalf("the invitation expires at %v", inv.ExpiresAt)
	}
	if list, err := e.app.Users.ListInvitations(ctx); err != nil || len(list) == 0 {
		t.Fatalf("list: %d, %v", len(list), err)
	}
	if _, err := e.app.Users.Redeem(ctx, token, 880001, "", "First"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Redeem(ctx, token, 880002, "", "Second"); err == nil {
		t.Fatal("the link worked twice")
	}

	inv, token, err = e.app.Users.CreateInvitation(ctx, users.InvitationInput{Role: "REPORTER", DisplayName: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.Users.RevokeInvitation(ctx, inv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Redeem(ctx, token, 880003, "", "Third"); err == nil {
		t.Fatal("a revoked link worked")
	}
}
