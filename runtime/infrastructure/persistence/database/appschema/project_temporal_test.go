package appschema

import (
	"strings"
	"testing"

	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
)

func TestProjectTemporalExclusionRequiresDatabaseSupportAndInstallsScopeIndex(t *testing.T) {
	ctx := t.Context()
	store := projectPolicyStore(t)
	scope := metadataTestInstallationScope()
	model := compilePolicyModel(t, `{"schema_version":"1","project":{"key":"rooms","name":"Rooms","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"booking":{"name":"Booking","fields":{"building":"text!","room":"integer!","start_at":"datetime!","end_at":"datetime!"},
 "constraints":{"slot":{"temporal_exclusion":{"scope_fields":["building","room"],"start_field":"start_at","end_field":"end_at"}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`)
	engine := store.store.RuntimeEngine
	// Expose only the base engine contract, without the temporal capability.
	store.store.RuntimeEngine = struct {
		persistencedriver.EngineProfile
	}{engine}
	if err := store.MaterializeProjectObjects(ctx, scope, model); err == nil || !strings.Contains(err.Error(), "temporal_exclusion") {
		t.Fatalf("unsupported database: %v", err)
	}
	store.store.RuntimeEngine = engine
	exists, err := store.store.RuntimeTableExists(ctx, "booking")
	if err != nil || exists {
		t.Fatalf("unsupported database created booking schema: %v %v", exists, err)
	}
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	if err := store.MaterializeProjectObjects(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	index := store.temporalExclusionIndexName("booking", "booking.temporal_exclusion.slot", []string{"tenant_id", "building", "room", "start_at", "end_at"})
	indexes, err := store.tableIndexes(ctx, "booking")
	if err != nil || !indexes[index] {
		t.Fatalf("expected %s, got %v, %v", index, indexes, err)
	}
}
