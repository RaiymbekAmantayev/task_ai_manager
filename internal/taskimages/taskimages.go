// Package taskimages keeps the screenshots of tasks while they are open. After a task is closed its
// pictures are an archive that is deleted after KeepClosed.
package taskimages

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/tasks"
)

// KeepClosed is how long the pictures of a closed task stay in the archive.
const KeepClosed = 10 * 24 * time.Hour

type Service struct {
	db    *database.DB
	tasks *tasks.Service
	dir   string
}

func New(db *database.DB, t *tasks.Service, dataDir string) *Service {
	return &Service{db: db, tasks: t, dir: filepath.Join(dataDir, "task-images")}
}

type Image struct {
	ID        uuid.UUID  `db:"id" json:"id"`
	MediaType string     `db:"media_type" json:"media_type"`
	CreatedAt time.Time  `db:"created_at" json:"created_at"`
	DeleteAt  *time.Time `db:"delete_at" json:"delete_at"` // set once the task is closed
}

func (s *Service) path(id uuid.UUID) string { return filepath.Join(s.dir, id.String()) }

// Add stores one picture of a task the actor can see.
func (s *Service) Add(ctx context.Context, taskID uuid.UUID, mediaType string, data []byte) error {
	if _, err := s.tasks.Get(ctx, taskID); err != nil {
		return err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.path(id), data, 0o600); err != nil {
		return err
	}
	_, err = s.db.Q(ctx).Exec(ctx, `INSERT INTO task_images (id, task_id, media_type) VALUES ($1,$2,$3)`, id, taskID, mediaType)
	return err
}

const selectImages = `SELECT i.id, i.media_type, i.created_at, t.closed_at + make_interval(secs => $2) AS delete_at
	FROM task_images i JOIN tasks t ON t.id=i.task_id WHERE i.task_id=$1`

// List returns the pictures of a task.
func (s *Service) List(ctx context.Context, taskID uuid.UUID) ([]Image, error) {
	if _, err := s.tasks.Get(ctx, taskID); err != nil {
		return nil, err
	}
	return database.CollectRows[Image](s.db.Q(ctx).Query(ctx, selectImages+` ORDER BY i.created_at, i.id`, taskID, KeepClosed.Seconds()))
}

// Open returns the content of one picture of a task.
func (s *Service) Open(ctx context.Context, taskID, imageID uuid.UUID) ([]byte, string, error) {
	if _, err := s.tasks.Get(ctx, taskID); err != nil {
		return nil, "", err
	}
	var mediaType string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT media_type FROM task_images WHERE id=$1 AND task_id=$2`, imageID, taskID).Scan(&mediaType); err != nil {
		return nil, "", database.MapError(err)
	}
	data, err := os.ReadFile(s.path(imageID))
	return data, mediaType, err
}

// Cleanup deletes the archive older than KeepClosed and files that lost their record (a removed task).
func (s *Service) Cleanup(ctx context.Context) error {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT i.id FROM task_images i JOIN tasks t ON t.id=i.task_id
		WHERE t.closed_at < now() - make_interval(secs => $1)`, KeepClosed.Seconds())
	if err != nil {
		return err
	}
	var old []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		old = append(old, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range old {
		// The file goes first: if it cannot be removed, the record stays and the job retries.
		if err := os.Remove(s.path(id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM task_images WHERE id=$1`, id); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		id, err := uuid.Parse(e.Name())
		info, ierr := e.Info()
		if err != nil || ierr != nil || time.Since(info.ModTime()) < time.Hour { // may still be being saved
			continue
		}
		var exists bool
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM task_images WHERE id=$1)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			_ = os.Remove(s.path(id))
		}
	}
	return nil
}
