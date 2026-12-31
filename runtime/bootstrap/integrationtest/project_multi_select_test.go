package integrationtest

import (
	"reflect"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const tagProject = `{"schema_version":"1","project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{"tags":"multi_select![urgent|repair|delivery];max_items=2"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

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
