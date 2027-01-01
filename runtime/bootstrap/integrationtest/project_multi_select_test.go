package integrationtest

import (
	"reflect"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const tagProject = `{"schema_version":"1","project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{"tags":"multi_select![urgent|repair|delivery];max_items=2"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestProjectMultiSelectRejectsMalformedImportCells(t *testing.T) {
	f := newProjectWriteFixture(t, tagProject)
	ctx := t.Context()
	const valid = `tags
"[""repair"",""urgent""]"
`
	for _, tc := range []struct{ name, cell string }{
		{"null", "null"}, {"boolean", "true"}, {"object", "{}"},
		{"number_item", "[1]"}, {"null_item", "[null]"}, {"trailing_json", "[] []"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(valid + tc.cell + "\n")
			preview, err := f.app.Records.PreviewImport(ctx, "ticket", raw, f.user)
			if err != nil || preview.CanApply || preview.ValidRows != 1 || len(preview.ErrorRows) != 1 {
				t.Fatalf("preview %+v err=%v", preview, err)
			}
			row := preview.ErrorRows[0]
			if row.Row != 3 || len(row.Issues) != 1 || row.Issues[0].Field != "tags" || row.Issues[0].Code != "backend.import.invalid_multi_select" {
				t.Fatalf("wrong location or duplicate error: %+v", row)
			}
			if _, err := f.app.Records.ApplyImport(ctx, "ticket", raw, f.user); apperror.CodeOf(err) != "backend.import.invalid_rows" {
				t.Fatalf("apply err=%v", err)
			}
			if rows := f.rows("ticket"); len(rows) != 0 {
				t.Fatalf("partial import: %+v", rows)
			}
		})
	}
}

func TestProjectMultiSelectImportKeepsIndependentRequiredErrors(t *testing.T) {
	source := strings.Replace(tagProject, `"fields":{"tags":`, `"fields":{"title":"text!","tags":`, 1)
	f := newProjectWriteFixture(t, source)
	raw := []byte("tags,title\nnull,\n[],A\n,B\n")
	preview, err := f.app.Records.PreviewImport(t.Context(), "ticket", raw, f.user)
	if err != nil || preview.CanApply || len(preview.ErrorRows) != 3 {
		t.Fatalf("preview %+v err=%v", preview, err)
	}
	first := preview.ErrorRows[0].Issues
	if len(first) != 2 || first[0].Code != "backend.import.invalid_multi_select" || first[0].Field != "tags" ||
		first[1].Code != "backend.validation.required" || first[1].Field != "title" {
		t.Fatalf("independent errors %+v", first)
	}
	for _, row := range preview.ErrorRows[1:] {
		if len(row.Issues) != 1 || row.Issues[0].Code != "backend.validation.required" || row.Issues[0].Field != "tags" {
			t.Fatalf("missing required collection: %+v", row)
		}
	}
}

func TestProjectMultiSelectBoundsOnSQLiteAndImport(t *testing.T) {
	source := tagProject
	ctx := t.Context()
	records, obj, user := projectFieldFixture(t, source)
	if obj.Fields[0].Config["max_items"] != 2 {
		t.Fatalf("max_items lost: %+v", obj.Fields[0])
	}
	input := map[string]any{"tags": []any{"urgent", "repair", " urgent "}}
	r, err := records.CreateRecord(ctx, obj.Key, input, user)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		values []string
		code   string
	}{
		{[]string{}, "required"},
		{[]string{"urgent", "bogus"}, "invalid_option"},
		{[]string{"urgent", "delivery", "repair"}, "multi_select_max_items"},
	} {
		fields := map[string]any{"tags": tc.values}
		code := "backend.validation." + tc.code
		if _, err := records.CreateRecord(ctx, obj.Key, fields, user); apperror.CodeOf(err) != code {
			t.Fatalf("create %v: %v", tc.values, err)
		}
		if _, err := records.UpdateRecord(ctx, obj.Key, r.RecordID, fields, user); apperror.CodeOf(err) != code {
			t.Fatalf("update %v: %v", tc.values, err)
		}
	}
	got, err := records.GetRecord(ctx, obj.Key, r.RecordID, user)
	if err != nil || !reflect.DeepEqual(got.Data["tags"], []string{"repair", "urgent"}) {
		t.Fatalf("canonical set: %#v %v", got.Data, err)
	}
	valid := `tags
"[""repair"",""delivery"",""repair""]"
`
	csv := []byte(valid + `"[""repair"",""delivery"",""urgent""]"
"[""bogus""]"
`)
	preview, err := records.PreviewImport(ctx, obj.Key, csv, user)
	if err != nil || preview.CanApply || preview.InvalidRows != 2 || len(preview.Rows) != 3 || !preview.Rows[0].Valid {
		t.Fatalf("preview: %+v err=%v", preview, err)
	}
	if _, err := records.ApplyImport(ctx, obj.Key, csv, user); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("invalid batch: %v", err)
	}
	if _, err := records.ApplyImport(ctx, obj.Key, []byte(valid), user); err != nil {
		t.Fatal(err)
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, user)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("persisted rows: %d %v", len(page.Items), err)
	}
}
