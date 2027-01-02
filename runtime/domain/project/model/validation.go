package projectmodel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	definitioncontract "github.com/domainry/domainry-runtime/runtime/domain/definition/contract"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

var stableKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var runtimeOwnedObjectKeys = map[string]bool{
	"record_timer":       true,
	"record_timer_event": true,
}

type Issue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Issues))
	for index, issue := range e.Issues {
		parts[index] = fmt.Sprintf("%s at %s: %s", issue.Code, issue.Pointer, issue.Message)
	}
	return strings.Join(parts, "; ")
}

// Validate checks the JSON-owned project model. knownPermissions is the
// frozen Runtime/project definition catalog; nil defers that cross-registry
// check while still validating the model's internal graph.
func Validate(model Model, knownPermissions map[string]bool) error {
	issues := []Issue{}
	add := func(code, pointer, message string) {
		issues = append(issues, Issue{Code: code, Pointer: pointer, Message: message})
	}
	if !stableKeyPattern.MatchString(strings.TrimSpace(model.Project.Key)) {
		add("project_model.project_key_invalid", "/project/key", "project key must be a stable lowercase identifier")
	}
	if strings.TrimSpace(model.Project.Name) == "" {
		add("project_model.project_name_required", "/project/name", "project name is required")
	}
	if mode := strings.TrimSpace(model.Project.SubjectErasureDefault); mode != "" && mode != "retain" && mode != "anonymize" && mode != "delete" {
		add("project_model.subject_erasure_default_invalid", "/project/subject_erasure_default", "subject erasure default must be retain, anonymize, or delete")
	}
	if err := (RuntimeModel{TimeZone: model.Project.TimeZone}).ValidateTimeZone(); err != nil {
		add("project_model.time_zone_invalid", "/project/time_zone", err.Error())
	}
	for key, object := range model.Objects {
		path := "/objects/" + pointerToken(key)
		if !stableKeyPattern.MatchString(key) || object.Key != key {
			add("project_model.object_key_invalid", path, "object map key must be a stable lowercase identifier")
		}
		if runtimeOwnedObjectKeys[key] || definitioncontract.IsFoundationObjectKey(key) {
			add("project_model.object_key_reserved", path, "object key is owned by Runtime or Identity")
		}
		if strings.TrimSpace(object.Name) == "" {
			add("project_model.object_name_required", path+"/name", "object name is required")
		}
		validateDirectGrantCapabilities(object, path, add)
		validateObjectFields(model, object, path, add)
		validateRestorePolicy(object, path, add)
		validateRecordRetention(model, object, path, add)
		validateLedgerPolicy(model, object, path, add)
		_, constraintIssues := object.compileConstraints(model.Objects)
		issues = append(issues, constraintIssues...)
		if parent := object.AuthorizationParent; parent != nil {
			owner, found := model.Objects[parent.ObjectKey]
			field, relationFound := object.Fields[parent.RelationField]
			if !found || parent.ObjectKey == key || owner.AuthorizationParent != nil || !relationFound || field.Type != "relation" || !field.Required || relationFieldTarget(field) != parent.ObjectKey {
				add("project_model.authorization_parent_invalid", path+"/authorization_parent", "authorization parent must be a direct required relation to an independent object")
			}
			capabilities := definitionmodel.EffectiveObjectCapabilities(definitionmodel.ObjectSchema{Capabilities: object.Capabilities})
			if capabilities.Create || capabilities.Update || capabilities.Delete || capabilities.Import || capabilities.Export {
				add("project_model.authorization_parent_invalid", path+"/authorization_parent", "dependent objects only allow generic reads; writes belong to parent Actions")
			}
		}
	}
	for key, role := range model.Roles {
		path := "/roles/" + pointerToken(key)
		if !stableKeyPattern.MatchString(key) || role.Key != key {
			add("project_model.role_key_invalid", path, "role map key must be a stable lowercase identifier")
		}
		if strings.TrimSpace(role.Name) == "" {
			add("project_model.role_name_required", path+"/name", "role name is required")
		}
		seenPermissions := map[string]bool{}
		for index, permission := range role.Permissions {
			permissionKey := strings.TrimSpace(permission.PermissionKey)
			permissionPath := fmt.Sprintf("%s/permissions/%d/permission_key", path, index)
			if permissionKey == "" || seenPermissions[permissionKey] {
				add("project_model.permission_invalid", permissionPath, "permission key must be non-empty and unique within the role")
			}
			seenPermissions[permissionKey] = true
			if knownPermissions != nil && !knownPermissions[permissionKey] {
				add("project_model.permission_unknown", permissionPath, fmt.Sprintf("permission %q is not published by an object or code registry", permissionKey))
			}
			if permission.DataPolicy == nil && !permission.DataScope.Valid() {
				add("project_model.data_scope_invalid", fmt.Sprintf("%s/permissions/%d/data_scope", path, index), "permission requires one supported data scope")
			}
			if permission.DataPolicy != nil && permission.DataScope != "" {
				add("project_model.data_policy_ambiguous", fmt.Sprintf("%s/permissions/%d", path, index), "data_scope and data_policy are mutually exclusive")
			}
		}
		validateRoleObjectPolicies(model, role, path, add)
	}
	adminRole := strings.TrimSpace(model.Project.InitialTenantAdministratorRole)
	if adminRole == "" || model.Roles[adminRole].Key == "" {
		add("project_model.initial_admin_role_invalid", "/project/initial_tenant_administrator_role", "initial administrator role must reference a declared role")
	}
	validateIdentityProfiles(model, add)
	if len(issues) == 0 {
		return nil
	}
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Pointer == issues[j].Pointer {
			return issues[i].Code < issues[j].Code
		}
		return issues[i].Pointer < issues[j].Pointer
	})
	return &ValidationError{Issues: issues}
}

