package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const claimCheckModel = `{"schema_version":"1","project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{
    "queue":"select![returns|billing]","status":"select![waiting|reopened|claimed]=waiting",
    "priority":"integer!","sequence":"integer!","assignee":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func claimCheckDescriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ObjectKey: "ticket", ActionKey: "ticket.take", Kind: runtimeext.HandlerKindObjectOperation, HandlerRevision: "1",
		InputType: "example.com/support.Empty", OutputType: "example.com/support.Assignment",
		OrderedClaim: &runtimeext.OrderedClaimCapability{
			QueueField: "queue", QueueValue: "returns", PriorityField: "priority", SequenceField: "sequence",
			StatusField: "status", EligibleStatuses: []string{"waiting", "reopened"}, ClaimedStatus: "claimed", ClaimedByField: "assignee",
		},
	}
}

func claimCheckOptions(t *testing.T, source string, d runtimeext.HandlerDescriptor, policies ...runtimeext.RecordPolicySet) Options {
	t.Helper()
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(opts.ModelFile, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	opts.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{projectCheckBusinessHandler{descriptor: d}},
			Definitions: runtimeext.ProjectDefinitions{RecordPolicies: policies}}, nil
	}
	return opts
}

func TestCheckProjectOrderedClaimIdentity(t *testing.T) {
	check := func(d runtimeext.HandlerDescriptor) string {
		t.Helper()
		opts := claimCheckOptions(t, claimCheckModel, d)
		if res := CheckProject(opts); res.State != projectCheckStateValid {
			t.Fatalf("invalid queue: %+v", res.Diagnostics)
		}
		project, err := prepareCheckedProject(opts, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		release, err := runtimeReleaseIdentity(BuildIdentity{}, project.extensions, connector.NewRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return release.CombinationSHA256
	}
	d := claimCheckDescriptor()
	original := check(d)
	if original != check(d) {
		t.Fatal("unstable queue release")
	}
	d.OrderedClaim.QueueValue = "billing"
	if check(d) == original {
		t.Fatal("queue change absent from release identity")
	}
	d.OrderedClaim.QueueField, d.OrderedClaim.QueueValue = "", ""
	if check(d) == original {
		t.Fatal("object-wide queue reused partition identity")
	}
	// Both the original pointer and a read of a binding are caller-owned.
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterBusinessHandler(projectCheckBusinessHandler{descriptor: d}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	d.OrderedClaim.EligibleStatuses[0] = "forged"
	b, _ := registry.BusinessHandlerBinding(d.ActionKey)
	b.Descriptor.OrderedClaim.EligibleStatuses[1] = "tampered"
	grant := registry.BusinessHandlerDescriptors()[0].OrderedClaim
	if grant.EligibleStatuses[0] != "waiting" || grant.EligibleStatuses[1] != "reopened" {
		t.Fatal("mutable registered grant")
	}
}

func TestCheckProjectOrderedClaimRejectsUnsafeGrants(t *testing.T) {
	type descriptor = runtimeext.HandlerDescriptor
	for name, mutate := range map[string]func(*descriptor){
		"record_action":     func(d *descriptor) { d.Kind = runtimeext.HandlerKindRecordOperation },
		"other_subject":     func(d *descriptor) { d.ActionKey = "audit.take" },
		"internal":          func(d *descriptor) { d.PermissionGrantMode = runtimeext.PermissionGrantInternal },
		"incomplete_queue":  func(d *descriptor) { d.OrderedClaim.QueueValue = "" },
		"unknown_queue":     func(d *descriptor) { d.OrderedClaim.QueueValue = "secret" },
		"bad_priority":      func(d *descriptor) { d.OrderedClaim.PriorityField = "missing" },
		"overlap":           func(d *descriptor) { d.OrderedClaim.SequenceField = "priority" },
		"same_status":       func(d *descriptor) { d.OrderedClaim.ClaimedStatus = "waiting" },
		"undeclared_status": func(d *descriptor) { d.OrderedClaim.EligibleStatuses = []string{"closed"} },
		"duplicate_status":  func(d *descriptor) { d.OrderedClaim.EligibleStatuses = []string{"waiting", "waiting"} },
		"empty":             func(d *descriptor) { d.OrderedClaim.EligibleStatuses = nil },
		"deleted":           func(d *descriptor) { d.OrderedClaim.ClaimedStatus = "deleted" },
		"missing_assignee":  func(d *descriptor) { d.OrderedClaim.ClaimedByField = "absent" },
		"additional_update": func(d *descriptor) {
			d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "ticket", Operations: []string{runtimeext.ObjectCapabilityUpdate}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := claimCheckDescriptor()
			mutate(&d)
			if res := CheckProject(claimCheckOptions(t, claimCheckModel, d)); res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 {
				t.Fatalf("invalid claim accepted: %+v", res)
			}
		})
	}
	for _, pair := range [][2]string{{`"text"`, `"integer"`}, {`"text"`, `"text!"`}, {`"integer!"`, `"integer"`}, {`"name":"Ticket"`, `"name":"Ticket","lifecycle_policy":{"mode":"append_only"}`}} {
		source := strings.Replace(claimCheckModel, pair[0], pair[1], 1)
		if res := CheckProject(claimCheckOptions(t, source, claimCheckDescriptor())); res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 {
			t.Errorf("invalid declaration accepted: %v", pair)
		}
	}
	set := runtimeext.RecordPolicySet{ObjectKey: "ticket", StateMachine: &runtimeext.StateMachine{Key: "work", Field: "status", Initial: "waiting", Transitions: []runtimeext.Transition{{From: "waiting", To: "claimed", ActionKey: "ticket.take"}}}}
	if res := CheckProject(claimCheckOptions(t, claimCheckModel, claimCheckDescriptor(), set)); res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != "project_definition.ordered_claim_invalid" {
		t.Fatalf("missing edge: %+v", res)
	}
}
