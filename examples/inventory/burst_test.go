package inventory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

// TestInventoryBurst measures a synchronized burst at the Runtime Action
// boundary. No HTTP server, retries, enlarged pool or synthetic clock.
func TestInventoryBurst(t *testing.T) {
	if os.Getenv("DOMAINRY_INVENTORY_BURST") != "1" {
		t.Skip("set DOMAINRY_INVENTORY_BURST=1 for the 500-actor SQLite load test")
	}
	for _, quantity := range []int{10, 500} {
		t.Run(fmt.Sprintf("stock_%d", quantity), func(t *testing.T) {
			runInventoryBurst(t, quantity)
		})
	}
}

type burstResult struct {
	latency     time.Duration
	err         error
	hold, entry string
}

func runInventoryBurst(t *testing.T, quantity int) {
	const count = 500
	f := inventoryFixture(t, filepath.Join(t.TempDir(), "stock.db"), time.Now, nil)
	id := f.open("burst", quantity)
	results := make(chan burstResult, count)
	var ready sync.WaitGroup
	ready.Add(count)
	var running, peak atomic.Int64
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := make(chan struct{})
	for i := range count {
		ref := fmt.Sprintf("purchase-%04d", i)
		request := actionmodel.ActionInvocation{
			ObjectKey: "stock", ActionKey: "stock.reserve", RecordID: id,
			Principal:      f.actor(f.clerk.TenantID, "clerk", fmt.Sprintf("buyer-%04d", i)),
			IdempotencyKey: ref, Input: reserve(ref, 1),
		}
		go func() {
			ready.Done()
			<-start
			n := running.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			began := time.Now()
			out, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, request)
			latency := time.Since(began)
			running.Add(-1)
			data, _ := out.Output["data"].(map[string]any)
			hold, _ := data["id"].(string)
			entry, _ := data["hold_entry"].(string)
			results <- burstResult{latency, err, hold, entry}
		}()
	}
	ready.Wait()
	before := f.store.DB().Stats()
	began := time.Now()
	timer := time.AfterFunc(60*time.Second, cancel)
	defer timer.Stop()
	close(start)
	var durations []time.Duration
	var accepted, insufficient int
	holds, entries := map[string]bool{}, map[string]bool{}
	failures := map[string]int{}
	for range count {
		r := <-results
		durations = append(durations, r.latency)
		if r.err == nil {
			accepted++
			if r.hold == "" || r.entry == "" || holds[r.hold] || entries[r.entry] {
				t.Errorf("missing or duplicate receipt %q %q", r.hold, r.entry)
			}
			holds[r.hold], entries[r.entry] = true, true
			continue
		}
		code := apperror.CodeOf(r.err)
		if code == "stock.insufficient" {
			insufficient++
			continue
		}
		if failures[code] == 0 {
			for cause := r.err; cause != nil; cause = errors.Unwrap(cause) {
				t.Logf("failure %s: %v params=%v", code, cause, apperror.ParamsOf(cause))
			}
		}
		failures[code]++
	}
	elapsed := time.Since(began)
	after := f.store.DB().Stats()
	slices.Sort(durations)
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	pct := func(p int) float64 { return ms(durations[(count*p+99)/100-1]) }
	t.Logf("stock=%d actors=%d peak=%d pool=%d accepted=%d insufficient=%d unexpected=%v elapsed_ms=%.1f p50_ms=%.1f p95_ms=%.1f p99_ms=%.1f max_ms=%.1f actions_s=%.1f reservations_s=%.1f db_waits=%d db_wait_ms_total=%.1f",
		quantity, count, peak.Load(), after.MaxOpenConnections, accepted, insufficient, failures, ms(elapsed), pct(50), pct(95), pct(99), pct(100), count/elapsed.Seconds(), float64(accepted)/elapsed.Seconds(), after.WaitCount-before.WaitCount, ms(after.WaitDuration-before.WaitDuration))
	if accepted != quantity || insufficient != count-quantity || len(failures) > 0 {
		t.Errorf("expected %d accepts and %d insufficient", quantity, count-quantity)
	}
	cents := accepted * 125
	auditStart := time.Now()
	f.audit(id, "reconcile", domain.Report{
		Available: int64(quantity - accepted), Held: int64(accepted), Holds: accepted, Movements: accepted,
		HeldValue: fmt.Sprintf("%d.%02d", cents/100, cents%100), ConsumedValue: "0.00",
	})
	t.Logf("audit_ms=%.1f available=%d held=%d unique_holds=%d unique_entries=%d", ms(time.Since(auditStart)), quantity-accepted, accepted, len(holds), len(entries))
}
