package validation

import (
	"context"
	"slices"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// DictionaryReader loads one authorized object binding. Persistence owns
// binding the read to the transaction that is about to write the record.
type DictionaryReader interface {
	ReadDictionary(ctx context.Context, objectKey, dictionaryKey string) (recordmodel.RecordDictionary, error)
}

// ValidateDictionaryChanges allows a historical selection to survive an
// unrelated edit. Every newly selected code must exist and be active.
func ValidateDictionaryChanges(ctx context.Context, reader DictionaryReader, object definitionmodel.ObjectSchema, before, after map[string]any) error {
	for _, field := range object.Fields {
		key := recordmodel.DictionaryKey(field)
		if key == "" {
			continue
		}
		value, present := after[field.Key]
		if !present {
			continue
		}
		previous, wasValid := recordmodel.DictionaryCodes(field, before[field.Key])
		codes, valid := recordmodel.DictionaryCodes(field, value)
		if !valid || !wasValid {
			return apperror.New(apperror.KindBadRequest, "backend.validation.invalid_option", nil, map[string]string{"field": field.Key})
		}
		var dictionary recordmodel.RecordDictionary
		loaded := false
		for _, code := range codes {
			if _, retained := slices.BinarySearch(previous, code); retained {
				continue
			}
			if !loaded {
				if reader == nil {
					return apperror.New(apperror.KindInternal, "backend.dictionary.unavailable", nil, nil)
				}
				var err error
				dictionary, err = reader.ReadDictionary(ctx, object.Key, key)
				if err != nil {
					return err
				}
				loaded = true
			}
			if !dictionary.Allows(code) {
				return apperror.New(apperror.KindBadRequest, "backend.validation.invalid_option", nil, map[string]string{"field": field.Key})
			}
		}
	}
	return nil
}
