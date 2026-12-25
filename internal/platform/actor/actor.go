// Package actor carries the authenticated principal through context.
package actor

import (
	"context"

	"github.com/google/uuid"
)

const (
	RoleOwner     = "OWNER"
	RoleAdmin     = "ADMIN"
	RoleDeveloper = "DEVELOPER"
	RoleReporter  = "REPORTER"
	RoleViewer    = "VIEWER"

	ChannelWeb          = "WEB"
	ChannelTelegram     = "TELEGRAM"
	ChannelCustomerLink = "CUSTOMER_LINK"
	ChannelSystem       = "SYSTEM"
	ChannelCLI          = "CLI"

	KindUser    = "USER"
	KindSystem  = "SYSTEM"
	KindContact = "CONTACT"
)

type Actor struct {
	Kind       string
	UserID     uuid.UUID
	Role       string
	Name       string
	TelegramID int64
	Channel    string
	SessionID  *uuid.UUID
	RequestID  string
	IP         string
	UserAgent  string
}

func (a *Actor) IsOwner() bool { return a != nil && a.Kind == KindUser && a.Role == RoleOwner }

type key struct{}

func With(ctx context.Context, a *Actor) context.Context { return context.WithValue(ctx, key{}, a) }

func From(ctx context.Context) *Actor {
	a, _ := ctx.Value(key{}).(*Actor)
	return a
}

// System returns a context acting as the internal system (background workers).
func System(ctx context.Context) context.Context {
	return With(ctx, &Actor{Kind: KindSystem, Role: "SYSTEM", Channel: ChannelSystem})
}

// UserIDPtr returns a pointer to the actor's user id or nil for non-user actors.
func UserIDPtr(ctx context.Context) *uuid.UUID {
	a := From(ctx)
	if a == nil || a.Kind != KindUser {
		return nil
	}
	id := a.UserID
	return &id
}
