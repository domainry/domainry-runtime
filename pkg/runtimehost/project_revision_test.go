package runtimehost

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestCheckProjectAllowsDeclaredQueueSequenceNamedVersion(t *testing.T) {
	d := claimCheckDescriptor()
	d.OrderedClaim.SequenceField = "version"
	source := strings.Replace(claimCheckModel, `"sequence"`, `"version"`, 1)
	if result := CheckProject(claimCheckOptions(t, source, d)); result.State != projectCheckStateValid {
		t.Fatal(result.Diagnostics)
	}
	d.OrderedClaim.PriorityField = "version"
	if result := CheckProject(claimCheckOptions(t, source, d)); result.State != projectCheckStateInvalid {
		t.Fatal("duplicate sequence and priority accepted")
	}
}

func TestCheckProjectValidatesHandlerInputsAtSource(t *testing.T) {
	type input struct {
		Approved bool `json:"approved"`
	}
	d := runtimeext.HandlerDescriptor{
		ObjectKey: "ticket", ActionKey: "ticket.edit", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: runtimeext.TypeIdentity[input](), OutputType: "example.com/support.Output",
		PayloadFields: runtimeext.TypedPayloadFields[input](), Defaults: map[string]any{"approved": "false", "item/a~b": true},
	}
	opts := claimCheckOptions(t, claimCheckModel, d)
	if model := CheckModel(opts); model.State != projectCheckStateValid {
		t.Fatalf("Go input rejected by model-only check: %+v", model.Diagnostics)
	}
	got := CheckProject(opts)
	if got.State != projectCheckStateInvalid || len(got.Diagnostics) != 2 {
		t.Fatalf("invalid defaults: %+v", got)
	}
	for i, key := range []string{"approved", "item~1a~0b"} {
		issue := got.Diagnostics[i]
		if issue.Code != "project_definition.handler_payload_invalid" || issue.Path != "/definitions/handlers/ticket.edit/defaults/"+key ||
			issue.Owner != "project_code" || issue.Category != "composition" || issue.Remediation == "" {
			t.Fatalf("wrong source diagnostic: %+v", issue)
		}
	}
	d.Defaults = map[string]any{"approved": false}
	if fixed := CheckProject(claimCheckOptions(t, claimCheckModel, d)); fixed.State != projectCheckStateValid {
		t.Fatalf("corrected default rejected: %+v", fixed.Diagnostics)
	}
}

func TestCheckProjectValidatesActionConcurrencyField(t *testing.T) {
	for _, tc := range []struct {
		field          string
		enabled, valid bool
	}{
		{"", true, true}, {"updated_at", true, true}, {"sequence", true, true},
		{"missing", true, false}, {"assignee", true, false}, {"sequence", false, false},
	} {
		d := runtimeext.HandlerDescriptor{
			ObjectKey: "ticket", ActionKey: "ticket.edit", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
			InputType: "example.com/support.Input", OutputType: "example.com/support.Output",
			OptimisticConcurrency: tc.enabled, ConcurrencyField: tc.field,
			ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "ticket", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
		}
		result := CheckProject(claimCheckOptions(t, claimCheckModel, d))
		if tc.valid {
			if result.State != projectCheckStateValid {
				t.Errorf("valid field %q rejected: %+v", tc.field, result.Diagnostics)
			}
			continue
		}
		if result.State != projectCheckStateInvalid || len(result.Diagnostics) != 1 ||
			result.Diagnostics[0].Code != "project_definition.handler_concurrency_invalid" ||
			result.Diagnostics[0].Path != "/definitions/handlers/ticket.edit/concurrency_field" {
			t.Errorf("field %q enabled=%v: %+v", tc.field, tc.enabled, result.Diagnostics)
		}
	}
}
