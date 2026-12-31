package record

import (
	"context"

	recordmutation "github.com/domainry/domainry-runtime/runtime/application/recordmutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// createImportedBatch uses canonical create planning for every row. Workflow
// execution is deferred until the rows and optional receipt commit together.
func (s *RecordApplicationService) createImportedBatch(ctx context.Context, result recordmodel.RecordImportApplyResult, claim recordmodel.RecordMutationClaimResult, principal principalmodel.Principal) error {
	authorized, err := recordImportCreateAuthorizationPrincipal(principal, result.ObjectKey)
	if err != nil {
		return err
	}
	plans := make([]transactionmodel.MutationPlan, 0, len(result.Preview.Rows))
	for i, row := range result.Preview.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		plan, _, err := s.PlanLocalizedCreate(ctx, result.ObjectKey, recordvalidation.RecordCloneData(row.Data), row.Translations, authorized)
		if err != nil {
			return err
		}
		plans = append(plans, plan)
		if err := recordImportBatchYield(ctx, i+1); err != nil {
			return err
		}
	}
	var receipt recordmutation.MutationBatchReceiptCommit
	if claim.Execution.OperationID != "" {
		receipt = func(ctx context.Context, commits []transactionmodel.RecordMutationCommit) error {
			return s.recordMutationExecution.CommitImportBatch(ctx, claim, commits, result)
		}
	}
	return s.create.commitPlannedBatch(ctx, plans, receipt, authorized)
}

func (s *RecordCreateApplicationService) commitPlannedBatch(ctx context.Context, plans []transactionmodel.MutationPlan, receipt recordmutation.MutationBatchReceiptCommit, principal principalmodel.Principal) error {
	if err := s.dependencies.MutationKernel.CommitBatch(ctx, plans, receipt); err != nil {
		return recordCreateCommitError(err)
	}
	if run := s.dependencies.ExecuteWorkflow; run != nil {
		for _, plan := range plans {
			run(ctx, plan.CanonicalCommit().WorkflowIntents, principal)
		}
	}
	return nil
}
