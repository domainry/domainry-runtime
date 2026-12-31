package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelFilePolicy(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"contract":"file","proof":"file_list"},
 "field_policies":{"contract":{"file":{"max_size_bytes":2048,"allowed_mime_types":["application/pdf","image/png"]}},
 "proof":{"file":{"max_files":2}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(input string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(opts.ModelFile, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	original := check(source)
	reordered := check(strings.Replace(source, `"application/pdf","image/png"`, `"IMAGE/PNG","application/pdf"`, 1))
	resized := check(strings.Replace(source, "2048", "1024", 1))
	if original.State != projectCheckStateValid || reordered.State != projectCheckStateValid || resized.State != projectCheckStateValid || original.ModelContentHash != reordered.ModelContentHash || original.ModelContentHash == resized.ModelContentHash {
		t.Fatalf("file policy identity: %+v %+v %+v", original.Diagnostics, reordered.Diagnostics, resized.Diagnostics)
	}
	for _, tc := range []struct{ name, from, to string }{
		{"wrong_type", `"proof":"file_list"`, `"proof":"text"`}, {"single", `"proof":"file_list"`, `"proof":"file"`},
		{"unknown_field", `"proof":{"file"`, `"extra":{"file"`}, {"unique", "file_list", "file_list;unique"}, {"default", "file_list", "file_list=bad"},
		{"mime", "image/png", "image/*"}, {"unavailable", "image/png", "application/x-not-supported"}, {"duplicate", "image/png", "Application/PDF"},
		{"empty_types", `"application/pdf","image/png"`, ""}, {"size_zero", "2048", "0"}, {"size_over", "2048", "134217729"},
		{"count_high", `"max_files":2`, `"max_files":101`}, {"count_zero", `"max_files":2`, `"max_files":0`}, {"empty", `"max_files":2`, ""},
		{"disable_scan", `"max_files":2`, `"scan_required":false`}, {"multi_policy", `"file":{"max_files":2}`, `"file":{"max_files":2},"numeric":{"precision":2,"scale":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := check(strings.Replace(source, tc.from, tc.to, 1))
			if r.State != projectCheckStateInvalid || len(r.Diagnostics) == 0 {
				t.Fatalf("accepted %s", tc.name)
			}
		})
	}
}
