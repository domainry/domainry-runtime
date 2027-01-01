package memory

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"

	businesseventcontract "github.com/domainry/domainry-runtime/runtime/domain/businessevent/contract"
	businesseventmodel "github.com/domainry/domainry-runtime/runtime/domain/businessevent/model"
)

type tenantState struct {
	events      []businesseventmodel.BusinessEvent
	subscribers map[uint64]chan businesseventmodel.BusinessEvent
}

// BusinessEventBackplane is the default process-local backplane. The same
// instance may be injected into several routers in tests/embedders to exercise
// the shared-backplane contract, but it is not a distributed implementation.
type BusinessEventBackplane struct {
	mu             sync.Mutex
	replayLimit    int
	subscriberSize int
	nextSubscriber uint64
	tenants        map[string]*tenantState
}

func NewBusinessEventBackplane(replayLimit, subscriberSize int) *BusinessEventBackplane {
	if replayLimit < 1 {
		replayLimit = 128
	}
	if subscriberSize < 1 {
		subscriberSize = 32
	}
	return &BusinessEventBackplane{replayLimit: replayLimit, subscriberSize: subscriberSize, tenants: map[string]*tenantState{}}
}

func (b *BusinessEventBackplane) Mode(context.Context) string {
	return businesseventcontract.BackplaneModeLocal
}

func (b *BusinessEventBackplane) Publish(_ context.Context, event businesseventmodel.BusinessEvent) (businesseventmodel.BusinessEvent, error) {
	// A process-local sequence can match a cursor from another tenant
	// or a previous process. Unknown cursors must always request resync.
	event.ID = rand.Text()
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.tenant(strings.TrimSpace(event.TenantID))
	state.events = append(state.events, event)
	if len(state.events) > b.replayLimit {
		state.events = append([]businesseventmodel.BusinessEvent(nil), state.events[len(state.events)-b.replayLimit:]...)
	}
	for id, subscriber := range state.subscribers {
		select {
		case subscriber <- event:
		default:
			delete(state.subscribers, id)
			close(subscriber)
		}
	}
	return event, nil
}

func (b *BusinessEventBackplane) Open(ctx context.Context, tenantID, afterID string) (businesseventcontract.Subscription, error) {
	tenantID = strings.TrimSpace(tenantID)
	afterID = strings.TrimSpace(afterID)
	b.mu.Lock()
	state := b.tenant(tenantID)
	replay, needsResync := replayAfter(state.events, afterID)
	current := ""
	if len(state.events) > 0 {
		current = state.events[len(state.events)-1].ID
	}
	b.nextSubscriber++
	subscriberID := b.nextSubscriber
	events := make(chan businesseventmodel.BusinessEvent, b.subscriberSize)
	state.subscribers[subscriberID] = events
	b.mu.Unlock()

	var once sync.Once
	stopped := make(chan struct{})
	closeSubscription := func() {
		once.Do(func() {
			b.mu.Lock()
			if active, ok := b.tenants[tenantID]; ok {
				if subscriber, found := active.subscribers[subscriberID]; found {
					delete(active.subscribers, subscriberID)
					close(subscriber)
				}
			}
			b.mu.Unlock()
			close(stopped)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			closeSubscription()
		case <-stopped:
		}
	}()
	return businesseventcontract.Subscription{Replay: replay, Events: events, NeedsResync: needsResync, CurrentEvent: current, Close: closeSubscription}, nil
}

func (b *BusinessEventBackplane) tenant(tenantID string) *tenantState {
	state := b.tenants[tenantID]
	if state == nil {
		state = &tenantState{subscribers: map[uint64]chan businesseventmodel.BusinessEvent{}}
		b.tenants[tenantID] = state
	}
	return state
}

func replayAfter(events []businesseventmodel.BusinessEvent, afterID string) ([]businesseventmodel.BusinessEvent, bool) {
	if afterID == "" {
		return nil, false
	}
	for index, event := range events {
		if event.ID == afterID {
			return append([]businesseventmodel.BusinessEvent(nil), events[index+1:]...), false
		}
	}
	return nil, true
}
