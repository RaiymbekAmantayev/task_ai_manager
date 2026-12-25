// Package logging configures structured JSON logging with secret redaction.
package logging

import (
	"io"
	"log/slog"
	"strings"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

// New returns a JSON slog logger that masks sensitive attribute keys and secret patterns in values.
func New(w io.Writer, level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: lvl,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if redact.IsSensitiveKey(a.Key) {
				return slog.String(a.Key, "[REDACTED]")
			}
			if a.Value.Kind() == slog.KindString {
				return slog.String(a.Key, redact.Text(a.Value.String()))
			}
			if a.Value.Kind() == slog.KindAny {
				if err, ok := a.Value.Any().(error); ok {
					return slog.String(a.Key, redact.Text(err.Error()))
				}
			}
			return a
		},
	})
	return slog.New(h)
}
