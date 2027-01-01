package publicationhandoff

import (
	"context"
	"errors"
	"testing"

	"github.com/domainry/domainry-foundation/worker"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
)

type recoveryQueue struct {
	publicationWorkerProbe
	polls int
}

func (q *recoveryQueue) ListDueOutbox(ctx context.Context, scope principalmodel.SystemScope, limit int, now string) ([]publicationmodel.Message, error) {
	q.polls++
	return q.publicationWorkerProbe.ListDueOutbox(ctx, scope, limit, now)
}

func TestRecoveryRefillsOnlyAfterProgressAndDoesNotSpin(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		accepted, failScan, cancel bool
		polls, hints               int
	}{
		{"progress", true, false, false, 2, 1},
		{"no_progress", false, false, false, 1, 0},
		{"poll_failed", true, true, false, 2, 0},
		{"stopping", true, false, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q := &recoveryQueue{}
			q.due = []publicationmodel.Message{{TenantID: "a", MessageID: "first"}, {TenantID: "b", MessageID: "second"}}
			s := NewPublicationHandoffApplicationService(Dependencies{WorkerRepository: q})
			b := &recoveryBatch{service: s}
			batch, err := b.poll(ctx, 2)
			if err != nil || len(batch) != 2 {
				t.Fatalf("poll=%v err=%v", batch, err)
			}
			b.finish(ctx, batch[0], tc.accepted)
			b.finish(ctx, batch[0], true)
			b.finish(ctx, worker.DurableTaskLocator{TaskID: "unrelated"}, true)
			if q.polls != 1 {
				t.Fatal("refilled before the batch finished")
			}
			q.due = []publicationmodel.Message{{TenantID: "a", MessageID: "third"}}
			if tc.failScan {
				q.listErr = errors.New("injected scan failure")
			}
			if tc.cancel {
				cancel()
			}
			b.finish(ctx, batch[1], false)
			if len(s.wakeups) != tc.hints {
				t.Fatalf("unwanted wakeups: %d", len(s.wakeups))
			}
			if tc.hints > 0 {
				hint := <-s.wakeups
				if hint.TaskID != "third" {
					t.Fatal(hint)
				}
				b.finish(ctx, hint, true)
			}
			if q.polls != tc.polls {
				t.Fatalf("polls=%d want=%d", q.polls, tc.polls)
			}
		})
	}
}
