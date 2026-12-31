package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelDictionary(t *testing.T) {
	const base = `{"schema_version":"1","project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"lead":{"name":"Lead","fields":{"title":"text!","channel":"select!@lead_channels","tags":"multi_select@lead_tags;max_items=2"},
 "import_columns":{"客户":"title","来源":"channel","Lead tags":"tags"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	var firstHash string
	for _, tc := range []struct {
		name, from, to string
		valid          bool
	}{
		{"valid", "", "", true},
		{"new_key", "lead_channels", "other_channels", true},
		{"new_alias", "来源", "获客渠道", true},
		{"url", "lead_channels", "https://remote.invalid/channels", false},
		{"expression", "lead_channels", "list(active)", false},
		{"missing", "lead_channels", "", false},
		{"default", "lead_channels", "lead_channels=web", false},
		{"mixed", "lead_channels", "lead_channels[phone|web]", false},
		{"not_select", "select!@", "text!@", false},
		{"bad_target", `"来源":"channel"`, `"来源":"missing"`, false},
		{"canonical_collision", `"来源"`, `"Ti_tle"`, false},
		{"alias_collision", `"来源"`, `"lead_tags"`, false},
		{"empty_alias", `"来源"`, `" "`, false},
		{"translation", `"来源"`, `"title@en-US"`, false},
		{"system", `"来源":"channel"`, `"来源":"tenant_id"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := minimalHostOptions()
			opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
			if err := os.WriteFile(opts.ModelFile, []byte(strings.Replace(base, tc.from, tc.to, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			for _, check := range []func(Options) ProjectCheckResult{CheckModel, CheckProject} {
				got := check(opts)
				if tc.valid && got.State != projectCheckStateValid || !tc.valid && (got.State != projectCheckStateInvalid || len(got.Diagnostics) == 0) {
					t.Fatalf("valid=%t got %s %+v", tc.valid, got.State, got.Diagnostics)
				}
				if tc.valid {
					if tc.name == "valid" {
						firstHash = got.ModelContentHash
					} else if got.ModelContentHash == firstHash {
						t.Fatal("model hash ignored policy change")
					}
				}
			}
		})
	}
}
