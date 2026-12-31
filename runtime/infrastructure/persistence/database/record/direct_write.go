package record

import (
	"fmt"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// Direct writes exist for infrastructure owners such as the development
// generator. They cannot provide before/after sets for aggregate limits.
func validateDirectWrite(object definitionmodel.ObjectSchema, row recordmodel.Record, operation string) error {
	if object.HasRecordRetention() {
		return fmt.Errorf("retention on %s requires the record mutation transaction", object.Key)
	}
	if recordmodel.HasDictionary(object) && operation != "delete" {
		return fmt.Errorf("dictionary selection on %s requires the record mutation transaction", object.Key)
	}
	if object.LedgerPolicy != nil {
		return fmt.Errorf("ledger %s requires a dedicated posting transaction", object.Key)
	}
	if operation == "delete" || row.Deleted {
		for _, edge := range object.ProjectRelations {
			if edge.Target == object.Key {
				return fmt.Errorf("deletion of %s requires the record mutation transaction", object.Key)
			}
		}
	}
	for _, rule := range object.Validations {
		if rule.CrossRecordConstraint() {
			return fmt.Errorf("cross-record rule %s requires the record mutation transaction", rule.Key)
		}
	}
	switch operation {
	case "create":
		return verifyGeneratedCodeWrite(transactionmodel.RecordMutationCommit{Object: object, Record: row}, operation)
	case "update":
		return recordvalidation.RecordValidateGeneratedInput(object, row.Data)
	}
	return nil
}
