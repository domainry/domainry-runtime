package integrationtest

import (
	"maps"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const allocationProject = `{
 "schema_version":"1","project":{"key":"expenses","name":"Expenses","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"allocation":{"name":"Allocation",
 "fields":{"requested":"currency!;min=0","ceiling":"currency!;exclusive_min=0","discount":"percent;min=0;exclusive_max=100",
 "start_day":"date","end_day":"date","review_at":"datetime","expires_at":"datetime","accepted":"boolean","units":"integer;exclusive_min=0;max=10"},
 "field_policies":{
 "requested":{"numeric":{"precision":22,"scale":3,"currency_code":"CNY"}},
 "ceiling":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}
 }},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func allocationPolicies() runtimeext.RecordPolicySet {
	return runtimeext.RecordPolicySet{
		ObjectKey: "allocation",
		CompareFields: []runtimeext.CompareFields{
			{Key: "budget", Left: "requested", Operator: runtimeext.CompareLTE, Right: "ceiling"},
			{Key: "period", Left: "start_day", Operator: runtimeext.CompareLT, Right: "end_day", Missing: runtimeext.CompareRequireBoth},
			{Key: "review_window", Left: "review_at", Operator: runtimeext.CompareLT, Right: "expires_at", Missing: runtimeext.CompareSkipMissing},
		},
		RequireTrue: []runtimeext.RequireTrue{{Key: "accepted_terms", Field: "accepted"}},
	}
}

func TestProjectComparisonsOnCompleteSQLiteCandidate(t *testing.T) {
	ctx := t.Context()
	records, obj, actor := projectFieldFixture(t, allocationProject, allocationPolicies())
	base := map[string]any{"requested": "9007199254740993.120", "ceiling": "9007199254740993.12", "accepted": true,
		"start_day": "2026-03-01", "end_day": "2026-03-31", "review_at": "2026-03-03T09:00:00+08:00", "discount": "0", "units": 10}
	first, err := records.CreateRecord(ctx, obj.Key, maps.Clone(base), actor)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, key string
		value     any
		code      string
	}{
		{"exceeds_by_mill", "requested", "9007199254740993.121", "backend.policy.compare_fields"},
		{"lower_limit", "ceiling", "9007199254740993.11", "backend.policy.compare_fields"},
		{"rounded_zero", "ceiling", "0.005", "backend.validation.exclusive_min"},
		{"rounded_upper", "discount", "99.995", "backend.validation.exclusive_max"},
		{"below_zero", "discount", "-0.01", "backend.validation.numeric_min"},
		{"open_zero", "units", 0, "backend.validation.exclusive_min"},
		{"above_upper", "units", 11, "backend.validation.numeric_max"},
		{"inverted_dates", "start_day", "2026-04-01", "backend.policy.compare_fields"},
		{"equal_dates", "end_day", "2026-03-01", "backend.policy.compare_fields"},
		{"clear_start", "start_day", nil, "backend.policy.comparison_required"},
		{"same_instant", "expires_at", "2026-03-03T01:00:00Z", "backend.policy.compare_fields"},
		{"precision_loss", "expires_at", "2026-03-03T01:00:00.0001Z", "backend.validation.datetime_format"},
		{"clear_acceptance", "accepted", nil, "backend.policy.require_true"},
		{"negative", "accepted", false, "backend.policy.require_true"},
		{"string_true", "accepted", "true", "backend.validation.boolean"},
		{"truthy", "accepted", "yes", "backend.validation.boolean"},
		{"numeric", "accepted", 1, "backend.validation.boolean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := maps.Clone(base)
			input[tc.key] = tc.value
			if _, err := records.CreateRecord(ctx, obj.Key, input, actor); apperror.CodeOf(err) != tc.code {
				t.Fatalf("create: %s %v", apperror.CodeOf(err), err)
			}
			if _, err := records.UpdateRecord(ctx, obj.Key, first.RecordID, map[string]any{tc.key: tc.value}, actor); apperror.CodeOf(err) != tc.code {
				t.Fatalf("update: %s %v", apperror.CodeOf(err), err)
			}
		})
	}
	delete(base, "accepted")
	if _, err := records.CreateRecord(ctx, obj.Key, base, actor); apperror.CodeOf(err) != "backend.policy.require_true" {
		t.Fatalf("missing assertion: %v", err)
	}
	actual, err := records.GetRecord(ctx, obj.Key, first.RecordID, actor)
	if err != nil || actual.Data["requested"] != "9007199254740993.120" || actual.Data["ceiling"] != "9007199254740993.12" || actual.Data["accepted"] != true {
		t.Fatalf("after rejection: %v, %v", actual.Data, err)
	}
	if _, err = records.UpdateRecord(ctx, obj.Key, first.RecordID, map[string]any{"expires_at": "2026-03-03T01:00:00.001Z", "units": 1, "discount": "99.99", "requested": "0"}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err = records.UpdateRecord(ctx, obj.Key, first.RecordID, map[string]any{"review_at": nil}, actor); err != nil {
		t.Fatalf("skip_missing: %v", err)
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, actor)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("unexpected writes: rows=%d err=%v", len(page.Items), err)
	}
}

func TestProjectComparisonAndStrictAssertionOnImport(t *testing.T) {
	ctx := t.Context()
	records, obj, actor := projectFieldFixture(t, allocationProject, allocationPolicies())
	const header = "requested,ceiling,start_day,end_day,accepted,units\n"
	const valid = "0,0.01,2026-01-01,2026-01-02,true,1\n"
	batch := []byte(header + valid +
		"0.011,0.01,2026-01-01,2026-01-02,true,1\n" +
		"0,1,2026-01-01,,true,1\n" +
		"0,1,2026-01-01,2026-01-02,yes,1\n" +
		"0,1,2026-01-01,2026-01-02,1,1\n" +
		"0,1,2026-01-01,2026-01-02,false,1\n" +
		"0,1,2026-01-01,2026-01-02,true,0\n")
	preview, err := records.PreviewImport(ctx, obj.Key, batch, actor)
	if err != nil || preview.CanApply || preview.InvalidRows != 6 || len(preview.Rows) != 7 || !preview.Rows[0].Valid {
		t.Fatalf("preview: %+v err=%v", preview, err)
	}
	for i, code := range []string{"backend.policy.compare_fields", "backend.policy.comparison_required", "backend.validation.boolean", "backend.validation.boolean", "backend.policy.require_true", "backend.validation.exclusive_min"} {
		issues := preview.Rows[i+1].Issues
		if len(issues) != 1 || issues[0].Code != code {
			t.Fatalf("row %d: expected %s got %v", i+2, code, issues)
		}
	}
	if _, err = records.ApplyImport(ctx, obj.Key, batch, actor); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("batch applied: %v", err)
	}
	if _, err = records.ApplyImport(ctx, obj.Key, []byte(header+valid), actor); err != nil {
		t.Fatal(err)
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, actor)
	if err != nil || len(page.Items) != 1 || page.Items[0].Data["accepted"] != true {
		t.Fatalf("persisted: %+v %v", page.Items, err)
	}
}
