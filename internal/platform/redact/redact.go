// Package redact masks secrets in free text and structured data. It is used for logs,
// stored evidence, scanner snippets, AI context and error messages (SECURITY_DESIGN §7).
package redact

import (
	"path"
	"regexp"
	"strings"
)

type pattern struct {
	kind string
	re   *regexp.Regexp
	// group to replace; 0 = whole match
	group int
}

var patterns = []pattern{
	{"private_key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), 0},
	{"anthropic_key", regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{10,}`), 0},
	{"api_key", regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`), 0},
	{"aws_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), 0},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`), 0},
	{"github_pat", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), 0},
	{"gitlab_token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}\b`), 0},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}\b`), 0},
	{"telegram_bot_token", regexp.MustCompile(`\b\d{8,10}:[A-Za-z0-9_\-]{35}\b`), 0},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\b`), 0},
	{"url_credentials", regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://[^/\s:@]+:)([^@\s/]+)(@)`), 2},
	{"bearer", regexp.MustCompile(`(?i)(bearer\s+)([A-Za-z0-9_\-.=+/]{16,})`), 2},
	{"kv_secret", regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret)\s*[=:]\s*["']?)([^"'\s&,;]{4,})`), 2},
}

// SensitiveKeys are JSON/form/header keys whose values are always masked.
var sensitiveKeys = []string{
	"password", "passwd", "secret", "token", "access_token", "refresh_token", "api_key", "apikey",
	"authorization", "cookie", "set-cookie", "private_key", "client_secret", "session", "csrf_token",
	"x-api-key", "code_hash", "token_hash",
}

// IsSensitiveKey reports whether a field name should have its value masked.
func IsSensitiveKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range sensitiveKeys {
		if k == s || strings.HasSuffix(k, "_"+s) || strings.HasSuffix(k, "-"+s) {
			return true
		}
	}
	return strings.Contains(k, "password") || strings.Contains(k, "secret")
}

// String masks every known secret pattern in s and returns the masked text and the kinds found.
func String(s string) (string, []string) {
	var kinds []string
	for _, p := range patterns {
		if !p.re.MatchString(s) {
			continue
		}
		kinds = append(kinds, p.kind)
		repl := "[REDACTED:" + p.kind + "]"
		if p.group == 0 {
			s = p.re.ReplaceAllString(s, repl)
			continue
		}
		s = p.re.ReplaceAllStringFunc(s, func(m string) string {
			sub := p.re.FindStringSubmatch(m)
			var b strings.Builder
			for i := 1; i < len(sub); i++ {
				if i == p.group {
					b.WriteString(repl)
				} else {
					b.WriteString(sub[i])
				}
			}
			return b.String()
		})
	}
	return s, kinds
}

// Text is String without the list of kinds.
func Text(s string) string {
	out, _ := String(s)
	return out
}

// Value recursively masks a decoded JSON value (maps, slices, strings).
func Value(v any) (any, []string) {
	var kinds []string
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, val := range t {
				if IsSensitiveKey(k) {
					if val != nil && val != "" {
						kinds = append(kinds, "key:"+strings.ToLower(k))
					}
					out[k] = "[REDACTED]"
					continue
				}
				out[k] = walk(val)
			}
			return out
		case []any:
			out := make([]any, len(t))
			for i, val := range t {
				out[i] = walk(val)
			}
			return out
		case string:
			s, k := String(t)
			kinds = append(kinds, k...)
			return s
		default:
			return x
		}
	}
	return walk(v), kinds
}

var deniedFileGlobs = []string{
	".env", ".env.*", "*.pem", "*.key", "*.p12", "*.pfx", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
	"*.kdbx", "credentials*.json", "service-account*.json", "secrets.*", "*.tfstate", "*.tfstate.*",
	".npmrc", ".pypirc", ".netrc", ".git-credentials", ".htpasswd",
}

// IsDeniedFile reports whether a repository file must never be read (secrets, keys, credentials).
// `.env.example`/`.env.sample` are allowed (values are redacted when read).
func IsDeniedFile(filePath string) bool {
	p := strings.ReplaceAll(filePath, "\\", "/")
	base := strings.ToLower(path.Base(p))
	if base == ".env.example" || base == ".env.sample" || base == ".env.dist" {
		return false
	}
	if strings.Contains(strings.ToLower(p), ".docker/config.json") {
		return true
	}
	for _, g := range deniedFileGlobs {
		if ok, _ := path.Match(g, base); ok {
			return true
		}
	}
	return false
}
