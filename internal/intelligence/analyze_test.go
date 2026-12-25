package intelligence

import (
	"slices"
	"testing"
)

func TestClassifyExcludesSecrets(t *testing.T) {
	for _, p := range []string{".env", "config/.env.production", "certs/server.key", "id_rsa", "secrets/credentials.json"} {
		if c := Classify(p, 10).Category; c != "EXCLUDED_SECRET" {
			t.Errorf("%s: %s", p, c)
		}
	}
	cases := map[string]string{"go.mod": "MANIFEST", "db/migrations/0001_init.sql": "MIGRATION", "internal/x/x_test.go": "TEST", "README.md": "DOC",
		"docker-compose.yml": "CONFIG", "internal/api/server.go": "SOURCE", "web/src/App.tsx": "SOURCE"}
	for p, want := range cases {
		if got := Classify(p, 10).Category; got != want {
			t.Errorf("%s: got %s want %s", p, got, want)
		}
	}
}

func TestGoSymbolsAndRoutes(t *testing.T) {
	src := []byte(`package api
type UserService struct{}
func (s *UserService) Get(id int) (string, error) { return "", nil }
func Routes(r Router) {
	r.Get("/api/users/{id}", h)
	mux.HandleFunc("POST /api/orders", h)
}
`)
	syms := ExtractSymbols(Classify("internal/api/routes.go", int64(len(src))), src)
	var names []string
	for _, s := range syms {
		names = append(names, s.Kind+":"+s.Name)
	}
	for _, want := range []string{"SERVICE:UserService", "METHOD:UserService.Get", "FUNCTION:Routes", "ROUTE:GET /api/users/{id}", "ROUTE:POST /api/orders"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing %s in %v", want, names)
		}
	}
}

func TestDetectFrameworks(t *testing.T) {
	fw, deps := DetectFrameworks("package.json", []byte(`{"dependencies":{"react":"^19","express":"^5"},"devDependencies":{"vite":"^7"}}`))
	if !slices.Contains(fw, "React") || !slices.Contains(fw, "Express") || len(deps) != 3 {
		t.Fatalf("fw=%v deps=%v", fw, deps)
	}
	fw, _ = DetectFrameworks("go.mod", []byte("module x\n\nrequire (\n\tgithub.com/go-chi/chi/v5 v5.0.0\n\tgithub.com/jackc/pgx/v5 v5.0.0\n)\n"))
	if !slices.Contains(fw, "chi") || !slices.Contains(fw, "pgx") {
		t.Fatalf("go fw=%v", fw)
	}
}
