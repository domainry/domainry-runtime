package record

import (
	"fmt"
	"time"

	"github.com/domainry/domainry-foundation/mutation"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// Protect even plans submitted by a transaction owner outside ordinary CRUD.
// On updates the caller's snapshot is used only as a predicate, never a SET.
func verifyGeneratedCodeWrite(commit transactionmodel.RecordMutationCommit, operation string) error {
	for _, field := range commit.Object.Fields {
		if !field.GeneratedCode.Enabled() {
			continue
		}
		value, supplied := commit.Record.Data[field.Key]
		switch operation {
		case "create":
			at, err := time.Parse(time.RFC3339Nano, commit.Record.CreatedAt)
			if err != nil {
				return fmt.Errorf("generated code creation time: %w", err)
			}
			expected, err := recordpolicy.GeneratedCodeValue(field.GeneratedCode, commit.Record.RecordID, at)
			if err != nil {
				return err
			}
			if value == expected {
				continue
			}
		case "conditional_update_many":
			if !supplied {
				continue
			}
		default:
			continue
		}
		return mutation.PolicyConflict(recordvalidation.GeneratedCodeReadOnly, commit.Object.Key, commit.Record.RecordID, field.Key)
	}
	return nil
}
