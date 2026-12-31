package appschema

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/domainry/domainry-foundation/apperror"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// SQLite uses ordered TEXT for all decimal formats. Physical column types
// cannot tell whether a new model would reinterpret already encoded amounts.
// Check the previous projection before applying any DDL or replacing metadata.
func (s ApplicationSchemaStore) checkProjectDecimalStorage(ctx context.Context, model projectmodel.RuntimeModel) error {
	if s.metadata == nil || s.metadata.DefinitionStore() == nil {
		return fmt.Errorf("Metadata Definition store is unavailable")
	}
	previous, err := s.metadata.DefinitionStore().List(ctx, metadatasdk.DefinitionQuery{
		Owner: metadatasdk.DefinitionOwnerMetadata, ResourceType: "field", SourceID: model.ProjectKey,
	})
	if err != nil {
		return fmt.Errorf("load installed field contracts: %w", err)
	}
	if len(previous) == 0 {
		return nil
	}
	current := make(map[string]definitionmodel.FieldSchema)
	for _, object := range model.Objects {
		for _, field := range object.Fields {
			current[metadataJoinedKey(object.Key, field.Key)] = field
		}
	}
	for _, definition := range previous {
		if definition.ResourceType != "field" {
			continue
		}
		var installed definitionmodel.FieldSchema
		if err := json.Unmarshal(definition.Payload, &installed); err != nil {
			return fmt.Errorf("decode installed field %s: %w", definition.ResourceKey, err)
		}
		next := current[definition.ResourceKey]
		compatible, err := compatibleDecimalStorage(installed, next)
		if err != nil {
			return fmt.Errorf("compare decimal contract %s: %w", definition.ResourceKey, err)
		}
		if compatible {
			continue
		}
		// Include soft-deleted records, which may later be restored.
		statement, args, err := query.NewSelectBuilder(s.store.SQLRenderer, definition.ObjectKey).
			Columns("tenant_id").Where(query.IsNotNull(installed.Key)).Limit(1).Build()
		if err != nil {
			return fmt.Errorf("build populated field check: %w", err)
		}
		var tenant any
		err = s.database().QueryRowContext(ctx, statement, args...).Scan(&tenant)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check stored values for %s: %w", definition.ResourceKey, err)
		}
		return &apperror.AppError{Kind: apperror.KindConflict, Code: "backend.metadata.decimal_storage_conflict", Params: map[string]string{"object": definition.ObjectKey, "field": installed.Key}}
	}
	return nil
}

func compatibleDecimalStorage(before, after definitionmodel.FieldSchema) (bool, error) {
	exact := func(f definitionmodel.FieldSchema) bool { return f.Type == "currency" || f.Type == "percent" }
	if !exact(before) && !exact(after) {
		return true, nil
	}
	if before.Type != after.Type {
		return false, nil
	}
	a, err := recordmodel.RecordNormalizeDecimalConfig(before.Config)
	if err != nil {
		return false, err
	}
	b, err := recordmodel.RecordNormalizeDecimalConfig(after.Config)
	if err != nil {
		return false, err
	}
	// Rounding affects future input only. It never changes the scale or offset
	// used to read an existing, already normalized value.
	return a.Precision == b.Precision && a.Scale == b.Scale && a.CurrencyCode == b.CurrencyCode, nil
}
