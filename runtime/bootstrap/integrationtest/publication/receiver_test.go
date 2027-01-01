package publication_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	integrationsdk "github.com/domainry/domainry-integration-sdk"
)

// This test receiver implements the Integration idempotency contract. The
// journal is separate from Runtime, so killing Runtime cannot undo a send.
type receiver struct {
	mu      sync.Mutex
	dir     string
	seen    map[string]integrationsdk.DeliveryRequest
	replays int
}

func readEffects(t *testing.T, dir string) []integrationsdk.DeliveryRequest {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "effects.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var effects []integrationsdk.DeliveryRequest
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var req integrationsdk.DeliveryRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		effects = append(effects, req)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return effects
}

func openReceiver(t *testing.T, dir string) *receiver {
	r := &receiver{dir: dir, seen: map[string]integrationsdk.DeliveryRequest{}}
	for _, req := range readEffects(t, dir) {
		r.seen[receiverKey(req)] = req
	}
	return r
}

func (r *receiver) Accept(_ context.Context, req integrationsdk.DeliveryRequest) (integrationsdk.DeliveryReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := receiverKey(req)
	if old, ok := r.seen[key]; ok {
		if old.MessageID != req.MessageID || !bytes.Equal(old.Payload, req.Payload) {
			return integrationsdk.DeliveryReceipt{}, errors.New("conflicting delivery")
		}
		r.replays++
	} else {
		f, err := os.OpenFile(filepath.Join(r.dir, "effects.jsonl"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			return integrationsdk.DeliveryReceipt{}, err
		}
		err = json.NewEncoder(f).Encode(req)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return integrationsdk.DeliveryReceipt{}, err
		}
		r.seen[key] = req
	}
	return integrationsdk.DeliveryReceipt{MessageID: req.MessageID, InvocationID: "receipt-" + req.MessageID, Status: integrationsdk.DeliveryStatusAccepted}, nil
}

func (*receiver) Query(context.Context, string) (integrationsdk.DeliveryReceipt, error) {
	return integrationsdk.DeliveryReceipt{}, errors.New("unexpected provider query")
}
