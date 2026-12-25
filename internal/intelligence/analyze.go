package intelligence

import (
	"bufio"
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

// FileInfo is the classification of one repository file.
type FileInfo struct {
	Path           string
	Language       string
	Size           int64
	Category       string
	ExcludedReason string
}

type Symbol struct {
	File      string
	Kind      string
	Name      string
	Signature string
	LineStart int
	LineEnd   int
	Metadata  map[string]any
}

var langByExt = map[string]string{
	".go": "Go", ".py": "Python", ".js": "JavaScript", ".jsx": "JavaScript", ".ts": "TypeScript", ".tsx": "TypeScript", ".php": "PHP",
	".java": "Java", ".kt": "Kotlin", ".rb": "Ruby", ".rs": "Rust", ".cs": "C#", ".sql": "SQL", ".vue": "Vue", ".svelte": "Svelte",
	".sh": "Shell", ".yml": "YAML", ".yaml": "YAML", ".json": "JSON", ".toml": "TOML", ".md": "Markdown", ".html": "HTML", ".css": "CSS", ".scss": "SCSS",
	".proto": "Protobuf", ".graphql": "GraphQL", ".prisma": "Prisma", ".swift": "Swift", ".c": "C", ".cpp": "C++", ".h": "C",
}

var manifests = map[string]bool{"go.mod": true, "package.json": true, "requirements.txt": true, "pyproject.toml": true, "Pipfile": true, "composer.json": true,
	"pom.xml": true, "build.gradle": true, "build.gradle.kts": true, "Cargo.toml": true, "Gemfile": true, "go.sum": false}

// SkipDir reports directories that are never scanned.
func SkipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist", "build", ".next", ".nuxt", "__pycache__", ".venv", "venv", "target", ".idea", ".vscode", "coverage", ".cache":
		return true
	}
	return false
}

// Classify decides the category of a file. Secret-like files are excluded and never read (spec §8).
func Classify(p string, size int64) FileInfo {
	fi := FileInfo{Path: p, Size: size}
	base := path.Base(p)
	ext := strings.ToLower(path.Ext(p))
	fi.Language = langByExt[ext]
	lower := strings.ToLower(p)
	switch {
	case redact.IsDeniedFile(p):
		fi.Category, fi.ExcludedReason = "EXCLUDED_SECRET", "secret or credential file"
	case manifests[base]:
		fi.Category = "MANIFEST"
	case strings.Contains(lower, "migration") || strings.Contains(lower, "/migrate/") || (ext == ".sql" && strings.Contains(lower, "db/")):
		fi.Category = "MIGRATION"
	case base == "schema.sql" || ext == ".prisma" || ext == ".graphql" || base == "schema.rb" || strings.HasSuffix(lower, "structure.sql"):
		fi.Category = "SCHEMA"
	case strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		strings.Contains(lower, "/tests/") || strings.HasPrefix(lower, "tests/") || strings.Contains(lower, "/__tests__/"):
		fi.Category = "TEST"
	case ext == ".md" || ext == ".rst" || ext == ".adoc" || strings.HasPrefix(lower, "docs/"):
		fi.Category = "DOC"
	case base == "Dockerfile" || strings.HasPrefix(base, "docker-compose") || ext == ".yml" || ext == ".yaml" || ext == ".toml" || ext == ".ini" ||
		ext == ".conf" || base == "Makefile" || (ext == ".json" && !strings.Contains(lower, "fixture")):
		fi.Category = "CONFIG"
	case fi.Language != "" && ext != ".json":
		fi.Category = "SOURCE"
	default:
		fi.Category = "OTHER"
	}
	if size > 2<<20 && fi.Category != "EXCLUDED_SECRET" {
		fi.ExcludedReason = "file too large to parse"
	}
	return fi
}

