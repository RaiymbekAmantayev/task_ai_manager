// Package intelligence is the Project Intelligence repository scanner (spec §8). It works without AI: it clones or
// fetches the repository with git (no shell, token passed through git config env), classifies files (secret files are
// excluded and never read), extracts code symbols and routes, detects frameworks and supports incremental scans.
package intelligence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/knowledge"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/jobs"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/sshutil"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
)

const JobScan = "repository.scan"

const maxFiles = 30000

var reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
var reBranch = regexp.MustCompile(`^[A-Za-z0-9._/\-]{1,200}$`)

type Service struct {
	db        *database.DB
	log       *slog.Logger
	perms     *permissions.Service
	audit     *audit.Service
	projects  *projects.Service
	knowledge *knowledge.Service
	jobs      *jobs.Runner
	dataDir   string
}

func New(db *database.DB, log *slog.Logger, p *permissions.Service, a *audit.Service, pr *projects.Service, k *knowledge.Service, j *jobs.Runner, dataDir string) *Service {
	s := &Service{db: db, log: log, perms: p, audit: a, projects: pr, knowledge: k, jobs: j, dataDir: dataDir}
	j.Register(JobScan, s.handleScanJob)
	return s
}

type Scan struct {
	ID           uuid.UUID       `db:"id" json:"id"`
	RepositoryID uuid.UUID       `db:"repository_id" json:"repository_id"`
	ProjectID    uuid.UUID       `db:"project_id" json:"project_id"`
	CommitSHA    *string         `db:"commit_sha" json:"commit_sha"`
	BaseSHA      *string         `db:"base_sha" json:"base_sha"`
	Mode         string          `db:"mode" json:"mode"`
	Status       string          `db:"status" json:"status"`
	StartedAt    *time.Time      `db:"started_at" json:"started_at"`
	FinishedAt   *time.Time      `db:"finished_at" json:"finished_at"`
	Summary      json.RawMessage `db:"summary" json:"summary"`
	Errors       json.RawMessage `db:"errors" json:"errors"`
	CreatedAt    time.Time       `db:"created_at" json:"created_at"`
}

const scanCols = `id, repository_id, project_id, commit_sha, base_sha, mode, status, started_at, finished_at, summary, errors, created_at`

// RequestScan enqueues a scan. Mode is INCREMENTAL when a previous successful scan exists (unless full=true).
func (s *Service) RequestScan(ctx context.Context, repoID uuid.UUID, full bool) (*Scan, error) {
	repo, err := s.projects.Repository(ctx, repoID, permissions.ViewRepository)
	if err != nil {
		return nil, err
	}
	mode := "FULL"
	var base *string
	if !full && repo.LastScannedSHA != nil {
		mode, base = "INCREMENTAL", repo.LastScannedSHA
	}
	var id uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var running int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM repository_scans WHERE repository_id=$1 AND status IN ('QUEUED','RUNNING')`, repoID).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return apperr.Conflict("scan_in_progress", "a scan of this repository is already queued or running")
		}
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO repository_scans (repository_id, project_id, base_sha, mode, created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			repoID, repo.ProjectID, base, mode, actor.UserIDPtr(ctx)).Scan(&id); err != nil {
			return err
		}
		if _, err := s.jobs.Enqueue(ctx, JobScan, map[string]any{"scan_id": id}, "scan:"+id.String()); err != nil {
			return err
		}
		_, err := s.audit.Log(ctx, "repository.scan_requested", &repo.ProjectID, "repository", repoID, map[string]any{"mode": mode})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.scan(ctx, id)
}

func (s *Service) scan(ctx context.Context, id uuid.UUID) (*Scan, error) {
	sc, err := database.CollectOne[Scan](s.db.Q(ctx).Query(ctx, `SELECT `+scanCols+` FROM repository_scans WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &sc, nil
}

func (s *Service) Scans(ctx context.Context, repoID uuid.UUID) ([]Scan, error) {
	if _, err := s.projects.Repository(ctx, repoID, permissions.ViewRepository); err != nil {
		return nil, err
	}
	return database.CollectRows[Scan](s.db.Q(ctx).Query(ctx, `SELECT `+scanCols+` FROM repository_scans WHERE repository_id=$1 ORDER BY created_at DESC LIMIT 50`, repoID))
}

