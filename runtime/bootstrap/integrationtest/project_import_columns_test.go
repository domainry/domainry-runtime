package integrationtest

import "testing"

func TestProjectImportColumnCollisions(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"lead":{"name":"Lead","fields":{"title":"text!","stage":"select![new|contacted]"},"import_columns":{"名称":"title","Lead Stage":"stage"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	f := newProjectWriteFixture(t, source)
	for _, raw := range []string{"title,名称,stage\nA,B,new", "名称,stage,lead_stage\nA,new,contacted", "名称,Lead Stage,lead_stage\nA,new,new"} {
		preview, err := f.app.Records.PreviewImport(t.Context(), "lead", []byte(raw), f.user)
		if err == nil && preview.CanApply {
			t.Fatalf("accepted duplicate header %+v", preview)
		}
		if _, err := f.app.Records.ApplyImport(t.Context(), "lead", []byte(raw), f.user); err == nil {
			t.Fatal("accepted duplicate column")
		}
	}
	if len(f.rows("lead")) != 0 {
		t.Fatal("partial import")
	}
	if _, err := f.app.Records.ApplyImport(t.Context(), "lead", []byte("名称,lead_stage\nAcme,contacted"), f.user); err != nil {
		t.Fatal(err)
	}
	rows := f.rows("lead")
	if len(rows) != 1 || rows[0].Data["stage"] != "contacted" || rows[0].Data["title"] != "Acme" {
		t.Fatalf("%+v", rows)
	}
}
