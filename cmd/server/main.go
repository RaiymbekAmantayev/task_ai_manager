// Command server runs the Personal AI Development Manager (HTTP API + dashboard, Telegram bot,
// background workers) and provides administrative subcommands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Asia/Almaty and other zones without OS tzdata (distroless image)

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/api"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/app"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/intake"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/config"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/logging"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/serverdb"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/telegram"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/users"
	"github.com/RaiymbekAmantayev/task_ai_manager/migrations"
)

var version = "dev"

const usage = `Usage: server <command> [flags]

Commands:
  serve             run HTTP API, dashboard, Telegram bot and workers (default)
  migrate           apply database migrations and exit
  bootstrap-owner   create the single OWNER: --telegram-id N --name "Name"
  login-link        print a one-time dashboard login link: [--telegram-id N] (default: OWNER)
  create-invite     create an invitation: --role DEVELOPER --name "Name" [--telegram-id N]
  check-telegram    verify the bot token (getMe) and print the bot username
  server-db-add     let investigations read a server database; prints the setup script for that server:
                    --project KEY --kind ltcbot|attendance --host HOST [--port 22]
  server-db-check   connect to every configured server database and report whether it answers
  version           print version
`

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "migrate":
		err = withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
			applied, err := db.Migrate(ctx, migrations.FS)
			if err != nil {
				return err
			}
			fmt.Printf("applied %d migration(s): %v\n", len(applied), applied)
			return nil
		})
	case "bootstrap-owner":
		err = bootstrapOwner(args)
	case "login-link":
		err = loginLink(args)
	case "create-invite":
		err = createInvite(args)
	case "server-db-add":
		err = serverDBAdd(args)
	case "server-db-check":
		err = serverDBCheck()
	case "check-telegram":
		err = checkTelegram()
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func withDB(fn func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logging.New(os.Stderr, cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(ctx, cfg, db, log)
}

func buildApp(cfg *config.Config, db *database.DB, log *slog.Logger) (*app.App, error) {
	var provider ai.Provider
	if cfg.AI.Enabled {
		switch cfg.AI.Provider {
		case "mock":
			provider = ai.NewMock()
		case "anthropic":
			provider = ai.NewAnthropic(cfg.AI.AnthropicAPIKey)
		}
	}
	return app.New(db, log, app.Options{
		BaseURL:         cfg.BaseURL,
		EncryptionKey:   cfg.EncryptionKey,
		EncryptionKeyID: cfg.EncryptionKeyID,
		SessionTTL:      int64(cfg.SessionTTL.Seconds()),
		CookieSecure:    cfg.CookieSecure,
		WebOwnerOnly:    cfg.WebOwnerOnly,
		DataDir:         cfg.DataDir,
		DockerProxyURL:  cfg.DockerProxyURL,
		AIProvider:      provider,
		AI: ai.Options{Enabled: cfg.AI.Enabled, DisabledReason: cfg.AI.DisabledReason, DefaultModel: cfg.AI.DefaultModel,
			ComplexModel: cfg.AI.ComplexModel, MonthlyBudgetUSD: cfg.AI.MonthlyBudgetUSD, DailyBudgetUSD: cfg.AI.DailyBudgetUSD},
	})
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logging.New(os.Stdout, cfg.LogLevel)
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	octx, cancel := context.WithTimeout(ctx, 30*time.Second)
	db, err := database.Open(octx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer db.Close()
	if os.Getenv("AUTO_MIGRATE") != "false" {
		mctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		applied, err := db.Migrate(mctx, migrations.FS)
		cancel()
		if err != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		if len(applied) > 0 {
			log.Info("migrations applied", "count", len(applied), "versions", applied)
		}
	}

	a, err := buildApp(cfg, db, log)
	if err != nil {
		return err
	}
	sys := actor.System(ctx)
	if err := a.AI.Init(sys); err != nil {
		log.Warn("AI init failed; AI stays unavailable", "err", err)
	}
	if cfg.OwnerTelegramID != 0 {
		if u, created, err := a.Users.BootstrapOwner(sys, cfg.OwnerTelegramID, cfg.OwnerName); err != nil {
			log.Warn("owner bootstrap skipped", "err", err)
		} else if created {
			log.Info("OWNER created", "user_id", u.ID)
		}
	}

	var bot *telegram.Bot
	if cfg.TelegramEnabled {
		in := intake.New(db, a.AI)
		in.DataDir = cfg.DataDir
		bot = telegram.New(telegram.NewClient(cfg.TelegramBotToken, cfg.TelegramAPIBase), telegram.Deps{
			DB: db, Log: log, Audit: a.Audit, Perms: a.Perms, Users: a.Users, Auth: a.Auth, Projects: a.Projects, Tasks: a.Tasks,
			CustomerApproval: a.CustomerApproval, Approvals: a.Approvals, AI: a.AI, Support: a.Support,
			Intake: in, Requirements: a.Requirements, Investigations: a.Investigations, ServerDB: a.ServerDB, TaskImages: a.TaskImages,
			BaseURL: cfg.BaseURL})
		ictx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := bot.Init(ictx)
		cancel()
		if err != nil {
			// The core keeps working without Telegram (login via `server login-link`).
			log.Error("telegram disabled: bot initialisation failed", "err", err)
			bot = nil
		} else {
			a.Auth.SetMessenger(bot)
			a.Notify.SetSender(bot)
			a.CustomerApproval.SetMessenger(bot)
			a.Support.SetSender(bot)
			log.Info("telegram bot connected", "username", bot.Username())
			go bot.Run(ctx)
		}
	}

	a.RegisterJobs()
	jobsDone := make(chan struct{})
	go func() { a.Jobs.Run(ctx, 2); close(jobsDone) }()

	var botInfo api.BotInfo
	if bot != nil {
		botInfo = bot
	}
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api.New(a, log, api.Config{StaticDir: cfg.StaticDir, Version: version, Bot: botInfo}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", cfg.HTTPAddr, "base_url", cfg.BaseURL, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	select {
	case <-jobsDone:
	case <-sctx.Done():
	}
	return nil
}

func ownerCtx(ctx context.Context, db *database.DB) (context.Context, *users.User, error) {
	var tg *int64
	var u users.User
	err := db.Pool.QueryRow(ctx, `SELECT id, display_name, role, telegram_id FROM users WHERE role='OWNER' AND status='ACTIVE'`).
		Scan(&u.ID, &u.DisplayName, &u.Role, &tg)
	if err != nil {
		return nil, nil, errors.New("no active OWNER: run `server bootstrap-owner` or set OWNER_TELEGRAM_ID")
	}
	u.TelegramID = tg
	a := &actor.Actor{Kind: actor.KindUser, UserID: u.ID, Role: u.Role, Name: u.DisplayName, Channel: actor.ChannelCLI}
	return actor.With(ctx, a), &u, nil
}

func bootstrapOwner(args []string) error {
	fs := flag.NewFlagSet("bootstrap-owner", flag.ExitOnError)
	tg := fs.Int64("telegram-id", 0, "OWNER Telegram user id")
	name := fs.String("name", "Owner", "display name")
	_ = fs.Parse(args)
	if *tg <= 0 {
		return errors.New("--telegram-id is required (the bot shows your id on /start)")
	}
	return withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
		if _, err := db.Migrate(ctx, migrations.FS); err != nil {
			return err
		}
		a, err := buildApp(cfg, db, log)
		if err != nil {
			return err
		}
		u, created, err := a.Users.BootstrapOwner(actor.System(ctx), *tg, *name)
		if err != nil {
			return err
		}
		fmt.Printf("owner %s (created=%v)\n", u.ID, created)
		return nil
	})
}

