// Package app wires all modules together (composition root) for the server binary and integration tests.
package app

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/approvals"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/audit"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/auth"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/changes"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customerapproval"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/customers"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/devops"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intelligence"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/investigations"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/knowledge"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/notifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/jobs"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/projects"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/requirements"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/secrets"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/serverdb"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/specifications"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/support"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/taskimages"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
)

// Options are the settings the composition root needs.
type Options struct {
	BaseURL         string
	EncryptionKey   []byte
	EncryptionKeyID string
	SessionTTL      int64 // seconds
	CookieSecure    bool
	WebOwnerOnly    bool // only the OWNER may sign in to the dashboard
	DataDir         string
	DockerProxyURL  string
	// AIProvider is nil when AI is disabled; the core works without it (Fallback Mode).
	AIProvider ai.Provider
	AI         ai.Options
	// AppHealth reports application health for DevOps diagnostics (optional).
	AppHealth func(ctx context.Context) map[string]any
}

type App struct {
	DB               *database.DB
	Log              *slog.Logger
	Jobs             *jobs.Runner
	Audit            *audit.Service
	Perms            *permissions.Service
	Secrets          *secrets.Store
	Users            *users.Service
	Auth             *auth.Service
	Notify           *notifications.Service
	Projects         *projects.Service
	Tasks            *tasks.Service
	Customers        *customers.Service
	Specs            *specifications.Service
	Requirements     *requirements.Service
	CustomerApproval *customerapproval.Service
	Investigations   *investigations.Service
	Approvals        *approvals.Service
	Changes          *changes.Service
	DevOps           *devops.Service
	Knowledge        *knowledge.Service
	Intelligence     *intelligence.Service
	AI               *ai.Service
	Support          *support.Service
	ServerDB         *serverdb.Service
	TaskImages       *taskimages.Service
}

func New(db *database.DB, log *slog.Logger, o Options) (*App, error) {
	cipher, err := crypto.NewCipher(o.EncryptionKey, o.EncryptionKeyID)
	if err != nil {
		return nil, err
	}
	a := &App{DB: db, Log: log}
	a.Jobs = jobs.NewRunner(db, log)
	a.Audit = audit.New(db)
	a.Perms = permissions.New(db, a.Audit)
	a.Secrets = secrets.New(db, cipher)
	a.Users = users.New(db, a.Perms, a.Audit)
	a.ServerDB = serverdb.New(db, a.Secrets, a.Perms, a.Audit)
	a.Notify = notifications.New(db, log, o.BaseURL)
	a.Auth = auth.New(db, a.Users, a.Audit, nil, durationSeconds(o.SessionTTL), o.CookieSecure, o.BaseURL)
	a.Auth.OwnerOnly = o.WebOwnerOnly
	a.Projects = projects.New(db, a.Perms, a.Audit, a.Secrets)
	a.Tasks = tasks.New(db, a.Perms, a.Audit, a.Projects, a.Notify)
	a.TaskImages = taskimages.New(db, a.Tasks, o.DataDir)
	a.Customers = customers.New(db, a.Perms, a.Audit)
	a.Specs = specifications.New(db, a.Perms, a.Audit, a.Notify)
	a.Specs.RecordTaskEvent = a.Tasks.RecordEvent
	a.Requirements = requirements.New(db, a.Perms, a.Audit, a.Notify, a.Specs, a.Tasks)
	a.CustomerApproval = customerapproval.New(db, log, a.Perms, a.Audit, a.Notify, a.Specs, a.Customers, o.BaseURL)
	a.CustomerApproval.RecordTaskEvent = a.Tasks.RecordEvent
	a.Investigations = investigations.New(db, log, a.Perms, a.Audit, a.Notify, a.Secrets, a.Jobs, a.Tasks)
	a.Approvals = approvals.New(db, a.Perms, a.Audit, a.Notify)
	a.Changes = changes.New(db, a.Perms, a.Audit, a.Notify, a.Approvals, a.Projects)
	a.Changes.RecordTaskEvent = a.Tasks.RecordEvent
	appHealth := o.AppHealth
	if appHealth == nil {
		appHealth = func(ctx context.Context) map[string]any { return map[string]any{"status": "ok"} }
	}
	a.DevOps = devops.New(db, a.Perms, a.Audit, a.Approvals, o.DockerProxyURL, appHealth)
	a.Knowledge = knowledge.New(db, a.Perms, a.Audit)
	dataDir := o.DataDir
	if dataDir == "" {
		dataDir = "./data"
	}
	a.Intelligence = intelligence.New(db, log, a.Perms, a.Audit, a.Projects, a.Knowledge, a.Jobs, dataDir)
	a.AI = ai.New(db, log, a.Perms, a.Audit, a.Notify, o.AIProvider, o.AI)
	a.AI.Hooks = ai.Hooks{
		ApplySpecSections: a.Specs.SetSectionsAI,
		AddHypothesis: func(ctx context.Context, invID uuid.UUID, statement string, rootCause bool) error {
			_, err := a.Investigations.AddHypothesis(ctx, invID, statement, rootCause, true)
			return err
		},
		RecordTaskEvent: a.Tasks.RecordEvent,
	}
	a.Tasks.AIAvailable = a.AI.Available
	a.Support = support.New(db, log, a.Perms, a.Audit, a.Notify, a.AI)
	return a, nil
}

// RegisterJobs registers periodic maintenance jobs.
func (a *App) RegisterJobs() {
	a.Jobs.Every("notifications.dispatch", seconds(5), a.Notify.Dispatch)
	a.Jobs.Every("auth.cleanup", seconds(3600), a.Auth.Cleanup)
	a.Jobs.Every("customer_approval.expire", seconds(300), a.CustomerApproval.ExpireDue)
	a.Jobs.Every("approvals.expire", seconds(300), a.Approvals.ExpireDue)
	a.Jobs.Every("task_images.cleanup", seconds(3600), a.TaskImages.Cleanup)
	a.Jobs.Every("repositories.sync", seconds(600), a.Intelligence.SyncDue) // each source every intelligence.SyncEvery
	a.Jobs.Every("ai.queue", seconds(3), a.AI.ProcessQueue)
	a.Jobs.Every("ai.reservations", seconds(600), a.AI.ExpireReservations)
}
