package service

import (
	"context"
	"slices"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// ReadDictionary is used after the object and field checks. Metadata's
// authenticated items endpoint does not grant access to any business field.
func (s *RecordValidationDomainService) ReadDictionary(ctx context.Context, objectKey, key string) (recordmodel.RecordDictionary, error) {
	if s == nil || s.dictionaries == nil {
		return recordmodel.RecordDictionary{}, recordServiceError(apperror.KindInternal, "backend.dictionary.unavailable", nil)
	}
	return s.dictionaries.ReadDictionary(ctx, objectKey, key)
}

// AuthorizeDictionaryChange checks the actual record before membership lookup.
// Clearing a selection is a write too. A status change in the same request
// cannot promote the caller's access to the field.
func (s *RecordContextualFieldPolicyDomainService) AuthorizeDictionaryChange(ctx context.Context, actor principalmodel.Principal, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange) error {
	for _, field := range object.Fields {
		if recordmodel.DictionaryKey(field) == "" {
			continue
		}
		if _, provided := change.Candidate.Data[field.Key]; !provided {
			continue
		}
		before, okBefore := recordmodel.DictionaryCodes(field, change.Before[field.Key])
		after, okAfter := recordmodel.DictionaryCodes(field, change.Candidate.Data[field.Key])
		if okBefore && okAfter && slices.Equal(before, after) {
			continue
		}
		target := change.Candidate
		if change.Before != nil {
			target.Data = change.Before
		}
		decision, err := s.Decide(ctx, actor, object, target, field.Key, "update")
		if err != nil {
			return err
		}
		if decision.Effect != "allow" {
			return recordServiceError(apperror.KindForbidden, "backend.validation.field_not_writable", nil, "field", field.Key)
		}
	}
	return nil
}
