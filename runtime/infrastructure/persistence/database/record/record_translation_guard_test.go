package record

import (
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func TestLocalizedValueCommitRejectsMalformedPlansBeforeWriting(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "product", Fields: []definitionmodel.FieldSchema{{Key: "sku", Type: "text"}, {Key: "title", Type: "text", Config: map[string]any{"localized": true}}}}
	type value = recordmodel.RecordLocalizedValueMutation
	valid := value{FieldKey: "title", Locale: "zh-CN", TextValue: "手机"}
	for _, tc := range []struct {
		operation string
		values    []value
	}{
		{"create", []value{{FieldKey: "sku", Locale: "zh-CN", TextValue: "sku"}}},
		{"create", []value{{FieldKey: "title", Locale: "zh_cn", TextValue: "手机"}}},
		{"update", []value{valid, valid}},
		{"update", []value{{FieldKey: "title", Locale: "en-US", TextValue: " Phone "}}},
		{"delete", []value{valid}},
		{"restore", []value{valid}},
	} {
		commit := transactionmodel.RecordMutationCommit{Object: object, Operation: tc.operation, LocalizedValues: tc.values}
		if err := (RecordStore{}).applyRecordMutationTx(t.Context(), nil, "t", commit, &transactionDictionaries{}); err == nil {
			t.Fatalf("accepted %s %+v", tc.operation, tc.values)
		}
	}
}
