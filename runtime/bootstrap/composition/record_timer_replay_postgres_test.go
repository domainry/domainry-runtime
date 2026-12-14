package composition

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/jackc/pgx/v5"
)

func TestRecordTimerRetriesReplaySafeActionInPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("RUNTIME_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("RUNTIME_POSTGRES_TEST_DSN is not configured")
	}
	testRecordTimerRetriesReplaySafeAction(t, func(t *testing.T, _ string) config.Config {
		schema := strings.ToLower("timer_replay_" + rand.Text())
		admin, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatalf("connect PostgreSQL cleanup session: %v", err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			defer admin.Close(ctx)
			// Runtime creates the isolated schema. The ORM has no schema-drop
			// operation for removing a test namespace and all of its fixtures.
			if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
				t.Errorf("drop PostgreSQL test schema: %v", err)
			}
		})
		return config.Config{
			DatabaseDriver:        "postgres",
			DatabaseDSN:           dsn,
			DatabaseSchema:        schema,
			DatabaseMigrationMode: "apply",
		}
	})
}
