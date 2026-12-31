package appschema

import (
	"strings"
	"testing"

	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
	"github.com/domainry/domainry-runtime/testsupport/aggregatefixture"
)

func TestProjectAggregateRequiresWriteReservationBeforeMaterializingEitherTable(t *testing.T) {
	ctx := t.Context()
	store := projectPolicyStore(t)
	scope := metadataTestInstallationScope()
	model := aggregatefixture.Compile(t).Model
	engine := store.store.RuntimeEngine
	store.store.RuntimeEngine = struct {
		persistencedriver.EngineProfile
	}{engine}
	if err := store.MaterializeProjectObjects(ctx, scope, model); err == nil || !strings.Contains(err.Error(), "related_aggregate") {
		t.Fatalf("unsupported database: %v", err)
	}
	store.store.RuntimeEngine = engine
	for _, name := range []string{"budget", "line"} {
		if exists, err := store.store.RuntimeTableExists(ctx, name); err != nil || exists {
			t.Fatalf("unsupported database created %s: %v %v", name, exists, err)
		}
	}
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	if err := store.MaterializeProjectObjects(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	index := store.relatedAggregateIndexName("line", "line.related_aggregate.quota", []string{"tenant_id", "budget", "deleted"})
	indexes, err := store.tableIndexes(ctx, "line")
	if err != nil || !indexes[index] {
		t.Fatalf("expected %s, got %v, %v", index, indexes, err)
	}
	if ok, err := store.ProjectModelMatches(ctx, scope, aggregatefixture.Compile(t).Model); !ok || err != nil {
		t.Fatalf("matching model after restart: %v, %v", ok, err)
	}
}
