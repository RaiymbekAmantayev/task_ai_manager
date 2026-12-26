// Package serverdb reads real records from the databases of the company's servers while a case is
// investigated. The system holds only its own SSH key; on the server that key can start nothing but a
// fixed lookup script, which uses a database user limited to SELECT. No passwords of the server or of
// the database ever reach the system.
package serverdb

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/sshutil"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/secrets"
)

//go:embed scripts
var scripts embed.FS

const (
	sshUser   = "pam-db"
	maxOutput = 200_000
	timeout   = 30 * time.Second
)

type kind struct {
	title, service, dbName string
	dbPort                 int
}

var kinds = map[string]kind{
	"ltcbot":     {title: "База Telegram-бота LTC", service: "hollibot", dbName: "hollibot", dbPort: 3306},
	"attendance": {title: "База кабинета преподавателя", service: "ltc-cabinet-node", dbName: "ltc_attendance", dbPort: 3307},
}

type Service struct {
	db      *database.DB
	secrets *secrets.Store
	perms   *permissions.Service
	audit   *audit.Service
}

func New(db *database.DB, sec *secrets.Store, perms *permissions.Service, au *audit.Service) *Service {
	return &Service{db: db, secrets: sec, perms: perms, audit: au}
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9.\-]{1,253}$`)

// Add registers a server database of a project and returns the script the owner runs on that server.
// Running it again keeps the same key and only updates the address.
func (s *Service) Add(ctx context.Context, projectKey, kindName, host string, port int) (string, error) {
	k, ok := kinds[kindName]
	if !ok {
		return "", errors.New("kind must be ltcbot or attendance")
	}
	if !hostRe.MatchString(host) || port < 1 || port > 65535 {
		return "", errors.New("invalid host or port")
	}
	var public string
	err := s.db.WithTx(ctx, func(ctx context.Context) error {
		var pid uuid.UUID
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM projects WHERE key=$1`, projectKey).Scan(&pid); err != nil {
			return fmt.Errorf("project %s: %w", projectKey, database.MapError(err))
		}
		// Another address means another server: forget its pinned key.
		err := s.db.Q(ctx).QueryRow(ctx, `UPDATE server_databases SET host=$3, port=$4,
			host_key = CASE WHEN host=$3 AND port=$4 THEN host_key END
			WHERE project_id=$1 AND kind=$2 RETURNING public_key`, pid, kindName, host, port).Scan(&public)
		if err == nil {
			return nil
		}
		private, pub, err := sshutil.GenerateKey("pam-db-" + kindName)
		if err != nil {
			return err
		}
		public = pub
		secretID, err := s.secrets.Put(ctx, "SERVER_DB", kindName, private)
		if err != nil {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO server_databases (project_id, kind, host, port, secret_id, public_key)
			VALUES ($1,$2,$3,$4,$5,$6)`, pid, kindName, host, port, secretID, public); err != nil {
			return err
		}
		_, err = s.audit.Log(ctx, "server_db.added", &pid, "project", pid, map[string]any{"kind": kindName, "host": host})
		return err
	})
	if err != nil {
		return "", err
	}
	return script(k, kindName, public)
}

// script fills the setup template for one kind of database.
func script(k kind, kindName, public string) (string, error) {
	read := func(name string) (string, error) {
		b, err := scripts.ReadFile("scripts/" + name)
		return strings.ReplaceAll(string(b), "\r\n", "\n"), err
	}
	var parts [5]string
	for i, name := range []string{"setup.sh", "lookup-common.js", "lookup-" + kindName + ".js", "mysql-" + kindName + ".sh", "grants-" + kindName + ".sql"} {
		text, err := read(name)
		if err != nil {
			return "", err
		}
		parts[i] = strings.TrimSpace(text)
	}
	return strings.NewReplacer(
		"__SERVICE__", k.service, "__DB_NAME__", k.dbName, "__DB_PORT__", strconv.Itoa(k.dbPort),
		"__MYSQL__", parts[3], "__LOOKUP__", parts[1]+"\n\n"+parts[2], "__SQL__", parts[4], "__PUBKEY__", public,
	).Replace(parts[0]) + "\n", nil
}

// Query is what to look for. Phones are 10 digits without the country code.
type Query struct {
	Phones []string `json:"phones,omitempty"`
	Names  []string `json:"names,omitempty"`
}

// Result is what one server database answered.
type Result struct {
	ProjectID uuid.UUID
	Title     string
	Text      string
	Err       error
}

type row struct {
	ID        uuid.UUID `db:"id"`
	ProjectID uuid.UUID `db:"project_id"`
	Kind      string    `db:"kind"`
	Host      string    `db:"host"`
	Port      int       `db:"port"`
	SecretID  uuid.UUID `db:"secret_id"`
	HostKey   *string   `db:"host_key"`
}

// Lookup asks the server databases of the given projects, in the order of the projects. A database that
// cannot be read is returned with Err, so the answer never claims it holds nothing.
func (s *Service) Lookup(ctx context.Context, projectIDs []uuid.UUID, q Query) ([]Result, error) {
	rows, err := database.CollectRows[row](s.db.Q(ctx).Query(ctx,
		`SELECT id, project_id, kind, host, port, secret_id, host_key FROM server_databases WHERE project_id = ANY($1)`, projectIDs))
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return slices.Index(projectIDs, rows[i].ProjectID) < slices.Index(projectIDs, rows[j].ProjectID)
	})
	input, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, r := range rows {
		if ok, _ := s.perms.Has(ctx, permissions.CreateInvestigation, &r.ProjectID); !ok {
			continue
		}
		res := Result{ProjectID: r.ProjectID, Title: kinds[r.Kind].title}
		res.Text, res.Err = s.run(ctx, r, input)
		_, _ = s.audit.Log(ctx, "investigation.server_db_lookup", &r.ProjectID, "project", r.ProjectID,
			map[string]any{"kind": r.Kind, "ok": res.Err == nil})
		out = append(out, res)
	}
	return out, nil
}

type limited struct{ buf bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > maxOutput {
		return 0, errors.New("answer too large")
	}
	return l.buf.Write(p)
}

func (s *Service) run(ctx context.Context, r row, input []byte) (string, error) {
	private, err := s.secrets.Get(ctx, r.SecretID)
	if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	seen := ""
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: sshUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(key)
			if r.HostKey != nil && *r.HostKey != seen {
				return errors.New("server key changed since the first connection")
			}
			return nil
		},
	})
	if err != nil {
		return "", err
	}
	client := ssh.NewClient(sc, chans, reqs)
	defer client.Close()
	if r.HostKey == nil {
		if _, err := s.db.Q(ctx).Exec(ctx, `UPDATE server_databases SET host_key=$2 WHERE id=$1 AND host_key IS NULL`, r.ID, seen); err != nil {
			return "", err
		}
	}
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	var stdout, stderr limited
	session.Stdin, session.Stdout, session.Stderr = bytes.NewReader(input), &stdout, &stderr
	// The server runs the lookup script whatever command is asked for.
	if err := session.Run("lookup"); err != nil {
		msg, _ := io.ReadAll(io.LimitReader(&stderr.buf, 200))
		return "", fmt.Errorf("lookup: %w %s", err, msg)
	}
	return render(stdout.buf.Bytes())
}

// render turns the JSON sections into compact lines for the AI.
func render(raw []byte) (string, error) {
	var sections map[string][]map[string]any
	if err := json.Unmarshal(raw, &sections); err != nil {
		return "", err
	}
	names := make([]string, 0, len(sections))
	for n := range sections {
		names = append(names, n)
	}
	// Records about the named people come before the general lists.
	sort.Slice(names, func(i, j int) bool {
		a, b := general(names[i]), general(names[j])
		if a != b {
			return b
		}
		return names[i] < names[j]
	})
	var sb strings.Builder
	for _, n := range names {
		if len(sections[n]) == 0 {
			continue
		}
		sb.WriteString(n + ":\n")
		for _, rec := range sections[n] {
			line, _ := json.Marshal(rec)
			sb.WriteString("  " + string(line) + "\n")
		}
	}
	if sb.Len() == 0 {
		return "Записей не найдено.\n", nil
	}
	return sb.String(), nil
}

func general(section string) bool {
	for _, p := range []string{"Последние", "Синхронизация", "Отметки, не дошедшие", "Запросы на исправление, ждущие"} {
		if strings.HasPrefix(section, p) {
			return true
		}
	}
	return false
}
