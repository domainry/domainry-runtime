package validation

import (
	"fmt"
	"testing"

	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
)

func TestProjectFieldConstraints(t *testing.T) {
	for _, tc := range []struct {
		declaration       string
		input, normalized any
		code              string
	}{
		{"text;min_length=4", "a", nil, "min_length"},
		{"text;max_length=2", "abcd", nil, "max_length"},
		{"text;pattern=^A", "BB", nil, "invalid_format"},
		{"integer;min=3", 1, nil, "numeric_min"},
		{"integer;max=3", 6, nil, "numeric_max"},
		{"integer;max=0", 1, nil, "numeric_max"},
		{"integer;min=9007199254740993", "9007199254740992", nil, "numeric_min"},
		{"currency;max=9999999999999999.98", "9999999999999999.99", nil, "numeric_max"},
		{"percent;min=12.35", "12.345", nil, "numeric_min"},
		{"text;min_length=2;max_length=2", "单据", "单据", ""},
		{"text;min_length=2", "", "", ""},
		{"text!", "", nil, "required"},
		{"select[a|b]", "c", nil, "invalid_option"},
		{"currency", "12.345", "12.34", ""},
		{"percent", "12.345", "12.34", ""},
		{"decimal", "12.345", "12.345", ""},
		{"number;min=-0.1;max=0.1", 0.1, 0.1, ""},
	} {
		t.Run(tc.declaration, func(t *testing.T) {
			source := fmt.Sprintf(`{"schema_version":"1","project":{"key":"crm","name":"CRM","time_zone":"UTC","initial_tenant_administrator_role":"admin"},"objects":{"customer":{"name":"Customer","fields":{"probe":%q}}},"roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}}`, tc.declaration)
			m, err := projectmodel.Decode([]byte(source))
			if err != nil {
				t.Fatal(err)
			}
			compiled, err := projectmodel.Compile(m)
			if err != nil {
				t.Fatal(err)
			}
			obj := compiled.Objects[0]
			data, err := RecordNormalizeData(obj, map[string]any{"probe": tc.input}, false)
			if err != nil {
				t.Fatal(err)
			}
			err = RecordValidateData(obj, data, false)
			if tc.code != "" {
				assertValidationCode(t, err, "backend.validation."+tc.code)
				return
			}
			if err != nil || data["probe"] != tc.normalized {
				t.Fatalf("got %#v, %v", data, err)
			}
		})
	}
}

func TestNumericDefaultsRetainSourcePrecision(t *testing.T) {
	model, err := projectmodel.Decode([]byte(`{
 "schema_version":"1","project":{"key":"crm","name":"CRM","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"quantity":"integer=9007199254740993;min=9007199254740993","ratio":"percent=12.345;max=12.34"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
 }`))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	obj := compiled.Objects[0]
	defaults := map[string]any{}
	for _, field := range obj.Fields {
		defaults[field.Key] = field.Default
	}
	data, err := RecordNormalizeData(obj, defaults, false)
	if err != nil || data["quantity"] != int64(9007199254740993) || data["ratio"] != "12.34" {
		t.Fatalf("defaults=%#v err=%v", data, err)
	}
	if err := RecordValidateData(obj, data, false); err != nil {
		t.Fatal(err)
	}
}
