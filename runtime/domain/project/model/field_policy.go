package projectmodel

import (
	"fmt"
	"slices"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// FieldPolicy is the closed source contract for storage options that need
// more structure than a compact field declaration. No raw Config is accepted.
type FieldPolicy struct {
	Localized     *bool          `json:"localized,omitempty"`
	OnDelete      *string        `json:"on_delete,omitempty"`
	GeneratedCode *GeneratedCode `json:"generated_code,omitempty"`
	Indexed       *bool          `json:"indexed,omitempty"`
	File          *FilePolicy    `json:"file,omitempty"`
	Numeric       *NumericPolicy `json:"numeric,omitempty"`
}

type NumericPolicy struct {
	Precision    int    `json:"precision"`
	Scale        *int   `json:"scale"`
	Rounding     string `json:"rounding,omitempty"`
	CurrencyCode string `json:"currency_code,omitempty"`
}

type compiledFieldPolicy struct {
	generatedCode  definitionmodel.GeneratedCode
	config         map[string]any
	decimalDefault string
}

func (p FieldPolicy) compile(field Field) (compiledFieldPolicy, error) {
	var result compiledFieldPolicy
	if p.Localized != nil {
		if !*p.Localized || p.OnDelete != nil || p.GeneratedCode != nil || p.File != nil || p.Indexed != nil || p.Numeric != nil {
			return result, fmt.Errorf("localized must be true and the only policy on a field")
		}
		declared := definitionmodel.FieldSchema{Key: field.Key, Type: field.Type, Unique: field.Unique, Config: map[string]any{"localized": true}}
		if err := recordmodel.RecordValidateLocalizedField(declared); err != nil {
			return result, err
		}
		return compiledFieldPolicy{config: declared.Config}, nil
	}
	if p.OnDelete != nil {
		if field.Type != "relation" || p.Indexed != nil || p.Numeric != nil || p.File != nil || p.GeneratedCode != nil {
			return result, fmt.Errorf("on_delete must be the only policy on a relation")
		}
		switch *p.OnDelete {
		case "restrict":
		case "set_null":
			if field.Required || len(field.Default) != 0 || field.LifecycleSubjectRelation {
				return result, fmt.Errorf("set_null requires an optional relation without a default or lifecycle subject")
			}
		default:
			return result, fmt.Errorf("on_delete must be restrict or set_null")
		}
		return compiledFieldPolicy{config: map[string]any{"on_delete": *p.OnDelete}}, nil
	}
	if p.GeneratedCode != nil {
		if p.Indexed != nil || p.Numeric != nil || p.File != nil {
			return result, fmt.Errorf("generated_code cannot be combined with indexed, numeric or file")
		}
		code, err := p.GeneratedCode.compile(field)
		return compiledFieldPolicy{generatedCode: code}, err
	}
	if p.File != nil {
		if p.Indexed != nil || p.Numeric != nil {
			return result, fmt.Errorf("file cannot be combined with indexed or numeric")
		}
		config, err := p.File.compile(field)
		return compiledFieldPolicy{config: config}, err
	}
	if p.Indexed == nil && p.Numeric == nil {
		return result, fmt.Errorf("field policy requires localized, indexed, numeric, file, on_delete or generated_code")
	}
	result.config = make(map[string]any)
	if p.Indexed != nil {
		if !*p.Indexed {
			return result, fmt.Errorf("indexed must be true; omit it to use the default")
		}
		if field.Unique || field.Type == "relation" {
			return result, fmt.Errorf("unique fields and relations are already indexed")
		}
		if !supportsOrdinaryIndex(field.Type) {
			return result, fmt.Errorf("ordinary index is unsupported for %s", field.Type)
		}
		result.config["indexed"] = true
	}
	if p.Numeric == nil {
		return result, nil
	}
	if field.Type != "currency" && field.Type != "percent" {
		return result, fmt.Errorf("numeric requires currency or percent")
	}
	n := p.Numeric
	if n.Scale == nil {
		return result, fmt.Errorf("numeric requires scale")
	}
	result.config["precision"] = n.Precision
	result.config["scale"] = *n.Scale
	if n.Rounding != "" {
		result.config["rounding_mode"] = n.Rounding
	}
	if n.CurrencyCode != "" {
		if field.Type != "currency" {
			return result, fmt.Errorf("currency_code requires currency")
		}
		result.config["currency_code"] = n.CurrencyCode
	}
	cfg, err := recordmodel.RecordNormalizeDecimalConfig(result.config)
	if err != nil {
		return result, err
	}
	result.config["rounding_mode"] = cfg.RoundingMode
	if field.Type == "currency" {
		result.config["currency_code"] = cfg.CurrencyCode
	}
	result.decimalDefault, err = field.validateNumericStorage(cfg)
	return result, err
}

func validateFieldPolicies(model Model, object Object, path string, add func(string, string, string)) {
	for key, field := range object.Fields {
		if object.FieldPolicies[key].Numeric == nil && (field.Validation.Min != "" || field.Validation.Max != "") {
			defaults, _ := recordmodel.RecordNormalizeDecimalConfig(nil)
			if _, err := field.validateNumericStorage(defaults); err != nil {
				add("project_model.field_validation_invalid", path+"/fields/"+pointerToken(key), err.Error())
			}
		}
		if field.Type != recordmodel.RecordFileFieldType && field.Type != recordmodel.RecordFileListFieldType {
			continue
		}
		if field.Unique || len(field.Default) > 0 {
			add("project_model.file_field_invalid", path+"/fields/"+pointerToken(key), "file fields cannot have defaults or uniqueness")
		}
	}
	for key, policy := range object.FieldPolicies {
		location := path + "/field_policies/" + pointerToken(key)
		field, found := object.Fields[key]
		if !found {
			add("project_model.field_policy_unknown_field", location, "policy must reference a declared field")
			continue
		}
		if policy.Localized != nil && (object.runtimeOwnsField(key) || object.isIdentityField(key)) {
			add("project_model.field_policy_invalid", location, "localized requires a business field outside all unique keys")
			continue
		}
		if policy.OnDelete != nil {
			if _, ok := model.Objects[relationFieldTarget(field)]; !ok || object.runtimeOwnsField(key) {
				add("project_model.field_policy_invalid", location, "on_delete requires a relation between project objects")
				continue
			}
			if *policy.OnDelete == "set_null" && (object.AuthorizationParent != nil || object.LedgerPolicy != nil ||
				object.Capabilities != nil && !object.Capabilities.Update ||
				object.LifecyclePolicy != nil && object.LifecyclePolicy.Mode == definitionmodel.ObjectLifecycleAppendOnly) {
				add("project_model.field_policy_invalid", location, "set_null requires an independently updatable object")
				continue
			}
		}
		if policy.GeneratedCode != nil && object.runtimeOwnsField(key) {
			add("project_model.field_policy_invalid", location, "generated_code requires a business field")
			continue
		}
		if _, err := policy.compile(field); err != nil {
			add("project_model.field_policy_invalid", location, err.Error())
		}
	}
}

func (o Object) isIdentityField(key string) bool {
	for _, c := range o.UniqueConstraints {
		if slices.Contains(c.Fields, key) {
			return true
		}
	}
	for _, c := range o.Constraints {
		if u := c.ConditionalUnique; u != nil && slices.Contains(u.Fields, key) {
			return true
		}
	}
	return false
}

func supportsOrdinaryIndex(kind string) bool {
	switch kind {
	case "text", "email", "phone", "select", "integer", "number", "currency", "percent", "date", "datetime", "boolean":
		return true
	default:
		return false
	}
}
