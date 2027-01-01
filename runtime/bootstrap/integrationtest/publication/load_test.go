package publication_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	integrationsdk "github.com/domainry/domainry-integration-sdk"
	app "github.com/domainry/domainry-runtime/runtime/application/publicationhandoff"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	outbox "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/publicationhandoff"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

const (
	tenants       = 9
	hotRows       = 384
	smallRows     = 4
	messages      = hotRows + (tenants-1)*smallRows
	crashOn       = 13
	recoverySlots = 8
)

func tenantID(i int) string { return fmt.Sprintf("tenant-%02d", i) }

func orders(i int) []integrationsdk.DeliveryRequest {
	n := smallRows
	if i == 0 {
		n = hotRows
	}
	tenant := tenantID(i)
	records := make([]integrationsdk.DeliveryRequest, n)
	for j := range records {
		key := fmt.Sprintf("order-%04d", j)
		records[j] = integrationsdk.DeliveryRequest{
			TenantID: tenant, MessageID: tenant + "-" + key, DeduplicationKey: key,
			ConnectorKey: "orders", Operation: "publish",
			Payload: json.RawMessage(fmt.Sprintf(`{"order":"%s","owner":"%s"}`, key, tenant)),
		}
	}
	return records
}

func openStore(t *testing.T, dir string) *database.RuntimeStore {
	t.Helper()
	db, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(dir, "runtime.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureRuntimeSchema(t.Context()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

type loadResult struct {
	Requests  int     `json:"requests"`
	Errors    int     `json:"errors"`
	ErrorRate float64 `json:"error_rate"`
	P50       int64   `json:"p50_ns"`
	P95       int64   `json:"p95_ns"`
	P99       int64   `json:"p99_ns"`
	Elapsed   int64   `json:"duration_ns"`
}

func produce(t *testing.T, dir string) loadResult {
	t.Helper()
	db := openStore(t, dir)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	service := app.NewPublicationHandoffApplicationService(app.Dependencies{Repository: outbox.NewPublicationStore(db)})
	type sample struct {
		elapsed int64
		err     error
	}
	samples := make(chan sample, messages+tenants)
	var producers sync.WaitGroup
	start := make(chan struct{})
	for i := range tenants {
		producers.Go(func() {
			requests := orders(i)
			// Retry the same business key with a fresh transport ID.
			retry := requests[0]
			retry.MessageID += "-retry"
			<-start
			for _, req := range append(requests, retry) {
				before := time.Now()
				receipt, err := service.Accept(t.Context(), req, "owner")
				elapsed := time.Since(before)
				expectedID := req.TenantID + "-" + req.DeduplicationKey
				if err == nil && (receipt.MessageID != expectedID || receipt.Status != integrationsdk.DeliveryStatusAccepted) {
					err = fmt.Errorf("unexpected receipt %q for %s", receipt.MessageID, req.MessageID)
				}
				samples <- sample{elapsed.Nanoseconds(), err}
			}
		})
	}
	started := time.Now()
	close(start)
	producers.Wait()
	close(samples)
	result := loadResult{Elapsed: time.Since(started).Nanoseconds()}
	var latency []int64
	for s := range samples {
		latency = append(latency, s.elapsed)
		if s.err != nil {
			if result.Errors == 0 {
				t.Errorf("first enqueue failure: %v", s.err)
			}
			result.Errors++
		}
	}
	result.Requests = len(latency)
	if result.Requests != messages+tenants {
		t.Fatal("missing enqueue samples")
	}
	result.ErrorRate = float64(result.Errors) / float64(result.Requests)
	slices.Sort(latency)
	rank := func(p int) int64 { return latency[(p*len(latency)+99)/100-1] }
	result.P50, result.P95, result.P99 = rank(50), rank(95), rank(99)
	return result
}

type audit struct {
	Accepted   int `json:"accepted"`
	Effects    int `json:"effects"`
	Replayed   int `json:"replayed_deliveries"`
	Duplicates int `json:"duplicate_writes"`
	Lost       int `json:"missing_messages"`
	Probes     int `json:"foreign_reads_attempted"`
	Leaks      int `json:"foreign_reads_returned"`
}

func reconcile(t *testing.T, db *database.RuntimeStore, dir string, interrupted string) audit {
	t.Helper()
	store := outbox.NewPublicationStore(db)
	result := audit{}
	effects := map[string]integrationsdk.DeliveryRequest{}
	for _, req := range readEffects(t, dir) {
		if _, ok := effects[req.MessageID]; ok {
			result.Duplicates++
		}
		effects[req.MessageID] = req
		result.Effects++
	}
	for i := range tenants {
		tenant := tenantID(i)
		expected := orders(i)
		rows, err := store.ListOutbox(t.Context(), tenant, "", "", 500)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > len(expected) {
			result.Duplicates += len(rows) - len(expected)
		}
		for _, req := range expected {
			row, found, err := store.GetOutbox(t.Context(), tenant, req.MessageID)
			if err != nil {
				t.Fatal(err)
			}
			effect, ok := effects[req.MessageID]
			if !found || !ok {
				result.Lost++
				continue
			}
			if row.TenantID != tenant || row.DedupKey != req.DeduplicationKey || row.Status != "accepted" ||
				row.LeaseOwner != "" || row.ResponseRef != "receipt-"+req.MessageID ||
				row.Payload["owner"] != tenant || row.Payload["order"] != req.DeduplicationKey ||
				effect.TenantID != tenant || effect.DeduplicationKey != req.DeduplicationKey ||
				!bytes.Equal(req.Payload, effect.Payload) {
				t.Fatalf("outbox or effect mismatch for %s", req.MessageID)
			}
			wantToken := int64(1)
			if req.MessageID == interrupted {
				wantToken++
			}
			if row.FencingToken != wantToken {
				t.Fatalf("%s token=%d want %d", req.MessageID, row.FencingToken, wantToken)
			}
			result.Accepted++
			_, visible, err := store.GetOutbox(t.Context(), tenantID((i+1)%tenants), req.MessageID)
			if err != nil {
				t.Fatal(err)
			}
			result.Probes++
			if visible {
				result.Leaks++
			}
		}
	}
	return result
}

func receiverKey(r integrationsdk.DeliveryRequest) string {
	return r.TenantID + "/" + r.DeduplicationKey
}
