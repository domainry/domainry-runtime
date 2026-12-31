package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelRecordRetention(t *testing.T) {
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(source string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(opts.ModelFile, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	const model = `{"schema_version":"1","project":{"key":"agreements","name":"Agreements","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
	"objects":{"contract":{"name":"Contract","fields":{"name":"text!"},
	"lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.object.default.v1"}}}},
	"roles":{"admin":{"name":"Admin","permissions":[]}}}`
	a, b := check(model), check(strings.Replace(model, "record.object.default.v1", "record.contract.v1", 1))
	if a.State != projectCheckStateValid || b.State != projectCheckStateValid || a.ModelContentHash == b.ModelContentHash {
		t.Fatalf("identity %+v %+v", a, b)
	}
	for _, tc := range []struct{ name, old, value string }{
		{"missing", "record.object.default.v1", ""},
		{"foreign", "record.object.default.v1", "upload.object.v1"},
		{"space", "record.object.default.v1", " record.object.default.v1"},
		{"technical", "record.object.default.v1", "cache.dictionary.v1"},
		{"inline", `"policy_key"`, `"default_days":1,"policy_key"`},
		{"append", "mutable", "append_only"},
		{"hold", `"name":"text!"`, `"legal_hold":"boolean"`},
		{"deadline", `"name":"text!"`, `"retain_until":"date"`},
		{"unprotected", `"name":"text!"`, `"status":"select![active|deleted]"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := strings.Replace(model, tc.old, tc.value, 1)
			if s == model {
				t.Fatal("invalid fixture")
			}
			r := check(s)
			if r.State != projectCheckStateInvalid || len(r.Diagnostics) == 0 {
				t.Fatalf("unsafe retention %+v", r)
			}
		})
	}
}

func TestCheckProjectRecordRetentionRejectsSetUpdate(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
    "objects":{
     "payment":{"name":"Payment","fields":{"note":"text"},"lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.payment.v1"}}},
     "refund":{"name":"Refund","fields":{"note":"text"},"lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.refund.v1"}}}},
    "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	checkRejectedRelationSetUpdates(t, source)
}
func TestCheckModelRecordRetentionProtectsSoftDeletionMarkers(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
    "objects":{"contract":{"name":"Contract","fields":{"name":"text!","status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"},
    "lifecycle_policy":{"mode":"soft_delete_only","retention":{"policy_key":"record.contract.v1"}}}},
    "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	for _, test := range []struct {
		old, value string
		valid      bool
	}{
		{"", "", true},
		{`"datetime"`, `"datetime;lifecycle_erase=delete"`, false},
		{`"time_zone"`, `"subject_erasure_default":"anonymize","time_zone"`, false},
	} {
		opts := minimalHostOptions()
		opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
		if err := os.WriteFile(opts.ModelFile, []byte(strings.Replace(source, test.old, test.value, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		if res := CheckModel(opts); (res.State == projectCheckStateValid) != test.valid {
			t.Fatalf("marker %+v %+v", test, res.Diagnostics)
		}
	}
}