func (s *Service) handleScanJob(ctx context.Context, payload json.RawMessage) error {
	var p struct {
		ScanID uuid.UUID `json:"scan_id"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	return s.RunScan(actor.System(ctx), p.ScanID)
}

// RunScan executes a queued scan.
func (s *Service) RunScan(ctx context.Context, scanID uuid.UUID) error {
	sc, err := s.scan(ctx, scanID)
	if err != nil {
		return err
	}
	if sc.Status != "QUEUED" {
		return nil
	}
	_, _ = s.db.Pool.Exec(ctx, `UPDATE repository_scans SET status='RUNNING', started_at=now() WHERE id=$1`, scanID)
	repo, err := database.CollectOne[struct {
		ProjectID    uuid.UUID  `db:"project_id"`
		Provider     string     `db:"provider"`
		URL          string     `db:"url"`
		Branch       string     `db:"default_branch"`
		LocalPath    *string    `db:"local_path"`
		CredentialID *uuid.UUID `db:"credential_id"`
		SSHHostKey   *string    `db:"ssh_host_key"`
	}](s.db.Q(ctx).Query(ctx, `SELECT project_id, provider, url, default_branch, local_path, credential_id, ssh_host_key FROM repositories WHERE id=$1`, sc.RepositoryID))
	if err != nil {
		return s.fail(ctx, sc, err)
	}
	token := ""
	if repo.CredentialID != nil {
		if token, err = s.projects.RepositoryCredential(ctx, sc.RepositoryID); err != nil {
			return s.fail(ctx, sc, fmt.Errorf("cannot decrypt repository credential: %w", err))
		}
	}
	dir := ""
	branchNote := ""
	sshHead := ""
	complete := true // the whole source was read
	if repo.Provider == "LOCAL" && repo.LocalPath != nil {
		dir = *repo.LocalPath
	} else if repo.Provider == "SSH" {
		dir = filepath.Join(s.dataDir, "repos", sc.RepositoryID.String())
		res, err := s.syncSSH(ctx, sc.RepositoryID, repo.ProjectID, repo.URL, token, repo.SSHHostKey, dir)
		if err != nil {
			_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET status='ERROR', last_error=$2 WHERE id=$1`, sc.RepositoryID, redact.Text(err.Error()))
			return s.fail(ctx, sc, err)
		}
		_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET status='CONNECTED', last_error=NULL, last_fetched_at=now() WHERE id=$1`, sc.RepositoryID)
		sshHead = res.Digest
		complete = !res.Truncated
		branchNote = sshNote(res)
	} else {
		dir = filepath.Join(s.dataDir, "repos", sc.RepositoryID.String())
		used, err := s.syncRepo(ctx, dir, repo.URL, repo.Branch, repo.Provider, token)
		if err != nil {
			_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET status='ERROR', last_error=$2 WHERE id=$1`, sc.RepositoryID, redact.Text(err.Error()))
			return s.fail(ctx, sc, err)
		}
		if used != repo.Branch {
			// The configured branch does not exist; the repository's default branch was used instead.
			branchNote = fmt.Sprintf("Ветка %q не найдена в репозитории, использована ветка по умолчанию %q.", repo.Branch, used)
			_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET default_branch=$2 WHERE id=$1`, sc.RepositoryID, used)
			_, _ = s.audit.Log(ctx, "repository.branch_corrected", &repo.ProjectID, "repository", sc.RepositoryID, map[string]any{"from": repo.Branch, "to": used})
		}
		_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET status='CONNECTED', last_error=NULL, last_fetched_at=now() WHERE id=$1`, sc.RepositoryID)
	}
	head := sshHead
	if repo.Provider != "SSH" {
		head, _ = git(ctx, dir, "", nil, "rev-parse", "HEAD")
		head = strings.TrimSpace(head)
	}
	if !reSHA.MatchString(head) {
		head = ""
	}
	var changed, deleted []string
	mode := sc.Mode
	if repo.Provider == "SSH" {
		mode = "FULL" // a server copy has no commit history to diff
	}
	if mode == "INCREMENTAL" && sc.BaseSHA != nil && head != "" {
		if *sc.BaseSHA == head {
			changed, deleted = nil, nil
		} else if out, err := git(ctx, dir, "", nil, "diff", "--name-status", "--no-renames", *sc.BaseSHA, head); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				f := strings.Fields(line)
				if len(f) < 2 {
					continue
				}
				if f[0] == "D" {
					deleted = append(deleted, f[1])
				} else {
					changed = append(changed, f[1])
				}
			}
		} else {
			mode = "FULL" // base commit not available (shallow clone or force push)
		}
	} else {
		mode = "FULL"
	}
	var errs []string
	var files []FileInfo
	if mode == "FULL" {
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				errs = append(errs, err.Error())
				return nil
			}
			if d.IsDir() {
				if p != dir && SkipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
				return nil
			}
			if len(files) >= maxFiles {
				complete = false
				return filepath.SkipAll
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(dir, p)
			files = append(files, Classify(filepath.ToSlash(rel), info.Size()))
			return nil
		})
		if err != nil {
			errs = append(errs, err.Error())
		}
	} else {
		for _, rel := range changed {
			if skipPath(rel) {
				continue
			}
			st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			files = append(files, Classify(rel, st.Size()))
		}
	}
	// extract symbols
	var symbols []Symbol
	languages := map[string]int{}
	categories := map[string]int{}
	var frameworks, deps []string
	dirs := map[string]int{}
	for _, f := range files {
		categories[f.Category]++
		if f.Language != "" && f.Category != "EXCLUDED_SECRET" {
			languages[f.Language]++
		}
		if parts := strings.SplitN(f.Path, "/", 3); len(parts) > 1 {
			dirs[parts[0]]++
		}
		if f.Category == "EXCLUDED_SECRET" || f.ExcludedReason != "" {
			continue
		}
		if f.Category != "SOURCE" && f.Category != "MIGRATION" && f.Category != "MANIFEST" && f.Category != "SCHEMA" {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path)))
		if err != nil {
			errs = append(errs, f.Path+": "+err.Error())
			continue
		}
		if f.Category == "MANIFEST" {
			fw, d := DetectFrameworks(f.Path, content)
			frameworks = append(frameworks, fw...)
			deps = append(deps, d...)
			continue
		}
		symbols = append(symbols, ExtractSymbols(f, content)...)
	}
	frameworks = uniq(frameworks)
	routes := 0
	kinds := map[string]int{}
	for _, sy := range symbols {
		kinds[sy.Kind]++
		if sy.Kind == "ROUTE" {
			routes++
		}
	}
	summary := map[string]any{"mode": mode, "files": len(files), "languages": languages, "categories": categories, "frameworks": frameworks,
		"dependencies_count": len(deps), "dependencies": firstN(uniq(deps), 200), "symbols": len(symbols), "symbol_kinds": kinds, "routes": routes,
		"top_directories": dirs, "changed_files": len(changed), "deleted_files": len(deleted), "excluded_secret_files": categories["EXCLUDED_SECRET"]}
	if branchNote != "" {
		summary["note"] = branchNote
	}
	if mode == "FULL" {
		found, updated, docErrs := s.syncDocs(ctx, sc.RepositoryID, repo.ProjectID, dir, files, complete && len(errs) == 0)
		summary["docs"], summary["docs_updated"] = found, updated
		errs = append(errs, docErrs...)
	}
	sumJSON, _ := json.Marshal(summary)
	if errs == nil {
		errs = []string{}
	}
	errJSON, _ := json.Marshal(firstN(errs, 100))
	status := "SUCCEEDED"
	if len(errs) > 0 {
		status = "PARTIAL"
	}
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if mode == "FULL" {
			if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM code_symbols WHERE repository_id=$1`, sc.RepositoryID); err != nil {
				return err
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM scanned_files WHERE repository_id=$1`, sc.RepositoryID); err != nil {
				return err
			}
		} else {
			touched := append(append([]string{}, changed...), deleted...)
			if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM code_symbols WHERE repository_id=$1 AND file_path = ANY($2)`, sc.RepositoryID, touched); err != nil {
				return err
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM scanned_files WHERE repository_id=$1 AND path = ANY($2)`, sc.RepositoryID, deleted); err != nil {
				return err
			}
		}
		for _, f := range files {
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO scanned_files (repository_id, scan_id, path, language, size_bytes, category, excluded_reason)
				VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (repository_id, path) DO UPDATE SET scan_id=EXCLUDED.scan_id, language=EXCLUDED.language,
				size_bytes=EXCLUDED.size_bytes, category=EXCLUDED.category, excluded_reason=EXCLUDED.excluded_reason`,
				sc.RepositoryID, scanID, f.Path, nullStr(f.Language), f.Size, f.Category, nullStr(f.ExcludedReason)); err != nil {
				return err
			}
		}
		for _, sy := range symbols {
			md, _ := json.Marshal(orMap(sy.Metadata))
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO code_symbols (repository_id, file_path, kind, name, signature, line_start, line_end, metadata, commit_sha)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, sc.RepositoryID, sy.File, sy.Kind, truncate(sy.Name, 500), truncate(sy.Signature, 500), sy.LineStart, sy.LineEnd, md, nullStr(head)); err != nil {
				return err
			}
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE repository_scans SET status=$2, finished_at=now(), commit_sha=$3, mode=$4, summary=$5, errors=$6 WHERE id=$1`,
			scanID, status, nullStr(head), mode, sumJSON, errJSON); err != nil {
			return err
		}
		if head != "" {
			if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE repositories SET last_scanned_sha=$2 WHERE id=$1`, sc.RepositoryID, head); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "repository.scan_completed", &repo.ProjectID, "repository", sc.RepositoryID, map[string]any{"scan_id": scanID, "status": status, "files": len(files), "symbols": len(symbols)})
		return err
	})
	if err != nil {
		return s.fail(ctx, sc, err)
	}
	if mode != "FULL" {
		return nil // counts of the changed files only: not a summary of the repository
	}
	// keep an architecture summary in the knowledge base (unverified, system generated)
	_ = s.knowledge.UpsertSystem(ctx, knowledge.Input{ProjectID: repo.ProjectID, Type: "ARCHITECTURE", Title: "Сводка сканирования репозитория " + repo.URL,
		Content: renderSummary(repo.URL, head, summary), SourceType: "REPO_SCAN", SourceRef: sc.RepositoryID.String(), SourceVersion: head,
		Confidence: "MEDIUM", VerificationStatus: "UNVERIFIED"})
	return nil
}

func renderSummary(url, sha string, s map[string]any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Репозиторий: %s\nКоммит: %s\nФайлов: %v, символов: %v, маршрутов API: %v\n", redact.Text(url), sha, s["files"], s["symbols"], s["routes"])
	if fw, ok := s["frameworks"].([]string); ok && len(fw) > 0 {
		fmt.Fprintf(&b, "Фреймворки: %s\n", strings.Join(fw, ", "))
	}
	if langs, ok := s["languages"].(map[string]int); ok {
		type kv struct {
			k string
			v int
		}
		var l []kv
		for k, v := range langs {
			l = append(l, kv{k, v})
		}
		sort.Slice(l, func(i, j int) bool { return l[i].v > l[j].v })
		var parts []string
		for _, x := range l {
			parts = append(parts, fmt.Sprintf("%s (%d)", x.k, x.v))
		}
		fmt.Fprintf(&b, "Языки: %s\n", strings.Join(parts, ", "))
	}
	if c, ok := s["categories"].(map[string]int); ok {
		fmt.Fprintf(&b, "Миграции: %d, тесты: %d, документация: %d, конфигурация: %d, исключено секретных файлов: %d\n",
			c["MIGRATION"], c["TEST"], c["DOC"], c["CONFIG"], c["EXCLUDED_SECRET"])
	}
	return b.String()
}

func (s *Service) fail(ctx context.Context, sc *Scan, err error) error {
	msg, _ := json.Marshal([]string{redact.Text(err.Error())})
	_, _ = s.db.Pool.Exec(context.WithoutCancel(ctx), `UPDATE repository_scans SET status='FAILED', finished_at=now(), errors=$2 WHERE id=$1`, sc.ID, msg)
	s.log.Warn("repository scan failed", "scan_id", sc.ID, "err", redact.Text(err.Error()))
	return nil // do not retry endlessly; the failure is recorded on the scan
}

// syncRepo clones or updates the repository and returns the branch it checked out. When the
// configured branch does not exist on the remote, the remote's default branch (HEAD) is used.
func (s *Service) syncRepo(ctx context.Context, dir, url, branch, provider, token string) (string, error) {
	if !reBranch.MatchString(branch) || strings.HasPrefix(branch, "-") {
		return "", errors.New("invalid branch name")
	}
	if !strings.HasPrefix(url, "https://") || strings.Contains(url, "@") {
		return "", errors.New("only https repository URLs without embedded credentials are supported")
	}
	env := []string{"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/bin/false", "GIT_CONFIG_NOSYSTEM=1"}
	if token != "" {
		user := "git"
		switch provider {
		case "GITHUB":
			user = "x-access-token"
		case "GITLAB":
			user = "oauth2"
		case "BITBUCKET":
			user = "x-token-auth"
		}
		basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + token))
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic "+basic)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	err := fetchBranch(cctx, dir, url, branch, env)
	if err != nil && branchMissing(err) {
		def, derr := remoteDefaultBranch(cctx, url, env)
		if derr != nil || def == "" || def == branch {
			return "", err
		}
		if err := fetchBranch(cctx, dir, url, def, env); err != nil {
			return "", err
		}
		return def, nil
	}
	return branch, err
}

func fetchBranch(ctx context.Context, dir, url, branch string, env []string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		// The repository URL was changed: the old clone belongs to another repository.
		if origin, _ := git(ctx, dir, "", nil, "config", "--get", "remote.origin.url"); strings.TrimSpace(origin) != url {
			_ = os.RemoveAll(dir)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
			return err
		}
		_ = os.RemoveAll(dir)
		_, err := git(ctx, "", "", env, "clone", "--depth", "200", "--single-branch", "--branch", branch, "--", url, dir)
		return err
	}
	if _, err := git(ctx, dir, "", env, "fetch", "--depth", "200", "origin", "--", branch); err != nil {
		return err
	}
	_, err := git(ctx, dir, "", env, "reset", "--hard", "FETCH_HEAD")
	return err
}

// branchMissing reports whether a clone/fetch failed because the branch does not exist on the remote.
func branchMissing(err error) bool {
	m := err.Error()
	return strings.Contains(m, "not found in upstream") || strings.Contains(m, "couldn't find remote ref")
}

// remoteDefaultBranch asks the remote which branch HEAD points to.
func remoteDefaultBranch(ctx context.Context, url string, env []string) (string, error) {
	out, err := git(ctx, "", "", env, "ls-remote", "--symref", "--", url, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		// ref: refs/heads/master	HEAD
		if rest, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			b, _, _ := strings.Cut(rest, "\t")
			b = strings.TrimSpace(b)
			if reBranch.MatchString(b) && !strings.HasPrefix(b, "-") {
				return b, nil
			}
		}
	}
	return "", nil
}

// git runs the git binary with fixed arguments (never through a shell). Output is redacted on error.
func git(ctx context.Context, dir, _ string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(minimalEnv(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error() // e.g. git binary missing, timeout
		}
		return "", fmt.Errorf("git %s failed: %s", args[0], redact.Text(msg))
	}
	return string(out), nil
}

func minimalEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "SYSTEMROOT", "TMPDIR", "TEMP", "TMP"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func skipPath(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if SkipDir(part) {
			return true
		}
	}
	return false
}

// ---- queries ----

type FileRow struct {
	Path           string  `db:"path" json:"path"`
	Language       *string `db:"language" json:"language"`
	Size           int64   `db:"size_bytes" json:"size_bytes"`
	Category       string  `db:"category" json:"category"`
	ExcludedReason *string `db:"excluded_reason" json:"excluded_reason"`
}

func (s *Service) Files(ctx context.Context, repoID uuid.UUID, category, prefix string, limit, offset int) ([]FileRow, error) {
	if _, err := s.projects.Repository(ctx, repoID, permissions.ViewRepository); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return database.CollectRows[FileRow](s.db.Q(ctx).Query(ctx, `SELECT path, language, size_bytes, category, excluded_reason FROM scanned_files
		WHERE repository_id=$1 AND ($2='' OR category=$2) AND ($3='' OR path LIKE $3 || '%') ORDER BY path LIMIT $4 OFFSET $5`, repoID, category, prefix, limit, offset))
}

type SymbolRow struct {
	FilePath  string          `db:"file_path" json:"file_path"`
	Kind      string          `db:"kind" json:"kind"`
	Name      string          `db:"name" json:"name"`
	Signature string          `db:"signature" json:"signature"`
	LineStart int             `db:"line_start" json:"line_start"`
	LineEnd   int             `db:"line_end" json:"line_end"`
	Metadata  json.RawMessage `db:"metadata" json:"metadata"`
}

// Symbols searches code symbols; signatures are code, so can_view_code is required.
func (s *Service) Symbols(ctx context.Context, repoID uuid.UUID, kind, q string, limit, offset int) ([]SymbolRow, error) {
	if _, err := s.projects.Repository(ctx, repoID, permissions.ViewCode); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return database.CollectRows[SymbolRow](s.db.Q(ctx).Query(ctx, `SELECT file_path, kind, name, signature, line_start, line_end, metadata FROM code_symbols
		WHERE repository_id=$1 AND ($2='' OR kind=$2) AND ($3='' OR name ILIKE '%' || $3 || '%' OR file_path ILIKE '%' || $3 || '%')
		ORDER BY kind, file_path, line_start LIMIT $4 OFFSET $5`, repoID, kind, q, limit, offset))
}

func firstN[T any](x []T, n int) []T {
	if len(x) > n {
		return x[:n]
	}
	if x == nil {
		return []T{}
	}
	return x
}

func orMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func nullStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// RemoveClone deletes the local working copy of a disconnected repository.
func (s *Service) RemoveClone(repoID uuid.UUID) {
	if s.dataDir == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(s.dataDir, "repos", repoID.String()))
}

// syncSSH copies the code from a server over read-only SFTP and pins the server key on first use.
func (s *Service) syncSSH(ctx context.Context, repoID, projectID uuid.UUID, rawURL, privateKey string, hostKey *string, dir string) (*sshSyncResult, error) {
	t, err := sshutil.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if privateKey == "" {
		return nil, errors.New("у источника нет ключа SSH")
	}
	known := ""
	if hostKey != nil {
		known = *hostKey
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	res, err := sshSync(cctx, dir, t, []byte(privateKey), known)
	if err != nil {
		return nil, err
	}
	if known == "" && res.HostKey != "" {
		_, _ = s.db.Pool.Exec(ctx, `UPDATE repositories SET ssh_host_key=$2 WHERE id=$1 AND ssh_host_key IS NULL`, repoID, res.HostKey)
		_, _ = s.audit.Log(ctx, "repository.host_key_trusted", &projectID, "repository", repoID, map[string]any{"host": t.Addr(), "fingerprint": res.HostKey})
	}
	return res, nil
}

func sshNote(r *sshSyncResult) string {
	parts := []string{fmt.Sprintf("Скопировано с сервера по SFTP (только чтение): %d файлов, %.1f МБ.", r.Files, float64(r.Bytes)/(1<<20))}
	if n := len(r.SkippedSecrets); n > 0 {
		names := r.SkippedSecrets
		if n > 10 {
			names = names[:10]
		}
		parts = append(parts, fmt.Sprintf("Не скачивались файлы с секретами (%d): %s.", n, strings.Join(names, ", ")))
	}
	if r.SkippedOther > 0 {
		parts = append(parts, fmt.Sprintf("Пропущено логов, архивов, медиа и больших файлов: %d.", r.SkippedOther))
	}
	if r.Truncated {
		parts = append(parts, "Достигнут лимит объёма: скопирована только часть файлов.")
	}
	return strings.Join(parts, " ")
}
