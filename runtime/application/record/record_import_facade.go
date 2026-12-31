package record

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/telemetry"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordmutation "github.com/domainry/domainry-runtime/runtime/application/recordmutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"go.opentelemetry.io/otel/attribute"
)

func (s *RecordApplicationService) PlanCreateMutation(ctx context.Context, objectKey string, data map[string]any, recordID string, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, data, true); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	return s.create.PlanCreateMutation(ctx, objectKey, data, recordID, principal)
}

func (s *RecordApplicationService) PlanUpdateMutation(ctx context.Context, objectKey, recordID string, patch map[string]any, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, patch, false); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	return s.update.PlanUpdateMutation(ctx, objectKey, recordID, patch, principal)
}

func (s *RecordUpdateApplicationService) PlanUpdateMutation(ctx context.Context, objectKey, recordID string, patch map[string]any, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	return s.planUpdateMutation(ctx, objectKey, recordID, patch, nil, principal)
}
func (s *RecordUpdateApplicationService) planUpdateMutation(ctx context.Context, objectKey, recordID string, patch map[string]any, translations recordmodel.RecordTranslations, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	object, authorizationPrincipal, err := s.authorizeUpdateObject(ctx, principal, objectKey)
	if err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	if err := recordpolicy.RecordValidateRuntimeOwnedCRUD(object, "update"); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	authorizationScope, err := resolveRecordMutationScope(s.dependencies.ScopeForAction, authorizationPrincipal, object, "update")
	if err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	record, found, err := loadRecordMutationTarget(ctx, s.dependencies.LoadTargetForAction, s.dependencies.Repository, principal.TenantID, object, recordID, authorizationScope)
	if err != nil {
		operation := "get record"
		if s.dependencies.LoadTargetForAction != nil {
			operation = "get scoped mutation target"
		}
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, recordUpdateError(apperror.KindInternal, "backend.internal", err, "operation", operation)
	}
	if !found {
		if planned := recordservice.RecordPlannedRelations(ctx); planned[objectKey] != nil {
			record, found = planned[objectKey][recordID]
			found = found && !record.Deleted
		}
	}
	if !found {
		if s.dependencies.LoadTargetForAction == nil {
			return transactionmodel.MutationPlan{}, recordmodel.Record{}, recordUpdateError(apperror.KindNotFound, "backend.record.not_found", nil)
		}
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, recordUpdateError(apperror.KindForbidden, "backend.record.outside_scope", nil)
	}
	allowed, err := s.canAccessScope(ctx, authorizationPrincipal, object, record, false)
	if err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	if !allowed {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, recordUpdateError(apperror.KindForbidden, "backend.record.outside_scope", nil)
	}
	values, err := validatedTranslations(object, translations)
	if err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	planned, err := s.planUpdate(ctx, objectKey, object, record, patch, values, nil, principal, authorizationPrincipal, authorizationScope)
	if err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	return planned.plan, planned.record, nil
}

func (s *RecordApplicationService) EnqueueImportJob(ctx context.Context, objectKey string, rawCSV []byte, key string, principal principalmodel.Principal) (recordmodel.RecordBatchJob, bool, error) {
	return s.dataExchange.EnqueueImport(ctx, objectKey, rawCSV, key, principal)
}

func (s *RecordApplicationService) EnqueueImportStream(ctx context.Context, objectKey string, source io.Reader, filename, contentType string, maxBytes int64, key string, principal principalmodel.Principal) (recordmodel.RecordBatchJob, bool, error) {
	return s.dataExchange.EnqueueImportStream(ctx, objectKey, source, filename, contentType, maxBytes, key, principal)
}

func (s *RecordApplicationService) DispatchExportIdempotent(ctx context.Context, objectKey, key string, options RecordExportOptions, principal principalmodel.Principal) (RecordExportDispatch, error) {
	return s.dataExchange.DispatchExportIdempotent(ctx, objectKey, key, options, principal)
}

func (s *RecordApplicationService) DownloadExport(ctx context.Context, jobID string, principal principalmodel.Principal) (dataexchange.Artifact, error) {
	return s.dataExchange.DownloadExport(ctx, jobID, principal)
}