var (
	reGoRoute     = regexp.MustCompile(`\.(Get|Post|Put|Patch|Delete|Head|Options|Handle|HandleFunc|GET|POST|PUT|PATCH|DELETE|Group|Route|Any)\(\s*"((?:[A-Z]+ )?/[^"]*)"`)
	reExpress     = regexp.MustCompile(`\b(?:app|router|server)\.(get|post|put|patch|delete|all|use)\(\s*['"\x60](/[^'"\x60]*)['"\x60]`)
	reLaravel     = regexp.MustCompile(`Route::(get|post|put|patch|delete|any|match|resource)\(\s*['"](/?[^'"]*)['"]`)
	rePyRoute     = regexp.MustCompile(`@(?:\w+)\.(get|post|put|patch|delete|route|api_route)\(\s*['"](/[^'"]*)['"]`)
	reDjangoPath  = regexp.MustCompile(`\b(?:re_)?path\(\s*r?['"]([^'"]*)['"]`)
	rePyDef       = regexp.MustCompile(`^(\s*)(async\s+)?def\s+([A-Za-z_]\w*)\s*\(`)
	rePyClass     = regexp.MustCompile(`^class\s+([A-Za-z_]\w*)\s*(\(([^)]*)\))?:`)
	reJSFunc      = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)\s*\(`)
	reJSClass     = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?class\s+([A-Za-z_$][\w$]*)`)
	reJSConstFn   = regexp.MustCompile(`^\s*export\s+const\s+([A-Za-z_$][\w$]*)\s*=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*=>`)
	rePHPClass    = regexp.MustCompile(`^\s*(?:final\s+|abstract\s+)?class\s+([A-Za-z_]\w*)`)
	rePHPFunc     = regexp.MustCompile(`^\s*(?:public|protected|private|static|\s)*function\s+([A-Za-z_]\w*)\s*\(`)
	reIntegration = regexp.MustCompile(`(?i)(amocrm\.(ru|com)|kommo\.com|api\.hh\.ru|api\.telegram\.org|api\.anthropic\.com|stripe\.com|api\.github\.com|googleapis\.com)`)
	reCreateTable = regexp.MustCompile(`(?i)create\s+table\s+(?:if\s+not\s+exists\s+)?["\x60]?([\w.]+)`)
)

// ExtractSymbols parses a source file. Go uses go/parser; other languages use conservative regexes.
func ExtractSymbols(fi FileInfo, content []byte) []Symbol {
	if fi.Category == "EXCLUDED_SECRET" || fi.ExcludedReason != "" {
		return nil
	}
	var out []Symbol
	switch fi.Language {
	case "Go":
		out = goSymbols(fi.Path, content)
	case "Python":
		out = regexSymbols(fi.Path, content, func(line string, n int) []Symbol {
			var r []Symbol
			if m := rePyClass.FindStringSubmatch(line); m != nil {
				kind := classKind(m[1], m[3], fi.Path)
				r = append(r, Symbol{File: fi.Path, Kind: kind, Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n})
			} else if m := rePyDef.FindStringSubmatch(line); m != nil {
				kind := "FUNCTION"
				if m[1] != "" {
					kind = "METHOD"
				}
				r = append(r, Symbol{File: fi.Path, Kind: kind, Name: m[3], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n})
			}
			return r
		})
	case "JavaScript", "TypeScript", "Vue", "Svelte":
		out = regexSymbols(fi.Path, content, func(line string, n int) []Symbol {
			if m := reJSClass.FindStringSubmatch(line); m != nil {
				return []Symbol{{File: fi.Path, Kind: classKind(m[1], "", fi.Path), Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n}}
			}
			if m := reJSFunc.FindStringSubmatch(line); m != nil {
				return []Symbol{{File: fi.Path, Kind: "FUNCTION", Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n}}
			}
			if m := reJSConstFn.FindStringSubmatch(line); m != nil {
				return []Symbol{{File: fi.Path, Kind: "FUNCTION", Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n}}
			}
			return nil
		})
	case "PHP":
		out = regexSymbols(fi.Path, content, func(line string, n int) []Symbol {
			if m := rePHPClass.FindStringSubmatch(line); m != nil {
				return []Symbol{{File: fi.Path, Kind: classKind(m[1], "", fi.Path), Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n}}
			}
			if m := rePHPFunc.FindStringSubmatch(line); m != nil {
				return []Symbol{{File: fi.Path, Kind: "METHOD", Name: m[1], Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n}}
			}
			return nil
		})
	}
	out = append(out, routeSymbols(fi, content)...)
	if fi.Category == "MIGRATION" {
		out = append(out, Symbol{File: fi.Path, Kind: "MIGRATION", Name: path.Base(fi.Path), Metadata: map[string]any{"tables": createdTables(content)}})
	}
	if fi.Category == "SOURCE" && reIntegration.Match(content) {
		hosts := map[string]bool{}
		for _, m := range reIntegration.FindAllString(string(content), 20) {
			hosts[strings.ToLower(m)] = true
		}
		list := make([]string, 0, len(hosts))
		for h := range hosts {
			list = append(list, h)
		}
		sort.Strings(list)
		out = append(out, Symbol{File: fi.Path, Kind: "INTEGRATION", Name: strings.Join(list, ","), Metadata: map[string]any{"hosts": list}})
	}
	return out
}

