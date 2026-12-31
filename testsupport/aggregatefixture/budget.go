// Package aggregatefixture supplies a compiled integer quota shared by storage tests.
package aggregatefixture

import (
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

const budgetProject = `{"schema_version":"1","project":{"key":"limits","name":"Limits","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
   "budget":{"name":"Budget","fields":{"capacity":"integer!;unit=piece","code":"text!;unique"}},
   "line":{"name":"Line","fields":{"budget":"relation!->budget","quantity":"integer!;unit=piece"},
     "constraints":{"quota":{"related_aggregate":{"aggregate":"sum","relation_field":"budget","value_field":"quantity","limit_field":"capacity"}}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

type Budget struct {
	Model         projectmodel.RuntimeModel
	Parent, Child definitionmodel.ObjectSchema
}

func Compile(t testing.TB) Budget {
	t.Helper()
	source, err := projectmodel.Decode([]byte(budgetProject))
	if err != nil {
		t.Fatal(err)
	}
	model, err := projectmodel.Compile(source)
	if err != nil {
		t.Fatal(err)
	}
	b := Budget{Model: model}
	for _, object := range model.Objects {
		switch object.Key {
		case "budget":
			b.Parent = object
		case "line":
			b.Child = object
		}
	}
	if b.Parent.Key == "" || b.Child.Key == "" {
		t.Fatal("missing budget or line schema")
	}
	return b
}

func (b Budget) Limit(id string, capacity int64) transactionmodel.RecordMutationCommit {
	return create(b.Parent, id, map[string]any{"capacity": capacity, "code": id})
}

func (b Budget) Line(id, budget string, quantity int64) transactionmodel.RecordMutationCommit {
	return create(b.Child, id, map[string]any{"budget": budget, "quantity": quantity})
}

func create(object definitionmodel.ObjectSchema, id string, data map[string]any) transactionmodel.RecordMutationCommit {
	const now = "2026-01-01T00:00:00Z"
	return transactionmodel.RecordMutationCommit{Operation: "create", Object: object, Record: recordmodel.Record{RecordID: id, CreatedAt: now, UpdatedAt: now, Data: data}}
}
