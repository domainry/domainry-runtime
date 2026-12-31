package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func policyCheckOptions(t *testing.T, mutate func(*runtimeext.RecordPolicySet, *runtimeext.HandlerDescriptor)) Options {
	t.Helper()
	options := minimalHostOptions()
	options.ModelFile = filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(options.ModelFile, []byte(`{
 "schema_version":"1",
 "project":{"key":"purchasing","name":"Purchasing","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{
    "status":"select![draft|approved]=draft","supplier":"text","amount":"currency!","note":"text","free":"boolean"
 }},"other":{"name":"Other","fields":{"name":"text!"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	options.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		d := runtimeext.HandlerDescriptor{ActionKey: "purchase.approve", ObjectKey: "purchase", Kind: runtimeext.HandlerKindRecordOperation,
			InputType: "example.com/purchasing.Input", OutputType: "example.com/purchasing.Output", HandlerRevision: "1",
			ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
		}
		paid := false
		set := runtimeext.RecordPolicySet{ObjectKey: "purchase",
			RequireWhen: []runtimeext.RequireWhen{{Key: "supplier", Field: "free", EqualsBool: &paid, RequiredFields: []string{"supplier"}}},
			StateMachine: &runtimeext.StateMachine{Key: "flow", Field: "status", Initial: "draft", Transitions: []runtimeext.Transition{{
				From: "draft", To: "approved", ActionKey: d.ActionKey, RequiredFields: []string{"supplier"}, UnchangedFields: []string{"amount"},
			}}},
			FieldLocks: []runtimeext.FieldLock{{Key: "lock", StateField: "status", States: []string{"approved"}, Fields: []string{"amount"}}},
		}
		if mutate != nil {
			mutate(&set, &d)
		}
		return runtimeext.ProjectExtensions{
			BusinessHandlers: []runtimeext.BusinessHandler{projectCheckBusinessHandler{descriptor: d}},
			Definitions:      runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{set}},
		}, nil
	}
	return options
}

func TestCheckProjectClosesPolicyReferencesAndRefreshesRelease(t *testing.T) {
	options := policyCheckOptions(t, nil)
	changed := policyCheckOptions(t, func(p *runtimeext.RecordPolicySet, _ *runtimeext.HandlerDescriptor) {
		p.FieldLocks[0].Fields = []string{"amount", "supplier"}
	})
	first, second := CheckProject(options), CheckProject(changed)
	if first.State != projectCheckStateValid || second.State != projectCheckStateValid || first.ModelContentHash == "" || first.ModelContentHash != second.ModelContentHash {
		t.Fatalf("model identity: %+v %+v", first, second)
	}
	check := func(options Options) string {
		project, err := prepareCheckedProject(options, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		release, err := runtimeReleaseIdentity(BuildIdentity{}, project.extensions, connector.NewRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return release.CombinationSHA256
	}
	if check(options) == check(changed) || check(options) != check(options) {
		t.Fatal("release must be deterministic and include rule-only changes")
	}
}

func TestCheckProjectRejectsInvalidRecordPolicies(t *testing.T) {
	type policy = runtimeext.RecordPolicySet
	type handler = runtimeext.HandlerDescriptor
	for name, mutate := range map[string]func(*policy, *handler){
		"unknown object":    func(p *policy, _ *handler) { p.ObjectKey = "unknown" },
		"empty set":         func(p *policy, _ *handler) { *p = policy{ObjectKey: "purchase"} },
		"duplicate keys":    func(p *policy, _ *handler) { p.FieldLocks[0].Key = "flow" },
		"unknown field":     func(p *policy, _ *handler) { p.FieldLocks[0].Fields = []string{"absent"} },
		"duplicate fields":  func(p *policy, _ *handler) { p.FieldLocks[0].Fields = []string{"amount", "amount"} },
		"no lock fields":    func(p *policy, _ *handler) { p.FieldLocks[0].Fields = nil },
		"not a select":      func(p *policy, _ *handler) { p.StateMachine.Field = "amount" },
		"default conflicts": func(p *policy, _ *handler) { p.StateMachine.Initial = "approved" },
		"unknown initial":   func(p *policy, _ *handler) { p.StateMachine.Initial = "hidden" },
		"wildcard":          func(p *policy, _ *handler) { p.StateMachine.Transitions[0].From = "*" },
		"duplicate edge": func(p *policy, _ *handler) {
			p.StateMachine.Transitions = append(p.StateMachine.Transitions, p.StateMachine.Transitions[0])
		},
		"self transition":       func(p *policy, _ *handler) { p.StateMachine.Transitions[0].To = "draft" },
		"fixed state":           func(p *policy, _ *handler) { p.StateMachine.Transitions[0].UnchangedFields = []string{"status"} },
		"unknown action":        func(p *policy, _ *handler) { p.StateMachine.Transitions[0].ActionKey = "purchase.other" },
		"wrong target":          func(_ *policy, d *handler) { d.ObjectKey = "other" },
		"read only":             func(_ *policy, d *handler) { d.ObjectCapabilities[0].Operations = []string{"get"} },
		"wrong handler kind":    func(_ *policy, d *handler) { d.Kind = runtimeext.HandlerKindObjectCreate },
		"unknown state":         func(p *policy, _ *handler) { p.FieldLocks[0].States = []string{"hidden"} },
		"boolean on text":       func(p *policy, _ *handler) { p.RequireWhen[0].Field = "note" },
		"conflicting condition": func(p *policy, _ *handler) { p.RequireWhen[0].Missing = true },
		"empty condition":       func(p *policy, _ *handler) { p.RequireWhen[0].EqualsBool = nil },
		"invalid condition option": func(p *policy, _ *handler) {
			p.RequireWhen[0] = runtimeext.RequireWhen{Key: "rule", Field: "status", OneOf: []string{"lost"}, RequiredFields: []string{"amount"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			result := CheckProject(policyCheckOptions(t, mutate))
			if result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0 {
				t.Fatalf("accepted invalid policy: %+v", result)
			}
			for _, diagnostic := range result.Diagnostics {
				if diagnostic.Owner == "project_code" && diagnostic.Category == "composition" && strings.HasPrefix(diagnostic.Path, "/definitions/record_policies/") {
					return
				}
			}
			t.Fatalf("no policy diagnostic: %+v", result.Diagnostics)
		})
	}
}