func loginLink(args []string) error {
	fs := flag.NewFlagSet("login-link", flag.ExitOnError)
	tg := fs.Int64("telegram-id", 0, "user Telegram id (default: OWNER)")
	_ = fs.Parse(args)
	return withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
		a, err := buildApp(cfg, db, log)
		if err != nil {
			return err
		}
		sys := actor.System(ctx)
		var uid = (*users.User)(nil)
		if *tg != 0 {
			uid, err = a.Users.ByTelegramID(sys, *tg)
			if err != nil {
				return errors.New("user not found")
			}
		} else {
			_, uid, err = ownerCtx(ctx, db)
			if err != nil {
				return err
			}
		}
		link, err := a.Auth.CreateLoginLink(sys, uid.ID, 15*time.Minute)
		if err != nil {
			return err
		}
		if _, err := a.Audit.Log(actor.With(ctx, &actor.Actor{Kind: actor.KindSystem, Channel: actor.ChannelCLI}), "auth.login_link_cli", nil, "user", uid.ID, nil); err != nil {
			return err
		}
		fmt.Println("One-time login link (valid 15 minutes):")
		fmt.Println(link)
		return nil
	})
}

func serverDBAdd(args []string) error {
	fs := flag.NewFlagSet("server-db-add", flag.ExitOnError)
	project := fs.String("project", "", "project key")
	kind := fs.String("kind", "", "ltcbot | attendance")
	host := fs.String("host", "", "server address")
	port := fs.Int("port", 22, "SSH port")
	_ = fs.Parse(args)
	return withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
		if _, err := db.Migrate(ctx, migrations.FS); err != nil {
			return err
		}
		a, err := buildApp(cfg, db, log)
		if err != nil {
			return err
		}
		octx, _, err := ownerCtx(ctx, db)
		if err != nil {
			return err
		}
		script, err := a.ServerDB.Add(octx, *project, *kind, *host, *port)
		if err != nil {
			return err
		}
		fmt.Print(script)
		return nil
	})
}

