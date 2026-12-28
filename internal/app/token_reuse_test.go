package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
)

func TestStoredTokenIsReusedOnlyForTheSameHost(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	a, b := e.project("AMO"), e.project("HH")
	const token = "test-token-value"
	src, err := e.app.Projects.AddRepository(ctx, projects.RepositoryInput{ProjectID: a.ID, Provider: "GITHUB", URL: "https://github.com/o/one", Credential: token})
	check(t, err)

	got, err := e.app.Projects.AddRepository(ctx, projects.RepositoryInput{ProjectID: b.ID, Provider: "GITHUB", URL: "https://github.com/o/two", CredentialFrom: &src.ID})
	check(t, err)
	if v, err := e.app.Projects.RepositoryCredential(ctx, got.ID); err != nil || v != token {
		t.Fatalf("the token was not reused: %v", err)
	}
	for _, url := range []string{"https://evil.example/o/two", "https://github.com.evil.example/o/two", "https://github.com:444/o/two"} {
		if _, err := e.app.Projects.AddRepository(ctx, projects.RepositoryInput{ProjectID: b.ID, Provider: "GENERIC_GIT", URL: url, CredentialFrom: &src.ID}); err == nil {
			t.Fatalf("the token would be sent to %s", url)
		}
	}
	check(t, e.app.Projects.DeleteRepository(ctx, src.ID))
	if v, err := e.app.Projects.RepositoryCredential(ctx, got.ID); err != nil || v != token {
		t.Fatalf("the copy was lost: %v", err)
	}

	list, err := e.app.Projects.TokenSources(ctx)
	check(t, err)
	out, _ := json.Marshal(list)
	if len(list) != 1 || strings.Contains(string(out), token) {
		t.Fatalf("token sources: %d", len(list))
	}
	admin := e.invite("ADMIN", 77001, "Admin", nil)
	if _, err := e.app.Projects.TokenSources(e.as(admin)); err == nil {
		t.Fatal("not only OWNER sees token sources")
	}
	if _, err := e.app.Projects.AddRepository(e.as(e.invite("REPORTER", 77002, "Reporter", &b.ID)), projects.RepositoryInput{ProjectID: b.ID, Provider: "GITHUB",
		URL: "https://github.com/o/three", CredentialFrom: &got.ID}); err == nil {
		t.Fatal("a reporter reused a token")
	}
}