func classKind(name, bases, file string) string {
	ln := strings.ToLower(name)
	lf := strings.ToLower(file)
	switch {
	case strings.HasSuffix(ln, "controller") || strings.Contains(lf, "/controllers/"):
		return "CONTROLLER"
	case strings.HasSuffix(ln, "service") || strings.Contains(lf, "/services/"):
		return "SERVICE"
	case strings.HasSuffix(ln, "job") || strings.HasSuffix(ln, "worker") || strings.Contains(lf, "/jobs/"):
		return "JOB"
	case strings.Contains(bases, "Model") || strings.Contains(lf, "/models/") || strings.Contains(lf, "/entities/"):
		return "MODEL"
	}
	return "TYPE"
}

func createdTables(content []byte) []string {
	var t []string
	for _, m := range reCreateTable.FindAllSubmatch(content, 100) {
		t = append(t, string(m[1]))
	}
	if t == nil {
		t = []string{}
	}
	return t
}

func regexSymbols(file string, content []byte, fn func(line string, n int) []Symbol) []Symbol {
	var out []Symbol
	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 256<<10), 256<<10)
	n := 0
	for sc.Scan() {
		n++
		out = append(out, fn(sc.Text(), n)...)
		if len(out) > 2000 {
			break
		}
	}
	return out
}

func routeSymbols(fi FileInfo, content []byte) []Symbol {
	if fi.Category != "SOURCE" {
		return nil
	}
	var out []Symbol
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 256<<10), 256<<10)
	for sc.Scan() {
		n++
		line := sc.Text()
		var res [][]string
		switch fi.Language {
		case "Go":
			res = reGoRoute.FindAllStringSubmatch(line, -1)
		case "JavaScript", "TypeScript":
			res = reExpress.FindAllStringSubmatch(line, -1)
		case "PHP":
			res = reLaravel.FindAllStringSubmatch(line, -1)
		case "Python":
			res = rePyRoute.FindAllStringSubmatch(line, -1)
			if res == nil && strings.HasSuffix(fi.Path, "urls.py") {
				for _, m := range reDjangoPath.FindAllStringSubmatch(line, -1) {
					res = append(res, []string{m[0], "PATH", "/" + strings.TrimPrefix(m[1], "/")})
				}
			}
		}
		for _, m := range res {
			method := strings.ToUpper(m[1])
			route := m[2]
			if parts := strings.SplitN(route, " ", 2); len(parts) == 2 && strings.ToUpper(parts[0]) == parts[0] {
				method, route = parts[0], parts[1] // Go 1.22 "GET /path" patterns
			}
			out = append(out, Symbol{File: fi.Path, Kind: "ROUTE", Name: method + " " + route, Signature: strings.TrimSpace(line), LineStart: n, LineEnd: n,
				Metadata: map[string]any{"method": method, "path": route}})
		}
	}
	return out
}

