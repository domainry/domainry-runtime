package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	access "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type fixture struct {
	t                              *testing.T
	app                            composition.RuntimeApplications
	store                          *persistence.RuntimeStore
	actor                          func(tenant, role, user string) principalmodel.Principal
	keeper, clerk, expiry, auditor principalmodel.Principal
}

func initialTime() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func inventoryFixture(t *testing.T, path string, clock func() time.Time, wrap func(runtimeext.BusinessHandler) runtimeext.BusinessHandler) fixture {
	t.Helper()
	model, err := projectmodel.Decode([]byte(Model()))
	if err != nil {
		t.Fatal(err)
	}
	ext, err := extensions(clock)
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		for i, h := range ext.BusinessHandlers {
			ext.BusinessHandlers[i] = wrap(h)
		}
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ext); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	store, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: path, LedgerSigningKey: strings.Repeat("test-only", 5)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchemaFor(ctx, persistence.RuntimeSchemaCapabilities{Ledger: true}); err != nil {
		t.Fatal(err)
	}
	app := testkit.NewRuntimeServices(ctx, testkit.RuntimeServicesConfig{ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: compiled.Objects, ProjectExtensions: registry, Store: store}).Applications()
	if errs := app.Actions.CatalogValidationErrors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	var spec struct {
		Roles map[string]struct {
			Permissions []string `json:"permissions"`
		} `json:"roles"`
	}
	if err := json.Unmarshal([]byte(Model()), &spec); err != nil {
		t.Fatal(err)
	}
	actor := func(tenant, role, user string) principalmodel.Principal {
		b := access.Bundle{Key: role}
		for _, perm := range spec.Roles[role].Permissions {
			key, ok := strings.CutSuffix(perm, ";all")
			if !ok {
				t.Fatalf("invalid grant: %s", perm)
			}
			b.Permissions = append(b.Permissions, key)
		}
		b.DataPolicies = access.DataPoliciesForPermissions(b.Permissions, "all")
		for _, obj := range compiled.Objects {
			for _, field := range obj.Fields {
				b.FieldPolicies = append(b.FieldPolicies, access.FieldPolicyFixture{ObjectKey: obj.Key, FieldKey: field.Key, Read: true})
			}
		}
		return access.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, RoleKey: role, UserID: user}}, b)
	}
	const tenant = "tenant-primary"
	return fixture{t: t, app: app, store: store, actor: actor, keeper: actor(tenant, "keeper", "storekeeper"), clerk: actor(tenant, "clerk", "buyer"), expiry: actor(tenant, "expiry", "worker"), auditor: actor(tenant, "auditor", "reviewer")}
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	return inventoryFixture(t, filepath.Join(t.TempDir(), "stock.db"), initialTime, nil)
}

func (f fixture) invoke(actor principalmodel.Principal, op, id, key string, input map[string]any) (actionmodel.ActionInvocationResult, error) {
	return f.app.Actions.Invoke(f.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "stock", ActionKey: "stock." + op, RecordID: id, Principal: actor, IdempotencyKey: key, Input: input,
	})
}
func (f fixture) apply(actor principalmodel.Principal, op, id, key string, input map[string]any) map[string]any {
	f.t.Helper()
	r, err := f.invoke(actor, op, id, key, input)
	data, ok := r.Output["data"].(map[string]any)
	if err != nil || !ok {
		f.t.Fatalf("%s as %s: code=%s err=%v params=%v out=%v", op, actor.RoleKey, apperror.CodeOf(err), err, apperror.ParamsOf(err), r.Output)
	}
	return data
}
func (f fixture) open(sku string, qty int) string {
	f.t.Helper()
	data := f.apply(f.keeper, "open", "", "open-"+sku, map[string]any{"sku": sku, "quantity": qty, "unit_cents": 125})
	id, _ := data["id"].(string)
	if id == "" {
		f.t.Fatal("missing stock ID")
	}
	return id
}
func source(ref string) map[string]any { return map[string]any{"request_no": ref} }
func reserve(ref string, qty int) map[string]any {
	return map[string]any{"request_no": ref, "quantity": qty, "ttl_seconds": 60}
}
func (f fixture) audit(id, key string, want domain.Report) {
	f.t.Helper()
	data := f.apply(f.auditor, "reconcile", id, key, map[string]any{})
	raw, err := json.Marshal(data)
	if err != nil {
		f.t.Fatal(err)
	}
	var got domain.Report
	if err := json.Unmarshal(raw, &got); err != nil || got != want {
		f.t.Fatalf("audit: got %+v want %+v err=%v", got, want, err)
	}
}
func (f fixture) rows(object string) []recordmodel.Record {
	f.t.Helper()
	page, err := f.app.Records.ListRecords(f.t.Context(), object, recordmodel.RecordListQuery{}, f.auditor)
	if err != nil {
		f.t.Fatal(err)
	}
	return page.Items
}

func TestInventoryReservationLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stock.db")
	now := initialTime()
	clock := func() time.Time { return now }
	f := inventoryFixture(t, path, clock, nil)
	id := f.open("USB", 10)
	first := f.apply(f.clerk, "reserve", id, "first", reserve("PO-1", 3))
	for _, key := range []string{"first", "fresh-key"} {
		again := f.apply(f.clerk, "reserve", id, key, reserve("PO-1", 3))
		if first["id"] == nil || first["id"] != again["id"] || first["hold_entry"] != again["hold_entry"] {
			t.Fatal("duplicate reservation")
		}
	}
	if _, err := f.invoke(f.clerk, "reserve", id, "different", reserve("PO-1", 4)); apperror.CodeOf(err) != "stock.request_conflict" {
		t.Fatalf("source mismatch: %v", err)
	}
	f.apply(f.clerk, "reserve", id, "second", reserve("PO-2", 4))
	f.apply(f.clerk, "reserve", id, "third", reserve("PO-3", 2))
	f.audit(id, "held", domain.Report{Available: 1, Held: 9, Holds: 3, Movements: 3, HeldValue: "11.25", ConsumedValue: "0.00"})
	if _, err := f.invoke(f.expiry, "expire", id, "early", source("PO-3")); apperror.CodeOf(err) != "stock.not_due" {
		t.Fatalf("premature expiry: %v", err)
	}
	f.apply(f.clerk, "confirm", id, "confirmed", source("PO-1"))
	f.apply(f.clerk, "confirm", id, "confirm-again", source("PO-1"))
	f.apply(f.clerk, "release", id, "release", source("PO-2"))
	f.apply(f.clerk, "release", id, "release-again", source("PO-2"))
	if _, err := f.invoke(f.clerk, "release", id, "undo", source("PO-1")); apperror.CodeOf(err) != "stock.already_settled" {
		t.Fatalf("released consumed stock: %v", err)
	}
	f.audit(id, "partial", domain.Report{Available: 5, Held: 2, Consumed: 3, Holds: 3, Movements: 5, HeldValue: "2.50", ConsumedValue: "3.75"})
	now = now.Add(time.Minute)
	if _, err := f.invoke(f.clerk, "confirm", id, "late", source("PO-3")); apperror.CodeOf(err) != "stock.expired" {
		t.Fatalf("late confirmation: %v", err)
	}
	f.apply(f.expiry, "expire", id, "expired", source("PO-3"))
	f.apply(f.expiry, "expire", id, "expire-again", source("PO-3"))
	if got := f.apply(f.clerk, "reserve", id, "after-release", reserve("PO-2", 4)); got["state"] != "released" {
		t.Fatal("resurrected closed reservation")
	}
	final := domain.Report{Available: 7, Consumed: 3, Holds: 3, Movements: 6, HeldValue: "0.00", ConsumedValue: "3.75"}
	f.audit(id, "final", final)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := inventoryFixture(t, path, clock, nil)
	reopened.audit(id, "reopened", final)
}

func TestInventoryConcurrentReservations(t *testing.T) {
	f := newFixture(t)
	id := f.open("SSD", 10)
	const count = 20
	start := make(chan struct{})
	results := make(chan error, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			<-start
			key := fmt.Sprintf("req-%d", i)
			_, err := f.invoke(f.clerk, "reserve", id, key, reserve(key, 1))
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if apperror.CodeOf(err) != "stock.insufficient" {
			for cause := err; cause != nil; cause = errors.Unwrap(cause) {
				t.Errorf("unexpected failure: %s %v %v", apperror.CodeOf(cause), cause, apperror.ParamsOf(cause))
			}
		}
	}
	if wins != 10 {
		t.Fatalf("stock=10 reserved=%d", wins)
	}
	f.audit(id, "audit", domain.Report{Held: 10, Holds: 10, Movements: 10, HeldValue: "12.50", ConsumedValue: "0.00"})
}

