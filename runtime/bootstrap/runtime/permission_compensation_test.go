package runtime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/requestcontext"
	identity "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-orm/query"
)

// All snapshots and writes go to the embedded Identity registry. The
// decorator only controls the point at which the caller observes a failure.
type permissionFault struct {
	identity.PermissionRegistry
	identity.PermissionSnapshotReader
	failBefore  func(identity.PermissionReconcileRequest) error
	corruptHash string
	attempts    int
	calls       []string
}

func (f *permissionFault) Reconcile(ctx context.Context, r identity.PermissionReconcileRequest) (identity.PermissionReconcileReceipt, error) {
	f.attempts++
	if f.failBefore != nil {
		if err := f.failBefore(r); err != nil {
			f.calls = append(f.calls, r.SourceOwner)
			return identity.PermissionReconcileReceipt{}, err
		}
	}
	receipt, err := f.PermissionRegistry.Reconcile(ctx, r)
	if err != nil {
		return receipt, err
	}
	f.calls = append(f.calls, r.SourceOwner)
	if r.SnapshotHash == f.corruptHash {
		receipt.SnapshotHash = ""
	}
	return receipt, err
}

func TestPermissionSnapshotBusyRetry(t *testing.T) {
	cfg := bootstrapTestConfig(t)
	cfg.DatabaseLockTimeout = 10 * time.Millisecond
	cfg.DatabaseMaxOpenConns = 2
	ctx := t.Context()
	store, err := prepareRuntimeStore(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tx, err := store.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Reserve the first connection as writer, without changing a tenant.
	stmt, args, err := query.NewUpdateBuilder(store.RuntimeRenderer(), "_tenants").Set("updated_at", int64(0)).Where(query.AlwaysFalse()).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatal(err)
	}
	_, busy := store.DB().ExecContext(ctx, stmt, args...)
	if busy == nil {
		t.Fatal("expected a real SQLite write conflict")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	wrapped := &identity.Error{Class: identity.ErrorClassInternal, Code: "backend.internal", Cause: busy}
	request, err := identity.NewPermissionReconcileRequest("module:audit", strings.Repeat("a", 64), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		failure  error
		attempts int
	}{
		{"released", wrapped, 2},
		{"exhausted", wrapped, 5},
		{"business_error", errors.New("database is locked"), 1},
		{"cancel", context.Canceled, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fault := &permissionFault{PermissionRegistry: runtimeIdentityPermissionRegistryStub{}}
			fault.failBefore = func(r identity.PermissionReconcileRequest) error {
				if r.PreviousSnapshotHash != request.PreviousSnapshotHash || r.SnapshotHash != request.SnapshotHash {
					t.Fatal("retry rebased the CAS")
				}
				if tc.name == "released" && fault.attempts == 2 {
					return nil
				}
				if tc.name == "cancel" {
					cancel()
					return wrapped
				}
				return tc.failure
			}
			receipt, err := writePermissionSnapshot(ctx, fault, request)
			if fault.attempts != tc.attempts {
				t.Fatalf("attempts=%d, error=%v", fault.attempts, err)
			}
			if tc.name == "released" {
				if err != nil || receipt.ValidateFor(request) != nil {
					t.Fatalf("receipt=%+v err=%v", receipt, err)
				}
			} else if !errors.Is(err, tc.failure) {
				t.Fatalf("wrong error: %v", err)
			}
		})
	}
}

func compositionPermissions(t *testing.T, host *Runtime, owners []string) *action.Registry {
	t.Helper()
	registry := action.NewRegistry()
	for _, definition := range host.authorizationActions().Definitions() {
		p := definition.Permission
		if p == nil || !slices.Contains(owners, p.Owner) {
			continue
		}
		p.Description += " (candidate)"
		if err := registry.Register(definition); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.Freeze(); err != nil {
		t.Fatal(err)
	}
	return registry
}

func readPermissionHash(t *testing.T, ctx context.Context, reader identity.PermissionSnapshotReader, owner string) string {
	t.Helper()
	request := identity.PermissionSourceSnapshotRequest{SourceOwner: owner}
	snapshot, err := reader.CurrentSourceSnapshot(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err = snapshot.ValidateFor(request); err != nil || len(snapshot.Definitions) == 0 {
		t.Fatalf("missing current %s permissions: %v", owner, err)
	}
	return snapshot.SnapshotHash
}

func TestFullModulePermissionCompensation(t *testing.T) {
	cfg := bootstrapTestConfig(t)
	host := openCompositionHost(t, cfg)
	ctx := requestcontext.WithTenantID(t.Context(), cfg.IdentityTenantID)
	registry := host.identityBinding.Permissions()
	reader := registry.(identity.PermissionSnapshotReader)
	const audit, exchange, report = "module:audit", "module:data_exchange", "module:report"
	owners := []string{audit, exchange, report}
	candidate := compositionPermissions(t, host, owners)
	before := map[string]string{}
	after := map[string]string{}
	proposed := runtimePermissionDefinitionsByOwner(candidate)
	for _, owner := range owners {
		before[owner] = readPermissionHash(t, ctx, reader, owner)
		r, err := identity.NewPermissionReconcileRequest(owner, before[owner], proposed[owner])
		if err != nil || r.SnapshotHash == before[owner] {
			t.Fatalf("expected a change for %s: %v", owner, err)
		}
		after[owner] = r.SnapshotHash
	}
	for _, scenario := range []string{"cancel_before_third", "bad_receipt_after_third", "another_publisher_applied_first"} {
		t.Run(scenario, func(t *testing.T) {
			forward, cancel := context.WithCancel(ctx)
			defer cancel()
			fault := &permissionFault{PermissionRegistry: registry, PermissionSnapshotReader: reader}
			if scenario == "bad_receipt_after_third" {
				fault.corruptHash = after[report]
			}
			fault.failBefore = func(r identity.PermissionReconcileRequest) error {
				if fault.attempts == 1 && scenario == "another_publisher_applied_first" {
					if _, err := writePermissionSnapshot(ctx, registry, r); err != nil {
						t.Fatal(err)
					}
				}
				if r.SnapshotHash != after[report] {
					return nil
				}
				for _, owner := range owners[:2] {
					if got := readPermissionHash(t, ctx, reader, owner); got != after[owner] {
						t.Fatalf("%s hash=%s expected=%s calls=%v", owner, got, after[owner], fault.calls)
					}
				}
				if fault.corruptHash != "" {
					return nil
				}
				cancel()
				return forward.Err()
			}
			err := reconcileRuntimePermissionRegistries(forward, fault, nil, candidate)
			want := []string{audit, exchange, report, exchange, audit}
			if fault.corruptHash != "" {
				want = []string{audit, exchange, report, report, exchange, audit}
				if err == nil || !strings.Contains(err.Error(), "identity.permission_reconcile_receipt_invalid") {
					t.Fatalf("expected receipt rejection: %v", err)
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected cancellation: %v", err)
			}
			if scenario == "another_publisher_applied_first" {
				want = want[:4]
			}
			if !slices.Equal(fault.calls, want) {
				t.Fatalf("permission calls=%v want %v: %v", fault.calls, want, err)
			}
			for _, owner := range owners {
				expected := before[owner]
				if scenario == "another_publisher_applied_first" && owner == audit {
					expected = after[owner]
				}
				if got := readPermissionHash(t, ctx, reader, owner); got != expected {
					t.Fatalf("%s final hash=%s want %s: %v", owner, got, expected, err)
				}
			}
		})
	}
}
