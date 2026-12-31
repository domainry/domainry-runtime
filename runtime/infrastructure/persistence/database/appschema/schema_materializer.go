package appschema

import (
	"context"
	"fmt"
	"strings"

	"github.com/domainry/domainry-orm/query"
	recordschema "github.com/domainry/domainry-orm/recordschema"
	ormschema "github.com/domainry/domainry-orm/schema"

	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	appschemastorage "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema/storage"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

func (r ApplicationSchemaStore) loadPhysicalSchemaSnapshot(ctx context.Context, objects []definitionmodel.ObjectSchema) (*appschemastorage.PhysicalSchemaSnapshot, error) {
	inspector, ok := r.storage.(appschemastorage.BulkPhysicalSchemaInspector)
	if !ok {
		return nil, nil
	}
	tables := make([]string, 0, len(objects))
	seen := map[string]bool{}
	for _, object := range objects {
		table := strings.TrimSpace(object.Key)
		if table != "" && !seen[table] {
			tables = append(tables, table)
			seen[table] = true
		}
	}
	snapshot, err := inspector.PhysicalSchema(ctx, r.database(), r.store.SQLRenderer, r.store.DatabaseSchema(), tables)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (r ApplicationSchemaStore) ensureObjectStorage(ctx context.Context, object definitionmodel.ObjectSchema) error {
	return r.ensureObjectStorageWithPhysicalSchema(ctx, object, nil, nil)
}

func (r ApplicationSchemaStore) ensureObjectStorageWithPhysicalSchema(ctx context.Context, object definitionmodel.ObjectSchema, existingTypes map[string]string, indexes map[string]bool) error {
	schemaDB := r.schemaDatabase()
	constraintIndexed := metadataConstraintIndexedFields(object)
	// Core identity/time columns may be declared by metadata so callers can
	// query and sort them; they still resolve to the canonical physical columns.
	// The remaining Record metadata columns are infrastructure-owned and cannot
	// be redefined as business data.
	reserved := map[string]bool{
		"deleted": true, "ext_info": true, "create_by": true, "update_by": true,
		"owner_user_id": true, "owner_org_id": true,
		recordschema.EntityIDColumn(object.Key): true,
	}
	for _, field := range object.Fields {
		if reserved[strings.TrimSpace(field.Key)] {
			return fmt.Errorf("object %s field %s conflicts with a Record system column", object.Key, field.Key)
		}
	}
	// Declare the complete fresh table at once. Creating only system columns
	// and then appending business fields would bypass the ORM's column order.
	// System columns remain owned by recordschema; only active business fields
	// are supplied here using the storage profile's exact typed definitions.
	if len(existingTypes) == 0 {
		columns := []ormschema.ColumnDefinition{}
		for _, field := range object.Fields {
			field = metadataConstraintIndexedField(field, constraintIndexed[field.Key])
			fieldKey := strings.TrimSpace(field.Key)
			if fieldKey == "" || strings.TrimSpace(field.DisabledAt) != "" || recordSystemField(object.Key, fieldKey) {
				continue
			}
			columns = append(columns, ormschema.Column(fieldKey, r.storage.FieldType(field, metadataFieldIndexed(field))))
		}
		createStatement, createArgs, buildErr := recordschema.NewTable(r.store.SQLRenderer, object.Key).IfNotExists().Columns(columns...).Build()
		if buildErr != nil {
			return fmt.Errorf("build object table %s: %w", object.Key, buildErr)
		}
		if _, err := schemaDB.ExecContext(ctx, createStatement, createArgs...); err != nil {
			return fmt.Errorf("ensure object table %s: %w", object.Key, err)
		}
	}
	existing := map[string]bool{}
	if len(existingTypes) > 0 {
		for column := range existingTypes {
			existing[column] = true
		}
	} else {
		var err error
		existing, err = r.tableColumns(ctx, object.Key)
		if err != nil {
			return err
		}
	}
	if indexes == nil {
		var err error
		indexes, err = r.tableIndexes(ctx, object.Key)
		if err != nil {
			return err
		}
	}
	ensureIndex := func(name string, unique bool, columns ...string) error {
		if indexes[name] {
			return nil
		}
		if err := r.createIndexKnownMissing(ctx, object.Key, name, unique, columns...); err != nil {
			return err
		}
		indexes[name] = true
		return nil
	}
	for _, required := range []string{"id", "tenant_id", recordschema.EntityIDColumn(object.Key)} {
		if !existing[required] {
			return fmt.Errorf("object %s is missing required Record system column %s", object.Key, required)
		}
	}
	for _, columnName := range []string{"deleted", "ext_info", "create_by", "update_by", "owner_user_id", "owner_org_id"} {
		if existing[columnName] {
			continue
		}
		column, ok := recordschema.SystemColumn(object.Key, columnName)
		if !ok {
			return fmt.Errorf("record system column %s is unavailable", columnName)
		}
		statement, args, buildErr := ormschema.NewAddColumn(r.store.SQLRenderer, object.Key, column).Build()
		if buildErr != nil {
			return fmt.Errorf("build record system column %s.%s: %w", object.Key, columnName, buildErr)
		}
		if _, err := schemaDB.ExecContext(ctx, statement, args...); err != nil {
			return fmt.Errorf("add record system column %s.%s: %w", object.Key, columnName, err)
		}
		existing[columnName] = true
	}
	if batchAdder, ok := r.storage.(appschemastorage.BatchColumnAdder); ok {
		additions := []appschemastorage.ColumnDefinition{}
		pending := map[string]bool{}
		for _, field := range object.Fields {
			field = metadataConstraintIndexedField(field, constraintIndexed[field.Key])
			fieldKey := strings.TrimSpace(field.Key)
			if fieldKey == "" || strings.TrimSpace(field.DisabledAt) != "" || recordSystemField(object.Key, fieldKey) || existing[fieldKey] || pending[fieldKey] {
				continue
			}
			additions = append(additions, appschemastorage.ColumnDefinition{Name: fieldKey, Type: r.metadataSQLTypeForField(field)})
			pending[fieldKey] = true
		}
		if len(additions) > 0 {
			if _, err := schemaDB.ExecContext(ctx, batchAdder.BatchAddColumnsSQL(r.store.SQLRenderer, object.Key, additions)); err != nil {
				return fmt.Errorf("add object columns for %s: %w", object.Key, err)
			}
			for _, addition := range additions {
				existing[addition.Name] = true
				if existingTypes == nil {
					existingTypes = map[string]string{}
				}
				existingTypes[addition.Name] = addition.Type
			}
		}
	}
	if err := ensureIndex(r.metadataFieldIndexName(object.Key, "tenant_id_id", false), false, "tenant_id", "id"); err != nil {
		return fmt.Errorf("create tenant record page index for %s: %w", object.Key, err)
	}
	if err := ensureIndex(r.metadataFieldIndexName(object.Key, "owner_user_id", false), false, "tenant_id", "owner_user_id"); err != nil {
		return fmt.Errorf("create owner user index for %s: %w", object.Key, err)
	}
	if err := ensureIndex(r.metadataFieldIndexName(object.Key, "owner_org_id", false), false, "tenant_id", "owner_org_id"); err != nil {
		return fmt.Errorf("create owner organization index for %s: %w", object.Key, err)
	}
	for _, field := range object.Fields {
		field = metadataConstraintIndexedField(field, constraintIndexed[field.Key])
		fieldKey := strings.TrimSpace(field.Key)
		if fieldKey == "" || strings.TrimSpace(field.DisabledAt) != "" || recordSystemField(object.Key, fieldKey) {
			continue
		}
		if existing[fieldKey] && metadataRequiresExactPhysicalType(field) {
			if existingTypes == nil {
				var typeErr error
				existingTypes, typeErr = r.tableColumnTypes(ctx, object.Key)
				if typeErr != nil {
					return typeErr
				}
			}
			currentType := existingTypes[fieldKey]
			targetType := r.metadataSQLTypeForField(field)
			if !metadataColumnTypeMatches(currentType, targetType) {
				return metadataPhysicalSchemaMismatch(object.Key, fieldKey, targetType, currentType)
			}
		}
		if !existing[fieldKey] {
			// Source-model additions use the same exact typed declarations as
			// fresh tables. Backfills below run before required-field validation.
			addColumn, args, buildErr := ormschema.NewAddColumn(r.store.SQLRenderer, object.Key,
				ormschema.Column(fieldKey, r.storage.FieldType(field, metadataFieldIndexed(field))),
			).Build()
			if buildErr != nil {
				return fmt.Errorf("build object column %s.%s: %w", object.Key, fieldKey, buildErr)
			}
			if _, err := schemaDB.ExecContext(ctx, addColumn, args...); err != nil {
				return fmt.Errorf("add column %s.%s: %w", object.Key, fieldKey, err)
			}
			existing[fieldKey] = true
		}
		if backfillValue := field.FieldBackfillValue(); backfillValue != nil {
			backfill, args, buildErr := query.NewUpdateBuilder(r.store.SQLRenderer, object.Key).Set(fieldKey, r.metadataDBFieldValue(field, backfillValue)).Where(query.IsNull(fieldKey)).Build()
			if buildErr != nil {
				return fmt.Errorf("build default for %s.%s: %w", object.Key, fieldKey, buildErr)
			}
			if _, err := schemaDB.ExecContext(ctx, backfill, args...); err != nil {
				return fmt.Errorf("initialize default for %s.%s: %w", object.Key, fieldKey, err)
			}
		}
		indexName := r.metadataFieldIndexName(object.Key, fieldKey, false)
		uniqueIndexName := r.metadataFieldIndexName(object.Key, fieldKey, true)
		if field.Unique {
			if indexes[indexName] {
				if err := r.dropManagedIndex(ctx, object.Key, indexName); err != nil {
					return err
				}
				delete(indexes, indexName)
			}
			if !indexes[uniqueIndexName] {
				if err := ensureIndex(uniqueIndexName, true, "tenant_id", fieldKey); err != nil {
					return fmt.Errorf("create unique field index %s: %w", uniqueIndexName, err)
				}
				indexes[uniqueIndexName] = true
			}
		} else if metadataFieldIndexed(field) {
			if indexes[uniqueIndexName] {
				if err := r.dropManagedIndex(ctx, object.Key, uniqueIndexName); err != nil {
					return err
				}
				delete(indexes, uniqueIndexName)
			}
			if !indexes[indexName] {
				if err := ensureIndex(indexName, false, fieldKey); err != nil {
					return fmt.Errorf("create field index %s: %w", indexName, err)
				}
				indexes[indexName] = true
			}
		} else {
			for _, managed := range []string{indexName, uniqueIndexName} {
				if indexes[managed] {
					if err := r.dropManagedIndex(ctx, object.Key, managed); err != nil {
						return err
					}
					delete(indexes, managed)
				}
			}
		}
	}
	desiredPublicIndexes := make(map[string]bool, len(object.PublicResources))
	for _, resource := range object.PublicResources {
		indexName := r.publicResourceAccessIndexName(object.Key, resource)
		desiredPublicIndexes[indexName] = true
		if indexes[indexName] {
			continue
		}
		if err := ensureIndex(indexName, true, strings.TrimSpace(resource.AccessKeyField)); err != nil {
			return fmt.Errorf("create public resource access index %s: %w", indexName, err)
		}
		indexes[indexName] = true
	}
	for existingIndex := range indexes {
		if !strings.HasPrefix(existingIndex, "uidx_public_") || desiredPublicIndexes[existingIndex] {
			continue
		}
		if err := r.dropManagedIndex(ctx, object.Key, existingIndex); err != nil {
			return err
		}
		delete(indexes, existingIndex)
	}
	for _, validation := range object.Validations {
		kind := strings.TrimSpace(validation.Type)
		if kind != "composite_unique" || len(validation.Fields) == 0 {
			continue
		}
		indexName := r.uniqueIndexName(object.Key, validation.Fields)
		if indexes[indexName] {
			continue
		}
		fields := []string{}
		for _, field := range validation.Fields {
			if field = strings.TrimSpace(field); field != "" {
				fields = append(fields, field)
			}
		}
		if len(fields) == 0 {
			continue
		}
		fields = append([]string{"tenant_id"}, fields...)
		if err := ensureIndex(indexName, true, fields...); err != nil {
			return fmt.Errorf("create unique index %s: %w", indexName, err)
		}
	}
	desiredOrdinaryIndexes := map[string]bool{}
	for _, validation := range object.Validations {
		if strings.TrimSpace(validation.Type) != "ordinary_index" || len(validation.Fields) < 2 {
			continue
		}
		indexName := r.ordinaryIndexName(object.Key, validation.Fields)
		desiredOrdinaryIndexes[indexName] = true
		if indexes[indexName] {
			continue
		}
		fields := append([]string{"tenant_id"}, validation.Fields...)
		if err := ensureIndex(indexName, false, fields...); err != nil {
			return fmt.Errorf("create ordinary composite index %s: %w", indexName, err)
		}
	}
	for existingIndex := range indexes {
		if !strings.HasPrefix(existingIndex, "idx_composite_") || desiredOrdinaryIndexes[existingIndex] {
			continue
		}
		if err := r.dropManagedIndex(ctx, object.Key, existingIndex); err != nil {
			return err
		}
		delete(indexes, existingIndex)
	}
	conditionalPolicies, err := recordvalidation.RecordConditionalUniquePolicies(object)
	if err != nil {
		return err
	}
	if err := r.reconcileConditionalIndexes(ctx, object.Key, conditionalPolicies, indexes); err != nil {
		return err
	}
	temporalPolicies, err := recordvalidation.RecordTemporalExclusionPolicies(object)
	if err != nil {
		return err
	}
	for _, policy := range temporalPolicies {
		fields := append([]string{"tenant_id"}, policy.ScopeFields...)
		fields = append(fields, policy.StartField, policy.EndField)
		indexName := r.temporalExclusionIndexName(object.Key, policy.Key, fields)
		if indexes[indexName] {
			continue
		}
		if err := ensureIndex(indexName, false, fields...); err != nil {
			return fmt.Errorf("create temporal exclusion index %s: %w", indexName, err)
		}
	}
	for _, validation := range object.Validations {
		var fields []string
		switch {
		case validation.AggregateLimit != nil && validation.AggregateLimit.Child == object.Key:
			a := validation.AggregateLimit
			fields = []string{"tenant_id", a.RelationField, "deleted"}
			if a.StatusField != "" {
				fields = append(fields, a.StatusField)
			}
		case validation.RelationGuard != nil && validation.RelationGuard.Child == object.Key:
			g := validation.RelationGuard
			fields = []string{"tenant_id", g.RelationField, "deleted"}
			if g.StatusField != "" {
				fields = append(fields, g.StatusField)
			}
			if g.Value.Key != "" {
				fields = append(fields, g.Value.Key)
			}
		default:
			continue
		}
		name := r.relatedAggregateIndexName(object.Key, validation.Key, fields)
		if !indexes[name] {
			if err := ensureIndex(name, false, fields...); err != nil {
				return fmt.Errorf("create aggregate index %s: %w", name, err)
			}
		}
	}
	aggregatePolicies, err := recordvalidation.RecordRelatedAggregateInvariants(object)
	if err != nil {
		return err
	}
	for _, policy := range aggregatePolicies {
		fields := []string{"tenant_id", policy.RelationField}
		if policy.StatusField != "" {
			fields = append(fields, policy.StatusField)
		}
		indexName := r.relatedAggregateIndexName(object.Key, policy.Key, fields)
		if indexes[indexName] {
			continue
		}
		if err := ensureIndex(indexName, false, fields...); err != nil {
			return fmt.Errorf("create related aggregate index %s: %w", indexName, err)
		}
	}
	return nil
}

func recordSystemField(objectKey, fieldKey string) bool {
	_, ok := recordschema.SystemColumn(objectKey, fieldKey)
	return ok
}

func metadataConstraintIndexedFields(object definitionmodel.ObjectSchema) map[string]bool {
	result := map[string]bool{}
	for _, validation := range object.Validations {
		if strings.TrimSpace(validation.Type) == "composite_unique" {
			for _, field := range validation.Fields {
				result[strings.TrimSpace(field)] = true
			}
		}
		if strings.TrimSpace(validation.Type) == "ordinary_index" {
			for _, field := range validation.Fields {
				result[strings.TrimSpace(field)] = true
			}
		}
		if strings.TrimSpace(validation.Type) == recordvalidation.ConditionalUniqueValidationType {
			for _, field := range validation.Fields {
				result[strings.TrimSpace(field)] = true
			}
			result[recordvalidation.RecordConfigString(validation.Config["condition_field"])] = true
		}
		if strings.TrimSpace(validation.Type) == "temporal_exclusion" {
			for _, key := range []string{"start_field", "end_field"} {
				result[recordvalidation.RecordConfigString(validation.Config[key])] = true
			}
			for _, field := range recordStringValues(validation.Config["scope_fields"]) {
				result[field] = true
			}
		}
		if g := validation.RelationGuard; g != nil && g.Child == object.Key {
			result[g.RelationField], result[g.StatusField], result[g.Value.Key] = true, true, true
		}
		if a := validation.AggregateLimit; a != nil && a.Child == object.Key {
			result[a.RelationField], result[a.StatusField] = true, true
		}
		if strings.TrimSpace(validation.Type) == "related_aggregate_invariant" {
			result[recordvalidation.RecordConfigString(validation.Config["relation_field"])] = true
			result[recordvalidation.RecordConfigString(validation.Config["status_field"])] = true
		}
	}
	delete(result, "")
	return result
}

func (r ApplicationSchemaStore) createConditionalUniqueIndex(ctx context.Context, table, indexName string, policy recordvalidation.RecordConditionalUniquePolicy) error {
	return r.createConditionalUniqueIndexWithSnapshot(ctx, table, indexName, policy, nil)
}

func (r ApplicationSchemaStore) createConditionalUniqueIndexWithSnapshot(ctx context.Context, table, indexName string, policy recordvalidation.RecordConditionalUniquePolicy, indexes map[string]bool) error {
	plan := r.storage.ConditionalUniquePlan(r.store.SQLRenderer, table, indexName, policy)
	if plan.GuardColumn != "" {
		columns, err := r.tableColumns(ctx, table)
		if err != nil {
			return err
		}
		if !columns[plan.GuardColumn] {
			if _, err := r.schemaDatabase().ExecContext(ctx, plan.AddGuardStatement); err != nil {
				return fmt.Errorf("add conditional unique guard %s: %w", plan.GuardColumn, err)
			}
		}
		if indexes == nil {
			return r.createIndexIfMissing(ctx, table, indexName, true, plan.IndexFields...)
		}
		return r.createIndexKnownMissing(ctx, table, indexName, true, plan.IndexFields...)
	}
	if _, err := r.schemaDatabase().ExecContext(ctx, plan.PartialStatement); err != nil {
		return fmt.Errorf("create partial unique index: %w", err)
	}
	return nil
}

func metadataConstraintIndexedField(field definitionmodel.FieldSchema, indexed bool) definitionmodel.FieldSchema {
	if !indexed {
		return field
	}
	config := make(map[string]any, len(field.Config)+1)
	for key, value := range field.Config {
		config[key] = value
	}
	config["indexed"] = true
	field.Config = config
	return field
}

func recordStringValues(value any) []string {
	result := []string{}
	switch values := value.(type) {
	case []string:
		for _, value := range values {
			if value = strings.TrimSpace(value); value != "" {
				result = append(result, value)
			}
		}
	case []any:
		for _, value := range values {
			if text := strings.TrimSpace(fmt.Sprint(value)); text != "" && text != "<nil>" {
				result = append(result, text)
			}
		}
	}
	return result
}

func metadataDBValue(value any) any {
	switch typed := value.(type) {
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	default:
		return value
	}
}

func (r ApplicationSchemaStore) metadataDBFieldValue(field definitionmodel.FieldSchema, value any) any {
	if strings.TrimSpace(field.Type) == "datetime" {
		return timevalue.Millis(value)
	}
	if recordmodel.RecordIsStructuredFieldType(field.Type) {
		if encoded, err := recordmodel.RecordEncodeStructuredFieldValue(field, value); err == nil {
			return encoded
		}
		return value
	}
	if field.Type == "currency" || field.Type == "percent" {
		config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
		if err != nil {
			return value
		}
		if r.store.RuntimeEngine != nil && r.store.RuntimeEngine.OrderedDecimalTextStorage() {
			if encoded, err := recordmodel.RecordEncodeSQLiteDecimal(value, config); err == nil {
				return encoded
			}
		}
		if normalized, err := recordmodel.RecordNormalizeDecimal(value, config); err == nil {
			return normalized
		}
	}
	return metadataDBValue(value)
}

func (r ApplicationSchemaStore) tableColumns(ctx context.Context, table string) (map[string]bool, error) {
	return r.storage.Columns(ctx, r.database(), r.store.SQLRenderer, r.store.DatabaseSchema(), table)
}

func (r ApplicationSchemaStore) tableColumnTypes(ctx context.Context, table string) (map[string]string, error) {
	return r.storage.ColumnTypes(ctx, r.database(), r.store.SQLRenderer, r.store.DatabaseSchema(), table)
}

func metadataColumnTypeMatches(current, target string) bool {
	normalize := func(value string) string {
		return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(value), " ", ""))
	}
	return normalize(current) == normalize(target)
}

func metadataRequiresExactPhysicalType(field definitionmodel.FieldSchema) bool {
	switch strings.TrimSpace(field.Type) {
	case "currency", "percent", "integer", "file", "file_list", "multi_select", "json":
		return true
	default:
		return false
	}
}

func metadataPhysicalSchemaMismatch(objectKey, columnKey, expectedType, actualType string) error {
	return &appschemamodel.ApplicationSchemaPhysicalSchemaMismatchError{
		ObjectKey:    strings.TrimSpace(objectKey),
		ColumnKey:    strings.TrimSpace(columnKey),
		ExpectedType: strings.TrimSpace(expectedType),
		ActualType:   strings.TrimSpace(actualType),
	}
}

func (r ApplicationSchemaStore) tableIndexes(ctx context.Context, table string) (map[string]bool, error) {
	return r.storage.Indexes(ctx, r.database(), r.store.SQLRenderer, r.store.DatabaseSchema(), table)
}

func (r ApplicationSchemaStore) dropManagedIndex(ctx context.Context, table, index string) error {
	if err := r.storage.DropIndex(ctx, r.schemaDatabase(), r.store.SQLRenderer, table, index); err != nil {
		return fmt.Errorf("drop index %s: %w", index, err)
	}
	return nil
}
