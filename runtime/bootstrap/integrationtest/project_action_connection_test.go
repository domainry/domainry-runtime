package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

// Model reservation handlers that lock the resource before staging writes.
// Automation definitions are checked during each subsequent write.
type lockBudgetBeforeSpending struct{ spendBudget }

func (h lockBudgetBeforeSpending) Descriptor() runtimeext.HandlerDescriptor {
	d := h.spendBudget.Descriptor()
	d.ObjectCapabilities[0].Operations = append(d.ObjectCapabilities[0].Operations, runtimeext.ObjectCapabilityGetForUpdate)
	return d
}

func (h lockBudgetBeforeSpending) Invoke(ctx context.Context, exec runtimeext.ActionExecution, input json.RawMessage) (json.RawMessage, error) {
	if _, err := exec.QueryRecords(ctx, runtimeext.RecordQuery{ObjectKey: "budget", Operation: runtimeext.QueryGetForUpdate, RecordID: exec.Identity().RecordID}); err != nil {
		return nil, err
	}
	return h.spendBudget.Invoke(ctx, exec, input)
}

func TestProjectActionReusesConnectionForMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, available     string
		requests, successes int
	}{
		{"single_connection", "17.20", 1, 1}, {"default_pool", "172.00", 20, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{lockBudgetBeforeSpending{spendBudget{grant: runtimeext.ObjectCapabilityConditionalUpdate}}}}
			app, objects, store := projectApplicationWithStore(t, budgetProject, ext)
			f := projectWriterFixture(t, app, objects, ext)
			id := f.create("budget", map[string]any{"available": tc.available})
			if tc.requests == 1 {
				store.DB().SetMaxOpenConns(1)
			}
			// The timeout catches hangs. Verify connection reuse directly, so
			// slow race-instrumented builds need no latency threshold.
			before := store.DB().Stats()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			start := make(chan struct{})
			results := make(chan error, tc.requests)
			for i := range tc.requests {
				go func() {
					<-start
					_, err := invokeBudgetSpend(ctx, f, id, fmt.Sprintf("spend-%d", i))
					results <- err
				}()
			}
			close(start)
			successes := 0
			for range tc.requests {
				err := <-results
				if err == nil {
					successes++
				} else if apperror.CodeOf(err) != "budget.insufficient" {
					t.Errorf("unexpected failure: %s %v", apperror.CodeOf(err), err)
				}
			}
			if waits := store.DB().Stats().WaitCount - before.WaitCount; tc.requests == 1 && waits != 0 {
				t.Fatalf("single action requested another connection %d times", waits)
			}
			if successes != tc.successes || len(f.rows("expense")) != tc.successes {
				t.Fatalf("successful debits=%d, want %d", successes, tc.successes)
			}
			f.expect("budget", id, "available", "0.00")
		})
	}
}
