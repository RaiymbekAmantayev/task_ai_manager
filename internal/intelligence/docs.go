package intelligence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/knowledge"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

// Project documentation kept next to the code: every Markdown file in the root, directly in docs/
// or anywhere under docs/ai/ of a connected source becomes entries of the knowledge base and follows the file on each scan.

const (
	docsDir = "docs/ai/"
	// SyncEvery is how often connected sources are re-read without anyone asking.
	SyncEvery = 5 * time.Hour
	// Readers of the knowledge base see about 2000 characters of an entry, so longer documents are split.
	maxDocEntryRunes = 1900
	docsFormat       = "v1:" // change it when the splitting changes, so unchanged files are imported again
)

// Root files that address people on GitHub or coding tools rather than describe the system.
var notProjectDocs = map[string]bool{"readme.md": true, "claude.md": true, "agents.md": true, "changelog.md": true, "change_log.md": true,
	"contributing.md": true, "license.md": true, "security.md": true, "code_of_conduct.md": true}

func isProjectDoc(f FileInfo) bool {
	p := strings.ToLower(f.Path)
	return f.Category != "EXCLUDED_SECRET" && f.ExcludedReason == "" && path.Ext(p) == ".md" &&
		(strings.HasPrefix(p, docsDir) || strings.Contains(p, "/"+docsDir) || (path.Dir(p) == "." || path.Dir(p) == "docs") && !notProjectDocs[path.Base(p)])
}

// syncDocs brings the knowledge entries of one source in line with its documentation files.
func (s *Service) syncDocs(ctx context.Context, repoID, projectID uuid.UUID, dir string, files []FileInfo, complete bool) (found, updated int, errs []string) {
	refs := []string{}
	for _, f := range files {
		if !isProjectDoc(f) {
			continue
		}
		found++
		ref := repoID.String() + ":" + f.Path
		refs = append(refs, ref)
		content, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path)))
		if err != nil {
			errs = append(errs, f.Path+": "+err.Error())
			continue
		}
		sum := sha256.Sum256(content)
		text := redact.Text(strings.ToValidUTF8(strings.ReplaceAll(string(content), "\x00", ""), ""))
		var entries []knowledge.Input
		for _, p := range splitDoc(f.Path, text) {
			entries = append(entries, knowledge.Input{Type: docType(f.Path), Title: p.title, Content: p.body})
		}
		changed, err := s.knowledge.ReplaceDocument(ctx, projectID, ref, docsFormat+hex.EncodeToString(sum[:]), entries)
		if err != nil {
			errs = append(errs, f.Path+": "+redact.Text(err.Error()))
			continue
		}
		if changed {
			updated++
		}
	}
	if complete { // a partly read source says nothing about which files were removed
		if err := s.knowledge.RetireDocuments(ctx, repoID.String()+":", refs); err != nil {
			errs = append(errs, redact.Text(err.Error()))
		}
	}
	return found, updated, errs
}

// SyncDue queues a scan of every connected source that was not scanned for SyncEvery.
func (s *Service) SyncDue(ctx context.Context) error {
	ctx = actor.System(ctx)
	// A restart in the middle of a scan leaves it RUNNING and would block the source for good.
	if _, err := s.db.Pool.Exec(ctx, `UPDATE repository_scans SET status='FAILED', finished_at=now(), errors='["сканирование прервано перезапуском"]'
		WHERE status='RUNNING' AND started_at < now() - interval '1 hour'`); err != nil {
		return err
	}
	rows, err := s.db.Pool.Query(ctx, `SELECT r.id FROM repositories r JOIN projects p ON p.id=r.project_id
		WHERE r.status<>'DISABLED' AND p.status<>'ARCHIVED'
		AND NOT EXISTS (SELECT 1 FROM repository_scans s WHERE s.repository_id=r.id
			AND (s.status IN ('QUEUED','RUNNING') OR s.created_at > now() - make_interval(secs => $1)))
		ORDER BY r.created_at`, SyncEvery.Seconds())
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.RequestScan(ctx, id, true); err != nil {
			s.log.Warn("scheduled repository scan was not queued", "repository_id", id, "err", redact.Text(err.Error()))
		}
	}
	return nil
}

// docType picks the knowledge section by the file name.
func docType(p string) string {
	name := strings.ToLower(strings.TrimSuffix(path.Base(p), path.Ext(p)))
	for _, r := range []struct {
		typ   string
		words []string
	}{
		{"KNOWN_ISSUES", []string{"issue", "problem", "pitfall", "gotcha", "ошибк", "проблем", "особенност"}},
		{"TECHNICAL_DECISIONS", []string{"decision", "решени"}},
		{"BUSINESS_RULES", []string{"rule", "business", "правил", "бизнес"}},
		{"INTEGRATIONS", []string{"integration", "webhook", "интеграц", "вебхук"}},
		{"DATABASE", []string{"database", "schema", "база"}},
		{"DEPLOYMENT", []string{"deploy", "server", "деплой", "сервер"}},
		{"API", []string{"api"}},
	} {
		for _, w := range r.words {
			if strings.Contains(name, w) {
				return r.typ
			}
		}
	}
	return "ARCHITECTURE"
}

type docPart struct{ title, body string }

// splitDoc cuts a Markdown document at its headings into parts that fit maxDocEntryRunes; short neighbours stay together.
func splitDoc(p, text string) []docPart {
	docTitle := strings.TrimSuffix(path.Base(p), path.Ext(p))
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	type section struct{ heading, body string }
	var sections []section
	var cur section
	fence, titled := "", false
	flush := func() {
		if strings.TrimSpace(cur.body) != "" {
			sections = append(sections, cur)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
		} else if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
		} else if h, level := heading(line); level > 0 {
			if level == 1 && !titled {
				docTitle, titled = h, true
				continue
			}
			flush()
			cur = section{heading: h}
		}
		cur.body += line + "\n"
	}
	flush()

	var parts []docPart
	var heads []string
	body := ""
	emit := func() {
		if b := strings.TrimSpace(body); b != "" {
			title := docTitle
			if len(heads) > 0 {
				title += " — " + strings.Join(heads, "; ")
			}
			parts = append(parts, docPart{truncateRunes(title, 200), b})
		}
		heads, body = nil, ""
	}
	for _, sec := range sections {
		for i, chunk := range splitLong(sec.body, maxDocEntryRunes) {
			if len([]rune(body))+len([]rune(chunk)) > maxDocEntryRunes {
				emit()
			}
			if sec.heading != "" {
				h := sec.heading
				if i > 0 {
					h = fmt.Sprintf("%s (продолжение %d)", h, i)
				}
				heads = append(heads, h)
			}
			body += chunk
		}
	}
	emit()
	return parts
}

func heading(line string) (string, int) {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n == len(line) || !unicode.IsSpace(rune(line[n])) {
		return "", 0
	}
	h := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line[n:]), "#"))
	if h == "" {
		return "", 0
	}
	return h, n
}

// splitLong cuts text at line ends; a single line longer than the limit is cut anywhere.
func splitLong(text string, limit int) []string {
	var out []string
	var cur []rune
	for _, line := range strings.SplitAfter(text, "\n") {
		r := []rune(line)
		if len(cur) > 0 && len(cur)+len(r) > limit {
			out, cur = append(out, string(cur)), nil
		}
		for len(r) > limit {
			out, r = append(out, string(r[:limit])), r[limit:]
		}
		cur = append(cur, r...)
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
