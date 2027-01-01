package publicationhandoff

import (
	"context"
	"sync"

	"github.com/domainry/domainry-foundation/worker"
)

// recoveryBatch belongs to one running dispatcher. The worker pool still owns
// concurrency and every delivery still requires the durable claim. Only a full
// recovery batch that made progress can request another immediate scan.
type recoveryBatch struct {
	service    *PublicationHandoffApplicationService
	mu         sync.Mutex
	pending    map[worker.DurableTaskLocator]struct{}
	slots      int
	progressed bool
}

func (b *recoveryBatch) poll(ctx context.Context, slots int) ([]worker.DurableTaskLocator, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// The periodic poll replaces any local hints lost to a full wakeup queue.
	return b.scan(ctx, slots)
}

func (b *recoveryBatch) scan(ctx context.Context, slots int) ([]worker.DurableTaskLocator, error) {
	b.pending = nil
	b.progressed = false
	due, err := b.service.recoverLocators(ctx, slots)
	if err == nil && len(due) == slots {
		b.slots = slots
		b.pending = make(map[worker.DurableTaskLocator]struct{}, slots)
		for _, locator := range due {
			b.pending[locator] = struct{}{}
		}
	}
	return due, err
}

func (b *recoveryBatch) finish(ctx context.Context, locator worker.DurableTaskLocator, accepted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, tracked := b.pending[locator]; !tracked {
		return
	}
	delete(b.pending, locator)
	b.progressed = b.progressed || accepted
	if len(b.pending) > 0 || !b.progressed || ctx.Err() != nil {
		return
	}
	// A failed scan records a failed worker outcome in recoverLocators.
	// The regular recovery timer retries it without spinning or invalidating
	// the delivery receipt that just committed.
	due, err := b.scan(ctx, b.slots)
	if err != nil {
		return
	}
	for _, next := range due {
		b.service.publish(next)
	}
}
