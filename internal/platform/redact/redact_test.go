package redact

import (
	"strings"
	"testing"
)

func TestStringMasksKnownSecrets(t *testing.T) {
	cases := []struct {
		name, in, mustNotContain string
	}{
		{"anthropic", "key=sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnop"},
		{"telegram", "bot 1234567890:AAFakeTokenForRedactionTest01234567 here", "AAFakeTokenFor"},
		{"github", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", "ghp_abcdefghij"},
		{"github_pat", "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyzABCDEFGHIJ", "github_pat_11ABCDEFG"},
		{"url creds", "postgres://pam:supersecret@db:5432/pam", "supersecret"},
		{"kv password", `password="hunter2hunter2"`, "hunter2"},
		{"bearer", "Authorization: Bearer abcdefghijklmnopqrstuvwxyz123", "abcdefghijklmnopqrstu"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "dozjgNryP4"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----", "MIIabc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, kinds := String(c.in)
			if strings.Contains(out, c.mustNotContain) {
				t.Fatalf("secret leaked: %q", out)
			}
			if len(kinds) == 0 {
				t.Fatalf("no kinds reported for %q", c.in)
			}
		})
	}
}

func TestStringKeepsPlainText(t *testing.T) {
	in := "Задача ATT-42: экспорт посещаемости в Excel, request_id=abc-123"
	if out := Text(in); out != in {
		t.Fatalf("plain text changed: %q", out)
	}
}

func TestValueMasksSensitiveKeys(t *testing.T) {
	v := map[string]any{
		"name":          "lead",
		"access_token":  "abc",
		"nested":        map[string]any{"client_secret": "zzz", "note": "Bearer abcdefghijklmnopqrstuvwxyz"},
		"list":          []any{"ok", map[string]any{"password": "p"}},
		"Authorization": "Basic xyz",
	}
	out, _ := Value(v)
	m := out.(map[string]any)
	if m["access_token"] != "[REDACTED]" || m["Authorization"] != "[REDACTED]" {
		t.Fatalf("top-level keys not masked: %v", m)
	}
	n := m["nested"].(map[string]any)
	if n["client_secret"] != "[REDACTED]" || strings.Contains(n["note"].(string), "abcdefghijkl") {
		t.Fatalf("nested not masked: %v", n)
	}
	l := m["list"].([]any)[1].(map[string]any)
	if l["password"] != "[REDACTED]" {
		t.Fatalf("list item not masked: %v", l)
	}
	if m["name"] != "lead" {
		t.Fatalf("plain value changed")
	}
}

func TestIsDeniedFile(t *testing.T) {
	denied := []string{".env", "config/.env.production", "certs/server.pem", "id_rsa", "deploy/id_ed25519.pub",
		"gcp/credentials.json", "secrets.yaml", "infra/terraform.tfstate", ".npmrc", "home/.docker/config.json"}
	allowed := []string{".env.example", "main.go", "README.md", "config/app.yaml", "src/keyboard.ts"}
	for _, p := range denied {
		if !IsDeniedFile(p) {
			t.Errorf("expected denied: %s", p)
		}
	}
	for _, p := range allowed {
		if IsDeniedFile(p) {
			t.Errorf("expected allowed: %s", p)
		}
	}
}
