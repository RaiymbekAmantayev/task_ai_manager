package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
)

func TestProjectDocsFollowTheFiles(t *testing.T) {
	e := newEnv(t)
	ctx := e.ownerCtx()
	p := e.project("DOCS")
	dir := t.TempDir()
	write := func(name, body string) {
		f := filepath.Join(dir, filepath.FromSlash(name))
		check(t, os.MkdirAll(filepath.Dir(f), 0o755))
		check(t, os.WriteFile(f, []byte(body), 0o644))
	}
	write("docs/ai/rules.md", "# Правила\nСкидка 10%\npassword: hunter2secret\n")
	write("docs/ai/issues.md", "# Ошибки\nДубли оплат\n")
	write("README.md", "# Не для базы знаний\n")

	intel := e.app.Intelligence
	db := e.app.DB.Pool
	var repo uuid.UUID
	check(t, db.QueryRow(e.bg, `INSERT INTO repositories (project_id, provider, url, local_path, created_by) VALUES ($1,'LOCAL','local',$2,$3) RETURNING id`,
		p.ID, dir, e.owner.ID).Scan(&repo))
	count := func(where string) (n int) {
		t.Helper()
		check(t, db.QueryRow(e.bg, `SELECT count(*) FROM project_knowledge WHERE source_type='REPO_DOC' AND `+where).Scan(&n))
		return n
	}
	sync := func() {
		t.Helper()
		_, err := db.Exec(e.bg, `UPDATE repository_scans SET created_at = now() - interval '6 hours'`)
		check(t, err)
		check(t, intel.SyncDue(e.bg))
		var scan uuid.UUID
		check(t, db.QueryRow(e.bg, `SELECT id FROM repository_scans WHERE status='QUEUED'`).Scan(&scan))
		check(t, intel.RunScan(actor.System(e.bg), scan))
	}

	sync()
	if count("true") != 2 || count("knowledge_type='BUSINESS_RULES' AND content LIKE '%Скидка 10%'") != 1 || count("knowledge_type='KNOWN_ISSUES'") != 1 {
		t.Fatal("the documents were not imported")
	}
	if count("content LIKE '%hunter2%'") != 0 {
		t.Fatal("a password reached the knowledge base")
	}

	// scanned a moment ago: nothing is queued
	check(t, intel.SyncDue(e.bg))
	var queued int
	check(t, db.QueryRow(e.bg, `SELECT count(*) FROM repository_scans WHERE status='QUEUED'`).Scan(&queued))
	if queued != 0 {
		t.Fatal("a fresh source was queued again")
	}

	var before, after uuid.UUID
	check(t, db.QueryRow(e.bg, `SELECT id FROM project_knowledge WHERE source_type='REPO_DOC' AND knowledge_type='KNOWN_ISSUES'`).Scan(&before))
	write("docs/ai/rules.md", "# Правила\nСкидка 20%\n")
	sync()
	check(t, db.QueryRow(e.bg, `SELECT id FROM project_knowledge WHERE source_type='REPO_DOC' AND knowledge_type='KNOWN_ISSUES'`).Scan(&after))
	if before != after {
		t.Fatal("an unchanged document was written again")
	}
	if count("content LIKE '%Скидка 20%'") != 1 || count("content LIKE '%Скидка 10%'") != 0 {
		t.Fatal("the change was not picked up")
	}

	check(t, os.Remove(filepath.Join(dir, "docs", "ai", "rules.md")))
	sync()
	if count("verification_status='OUTDATED' AND content LIKE '%Скидка 20%'") != 1 || count("verification_status<>'OUTDATED'") != 1 {
		t.Fatal("a removed document is still current")
	}
	write("docs/ai/rules.md", "# Правила\nСкидка 20%\n")
	sync()
	if count("verification_status='OUTDATED'") != 0 || count("true") != 2 {
		t.Fatal("a returned document stayed outdated")
	}

	check(t, e.app.Projects.DeleteRepository(ctx, repo))
	if count("verification_status<>'OUTDATED'") != 0 {
		t.Fatal("documents of a disconnected source are still current")
	}
}
