package http

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ExpiringIPBlocklist is a process-local emergency control. Production
// composition should replace it with a shared implementation so a ban is
// applied by every runtime replica.
type ExpiringIPBlocklist struct {
	mu      sync.Mutex
	blocked map[string]time.Time
}

func NewExpiringIPBlocklist() *ExpiringIPBlocklist {
	return &ExpiringIPBlocklist{blocked: map[string]time.Time{}}
}

func (b *ExpiringIPBlocklist) AllowIP(_ context.Context, value string) (bool, time.Duration, error) {
	if b == nil {
		return false, 0, errors.New("nil IP blocklist")
	}
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return false, 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	expires, ok := b.blocked[ip]
	if !ok || !expires.After(time.Now()) {
		if ok {
			delete(b.blocked, ip)
		}
		return true, 0, nil
	}
	return false, time.Until(expires), nil
}

func (b *ExpiringIPBlocklist) BlockIP(value string, duration time.Duration) error {
	if b == nil {
		return errors.New("nil IP blocklist")
	}
	if duration <= 0 {
		return errors.New("IP block duration must be positive")
	}
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blocked == nil {
		b.blocked = map[string]time.Time{}
	}
	b.blocked[ip] = time.Now().Add(duration)
	return nil
}

func (b *ExpiringIPBlocklist) UnblockIP(value string) error {
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.blocked, ip)
	return nil
}
