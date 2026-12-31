package runtime

import (
	"testing"

	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

type withoutRetention struct{ lifecyclesdk.Binding }
type withRetention struct {
	lifecyclesdk.Binding
	persistence.RecordRetention
}

func TestProjectRecordRetentionAdmission(t *testing.T) {
	store := &persistence.RuntimeStore{}
	plain := definitionmodel.ObjectSchema{Key: "note"}
	protected := definitionmodel.ObjectSchema{Key: "contract", LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{
		Mode: definitionmodel.ObjectLifecycleMutable, Retention: &definitionmodel.RecordRetentionBinding{PolicyKey: "record.contract.v1"},
	}}
	objects := []definitionmodel.ObjectSchema{plain, protected, protected}
	if err := bindProjectRecordRetention(store, nil, objects[:1]); err != nil {
		t.Fatal(err)
	}
	for _, disabled := range []lifecyclesdk.Binding{nil, withoutRetention{}} {
		if err := bindProjectRecordRetention(store, disabled, objects); err == nil {
			t.Fatal("unguarded retention project admitted")
		}
	}
	if err := bindProjectRecordRetention(store, withRetention{}, objects); err != nil {
		t.Fatal(err)
	}
	if err := bindProjectRecordRetention(store, withRetention{}, objects); err == nil {
		t.Fatal("rebound owner port")
	}
}
