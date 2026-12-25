// Package devops implements DevOps Diagnostics (spec §19) and the Restricted Executor (spec §18):
// a fixed allowlist of commands, no shell, no SSH, no secrets; validated arguments; read-only by default.
// Docker is reached only through a read-only docker socket proxy over HTTP.
package devops

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/approvals"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
)

const maxOutput = 256 << 10

var reContainer = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

type ArgSpec struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // container | int
	Required bool   `json:"required"`
	Max      int    `json:"max,omitempty"`
}

type Command struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Mutating    bool      `json:"mutating"`
	RiskLevel   string    `json:"risk_level"`
	Args        []ArgSpec `json:"args"`
	run         func(ctx context.Context, s *Service, args map[string]string) (string, error)
}

type Service struct {
	db        *database.DB
	perms     *permissions.Service
	audit     *audit.Service
	approvals *approvals.Service
	dockerURL string
	http      *http.Client
	appHealth func(ctx context.Context) map[string]any
	commands  map[string]*Command
}

func New(db *database.DB, p *permissions.Service, a *audit.Service, ap *approvals.Service, dockerProxyURL string, appHealth func(ctx context.Context) map[string]any) *Service {
	s := &Service{db: db, perms: p, audit: a, approvals: ap, dockerURL: strings.TrimRight(dockerProxyURL, "/"),
		http: &http.Client{Timeout: 15 * time.Second}, appHealth: appHealth, commands: map[string]*Command{}}
	for _, c := range registry() {
		s.commands[c.ID] = c
	}
	return s
}

func registry() []*Command {
	return []*Command{
		{ID: "host.cpu_load", Description: "Load average and CPU count", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			return jsonStr(cpuLoad())
		}},
		{ID: "host.memory", Description: "Memory usage (/proc/meminfo)", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			return jsonStr(memInfo())
		}},
		{ID: "host.disk_usage", Description: "Disk usage of the data volume and root", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			return jsonStr(diskUsage())
		}},
		{ID: "pg.health", Description: "PostgreSQL version, size, connections", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			return jsonStr(s.pgHealth(ctx))
		}},
		{ID: "app.health", Description: "Application health (DB, jobs, Telegram, AI)", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			if s.appHealth == nil {
				return "{}", nil
			}
			return jsonStr(s.appHealth(ctx))
		}},
		{ID: "docker.ps", Description: "List containers (read-only proxy)", RiskLevel: "LOW", run: func(ctx context.Context, s *Service, _ map[string]string) (string, error) {
			return s.docker(ctx, "/containers/json?all=1")
		}},
		{ID: "docker.inspect.health", Description: "Container state and health", RiskLevel: "LOW", Args: []ArgSpec{{Name: "container", Kind: "container", Required: true}},
			run: func(ctx context.Context, s *Service, a map[string]string) (string, error) {
				raw, err := s.docker(ctx, "/containers/"+url.PathEscape(a["container"])+"/json")
				if err != nil {
					return "", err
				}
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) != nil {
					return raw, nil
				}
				return jsonStr(map[string]any{"name": m["Name"], "state": m["State"], "image": asMap(m["Config"])["Image"], "restart_count": m["RestartCount"]})
			}},
		{ID: "docker.logs", Description: "Last lines of container logs (≤500)", RiskLevel: "LOW", Args: []ArgSpec{{Name: "container", Kind: "container", Required: true}, {Name: "tail", Kind: "int", Max: 500}},
			run: func(ctx context.Context, s *Service, a map[string]string) (string, error) {
				tail := a["tail"]
				if tail == "" {
					tail = "200"
				}
				raw, err := s.docker(ctx, "/containers/"+url.PathEscape(a["container"])+"/logs?stdout=1&stderr=1&timestamps=1&tail="+tail)
				if err != nil {
					return "", err
				}
				return stripDockerFrames(raw), nil
			}},
		{ID: "docker.stats", Description: "One-shot container resource usage", RiskLevel: "LOW", Args: []ArgSpec{{Name: "container", Kind: "container", Required: true}},
			run: func(ctx context.Context, s *Service, a map[string]string) (string, error) {
				return s.docker(ctx, "/containers/"+url.PathEscape(a["container"])+"/stats?stream=false")
			}},
		{ID: "docker.restart", Description: "Restart a container (requires approval; proxy must allow it)", Mutating: true, RiskLevel: "HIGH",
			Args: []ArgSpec{{Name: "container", Kind: "container", Required: true}},
			run: func(ctx context.Context, s *Service, a map[string]string) (string, error) {
				return s.dockerPost(ctx, "/containers/"+url.PathEscape(a["container"])+"/restart?t=10")
			}},
	}
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func jsonStr(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), err
}

