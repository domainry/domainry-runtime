package devdata

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestEligibleObjectsOrdersRequiredRelationsAndSkipsUnsafeObjects(t *testing.T) {
	objects := []definitionmodel.ObjectSchema{
		{Key: "child", Fields: []definitionmodel.FieldSchema{{Key: "parent_id", Type: "relation", Required: true, Validation: definitionmodel.FieldValidation{Target: "parent"}}}},
		{Key: "parent", Fields: []definitionmodel.FieldSchema{{Key: "name", Name: "Name", Type: "text", Required: true}}},
		{Key: "secret", Fields: []definitionmodel.FieldSchema{{Key: "token", Type: "text", Required: true, Sensitive: true}}},
		{Key: "record_timer", Config: map[string]any{"runtime_owned": true}, Fields: []definitionmodel.FieldSchema{{Key: "timer_key", Type: "text", Required: true}}},
	}
	got := eligibleObjects(objects)
	if len(got) != 2 || got[0].Key != "parent" || got[1].Key != "child" {
		t.Fatalf("unexpected eligible order: %#v", got)
	}
}

func TestRelationTargetSupportsStrictAndInternalRepresentations(t *testing.T) {
	strict := definitionmodel.FieldSchema{Type: "relation", Validation: definitionmodel.FieldValidation{Target: "customer"}}
	if got := relationTarget(strict); got != "customer" {
		t.Fatalf("strict model relation target = %q", got)
	}
	internal := definitionmodel.FieldSchema{Type: "relation", Config: map[string]any{"target": "supplier"}, Validation: definitionmodel.FieldValidation{Target: "customer"}}
	if got := relationTarget(internal); got != "supplier" {
		t.Fatalf("internal relation target = %q", got)
	}
}

func TestDeterministicIDUsesSeed(t *testing.T) {
	first := deterministicID(7, "customer", 1)
	if first != deterministicID(7, "customer", 1) || first == deterministicID(8, "customer", 1) {
		t.Fatalf("development IDs must be stable per seed: %q", first)
	}
}

func TestGeneratedDataUsesRecordIdentityAndSkipsTransactionOnlyModels(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "purchase", Fields: []definitionmodel.FieldSchema{
		{Key: "reference", Type: "text", Required: true, Unique: true, GeneratedCode: definitionmodel.GeneratedCode{Prefix: "PO", TimeZone: "Asia/Shanghai"}},
	}}
	at := time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC)
	generate := func(id string) string {
		t.Helper()
		row, err := generatedData(rand.New(rand.NewSource(42)), obj, 0, nil, id, at)
		if err != nil {
			t.Fatal(err)
		}
		return row["reference"].(string)
	}
	a := generate("a")
	if !strings.HasPrefix(a, "PO-20260102-") || a != generate("a") || a == generate("b") {
		t.Fatal(a)
	}
	for _, kind := range []string{definitionmodel.RelatedAggregateValidation, "temporal_exclusion"} {
		obj.Validations = []definitionmodel.ValidationSchema{{Type: kind}}
		if objectEligible(obj) {
			t.Fatalf("independent seeds would bypass %s", kind)
		}
	}
}
