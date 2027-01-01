package service

import (
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"

	"context"
	"sort"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

type RecordDeleteReference struct {
	Object definitionmodel.ObjectSchema
	Field  definitionmodel.FieldSchema
	Record recordmodel.Record
}

// RecordRelationClear groups every field referring to one target in one row.
// Its fields must be validated and written as a single authorized patch.
type RecordRelationClear struct {
	ObjectKey string
	RecordID  string
	Fields    []string
	TargetID  string
}

type RecordDeleteRelationCallbacks struct {
	SetNull func(context.Context, RecordRelationClear) error
	Cascade func(context.Context, RecordDeleteReference) error
}

// RecordDeleteRelationDomainService removes record relations.
type RecordDeleteRelationDomainService struct {
	repository recordrepository.RecordRepository
	schemaMap  func() map[string]definitionmodel.ObjectSchema
}

func NewRecordDeleteRelationDomainService(repository recordrepository.RecordRepository, schemaMap func() map[string]definitionmodel.ObjectSchema) *RecordDeleteRelationDomainService {
	return &RecordDeleteRelationDomainService{repository: repository, schemaMap: schemaMap}
}

func (s *RecordDeleteRelationDomainService) Apply(ctx context.Context, tenantID, targetObjectKey, targetRecordID string, callbacks RecordDeleteRelationCallbacks) error {
	references, err := s.References(ctx, tenantID, targetObjectKey, targetRecordID)
	if err != nil {
		return err
	}
	type row struct{ object, id string }
	fields := make(map[row][]string)
	for _, ref := range references {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch recordpolicy.RecordRelationDeletePolicy(ref.Field) {
		case "cascade":
			continue
		case "set_null":
			if !ref.Field.Required {
				key := row{ref.Object.Key, ref.Record.RecordID}
				fields[key] = append(fields[key], ref.Field.Key)
				continue
			}
		}
		return recordServiceError(apperror.KindConflict, "backend.relation.delete_restricted", nil,
			"object", targetObjectKey, "record", targetRecordID, "source_object", ref.Object.Key, "field", ref.Field.Key)
	}
	// Only run callbacks after every restrictive reference has been checked.
	// Preserve the deterministic order of each row's first matching field.
	for _, ref := range references {
		if err := ctx.Err(); err != nil {
			return err
		}
		if recordpolicy.RecordRelationDeletePolicy(ref.Field) == "cascade" {
			if callbacks.Cascade != nil {
				if err := callbacks.Cascade(ctx, ref); err != nil {
					return err
				}
			}
			continue
		}
		key := row{ref.Object.Key, ref.Record.RecordID}
		if keys := fields[key]; len(keys) > 0 && callbacks.SetNull != nil {
			clear := RecordRelationClear{ObjectKey: ref.Object.Key, RecordID: ref.Record.RecordID, Fields: keys, TargetID: targetRecordID}
			if err := callbacks.SetNull(ctx, clear); err != nil {
				return err
			}
			delete(fields, key)
		}
	}
	return nil
}

func (s *RecordDeleteRelationDomainService) References(ctx context.Context, tenantID, targetObjectKey, targetRecordID string) ([]RecordDeleteReference, error) {
	schema := s.schemaMap()
	keys := make([]string, 0, len(schema))
	for key := range schema {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	plan := plannedRelationsFrom(ctx)
	references := []RecordDeleteReference{}
	for _, key := range keys {
		object := schema[key]
		for _, field := range object.Fields {
			if field.Type != "relation" || relationTarget(field) != targetObjectKey {
				continue
			}
			for pageNumber := 1; ; pageNumber++ {
				page, err := s.repository.ListRecords(ctx, tenantID, object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(pageNumber, 200),
					AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted,
					Filters:           map[string]any{field.Key: targetRecordID},
				})
				if err != nil {
					return nil, recordInternalError("list relation delete references", err)
				}
				for _, record := range page.Items {
					if record.Deleted {
						continue
					}
					if record.TenantID != "" && record.TenantID != tenantID {
						return nil, recordInternalError("unexpected relation tenant", nil)
					}
					// The database still contains earlier explicit deletes until
					// Action commit. Only the exact authorized child can be skipped.
					// Persistence checks all surviving links after the writes.
					if plan.removes(tenantID, object.Key, record.RecordID) {
						continue
					}
					references = append(references, RecordDeleteReference{Object: object, Field: field, Record: record})
				}
				if !page.HasNext {
					break
				}
			}
		}
	}
	return references, nil
}
