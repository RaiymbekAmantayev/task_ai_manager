package testutil

import (
	"context"
	"testing"

	"github.com/RaiymbekAmantayev/task_ai_manager/migrations"
)

func TestMigrationsApplyAndAreIdempotent(t *testing.T) {
	db := NewDB(t)
	applied, err := db.Migrate(context.Background(), migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 0 {
		t.Fatalf("second run applied %v", applied)
	}
}
