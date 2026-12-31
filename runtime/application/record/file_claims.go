package record

import (
	"context"
	"reflect"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

// fileReferenceValidator verifies newly claimed artifacts. Editing an unrelated
// field on a shared record must not require being the original uploader.
type fileReferenceValidator func(context.Context, definitionmodel.ObjectSchema, map[string]any, principalmodel.Principal) error

func (verify fileReferenceValidator) validateClaims(ctx context.Context, object definitionmodel.ObjectSchema, before, next map[string]any, actor principalmodel.Principal) error {
	var claims map[string]any
	for _, field := range object.Fields {
		if field.Type != recordmodel.RecordFileFieldType && field.Type != recordmodel.RecordFileListFieldType {
			continue
		}
		value := next[field.Key]
		if recordvalidation.RecordIsEmptyValue(value) || reflect.DeepEqual(before[field.Key], value) {
			continue
		}
		if verify == nil {
			return apperror.New(apperror.KindUnavailable, "backend.upload.file_reference_verifier_unavailable", nil, map[string]string{"field": field.Key})
		}
		if claims == nil {
			claims = make(map[string]any)
		}
		claims[field.Key] = value
	}
	if verify == nil {
		return nil
	}
	return verify(ctx, object, claims, actor)
}
