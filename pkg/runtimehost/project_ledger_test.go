package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestCheckProjectLedgerGrantsAndSchema(t *testing.T) {
	const model = `{
	 "schema_version":"1",
	 "project":{"key":"payments","name":"Payments","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
	 "objects":{"wallet":{"name":"Wallet","fields":{"name":"text!"}},
	 "journal":{"name":"Journal","fields":{"amount":"currency!"},"capabilities":{},
	    "lifecycle_policy":{"mode":"append_only"},
	    "ledger_policy":{"account_object":"wallet","integrity":"sha256_chain","signature":"hmac_sha256"},
	    "field_policies":{"amount":{"numeric":{"precision":21,"scale":2,"currency_code":"CNY"}}}}},
	 "roles":{"admin":{"name":"Admin","permissions":[]}}
	}`
	for _, tc := range []struct {
		name, from, to, op string
		valid              bool
	}{
		{name: "post", valid: true},
		{name: "reverse", op: runtimeext.ObjectCapabilityLedgerReverse, valid: true},
		{name: "balance", op: runtimeext.ObjectCapabilityLedgerBalance, valid: true},
		{name: "replay", op: runtimeext.ObjectCapabilityLedgerReplay, valid: true},
		{name: "crud allowed", from: `"capabilities":{}`, to: `"capabilities":{"create":true}`},
		{name: "implicit crud", from: `"capabilities":{},`, to: ""},
		{name: "mutable", from: "append_only", to: "mutable"},
		{name: "unknown account", from: `"account_object":"wallet"`, to: `"account_object":"other"`},
		{name: "reserved fields", from: `"amount":"currency!"`, to: `"amount":"currency!","actor_id":"text"`},
		{name: "bad precision", from: `"precision":21`, to: `"precision":1`},
		{name: "subject amount", from: "currency!", to: "currency!;lifecycle_subject_identity"},
		{name: "erase by default", from: `"key":"payments"`, to: `"key":"payments","subject_erasure_default":"delete"`},
		{name: "retain explicitly", from: "currency!", to: "currency!;lifecycle_erase=retain", valid: true},
		{name: "text pattern", from: "currency!", to: "currency!;pattern=.*"},
		{name: "generic record policy"},
		{name: "optional amount", from: "currency!", to: "currency"},
		{name: "unsupported evidence", from: "sha256_chain", to: "none"},
		{name: "unknown signer", from: "hmac_sha256", to: "unknown"},
		{name: "ordinary update", op: runtimeext.ObjectCapabilityUpdate},
		{name: "ordinary read", op: runtimeext.ObjectCapabilityGet},
		{name: "ordinary create", op: runtimeext.ObjectCapabilityCreate},
		{name: "set mutation", op: runtimeext.ObjectCapabilityConditionalUpdateMany},
		{name: "ledger op on ordinary object"},
		{name: "ledger replay from record", op: runtimeext.ObjectCapabilityLedgerReplay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := minimalHostOptions()
			options.ModelFile = filepath.Join(t.TempDir(), "model.json")
			if err := os.WriteFile(options.ModelFile, []byte(strings.Replace(model, tc.from, tc.to, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			options.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
				op := tc.op
				if op == "" {
					op = runtimeext.ObjectCapabilityLedgerPost
				}
				kind, target := runtimeext.HandlerKindRecordOperation, "journal"
				if tc.name == "replay" {
					kind = runtimeext.HandlerKindObjectOperation
				}
				if tc.name == "ledger op on ordinary object" {
					target = "wallet"
				}
				d := runtimeext.HandlerDescriptor{ActionKey: "wallet.calculate", ObjectKey: "wallet", Kind: kind, InputType: "example.com/wallet.Request", OutputType: "example.com/wallet.Response", HandlerRevision: "1", ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: target, Operations: []string{op}}}}
				project := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{projectCheckBusinessHandler{descriptor: d}}}
				if tc.name == "generic record policy" {
					project.Definitions.RecordPolicies = []runtimeext.RecordPolicySet{{
						ObjectKey:            "journal",
						ThresholdPermissions: []runtimeext.ThresholdPermission{{Key: "large", Field: "amount", Operator: runtimeext.CompareGT, Threshold: "5000.00", Permission: "wallet.calculate"}},
					}}
				}
				return project, nil
			}
			result := CheckProject(options)
			if tc.valid && result.State != projectCheckStateValid || !tc.valid && (result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0) {
				t.Fatalf("unexpected project validation %+v", result)
			}
		})
	}
}