func (s *RecordApplicationService) StartDataExchangeWorker(ctx context.Context, interval time.Duration, limit int) <-chan struct{} {
	return s.dataExchange.StartWorker(ctx, interval, limit)
}

func (s *RecordApplicationService) PreviewImport(ctx context.Context, objectKey string, rawCSV []byte, principal principalmodel.Principal) (recordmodel.RecordImportPreview, error) {
	return s.importer.Preview(ctx, objectKey, rawCSV, principal)
}

func (s *RecordApplicationService) ApplyImport(ctx context.Context, objectKey string, rawCSV []byte, principal principalmodel.Principal) (recordmodel.RecordImportApplyResult, error) {
	return s.importer.Apply(ctx, objectKey, rawCSV, principal)
}

func (s *RecordApplicationService) ApplyImportIdempotent(ctx context.Context, objectKey string, rawCSV []byte, operationKey string, principal principalmodel.Principal) (recordmodel.RecordImportApplyResult, bool, error) {
	return s.importer.ApplyIdempotent(ctx, objectKey, rawCSV, operationKey, principal)
}

func (s *RecordApplicationService) CreateRecord(ctx context.Context, objectKey string, data map[string]any, principal principalmodel.Principal) (record recordmodel.Record, err error) {
	ctx, span := telemetry.StartUseCase(ctx, "record.create", attribute.String("object.key", objectKey))
	defer func() { telemetry.EndUseCase(span, err, "") }()
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, "", data, true); err != nil {
		return recordmodel.Record{}, err
	}
	return s.create.Create(ctx, objectKey, data, principal)
}

func (s *RecordApplicationService) CreateRecordIdempotent(ctx context.Context, objectKey string, data map[string]any, idempotencyKey string, principal principalmodel.Principal) (recordmodel.Record, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, "", data, true); err != nil {
		return recordmodel.Record{}, err
	}
	return s.create.CreateIdempotent(ctx, objectKey, data, idempotencyKey, principal)
}

func (s *RecordApplicationService) CreateRecordIdempotentResult(ctx context.Context, objectKey string, data map[string]any, idempotencyKey string, principal principalmodel.Principal) (recordmodel.Record, bool, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, false, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, "", data, true); err != nil {
		return recordmodel.Record{}, false, err
	}
	object, err := s.queryPolicy.ObjectForAction(principal, objectKey, "create")
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	if s.recordMutationExecution == nil {
		return recordmodel.Record{}, false, apperror.New(apperror.KindInternal, "backend.idempotency.receipt_unavailable", nil, nil)
	}
	replay, claim, found, err := s.recordMutationExecution.BeginCreate(ctx, objectKey, idempotencyKey, recordvalidation.RecordCloneData(data), principal)
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	if found {
		return recordpolicy.RecordFilterReadable(principal, object, replay), true, nil
	}
	created, err := s.create.CreateClaimed(ctx, objectKey, data, claim, principal)
	return created, false, err
}

func (s *RecordApplicationService) createImportedRecord(ctx context.Context, objectKey string, data map[string]any, principal principalmodel.Principal) (recordmodel.Record, error) {
	authorized, err := recordImportCreateAuthorizationPrincipal(principal, objectKey)
	if err != nil {
		return recordmodel.Record{}, err
	}
	return s.CreateRecord(ctx, objectKey, data, authorized)
}

func (s *RecordApplicationService) createImportedRecordIdempotentResult(ctx context.Context, objectKey string, data map[string]any, idempotencyKey string, principal principalmodel.Principal) (recordmodel.Record, bool, error) {
	authorized, err := recordImportCreateAuthorizationPrincipal(principal, objectKey)
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	return s.CreateRecordIdempotentResult(ctx, objectKey, data, idempotencyKey, authorized)
}

