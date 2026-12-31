package record

import (
	"context"
	"slices"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
)

func (s *RecordApplicationService) dictionaryOptions(ctx context.Context, source definitionmodel.ObjectSchema, field definitionmodel.FieldSchema, request RecordReferenceOptionRequest, actor principalmodel.Principal) (RecordReferenceOptionPage, error) {
	var empty RecordReferenceOptionPage
	if _, err := s.objectForAction(actor, source.Key, "read"); err != nil {
		return empty, err
	}
	if !recordpolicy.RecordCanReadObjectFieldKeyForPrincipal(actor, source, field.Key) ||
		recordpolicy.RecordFieldReadMaskedForPrincipal(actor, source.Key, field.Key) ||
		recordpolicy.RecordFieldRequiresPolicyEvaluation(actor, source.Key, field.Key, "read") {
		return empty, apperror.New(apperror.KindForbidden, "backend.dictionary.denied", nil, nil)
	}
	languages := recordmodel.RecordListQuery{Locale: request.Locale, FallbackLocale: request.FallbackLocale}
	if err := languages.NormalizeContentLocales(); err != nil {
		return empty, apperror.New(apperror.KindBadRequest, "backend.record.locale_invalid", err, nil)
	}
	var retained []string
	if request.RecordID != "" {
		// A client cannot enumerate retired codes by submitting arbitrary IDs.
		row, err := s.GetRecord(ctx, source.Key, request.RecordID, actor)
		if err != nil {
			return empty, err
		}
		retained, _ = recordmodel.DictionaryCodes(field, row.Data[field.Key])
	}
	dict, err := s.dictionaries.ReadDictionary(ctx, source.Key, recordmodel.DictionaryKey(field))
	if err != nil {
		return empty, err
	}
	query := strings.ToLower(strings.TrimSpace(request.Query))
	matched := make([]RecordReferenceOption, 0, len(dict.Choices))
	for _, c := range dict.Choices {
		if !c.Active && !slices.Contains(retained, c.Code) {
			continue
		}
		name := c.Name(languages.Locale, languages.FallbackLocale)
		if query != "" && !strings.Contains(strings.ToLower(name), query) && !strings.Contains(strings.ToLower(c.Code), query) {
			continue
		}
		matched = append(matched, RecordReferenceOption{ID: c.Code, Name: name, Disabled: !c.Active})
	}
	return referenceOptionPage(matched, request), nil
}

func referenceOptionPage(items []RecordReferenceOption, request RecordReferenceOptionRequest) RecordReferenceOptionPage {
	limit := request.Limit
	if limit <= 0 {
		limit = recordReferenceDefaultLimit
	}
	limit = min(limit, recordReferenceMaximumLimit)
	page := max(1, request.Page)
	if page-1 > len(items)/limit {
		return RecordReferenceOptionPage{Items: []RecordReferenceOption{}}
	}
	start := (page - 1) * limit
	end := min(len(items), start+limit)
	return RecordReferenceOptionPage{Items: items[start:end], HasMore: end < len(items)}
}

// addDictionaryHints is deliberately preview-only. No labels or retired
// options are copied into a stored import receipt. The ordinary options route
// enforces the same object, field and Metadata read grants as the picker.
func (s *RecordImportApplicationService) addDictionaryHints(ctx context.Context, object definitionmodel.ObjectSchema, preview recordmodel.RecordImportPreview, actor principalmodel.Principal) {
	if preview.InvalidRows == 0 || s.dependencies.Options == nil || !recordmodel.HasDictionary(object) {
		return
	}
	hints := map[string]string{}
	for _, row := range preview.ErrorRows {
		for i := range row.Issues {
			issue := &row.Issues[i]
			if issue.Code != "backend.validation.invalid_option" {
				continue
			}
			text, lookedUp := hints[issue.Field]
			if !lookedUp {
				hints[issue.Field] = ""
				dynamic := slices.ContainsFunc(object.Fields, func(field definitionmodel.FieldSchema) bool {
					return field.Key == issue.Field && recordmodel.DictionaryKey(field) != ""
				})
				if !dynamic {
					continue
				}
				page, err := s.dependencies.Options(ctx, object.Key, issue.Field, RecordReferenceOptionRequest{Limit: 10}, actor)
				if err != nil {
					continue
				}
				var values []string
				for _, item := range page.Items {
					if !item.Disabled {
						values = append(values, item.ID)
					}
				}
				text = strings.Join(values, ", ")
				hints[issue.Field] = text
			}
			if text != "" {
				if issue.Params == nil {
					issue.Params = map[string]string{}
				}
				issue.Params["options"] = text
			}
		}
	}
}