// Commands lists the allowlist.
func (s *Service) Commands(ctx context.Context) ([]Command, error) {
	if err := s.perms.Require(ctx, permissions.ExecuteDevops, nil); err != nil {
		return nil, err
	}
	out := make([]Command, 0, len(s.commands))
	for _, c := range s.commands {
		cc := *c
		if cc.Args == nil {
			cc.Args = []ArgSpec{}
		}
		out = append(out, cc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Service) validate(c *Command, args map[string]string) (map[string]string, error) {
	clean := map[string]string{}
	allowed := map[string]ArgSpec{}
	for _, a := range c.Args {
		allowed[a.Name] = a
	}
	for k := range args {
		if _, ok := allowed[k]; !ok {
			return nil, apperr.Validation("unknown argument " + k)
		}
	}
	for _, spec := range c.Args {
		v := strings.TrimSpace(args[spec.Name])
		if v == "" {
			if spec.Required {
				return nil, apperr.Validation("argument " + spec.Name + " is required")
			}
			continue
		}
		switch spec.Kind {
		case "container":
			if !reContainer.MatchString(v) {
				return nil, apperr.Validation("invalid container name")
			}
		case "int":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || (spec.Max > 0 && n > spec.Max) {
				return nil, apperr.Validation(fmt.Sprintf("%s must be 1..%d", spec.Name, spec.Max))
			}
		}
		clean[spec.Name] = v
	}
	return clean, nil
}

type Execution struct {
	ID         uuid.UUID       `db:"id" json:"id"`
	ApprovalID *uuid.UUID      `db:"approval_id" json:"approval_id"`
	CommandID  string          `db:"command_id" json:"command_id"`
	Args       json.RawMessage `db:"args" json:"args"`
	StartedAt  time.Time       `db:"started_at" json:"started_at"`
	FinishedAt *time.Time      `db:"finished_at" json:"finished_at"`
	ExitCode   *int            `db:"exit_code" json:"exit_code"`
	Stdout     string          `db:"stdout_redacted" json:"stdout"`
	Stderr     string          `db:"stderr_redacted" json:"stderr"`
	Status     string          `db:"status" json:"status"`
}

type RunResult struct {
	Execution *Execution          `json:"execution,omitempty"`
	Approval  *approvals.Approval `json:"approval,omitempty"`
}

// Run executes a read-only command immediately; a mutating command creates an approval request instead.
func (s *Service) Run(ctx context.Context, commandID string, args map[string]string, approvalID *uuid.UUID) (*RunResult, error) {
	if err := s.perms.Require(ctx, permissions.ExecuteDevops, nil); err != nil {
		return nil, err
	}
	c, ok := s.commands[commandID]
	if !ok {
		s.audit.Denied(ctx, "DENIED", "devops.run", permissions.ExecuteDevops, nil, "command", commandID)
		return nil, apperr.Rule("command_not_allowed", "command is not in the allowlist")
	}
	clean, err := s.validate(c, args)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"command": c.ID, "args": clean}
	if c.Mutating && approvalID == nil {
		a, err := s.approvals.Request(ctx, approvals.RequestInput{ActionType: "devops." + c.ID, RiskLevel: c.RiskLevel, Payload: payload,
			Summary: fmt.Sprintf("DevOps: %s %v", c.ID, clean)})
		if err != nil {
			return nil, err
		}
		return &RunResult{Approval: a}, nil
	}
	argsJSON, _ := json.Marshal(clean)
	var execID uuid.UUID
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO tool_executions (approval_id, command_id, args, requested_by) VALUES ($1,$2,$3,$4) RETURNING id`,
			approvalID, c.ID, argsJSON, actor.From(ctx).UserID).Scan(&execID); err != nil {
			return err
		}
		if c.Mutating {
			if err := s.approvals.Consume(ctx, *approvalID, payload, execID, permissions.ExecuteDevops); err != nil {
				return err
			}
		}
		_, err := s.audit.Log(ctx, "devops.command_started", nil, "tool_execution", execID, map[string]any{"command": c.ID, "args": clean, "approval_id": approvalID})
		return err
	})
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	out, runErr := c.run(rctx, s, clean)
	cancel()
	status, code, stderr := "SUCCEEDED", 0, ""
	if runErr != nil {
		status, code, stderr = "FAILED", 1, runErr.Error()
		if rctx.Err() == context.DeadlineExceeded {
			status = "TIMEOUT"
		}
	}
	if len(out) > maxOutput {
		out = out[:maxOutput] + "\n…[truncated]"
	}
	out = redact.Text(out)
	stderr = redact.Text(stderr)
	if _, err := s.db.Pool.Exec(context.WithoutCancel(ctx), `UPDATE tool_executions SET finished_at=now(), exit_code=$2, stdout_redacted=$3, stderr_redacted=$4, status=$5 WHERE id=$1`,
		execID, code, out, stderr, status); err != nil {
		return nil, err
	}
	e, err := s.Execution(ctx, execID)
	return &RunResult{Execution: e}, err
}

func (s *Service) Execution(ctx context.Context, id uuid.UUID) (*Execution, error) {
	if err := s.perms.Require(ctx, permissions.ExecuteDevops, nil); err != nil {
		return nil, err
	}
	e, err := database.CollectOne[Execution](s.db.Q(ctx).Query(ctx, `SELECT id, approval_id, command_id, args, started_at, finished_at, exit_code, stdout_redacted,
		stderr_redacted, status FROM tool_executions WHERE id=$1`, id))
	if err != nil {
		return nil, database.MapError(err)
	}
	return &e, nil
}

func (s *Service) Executions(ctx context.Context, limit int) ([]Execution, error) {
	if err := s.perms.Require(ctx, permissions.ExecuteDevops, nil); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return database.CollectRows[Execution](s.db.Q(ctx).Query(ctx, `SELECT id, approval_id, command_id, args, started_at, finished_at, exit_code,
		left(stdout_redacted, 2000) AS stdout_redacted, stderr_redacted, status FROM tool_executions ORDER BY started_at DESC LIMIT $1`, limit))
}

// Diagnostics aggregates host, PostgreSQL, Docker and app health with warnings (spec §19).
func (s *Service) Diagnostics(ctx context.Context) (map[string]any, error) {
	if err := s.perms.Require(ctx, permissions.ManageServers, nil); err != nil {
		return nil, err
	}
	res := map[string]any{"collected_at": time.Now().UTC()}
	var warnings []string
	cpu := cpuLoad()
	res["cpu"] = cpu
	if l, ok := cpu["load1"].(float64); ok {
		if n, ok := cpu["cpus"].(int); ok && n > 0 && l > float64(n)*1.5 {
			warnings = append(warnings, fmt.Sprintf("Высокая нагрузка CPU: load1=%.2f при %d CPU", l, n))
		}
	}
	mem := memInfo()
	res["memory"] = mem
	if p, ok := mem["used_percent"].(float64); ok && p > 90 {
		warnings = append(warnings, fmt.Sprintf("Память занята на %.0f%%", p))
	}
	disks := diskUsage()
	res["disk"] = disks
	for _, d := range disks {
		if p, ok := d["used_percent"].(float64); ok && p > 85 {
			warnings = append(warnings, fmt.Sprintf("Диск %v заполнен на %.0f%%", d["path"], p))
		}
	}
	res["postgres"] = s.pgHealth(ctx)
	if s.appHealth != nil {
		res["app"] = s.appHealth(ctx)
	}
	if s.dockerURL != "" {
		raw, err := s.docker(ctx, "/containers/json?all=1")
		if err != nil {
			res["docker"] = map[string]any{"available": false, "error": err.Error()}
			warnings = append(warnings, "Docker proxy недоступен: "+err.Error())
		} else {
			var list []map[string]any
			_ = json.Unmarshal([]byte(raw), &list)
			var cs []map[string]any
			for _, c := range list {
				names := c["Names"]
				state := fmt.Sprint(c["State"])
				status := fmt.Sprint(c["Status"])
				cs = append(cs, map[string]any{"names": names, "image": c["Image"], "state": state, "status": status})
				if state != "running" || strings.Contains(status, "unhealthy") {
					warnings = append(warnings, fmt.Sprintf("Контейнер %v: %s (%s)", names, state, status))
				}
			}
			res["docker"] = map[string]any{"available": true, "containers": cs}
		}
	} else {
		res["docker"] = map[string]any{"available": false, "error": "DOCKER_PROXY_URL is not configured"}
	}
	if warnings == nil {
		warnings = []string{}
	}
	res["warnings"] = warnings
	res["instructions"] = instructions(warnings)
	return res, nil
}

func instructions(w []string) []string {
	var out []string
	for _, x := range w {
		switch {
		case strings.HasPrefix(x, "Диск"):
			out = append(out, "Освободите место: `docker system prune` (осторожно с volumes), очистите старые бэкапы в каталоге backups, проверьте размер логов контейнеров.")
		case strings.HasPrefix(x, "Память"):
			out = append(out, "Проверьте потребление контейнеров (docker.stats), при необходимости ограничьте memory в docker-compose или увеличьте RAM/swap.")
		case strings.HasPrefix(x, "Контейнер"):
			out = append(out, "Посмотрите логи контейнера (docker.logs) и его health (docker.inspect.health); перезапуск — через approval.")
		case strings.HasPrefix(x, "Docker proxy"):
			out = append(out, "Убедитесь, что сервис docker-proxy запущен и DOCKER_PROXY_URL указывает на него.")
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (s *Service) pgHealth(ctx context.Context) map[string]any {
	res := map[string]any{"ok": false}
	var version string
	var size, conns, maxConns int64
	err := s.db.Pool.QueryRow(ctx, `SELECT version(), pg_database_size(current_database()), (SELECT count(*) FROM pg_stat_activity), current_setting('max_connections')::bigint`).
		Scan(&version, &size, &conns, &maxConns)
	if err != nil {
		res["error"] = err.Error()
		return res
	}
	st := s.db.Pool.Stat()
	return map[string]any{"ok": true, "version": version, "database_size_bytes": size, "connections": conns, "max_connections": maxConns,
		"pool": map[string]any{"total": st.TotalConns(), "idle": st.IdleConns(), "acquired": st.AcquiredConns()}}
}

func (s *Service) docker(ctx context.Context, path string) (string, error) {
	if s.dockerURL == "" {
		return "", apperr.Unavailable("docker_unavailable", "DOCKER_PROXY_URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.dockerURL+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxOutput+1))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("docker proxy returned HTTP %d", resp.StatusCode)
	}
	return string(b), nil
}

func (s *Service) dockerPost(ctx context.Context, path string) (string, error) {
	if s.dockerURL == "" {
		return "", apperr.Unavailable("docker_unavailable", "DOCKER_PROXY_URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.dockerURL+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("docker proxy refused the action (HTTP %d); mutating actions are disabled on the read-only proxy", resp.StatusCode)
	}
	return "restarted", nil
}

// stripDockerFrames removes the 8-byte multiplexing headers of the docker logs stream.
func stripDockerFrames(raw string) string {
	b := []byte(raw)
	var out strings.Builder
	for len(b) >= 8 && (b[0] == 1 || b[0] == 2) && b[1] == 0 && b[2] == 0 && b[3] == 0 {
		n := int(b[4])<<24 | int(b[5])<<16 | int(b[6])<<8 | int(b[7])
		if 8+n > len(b) {
			break
		}
		out.Write(b[8 : 8+n])
		b = b[8+n:]
	}
	if out.Len() == 0 {
		return raw
	}
	return out.String()
}

func cpuLoad() map[string]any {
	res := map[string]any{"cpus": numCPU()}
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		res["available"] = false
		return res
	}
	f := strings.Fields(string(b))
	if len(f) >= 3 {
		l1, _ := strconv.ParseFloat(f[0], 64)
		l5, _ := strconv.ParseFloat(f[1], 64)
		l15, _ := strconv.ParseFloat(f[2], 64)
		res["load1"], res["load5"], res["load15"] = l1, l5, l15
	}
	return res
}

func memInfo() map[string]any {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return map[string]any{"available": false}
	}
	defer file.Close()
	vals := map[string]int64{}
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			vals[strings.TrimSuffix(f[0], ":")] = n * 1024
		}
	}
	total, avail := vals["MemTotal"], vals["MemAvailable"]
	res := map[string]any{"total_bytes": total, "available_bytes": avail, "swap_total_bytes": vals["SwapTotal"], "swap_free_bytes": vals["SwapFree"]}
	if total > 0 {
		res["used_percent"] = float64(total-avail) * 100 / float64(total)
	}
	return res
}