// Intercept the last write only. The stock change, hold and ledger posting
// must already have been accepted by the real transaction.
type movementFault struct {
	runtimeext.BusinessHandler
	staged []string
}
type faultExecution struct {
	runtimeext.ActionExecution
	fault *movementFault
}

func (f *movementFault) Invoke(ctx context.Context, exec runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	return f.BusinessHandler.Invoke(ctx, faultExecution{exec, f}, raw)
}
func (e faultExecution) StageLedgerEntry(ctx context.Context, r runtimeext.LedgerEntryRequest) (runtimeext.LedgerReceipt, error) {
	out, err := runtimeext.StageLedgerEntry(ctx, e.ActionExecution, r)
	if err == nil {
		e.fault.staged = append(e.fault.staged, "ledger")
	}
	return out, err
}
func (e faultExecution) ApplyRecordMutation(ctx context.Context, m runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	if m.ObjectKey == "stock_move" {
		m.Fields["quantity"] = 0
	}
	out, err := e.ActionExecution.ApplyRecordMutation(ctx, m)
	if err == nil {
		e.fault.staged = append(e.fault.staged, m.ObjectKey)
	}
	return out, err
}

func TestInventoryRollback(t *testing.T) {
	var fault *movementFault
	f := inventoryFixture(t, filepath.Join(t.TempDir(), "stock.db"), initialTime, func(h runtimeext.BusinessHandler) runtimeext.BusinessHandler {
		if h.Descriptor().ActionKey != "stock.reserve" {
			return h
		}
		fault = &movementFault{BusinessHandler: h}
		return fault
	})
	id := f.open("CPU", 3)
	if _, err := f.invoke(f.clerk, "reserve", id, "fail", reserve("R1", 2)); err == nil || strings.Join(fault.staged, ",") != "stock,ledger,stock_hold" {
		t.Fatalf("expected failure on last movement: %v %v", fault.staged, err)
	}
	f.audit(id, "unchanged", domain.Report{Available: 3, HeldValue: "0.00", ConsumedValue: "0.00"})
}

func TestInventoryAuthorityAndScope(t *testing.T) {
	f := newFixture(t)
	id := f.open("CPU", 3)
	f.apply(f.clerk, "reserve", id, "first", reserve("A", 1))
	other := f.actor(f.clerk.TenantID, "clerk", "somebody-else")
	for _, op := range []string{"release", "confirm"} {
		if _, err := f.invoke(other, op, id, "other-"+op, source("A")); apperror.CodeOf(err) != "stock.unavailable" {
			t.Fatalf("another user %s: %v", op, err)
		}
	}
	if _, err := f.invoke(other, "reserve", id, "other-reserve", reserve("A", 1)); apperror.CodeOf(err) != "stock.request_conflict" {
		t.Fatalf("other user acquired duplicate source: %v", err)
	}
	if _, err := f.invoke(f.clerk, "expire", id, "illegal-expire", source("A")); apperror.CodeOf(err) != "backend.action.permission_denied" {
		t.Fatalf("expected role to block expiry: %s %v", apperror.CodeOf(err), err)
	}
	foreign := f.actor("another-tenant", "clerk", f.clerk.UserID)
	if _, err := f.invoke(foreign, "reserve", id, "foreign", reserve("B", 1)); err == nil {
		t.Fatal("foreign tenant reserved existing stock")
	}
	if _, err := f.app.Records.UpdateRecord(t.Context(), "stock", id, map[string]any{"available": 99}, f.clerk); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("direct stock mutation: %v", err)
	}
	second := f.open("SSD", 2)
	f.apply(f.clerk, "reserve", second, "other-sku", reserve("A", 2))
	f.audit(second, "second-sku", domain.Report{Held: 2, Holds: 1, Movements: 1, HeldValue: "2.50", ConsumedValue: "0.00"})
	f.audit(id, "first-sku", domain.Report{Available: 2, Held: 1, Holds: 1, Movements: 1, HeldValue: "1.25", ConsumedValue: "0.00"})
}

func TestInventoryHistoryAcrossPages(t *testing.T) {
	f := newFixture(t)
	id := f.open("SSD", 101)
	for i := range 101 {
		ref := fmt.Sprintf("order-%d", i)
		f.apply(f.clerk, "reserve", id, ref, reserve(ref, 1))
	}
	f.apply(f.clerk, "confirm", id, "last", source("order-100"))
	f.audit(id, "audit", domain.Report{Held: 100, Consumed: 1, Holds: 101, Movements: 102, HeldValue: "125.00", ConsumedValue: "1.25"})
}