func validateDirectGrantCapabilities(object Object, path string, add func(string, string, string)) {
	if object.DirectGrantCapabilities == nil {
		return
	}
	executable := definitionmodel.EffectiveObjectCapabilities(definitionmodel.ObjectSchema{Capabilities: object.Capabilities})
	direct := *object.DirectGrantCapabilities
	for _, operation := range []struct {
		key        string
		direct     bool
		executable bool
	}{
		{key: "create", direct: direct.Create, executable: executable.Create},
		{key: "read", direct: direct.Read, executable: executable.Read},
		{key: "update", direct: direct.Update, executable: executable.Update},
		{key: "delete", direct: direct.Delete, executable: executable.Delete},
		{key: "import", direct: direct.Import, executable: executable.Import},
		{key: "export", direct: direct.Export, executable: executable.Export},
	} {
		if operation.direct && !operation.executable {
			add("project_model.direct_grant_capability_not_executable", path+"/direct_grant_capabilities/"+operation.key, "a directly grantable operation must also be executable")
		}
	}
}

func validateObjectFields(model Model, object Object, path string, add func(string, string, string)) {
	validateFieldPolicies(model, object, path, add)
	validateImportColumns(object, path, add)
	if len(object.Fields) == 0 {
		add("project_model.object_fields_required", path+"/fields", "object requires at least one field")
	}
	seen := map[string]bool{}
	for mapKey, field := range object.Fields {
		fieldPath := path + "/fields/" + pointerToken(mapKey)
		key := strings.TrimSpace(field.Key)
		if !stableKeyPattern.MatchString(key) || key != mapKey || seen[key] {
			add("project_model.field_key_invalid", fieldPath+"/key", "field key must be a unique stable lowercase identifier")
		}
		seen[key] = true
		if strings.TrimSpace(field.Name) == "" {
			add("project_model.field_name_required", fieldPath+"/name", "field name is required")
		}
		if field.DictionaryKey != "" && (!stableKeyPattern.MatchString(field.DictionaryKey) || (field.Type != "select" && field.Type != recordmodel.RecordMultiSelectFieldType) ||
			len(field.Validation.Options) != 0 || len(field.Default) != 0 || object.runtimeOwnsField(key)) {
			add("project_model.dictionary_invalid", fieldPath, "dictionary reference requires a business select without inline options or defaults")
		}
		if err := field.Validation.validateFor(field.Type); err != nil {
			add("project_model.field_validation_invalid", fieldPath, err.Error())
		}
		if len(field.Default) != 0 && !json.Valid(field.Default) {
			add("project_model.field_default_invalid", fieldPath+"/default", "field default must be valid JSON")
		}
		if field.Type == recordmodel.RecordMultiSelectFieldType {
			if (len(field.Validation.Options) == 0 && field.DictionaryKey == "") || field.Unique || len(field.Default) > 0 || field.MaxItems < 0 || field.MaxItems > recordmodel.RecordMultiSelectMaximumItems {
				add("project_model.multi_select_invalid", fieldPath, "multi_select needs options and a valid item bound, without uniqueness or defaults")
			}
		} else if field.MaxItems != 0 {
			add("project_model.multi_select_invalid", fieldPath, "max_items requires multi_select")
		}
		if field.JSONShape != "" && (field.Type != "json" || (field.JSONShape != "object" && field.JSONShape != "array")) {
			add("project_model.field_json_shape_invalid", fieldPath+"/json_shape", "json shape requires a json field and object or array")
		}
		if field.LifecycleSubjectFile && field.Type != "file" && field.Type != "file_list" {
			add("project_model.lifecycle_subject_file_invalid", fieldPath, "lifecycle_subject_file requires file or file_list")
		}
		if field.LifecycleSubjectRelation && field.Type != "relation" {
			add("project_model.lifecycle_subject_relation_invalid", fieldPath, "lifecycle_subject_relation requires a relation")
		}
		if strings.TrimSpace(field.Type) == "relation" {
			target := ""
			if field.Relation != nil {
				target = strings.TrimSpace(field.Relation.TargetObjectKey)
			}
			if target == "" {
				add("project_model.relation_target_required", fieldPath, "relation field requires a target object")
			} else if model.Objects[target].LedgerPolicy != nil {
				add("project_model.ledger_invalid", fieldPath, "a ledger cannot be queried through an ordinary relation")
			} else if _, exists := model.Objects[target]; !exists && target != "identity_user" && target != "organization_unit" {
				add("project_model.relation_target_unknown", fieldPath, fmt.Sprintf("relation target %q is not declared", target))
			}
		} else if field.Relation != nil {
			add("project_model.relation_target_unexpected", fieldPath+"/relation", "only relation fields may declare relation metadata")
		}
	}
	for key, constraint := range object.UniqueConstraints {
		constraintPath := path + "/unique_constraints/" + pointerToken(key)
		if !stableKeyPattern.MatchString(key) || constraint.Key != key {
			add("project_model.unique_constraint_key_invalid", constraintPath, "unique constraint key must be a stable lowercase identifier")
		}
		if len(constraint.Fields) < 2 {
			add("project_model.unique_constraint_fields_invalid", constraintPath+"/fields", "composite unique constraint requires at least two fields")
		}
		constraintFields := map[string]bool{}
		for _, fieldKey := range constraint.Fields {
			if _, exists := object.Fields[fieldKey]; !exists || constraintFields[fieldKey] {
				add("project_model.unique_constraint_field_invalid", constraintPath+"/fields", fmt.Sprintf("field %q must exist and occur once", fieldKey))
			}
			constraintFields[fieldKey] = true
		}
	}
	for key, index := range object.Indexes {
		indexPath := path + "/indexes/" + pointerToken(key)
		if !stableKeyPattern.MatchString(key) || index.Key != key {
			add("project_model.index_key_invalid", indexPath, "index key must be a stable lowercase identifier and match its map key")
		}
		if _, exists := object.UniqueConstraints[key]; exists {
			add("project_model.index_key_duplicate", indexPath, "index key is already used by unique_constraints")
		}
		if _, exists := object.Constraints[key]; exists {
			add("project_model.index_key_duplicate", indexPath, "index key is already used by constraints")
		}
		if len(index.Fields) < 2 {
			add("project_model.index_fields_invalid", indexPath+"/fields", "ordinary index requires at least two fields")
		}
		seenFields := map[string]bool{}
		for _, fieldKey := range index.Fields {
			field, exists := object.Fields[fieldKey]
			if !exists || seenFields[fieldKey] {
				add("project_model.index_field_invalid", indexPath+"/fields", fmt.Sprintf("field %q must exist and occur once", fieldKey))
				continue
			}
			seenFields[fieldKey] = true
			if field.Unique || field.Type == "relation" || !supportsOrdinaryIndex(field.Type) {
				add("project_model.index_field_invalid", indexPath+"/fields", fmt.Sprintf("field %q does not support an ordinary composite index", fieldKey))
			}
		}
		for uniqueKey, constraint := range object.UniqueConstraints {
			if orderedFieldsEqual(index.Fields, constraint.Fields) {
				add("project_model.index_redundant", indexPath, fmt.Sprintf("index duplicates unique constraint %q", uniqueKey))
			}
		}
		for otherKey, other := range object.Indexes {
			if key < otherKey && orderedFieldsEqual(index.Fields, other.Fields) {
				add("project_model.index_redundant", indexPath, fmt.Sprintf("index duplicates ordinary index %q", otherKey))
			}
		}
	}
}

func orderedFieldsEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func validateRoleObjectPolicies(model Model, role Role, path string, add func(string, string, string)) {
	fieldExists := func(objectKey, fieldKey string) bool {
		object, exists := model.Objects[objectKey]
		if !exists {
			return false
		}
		if _, found := object.Fields[fieldKey]; found {
			return true
		}
		return fieldKey == "id"
	}
	for index, policy := range role.FieldPermissions {
		if !fieldExists(policy.ObjectKey, policy.FieldKey) {
			add("project_model.field_permission_target_unknown", fmt.Sprintf("%s/field_permissions/%d", path, index), "field permission references an unknown object or field")
		}
	}
	for index, policy := range role.ReferencePermissions {
		pointer := fmt.Sprintf("%s/reference_permissions/%d", path, index)
		source := model.Objects[policy.SourceObjectKey]
		identityUser := policy.TargetObjectKey == definitioncontract.IdentityUserObjectKey
		if !relationTargets(source, policy.RelationFieldKey, policy.TargetObjectKey) || (!identityUser && model.Objects[policy.TargetObjectKey].Key == "") {
			add("project_model.reference_permission_target_invalid", pointer, "reference permission must match a declared relation")
			continue
		}
		if policy.Mode != "" && policy.Mode != "selected_fields" && policy.Mode != "deny" {
			add("project_model.reference_permission_mode_invalid", pointer+"/mode", "reference mode must be selected_fields or deny")
		}
		if policy.Mode == "selected_fields" && len(policy.DisplayFields) == 0 {
			add("project_model.reference_display_field_required", pointer+"/display_fields", "select id or a target display field")
		}
		for i, field := range policy.DisplayFields {
			valid := fieldExists(policy.TargetObjectKey, field)
			if identityUser {
				valid = definitioncontract.IdentityUserReferenceField(field)
			}
			if !valid {
				add("project_model.reference_display_field_unknown", fmt.Sprintf("%s/display_fields/%d", pointer, i), fmt.Sprintf("target field %q is not declared", field))
			}
		}
	}
	for index, rule := range role.ExportRules {
		if _, exists := model.Objects[rule.ObjectKey]; !exists {
			add("project_model.export_rule_object_unknown", fmt.Sprintf("%s/export_rules/%d/object_key", path, index), "export rule references an unknown object")
		}
		for _, field := range rule.Fields {
			if !fieldExists(rule.ObjectKey, field) {
				add("project_model.export_rule_field_unknown", fmt.Sprintf("%s/export_rules/%d/fields", path, index), fmt.Sprintf("export field %q is not declared", field))
			}
		}
	}
}

