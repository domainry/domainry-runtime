package record

import (
	"context"
	"testing"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordruntime "github.com/domainry/domainry-runtime/runtime/domain/record/runtime"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
)

type importChoices struct{ active bool }

func (d *importChoices) ReadDictionary(_ context.Context, object, key string) (recordmodel.RecordDictionary, error) {
	if object != "lead" || key != "lead_channels" {
		return recordmodel.RecordDictionary{}, apperror.New(apperror.KindForbidden, "backend.dictionary.denied", nil, nil)
	}
	return recordmodel.NewRecordDictionary([]recordmodel.DictionaryChoice{{Code: "web", Active: d.active}}), nil
}

func TestDictionaryDataExchangeRechecksStructuredRows(t *testing.T) {
	ctx := t.Context()
	field := definitionmodel.FieldSchema{Key: "channel", Type: "select", Required: true, Config: map[string]any{"dictionary_key": "lead_channels", "import_aliases": []string{"来源"}}}
	object := definitionmodel.ObjectSchema{Key: "lead", Fields: []definitionmodel.FieldSchema{field}}
	source := &importChoices{active: true}
	validator := recordservice.NewRecordValidationDomainService(recordservice.RecordValidationDependencies{Dictionaries: source})
	service := NewRecordImportApplicationService(RecordImportDependencies{
		Repository: &importRepositoryProbe{existing: map[string]bool{}},
		ObjectForAction: func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
			return object, nil
		},
		ValidateCandidate: validator.ValidateImportCandidate,
		Execution:         recordruntime.NewRecordMutationExecutionRuntime(&importExecutionProbe{}),
		CreateIdempotent: func(context.Context, string, map[string]any, string, principalmodel.Principal) (recordmodel.Record, bool, error) {
			t.Fatal("dictionary import used an individual create")
			return recordmodel.Record{}, false, nil
		},
		CreateBatch: func(context.Context, recordmodel.RecordImportApplyResult, recordmodel.RecordMutationClaimResult, principalmodel.Principal) error {
			t.Fatal("rejected rows reached commit")
			return nil
		},
	})
	actor := recordFullAccessPrincipal(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "clerk"}})
	batch := dataexchange.ImportBatch{ObjectKey: "lead", Scope: dataexchange.Scope{TenantID: actor.TenantID, ActorID: actor.UserID}, ChunkID: "chunk-1", Headers: []string{"来源"}, Rows: []dataexchange.ImportRow{{Number: 2, Values: []string{"web"}}}}
	provider := newRecordDataExchangeImportProvider(service, actor)
	result, err := provider.ValidateImportBatch(ctx, batch)
	if err != nil || result.Accepted != 1 || result.Rejected != 0 {
		t.Fatalf("validate %+v %v", result, err)
	}
	source.active = false
	if _, err := provider.ApplyImportBatch(ctx, batch); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("accepted retired code %s %v", apperror.CodeOf(err), err)
	}
	source.active = true
	batch.Headers = []string{"来源", "channel"}
	batch.Rows[0].Values = []string{"web", "web"}
	if result, err := provider.ValidateImportBatch(ctx, batch); err != nil || result.Rejected != 1 || result.Accepted != 0 {
		t.Fatalf("duplicate column %+v %v", result, err)
	}
}
