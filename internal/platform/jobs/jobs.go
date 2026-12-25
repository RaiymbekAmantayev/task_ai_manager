// Package jobs implements a PostgreSQL-backed job queue (FOR UPDATE SKIP LOCKED) and a simple scheduler.
package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Handler func(ctx context.Context, payload json.RawMessage) error

type Runner struct {
	db       *database.DB
	log      *slog.Logger
	handlers map[string]Handler
	workerID string
	lease    time.Duration
	mu       sync.RWMutex
	periodic []periodicTask
	stats    Stats
}

type Stats struct {
	mu        sync.Mutex
	Processed int64
	Failed    int64
	LastRunAt time.Time
}

type periodicTask struct {
	name     string
	interval time.Duration
	fn       func(ctx context.Context) error
}

func NewRunner(db *database.DB, log *slog.Logger) *Runner {
	host, _ := os.Hostname()
	return &Runner{db: db, log: log, handlers: map[string]Handler{}, workerID: fmt.Sprintf("%s-%d", host, os.Getpid()), lease: 5 * time.Minute}
}

func (r *Runner) Register(kind string, h Handler) {
	r.mu.Lock()
	r.handlers[kind] = h
	r.mu.Unlock()
}

// Every registers a periodic in-process task.
func (r *Runner) Every(name string, interval time.Duration, fn func(ctx context.Context) error) {
	r.periodic = append(r.periodic, periodicTask{name, interval, fn})
}

// Enqueue inserts a job (in the transaction bound to ctx, if any). A non-empty dedupKey makes it idempotent.
func (r *Runner) Enqueue(ctx context.Context, kind string, payload any, dedupKey string) (uuid.UUID, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return uuid.Nil, err
	}
	var dk *string
	if dedupKey != "" {
		dk = &dedupKey
	}
	var id uuid.UUID
	err = r.db.Q(ctx).QueryRow(ctx, `
		INSERT INTO jobs (kind, payload, dedup_key) VALUES ($1, $2, $3)
		ON CONFLICT (dedup_key) DO UPDATE SET dedup_key = EXCLUDED.dedup_key
		RETURNING id`, kind, b, dk).Scan(&id)
	return id, err
}

func (r *Runner) Snapshot() (processed, failed int64, last time.Time) {
	r.stats.mu.Lock()
	defer r.stats.mu.Unlock()
	return r.stats.Processed, r.stats.Failed, r.stats.LastRunAt
}

// Run processes jobs until ctx is cancelled.
func (r *Runner) Run(ctx context.Context, workers int) {
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.loop(ctx)
		}()
	}
	for _, p := range r.periodic {
		wg.Add(1)
		go func(p periodicTask) {
			defer wg.Done()
			t := time.NewTicker(p.interval)
			defer t.Stop()
			for {
				if err := p.fn(ctx); err != nil && ctx.Err() == nil {
					r.log.Warn("periodic task failed", "task", p.name, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}(p)
	}
	wg.Wait()
}

func (r *Runner) loop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		worked, err := r.processOne(ctx)
		if err != nil && ctx.Err() == nil {
			r.log.Warn("job loop error", "err", err)
		}
		if !worked {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

func (r *Runner) processOne(ctx context.Context) (bool, error) {
	var (
		id       uuid.UUID
		kind     string
		payload  []byte
		attempts int
		maxAtt   int
	)
	// Return expired leases (crashed workers) to the queue.
	_, _ = r.db.Pool.Exec(ctx, `UPDATE jobs SET status='PENDING', locked_until=NULL, locked_by=NULL
		WHERE status='RUNNING' AND locked_until < now()`)
	err := r.db.Pool.QueryRow(ctx, `
		UPDATE jobs SET status='RUNNING', attempts = attempts + 1, locked_until = now() + $1::interval, locked_by = $2
		WHERE id = (SELECT id FROM jobs WHERE status='PENDING' AND run_at <= now()
		            ORDER BY priority, run_at FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, kind, payload, attempts, max_attempts`,
		fmt.Sprintf("%d seconds", int(r.lease.Seconds())), r.workerID).Scan(&id, &kind, &payload, &attempts, &maxAtt)
	if database.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r.mu.RLock()
	h, ok := r.handlers[kind]
	r.mu.RUnlock()
	var runErr error
	if !ok {
		runErr = fmt.Errorf("no handler for job kind %q", kind)
		attempts = maxAtt
	} else {
		jctx, cancel := context.WithTimeout(ctx, r.lease-10*time.Second)
		runErr = safeRun(jctx, h, payload)
		cancel()
	}
	r.stats.mu.Lock()
	r.stats.LastRunAt = time.Now()
	if runErr == nil {
		r.stats.Processed++
	} else {
		r.stats.Failed++
	}
	r.stats.mu.Unlock()

	bg := context.WithoutCancel(ctx)
	if runErr == nil {
		_, err = r.db.Pool.Exec(bg, `UPDATE jobs SET status='SUCCEEDED', finished_at=now(), locked_until=NULL, last_error=NULL WHERE id=$1`, id)
		return true, err
	}
	r.log.Warn("job failed", "job_id", id, "kind", kind, "attempt", attempts, "err", runErr)
	if attempts >= maxAtt {
		_, err = r.db.Pool.Exec(bg, `UPDATE jobs SET status='FAILED', finished_at=now(), locked_until=NULL, last_error=$2 WHERE id=$1`, id, runErr.Error())
		return true, err
	}
	backoff := time.Duration(math.Min(math.Pow(2, float64(attempts))*5, 3600)) * time.Second
	_, err = r.db.Pool.Exec(bg, `UPDATE jobs SET status='PENDING', locked_until=NULL, last_error=$2, run_at = now() + $3::interval WHERE id=$1`,
		id, runErr.Error(), fmt.Sprintf("%d seconds", int(backoff.Seconds())))
	return true, err
}

func safeRun(ctx context.Context, h Handler, payload []byte) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic: %v", rec)
		}
	}()
	return h(ctx, payload)
}