func validateIdentityProfiles(model Model, add func(string, string, string)) {
	for key, binding := range model.IdentityProfiles {
		path := "/identity_profiles/" + pointerToken(key)
		object, exists := model.Objects[binding.ObjectKey]
		if !stableKeyPattern.MatchString(key) || binding.BusinessIdentity.Key != key {
			add("project_model.identity_profile_key_invalid", path, "identity profile map key must be a stable lowercase identifier")
		}
		if !exists {
			add("project_model.identity_profile_object_unknown", path+"/object_key", "identity profile references an unknown object")
			continue
		}
		if binding.Cardinality == "" {
			binding.Cardinality = "one_to_one"
		}
		if binding.Cardinality != "one_to_one" {
			add("project_model.identity_profile_cardinality_invalid", path+"/cardinality", "only one_to_one is supported")
		}
		found := false
		if field, fieldFound := object.Fields[binding.IdentityRelationField]; fieldFound {
			found = field.Type == "relation" && field.Unique && relationFieldTarget(field) == "identity_user"
		}
		if !found {
			add("project_model.identity_profile_relation_invalid", path+"/identity_relation_field", "identity relation must be a unique relation to identity_user")
		}
		switch binding.DefaultVisibility {
		case "when_readable", "hidden":
		default:
			add("project_model.identity_profile_visibility_invalid", path+"/default_visibility", "visibility must be when_readable or hidden")
		}
	}
}