// recordImportCreateAuthorizationPrincipal delegates only the create effect
// needed to persist a validated import row. The derived bundle projects the
// exact import data predicate onto create and does not grant update, delete,
// export, or any other object operation.
func recordImportCreateAuthorizationPrincipal(principal principalmodel.Principal, objectKey string) (principalmodel.Principal, error) {
	objectKey = strings.TrimSpace(objectKey)
	if principal.AccessBundle != nil {
		bundle, err := identitysdk.DeriveExecutionAccess(*principal.AccessBundle, identitysdk.ExecutionGrant{
			Resource: identitysdk.ResourceType(objectKey), Action: "create",
			SourceResource: identitysdk.ResourceType(objectKey), SourceAction: "import",
		}, principal.AuthorizationEvaluationTime())
		if err != nil {
			return principalmodel.Principal{}, apperror.New(apperror.KindForbidden, "backend.permission.denied", err, nil)
		}
		authorized := principal
		authorized.AccessBundle = &bundle
		authorized.Permissions = authorized.PermissionKeys()
		return authorized, nil
	}
	if principal.SystemScope.Valid() && principal.Allows(objectKey, "import") {
		authorized := principal
		authorized.SystemCapabilities = append(append([]string(nil), principal.SystemCapabilities...), objectKey+".create")
		return authorized, nil
	}
	return principalmodel.Principal{}, apperror.New(apperror.KindForbidden, "backend.permission.denied", nil, nil)
}

func (s *RecordApplicationService) CreateLocalizedRecordIdempotentResult(ctx context.Context, objectKey string, data map[string]any, translations recordmodel.RecordTranslations, idempotencyKey string, principal principalmodel.Principal) (recordmodel.Record, bool, error) {
	if len(translations) == 0 {
		return s.CreateRecordIdempotentResult(ctx, objectKey, data, idempotencyKey, principal)
	}
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, false, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, "", data, true); err != nil {
		return recordmodel.Record{}, false, err
	}
	object, err := s.queryPolicy.ObjectForAction(principal, objectKey, "create")
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	localizedValues, err := recordvalidation.RecordNormalizeTranslations(object, translations)
	if err != nil {
		return recordmodel.Record{}, false, apperror.New(apperror.KindBadRequest, "backend.record.localized_values_invalid", err, map[string]string{"detail": err.Error()})
	}
	if s.recordMutationExecution == nil {
		return recordmodel.Record{}, false, apperror.New(apperror.KindInternal, "backend.idempotency.receipt_unavailable", nil, nil)
	}
	fingerprintInput := recordvalidation.RecordCloneData(data)
	fingerprintInput["__localized_values"] = localizedValues
	replay, claim, found, err := s.recordMutationExecution.BeginCreate(ctx, objectKey, idempotencyKey, fingerprintInput, principal)
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	if found {
		return recordpolicy.RecordFilterReadable(principal, object, replay), true, nil
	}
	created, err := s.create.CreateClaimedLocalized(ctx, objectKey, data, translations, claim, principal)
	return created, false, err
}

func (s *RecordApplicationService) UpdateRecord(ctx context.Context, objectKey, recordID string, patch map[string]any, principal principalmodel.Principal) (record recordmodel.Record, err error) {
	ctx, span := telemetry.StartUseCase(ctx, "record.update", attribute.String("object.key", objectKey))
	defer func() { telemetry.EndUseCase(span, err, "") }()
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, patch, false); err != nil {
		return recordmodel.Record{}, err
	}
	return s.update.Update(ctx, objectKey, recordID, patch, principal)
}

func (s *RecordApplicationService) UpdateRecordIdempotent(ctx context.Context, objectKey, recordID string, patch map[string]any, idempotencyKey string, principal principalmodel.Principal) (record recordmodel.Record, err error) {
	ctx, span := telemetry.StartUseCase(ctx, "record.update", attribute.String("object.key", objectKey))
	defer func() { telemetry.EndUseCase(span, err, "") }()
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, patch, false); err != nil {
		return recordmodel.Record{}, err
	}
	return s.update.UpdateIdempotent(ctx, objectKey, recordID, patch, idempotencyKey, principal)
}

func (s *RecordApplicationService) UpdateLocalizedRecord(ctx context.Context, objectKey, recordID string, patch map[string]any, translations recordmodel.RecordTranslations, principal principalmodel.Principal) (recordmodel.Record, error) {
	if len(translations) == 0 {
		return s.UpdateRecord(ctx, objectKey, recordID, patch, principal)
	}
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, patch, false); err != nil {
		return recordmodel.Record{}, err
	}
	return s.update.UpdateLocalized(ctx, objectKey, recordID, patch, translations, principal)
}

