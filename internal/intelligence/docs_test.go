package intelligence

import (
	"strings"
	"testing"
)

func TestSplitDocKeepsEverythingInReadableParts(t *testing.T) {
	long := strings.Repeat("строка про оплату\n", 300)
	doc := "# Оплаты\nВведение\n\n## Правила\nкоротко\n\n```sh\n# не заголовок\n```\n## Возвраты\n" + long + "## Итог\nконец\n"
	parts := splitDoc("docs/ai/pay.md", doc)
	all := ""
	for _, p := range parts {
		if n := len([]rune(p.body)); n > maxDocEntryRunes {
			t.Fatalf("part %q has %d characters", p.title, n)
		}
		if !strings.HasPrefix(p.title, "Оплаты") || strings.Contains(p.title, "не заголовок") {
			t.Fatalf("title %q", p.title)
		}
		all += p.body + "\n"
	}
	for _, want := range []string{"Введение", "коротко", "# не заголовок", "## Итог", "конец"} {
		if !strings.Contains(all, want) {
			t.Errorf("lost %q", want)
		}
	}
	if got := strings.Count(all, "строка про оплату"); got != 300 {
		t.Fatalf("%d of 300 lines kept", got)
	}
	if len(splitDoc("docs/ai/empty.md", "# Только заголовок\n")) != 0 {
		t.Fatal("an empty document made entries")
	}
}

func TestProjectDocPaths(t *testing.T) {
	for p, want := range map[string]bool{"docs/ai/a.md": true, "docs/ai/sub/b.MD": true, "backend/docs/ai/c.md": true,
		"docs/knowledge-base.md": true, "docs/README.md": false, "docs/old/a.md": false, "deploy/a.md": false, "README.md": false, "CLAUDE.md": false, "KNOWLEDGE_BASE.md": true, "src/notes.md": false, "secrets.md": false, "docs/ai/data.json": false, "docs/ai/secrets.md": false, "mydocs/ai/a.md": false} {
		if got := isProjectDoc(Classify(p, 10)); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}