func relationTargets(object Object, fieldKey, target string) bool {
	if field, found := object.Fields[fieldKey]; found {
		return field.Type == "relation" && relationFieldTarget(field) == target
	}
	return false
}

func relationFieldTarget(field Field) string {
	if field.Relation != nil {
		return strings.TrimSpace(field.Relation.TargetObjectKey)
	}
	return ""
}

func projectTimeZone(zone string) string {
	if strings.TrimSpace(zone) == "" {
		return "UTC"
	}
	return zone
}

// RuntimeObjects converts the closed project contract into Runtime's current
// internal storage definition type. The conversion is one-way and never
// exposes legacy generic Config fields in model.json.
func RuntimeObjects(model Model) ([]definitionmodel.ObjectSchema, error) {
	objectKeys := make([]string, 0, len(model.Objects))
	for key := range model.Objects {
		objectKeys = append(objectKeys, key)
	}
	sort.Strings(objectKeys)
	result := make([]definitionmodel.ObjectSchema, 0, len(objectKeys))
	for _, objectKey := range objectKeys {
		object := model.Objects[objectKey]
		fieldKeys := make([]string, 0, len(object.Fields))
		for key := range object.Fields {
			fieldKeys = append(fieldKeys, key)
		}
		sort.Strings(fieldKeys)
		fields := make([]definitionmodel.FieldSchema, 0, len(fieldKeys))
		for _, fieldKey := range fieldKeys {
			field := object.Fields[fieldKey]
			var defaultValue any
			if len(field.Default) != 0 {
				decoder := json.NewDecoder(bytes.NewReader(field.Default))
				if field.Type == "integer" || field.Type == "percent" || field.Type == "decimal" || field.Type == "currency" {
					decoder.UseNumber()
				}
				if err := decoder.Decode(&defaultValue); err != nil {
					return nil, fmt.Errorf("decode default for %s.%s: %w", objectKey, fieldKey, err)
				}
			}
			var code definitionmodel.GeneratedCode
			config := map[string]any{}
			if policy, found := object.FieldPolicies[fieldKey]; found {
				compiled, err := policy.compile(field)
				if err != nil {
					return nil, fmt.Errorf("compile field policy for %s.%s: %w", objectKey, fieldKey, err)
				}
				if compiled.config != nil {
					config = compiled.config
				}
				if compiled.generatedCode.Enabled() {
					code = compiled.generatedCode
					code.TimeZone = projectTimeZone(model.Project.TimeZone)
				}
				if compiled.decimalDefault != "" {
					defaultValue = compiled.decimalDefault
				}
			}
			if field.DictionaryKey != "" {
				config["dictionary_key"] = field.DictionaryKey
			}
			if aliases := object.importAliases(fieldKey); len(aliases) > 0 {
				config["import_aliases"] = aliases
			}
			if field.Unit != "" {
				config["unit"] = field.Unit
			}
			if field.MaxItems != 0 {
				config["max_items"] = field.MaxItems
			}
			if field.JSONShape != "" {
				config["json_shape"] = field.JSONShape
			}
			erase := field.LifecycleErase
			if erase == "" {
				erase = strings.TrimSpace(model.Project.SubjectErasureDefault)
			}
			if erase != "" {
				config["lifecycle_erase"] = erase
			}
			if field.LifecycleSubjectIdentity {
				config["lifecycle_subject_identity"] = true
			}
			if field.LifecycleSubjectFile {
				config["lifecycle_subject_file"] = true
			}
			if field.LifecycleSubjectRelation {
				config["lifecycle_subject_relation"] = true
			}
			if len(config) == 0 {
				config = nil
			}
			fields = append(fields, definitionmodel.FieldSchema{
				Key: fieldKey, Name: field.Name, Description: field.Description, Type: field.Type, I18n: field.I18n, GeneratedCode: code,
				Validation: definitionmodel.FieldValidation{MinLength: field.Validation.MinLength, MaxLength: field.Validation.MaxLength, Min: field.Validation.Min, Max: field.Validation.Max, MinExclusive: field.Validation.MinExclusive, MaxExclusive: field.Validation.MaxExclusive, Pattern: field.Validation.Pattern, Options: append([]string(nil), field.Validation.Options...), Target: runtimeRelationFieldTarget(model, field)},
				Required:   field.Required, Unique: field.Unique, Default: defaultValue, Sensitive: field.Sensitive, Config: config,
			})
		}
		constraintKeys := make([]string, 0, len(object.UniqueConstraints))
		for key := range object.UniqueConstraints {
			constraintKeys = append(constraintKeys, key)
		}
		sort.Strings(constraintKeys)
		validations := make([]definitionmodel.ValidationSchema, 0, len(constraintKeys))
		for _, key := range constraintKeys {
			constraint := object.UniqueConstraints[key]
			validations = append(validations, definitionmodel.ValidationSchema{Key: key, ObjectKey: objectKey, Type: "composite_unique", Fields: append([]string(nil), constraint.Fields...)})
		}
		indexKeys := make([]string, 0, len(object.Indexes))
		for key := range object.Indexes {
			indexKeys = append(indexKeys, key)
		}
		sort.Strings(indexKeys)
		for _, key := range indexKeys {
			index := object.Indexes[key]
			validations = append(validations, definitionmodel.ValidationSchema{Key: key, ObjectKey: objectKey, Type: "ordinary_index", Fields: append([]string(nil), index.Fields...)})
		}
		constraints, issues := object.compileConstraints(model.Objects)
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		validations = append(validations, constraints...)
		if object.LedgerPolicy != nil {
			fields = append(fields, ledgerColumns()...)
			validations = append(validations, definitionmodel.ValidationSchema{Key: "ledger_sequence", ObjectKey: objectKey, Type: "composite_unique", Fields: []string{"application_key", "sequence"}})
			validations = append(validations, definitionmodel.ValidationSchema{Key: "ledger_account_sequence", ObjectKey: objectKey, Type: "ordinary_index", Fields: []string{"application_key", "account_id", "sequence"}})
		}
		result = append(result, definitionmodel.ObjectSchema{
			Key: objectKey, Name: object.Name, Description: object.Description, I18n: object.I18n, Fields: fields, Validations: validations,
			Capabilities: object.Capabilities, DirectGrantCapabilities: object.DirectGrantCapabilities,
			AuthorizationParent: object.AuthorizationParent,
			LifecyclePolicy:     object.LifecyclePolicy, LedgerPolicy: object.LedgerPolicy,
			ExportAssurancePolicy: object.ExportAssurancePolicy,
		})
	}
	attachRelationDependencies(result)
	attachProjectRelations(result)
	return result, nil
}

func runtimeRelationFieldTarget(model Model, field Field) string {
	target := relationFieldTarget(field)
	if target == "organization_unit" {
		if _, declaredByProduct := model.Objects[target]; !declaredByProduct {
			return definitioncontract.IdentityOrganizationUnitObjectKey
		}
	}
	return target
}

func ContentHash(model Model) (string, error) {
	payload, err := json.Marshal(model)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]), nil
}
