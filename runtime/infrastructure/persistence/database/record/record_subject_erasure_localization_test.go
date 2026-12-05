package record

import (
	"testing"

	ormschema "github.com/domainry/domainry-orm/schema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestSubjectRecordErasureClearsTranslationsAtomicallyAndRetainsDeclaredEvidence(t *testing.T) {
	store := openRuntimeStore(t)
	if err := store.EnsureApplicationSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	createTestRecordTable(t, store, "member_profile", ormschema.Column("name", ormschema.Text()), ormschema.Column("sku", ormschema.Text()))
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		recordID := "alice-" + tenant
		if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO member_profile(tenant_id,member_profile_id,updated_at,name,sku) VALUES(?,?,?,?,?)`, tenant, recordID, int64(1790121600000), "private name", "retained sku"); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"name", "sku"} {
			for _, locale := range []string{"zh-CN", "en-US"} {
				if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO _record_localized_values(tenant_id,object_key,record_id,field_key,locale,text_value,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, tenant, "member_profile", recordID, field, locale, "private translated "+field, int64(1790121600000), int64(1790121600000)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	object := definitionmodel.ObjectSchema{Key: "member_profile", Fields: []definitionmodel.FieldSchema{
		{Key: "name", Type: "text", Config: map[string]any{"localized": true, "lifecycle_erase": "delete"}},
		{Key: "sku", Type: "text", Config: map[string]any{"localized": true, "lifecycle_erase": "retain"}},
	}}
	mutation := recordmodel.SubjectErasureMutation{ObjectKey: "member_profile", RecordID: "alice-tenant-a", BeforeUpdatedAt: "2026-09-23T00:00:00Z", AfterUpdatedAt: "2026-09-24T00:00:00Z", Values: map[string]any{"name": nil}}
	records := NewRecordStore(store)
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TRIGGER fail_erasure_base BEFORE UPDATE ON member_profile WHEN OLD.tenant_id='tenant-a' BEGIN SELECT RAISE(ABORT,'injected base update failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := records.ApplySubjectErasure(t.Context(), "tenant-a", []definitionmodel.ObjectSchema{object}, []recordmodel.SubjectErasureMutation{mutation}); err == nil {
		t.Fatal("base update failure was ignored")
	}
	var count int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _record_localized_values WHERE tenant_id='tenant-a' AND field_key='name'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("failed erasure partially removed translations: %d %v", count, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `DROP TRIGGER fail_erasure_base`); err != nil {
		t.Fatal(err)
	}
	if err := records.ApplySubjectErasure(t.Context(), "tenant-a", []definitionmodel.ObjectSchema{object}, []recordmodel.SubjectErasureMutation{mutation}); err != nil {
		t.Fatal(err)
	}
	for _, expect := range []struct {
		tenant, field string
		count         int
	}{{"tenant-a", "name", 0}, {"tenant-a", "sku", 2}, {"tenant-b", "name", 2}, {"tenant-b", "sku", 2}} {
		if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _record_localized_values WHERE tenant_id=? AND field_key=?`, expect.tenant, expect.field).Scan(&count); err != nil || count != expect.count {
			t.Fatalf("translations %s/%s: %d want %d err=%v", expect.tenant, expect.field, count, expect.count, err)
		}
	}
	if err := records.ApplySubjectErasure(t.Context(), "tenant-a", []definitionmodel.ObjectSchema{object}, []recordmodel.SubjectErasureMutation{mutation}); err != nil {
		t.Fatal("idempotent retry failed", err)
	}
}
