package publication_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-foundation/worker"
	app "github.com/domainry/domainry-runtime/runtime/application/publicationhandoff"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	outbox "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/publicationhandoff"
)

const checkpoint = "publication-receiver-synced"

type crashPoint struct{ completed int }

func (p *crashPoint) Check(_ context.Context, point worker.FaultPoint) error {
	if point == worker.FaultWorkerBeforeComplete {
		p.completed++
		if p.completed == crashOn {
			fmt.Println(checkpoint)
			// The parent kills this test binary while the worker still owns
			// the lease. EOF also releases the child if the parent exits.
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(2)
		}
	}
	return nil
}

func runUntilCrash(t *testing.T, dir string) {
	db := openStore(t, dir)
	defer db.Close()
	service := app.NewPublicationHandoffApplicationService(app.Dependencies{
		Repository: outbox.NewPublicationStore(db), WorkerRepository: outbox.NewWorkerStore(db),
		Delivery: openReceiver(t, dir), Worker: worker.Dependencies{WorkerID: "original", Faults: &crashPoint{}},
	})
	<-service.StartWorker(t.Context(), time.Second, 1)
	t.Fatal("worker stopped before fault")
}

func interrupt(t *testing.T, dir string) time.Time {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestSQLitePublicationRecovery$")
	cmd.Env = append(os.Environ(), "DOMAINRY_TEST_OUTBOX_CHILD="+dir)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		if scanner.Text() != checkpoint {
			t.Log(scanner.Text())
			continue
		}
		at := time.Now()
		killErr := cmd.Process.Kill()
		waitErr := cmd.Wait()
		var exit *exec.ExitError
		if killErr != nil || !errors.As(waitErr, &exit) || ctx.Err() != nil {
			t.Fatalf("expected forced child exit, kill=%v wait=%v ctx=%v", killErr, waitErr, ctx.Err())
		}
		return at
	}
	t.Fatalf("worker never reached durable receiver: read=%v wait=%v", scanner.Err(), cmd.Wait())
	return time.Time{}
}

type offsetClock struct{ delta time.Duration }

func (c offsetClock) Now() time.Time { return time.Now().UTC().Add(c.delta) }

type completions struct {
	outbox.WorkerStore
	accepted chan string
}

func (c completions) UpdateOutboxStatus(ctx context.Context, tenant, id, owner string, token int64, status, ref, detail, now string) (publicationmodel.Message, error) {
	row, err := c.WorkerStore.UpdateOutboxStatus(ctx, tenant, id, owner, token, status, ref, detail, now)
	if err == nil && row.Status == "accepted" {
		c.accepted <- id
	}
	return row, err
}

func TestSQLitePublicationRecovery(t *testing.T) {
	if child := os.Getenv("DOMAINRY_TEST_OUTBOX_CHILD"); child != "" {
		runUntilCrash(t, child)
		return
	}
	dir := t.TempDir()
	started := time.Now()
	load := produce(t, dir)
	if load.Errors > 0 {
		t.Fatalf("load failed: %+v", load)
	}
	killed := interrupt(t, dir)
	t.Log("worker process interrupted after durable delivery, reopening the same SQLite database")
	journal := readEffects(t, dir)
	if len(journal) != crashOn {
		t.Fatalf("effects at crash=%d", len(journal))
	}
	served := map[string]bool{}
	for _, entry := range journal[:tenants] {
		served[entry.TenantID] = true
	}
	if len(served) != tenants {
		t.Fatalf("first %d slots only served %v", tenants, served)
	}

	db := openStore(t, dir)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	store := outbox.NewPublicationStore(db)
	interrupted := journal[crashOn-1]
	row, found, err := store.GetOutbox(t.Context(), interrupted.TenantID, interrupted.MessageID)
	if err != nil || !found || row.Status != "sending" || row.LeaseOwner != "original" || row.FencingToken != 1 {
		t.Fatalf("wrong crash window: %+v %v", row, err)
	}
	expires, err := time.Parse(time.RFC3339Nano, row.LeaseExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	recorder := completions{outbox.NewWorkerStore(db), make(chan string, messages)}
	if _, claimed, err := recorder.ClaimOutbox(t.Context(), row.TenantID, row.MessageID, "early", time.Now().UTC().Format(time.RFC3339)); err != nil || claimed {
		t.Fatalf("claim before lease expiry: claimed=%v err=%v", claimed, err)
	}
	provider := openReceiver(t, dir)
	realLease := os.Getenv("RUNTIME_SQLITE_REAL_LEASE") == "1"
	deps := worker.Dependencies{WorkerID: "restarted"}
	if !realLease {
		deps.Clock = offsetClock{time.Until(expires) + time.Second}
	}
	service := app.NewPublicationHandoffApplicationService(app.Dependencies{
		Repository: store, WorkerRepository: recorder, Delivery: provider, Worker: deps,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := service.StartWorker(ctx, time.Second, recoverySlots)
	defer func() { cancel(); <-done }()
	// The 30s fallback poll must not be necessary to drain runnable rows.
	remaining := messages - len(journal)
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()
	var drained time.Duration
	reclaimed := false
	for remaining > 0 || !reclaimed {
		select {
		case id := <-recorder.accepted:
			if id == row.MessageID {
				if realLease && time.Now().Before(expires) {
					t.Fatal("worker ignored active lease")
				}
				reclaimed = true
			} else {
				remaining--
				if remaining == 0 {
					drained = time.Since(killed)
					if realLease && !reclaimed {
						t.Logf("runnable backlog drained in %v, waiting for the original lease to expire", drained)
						timeout.Reset(time.Until(expires) + time.Minute)
					}
				}
			}
		case <-timeout.C:
			t.Fatalf("recovery stalled: queued=%d reclaimed=%v", remaining, reclaimed)
		case <-done:
			t.Fatal("recovery worker stopped early")
		}
	}
	recovered := time.Since(killed)
	cancel()
	<-done
	if _, err := recorder.UpdateOutboxStatus(t.Context(), row.TenantID, row.MessageID, row.LeaseOwner, row.FencingToken, "failed", "", "stale", time.Now().UTC().Format(time.RFC3339)); !mutation.IsMutationConflict(err, mutation.MutationConflictLeaseLost) {
		t.Fatalf("stale lease rejection: %v", err)
	}
	result := reconcile(t, db, dir, row.MessageID)
	result.Replayed = provider.replays
	if result.Accepted != messages || result.Effects != messages || result.Replayed != 1 || result.Duplicates != 0 || result.Lost != 0 || result.Probes != messages || result.Leaks != 0 {
		t.Fatalf("invalid recovery: %+v", result)
	}
	var driver string
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range build.Deps {
			if dep.Path == "modernc.org/sqlite" {
				driver = dep.Path + "@" + dep.Version
			}
		}
	}
	if driver == "" {
		t.Fatal("missing SQLite driver version")
	}
	report, err := json.Marshal(map[string]any{
		"database": driver, "tenants": tenants, "hot_rows": hotRows, "rows_per_small_tenant": smallRows,
		"messages": messages, "producers": tenants, "recovery_slots": recoverySlots,
		"first_round_tenants": len(served), "receiver": "local_idempotent_journal",
		"interruption": "process_kill_before_completion", "effects_at_kill": len(journal),
		"real_lease": realLease, "lease_remaining_ns": expires.Sub(killed).Nanoseconds(),
		"backlog_drained_ns": drained.Nanoseconds(), "recovery_ns": recovered.Nanoseconds(),
		"duration_ns": time.Since(started).Nanoseconds(), "enqueue": load, "audit": result,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log("sqlite-publication-recovery", string(report))
}