func (s *RecordApplicationService) UpdateLocalizedRecordIdempotent(ctx context.Context, objectKey, recordID string, patch map[string]any, translations recordmodel.RecordTranslations, idempotencyKey string, principal principalmodel.Principal) (recordmodel.Record, error) {
	if len(translations) == 0 {
		return s.UpdateRecordIdempotent(ctx, objectKey, recordID, patch, idempotencyKey, principal)
	}
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, patch, false); err != nil {
		return recordmodel.Record{}, err
	}
	return s.update.UpdateLocalizedIdempotent(ctx, objectKey, recordID, patch, translations, idempotencyKey, principal)
}

func (s *RecordApplicationService) ConditionalUpdateRecord(ctx context.Context, objectKey, recordID string, input transactionmodel.ConditionalUpdateInput, principal principalmodel.Principal) (recordmodel.Record, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, input.Patch, false); err != nil {
		return recordmodel.Record{}, err
	}
	return s.update.ConditionalUpdate(ctx, objectKey, recordID, input, principal)
}

func (s *RecordApplicationService) validateProfileBindingMutation(ctx context.Context, objectKey, recordID string, values map[string]any, creating bool) error {
	if s == nil || s.identityProfileExtensions == nil || len(values) == 0 {
		return nil
	}
	for _, extension := range s.identityProfileExtensions() {
		field := strings.TrimSpace(extension.IdentityRelationField)
		if strings.TrimSpace(extension.ObjectKey) != strings.TrimSpace(objectKey) || !extension.BindingLifecycle.AllowUnbound || field == "" {
			continue
		}
		value, present := values[field]
		if !present {
			continue
		}
		if creating && (value == nil || strings.TrimSpace(fmt.Sprint(value)) == "") {
			continue
		}
		if invocation, ok := recordmutation.MutationInvocationFromContext(ctx); ok && invocation.Source == transactionmodel.MutationSourceAction {
			for _, authority := range invocation.ProfileBindingAuthorities {
				if strings.TrimSpace(authority.ObjectKey) == strings.TrimSpace(objectKey) &&
					strings.TrimSpace(authority.ProfileID) == strings.TrimSpace(recordID) &&
					strings.TrimSpace(authority.FieldKey) == field &&
					strings.TrimSpace(authority.IdentityUserID) == strings.TrimSpace(fmt.Sprint(value)) {
					return nil
				}
			}
		}
		return apperror.New(apperror.KindForbidden, "backend.identity.profile_binding_command_required", nil, map[string]string{
			"object_key": objectKey,
			"field_key":  field,
		})
	}
	return nil
}

func (s *RecordApplicationService) DeleteRecord(ctx context.Context, objectKey, recordID string, principal principalmodel.Principal) (err error) {
	ctx, span := telemetry.StartUseCase(ctx, "record.delete", attribute.String("object.key", objectKey))
	defer func() { telemetry.EndUseCase(span, err, "") }()
	if err := recordAuthorizeCommand(principal); err != nil {
		return err
	}
	return s.delete.Delete(ctx, objectKey, recordID, principal)
}

func (s *RecordApplicationService) DeleteRecordExpected(ctx context.Context, objectKey, recordID, expectedUpdatedAt string, principal principalmodel.Principal) error {
	if err := recordAuthorizeCommand(principal); err != nil {
		return err
	}
	return s.delete.DeleteExpected(ctx, objectKey, recordID, expectedUpdatedAt, principal)
}

func (s *RecordApplicationService) DeleteRecordExpectedIdempotent(ctx context.Context, objectKey, recordID, expectedUpdatedAt, idempotencyKey string, principal principalmodel.Principal) (bool, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return false, err
	}
	return s.delete.DeleteExpectedIdempotent(ctx, objectKey, recordID, expectedUpdatedAt, idempotencyKey, principal)
}

func (s *RecordApplicationService) RestoreRecord(ctx context.Context, objectKey, recordID string, principal principalmodel.Principal) (recordmodel.Record, error) {
	if err := recordAuthorizeCommand(principal); err != nil {
		return recordmodel.Record{}, err
	}
	return s.restore.Restore(ctx, objectKey, recordID, principal)
}