// serverDBCheck reports only whether each database answers: records are not printed.
func serverDBCheck() error {
	return withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
		a, err := buildApp(cfg, db, log)
		if err != nil {
			return err
		}
		octx, _, err := ownerCtx(ctx, db)
		if err != nil {
			return err
		}
		list, err := a.Projects.List(octx, "ACTIVE")
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, 0, len(list))
		for _, p := range list {
			ids = append(ids, p.ID)
		}
		results, err := a.ServerDB.Lookup(octx, ids, serverdb.Query{})
		if err != nil {
			return err
		}
		for _, r := range results {
			if r.Err != nil {
				fmt.Printf("%s: ERROR %v\n", r.Title, r.Err)
				continue
			}
			fmt.Printf("%s: OK (%d lines)\n", r.Title, strings.Count(r.Text, "\n"))
		}
		return nil
	})
}

func createInvite(args []string) error {
	fs := flag.NewFlagSet("create-invite", flag.ExitOnError)
	role := fs.String("role", "DEVELOPER", "ADMIN | DEVELOPER | REPORTER | VIEWER")
	name := fs.String("name", "", "display name")
	tg := fs.Int64("telegram-id", 0, "intended Telegram id (optional)")
	_ = fs.Parse(args)
	return withDB(func(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) error {
		a, err := buildApp(cfg, db, log)
		if err != nil {
			return err
		}
		octx, _, err := ownerCtx(ctx, db)
		if err != nil {
			return err
		}
		in := users.InvitationInput{Role: *role, DisplayName: *name}
		if *tg != 0 {
			in.IntendedTelegramID = tg
		}
		inv, token, err := a.Users.CreateInvitation(octx, in)
		if err != nil {
			return err
		}
		fmt.Printf("invitation %s (expires %s)\n", inv.ID, inv.ExpiresAt.Format(time.RFC3339))
		fmt.Println("Send this to the person; they open the bot and send:")
		fmt.Println("/start inv_" + token)
		if cfg.TelegramEnabled {
			if me, err := telegram.NewClient(cfg.TelegramBotToken, cfg.TelegramAPIBase).GetMe(ctx); err == nil {
				fmt.Println("or open: https://t.me/" + me.Username + "?start=inv_" + token)
			}
		}
		return nil
	})
}

func checkTelegram() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.TelegramBotToken == "" {
		return errors.New("TELEGRAM_BOT_TOKEN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	me, err := telegram.NewClient(cfg.TelegramBotToken, cfg.TelegramAPIBase).GetMe(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("bot ok: @%s (id %s)\n", me.Username, strconv.FormatInt(me.ID, 10))
	return nil
}