func goSymbols(file string, content []byte) []Symbol {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, content, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var out []Symbol
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			kind, name := "FUNCTION", decl.Name.Name
			if decl.Recv != nil && len(decl.Recv.List) > 0 {
				kind = "METHOD"
				name = recvName(decl.Recv.List[0].Type) + "." + name
			}
			start, end := fset.Position(decl.Pos()).Line, fset.Position(decl.End()).Line
			out = append(out, Symbol{File: file, Kind: kind, Name: name, Signature: goSignature(content, fset, decl), LineStart: start, LineEnd: end})
		case *ast.GenDecl:
			if decl.Tok != token.TYPE {
				continue
			}
			for _, sp := range decl.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok {
					continue
				}
				kind := "TYPE"
				if _, isStruct := ts.Type.(*ast.StructType); isStruct {
					kind = classKind(ts.Name.Name, "", file)
					if kind == "TYPE" && (strings.Contains(file, "/model") || strings.Contains(file, "/domain/")) {
						kind = "MODEL"
					}
				}
				out = append(out, Symbol{File: file, Kind: kind, Name: ts.Name.Name, Signature: "type " + ts.Name.Name,
					LineStart: fset.Position(ts.Pos()).Line, LineEnd: fset.Position(ts.End()).Line})
			}
		}
	}
	return out
}

func recvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvName(t.X)
	case *ast.IndexListExpr:
		return recvName(t.X)
	}
	return "?"
}

func goSignature(content []byte, fset *token.FileSet, d *ast.FuncDecl) string {
	start := fset.Position(d.Pos()).Offset
	end := fset.Position(d.Type.End()).Offset
	if start < 0 || end > len(content) || start >= end {
		return d.Name.Name
	}
	s := strings.Join(strings.Fields(string(content[start:end])), " ")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// DetectFrameworks inspects manifests for well-known frameworks and lists dependencies.
func DetectFrameworks(manifest string, content []byte) (frameworks []string, deps []string) {
	base := path.Base(manifest)
	known := map[string]string{
		"github.com/gin-gonic/gin": "Gin", "github.com/go-chi/chi": "chi", "github.com/labstack/echo": "Echo", "github.com/gofiber/fiber": "Fiber",
		"gorm.io/gorm": "GORM", "github.com/jackc/pgx": "pgx", "github.com/go-telegram-bot-api": "telegram-bot-api",
		"react": "React", "vue": "Vue", "next": "Next.js", "express": "Express", "@nestjs/core": "NestJS", "svelte": "Svelte", "nuxt": "Nuxt", "vite": "Vite",
		"laravel/framework": "Laravel", "symfony/symfony": "Symfony", "django": "Django", "flask": "Flask", "fastapi": "FastAPI", "sqlalchemy": "SQLAlchemy",
		"rails": "Rails", "spring-boot": "Spring Boot",
	}
	add := func(dep string) {
		deps = append(deps, dep)
		for k, v := range known {
			if dep == k || strings.HasPrefix(dep, k+"/") || strings.HasPrefix(dep, k+"@") {
				frameworks = append(frameworks, v)
			}
		}
	}
	switch base {
	case "go.mod":
		inReq := false
		for _, line := range strings.Split(string(content), "\n") {
			l := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(l, "require ("):
				inReq = true
			case inReq && l == ")":
				inReq = false
			case inReq && l != "" && !strings.HasPrefix(l, "//"):
				add(strings.Fields(l)[0])
			case strings.HasPrefix(l, "require ") && !strings.HasSuffix(l, "("):
				if f := strings.Fields(l); len(f) >= 2 {
					add(f[1])
				}
			}
		}
	case "package.json":
		var pj struct {
			Deps    map[string]string `json:"dependencies"`
			DevDeps map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(content, &pj) == nil {
			for d := range pj.Deps {
				add(d)
			}
			for d := range pj.DevDeps {
				add(d)
			}
		}
	case "composer.json":
		var cj struct {
			Require map[string]string `json:"require"`
		}
		if json.Unmarshal(content, &cj) == nil {
			for d := range cj.Require {
				add(d)
			}
		}
	case "requirements.txt":
		for _, line := range strings.Split(string(content), "\n") {
			l := strings.TrimSpace(line)
			if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "-") {
				continue
			}
			name := strings.ToLower(regexp.MustCompile(`[<>=!~\[; ]`).Split(l, 2)[0])
			add(name)
		}
	}
	sort.Strings(deps)
	frameworks = uniq(frameworks)
	return
}

func uniq(x []string) []string {
	sort.Strings(x)
	out := x[:0]
	for i, v := range x {
		if i == 0 || v != x[i-1] {
			out = append(out, v)
		}
	}
	return out
}
