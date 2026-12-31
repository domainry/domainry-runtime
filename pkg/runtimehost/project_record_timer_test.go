package runtimehost

import (
	"os"
	"path/filepath"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const timerCheckModel = `{"schema_version":"1","project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"quote":{"name":"Quote","fields":{"status":"text!"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`

func timerCheckActions() []runtimeext.HandlerDescriptor {
	var result []runtimeext.HandlerDescriptor
	for _, op := range []string{runtimeext.RecordTimerSchedule, runtimeext.RecordTimerCancel, runtimeext.RecordTimerFire} {
		d := runtimeext.HandlerDescriptor{ActionKey: "quote." + op, ObjectKey: "quote", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
			InputType: "example.com/quotes.Input", OutputType: "example.com/quotes.Output",
			RecordTimer:        &runtimeext.RecordTimerCapability{Purpose: "expiry", Operation: op, TargetAction: "quote.fire"},
			ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "quote", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
		}
		if op == runtimeext.RecordTimerFire {
			d.RecordTimerReplaySafe = true
			d.PermissionGrantMode = runtimeext.PermissionGrantInternal
		}
		result = append(result, d)
	}
	return result
}

func timerProjectOptions(t *testing.T, actions []runtimeext.HandlerDescriptor) Options {
	t.Helper()
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(opts.ModelFile, []byte(timerCheckModel), 0600); err != nil {
		t.Fatal(err)
	}
	opts.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		var ext runtimeext.ProjectExtensions
		for _, d := range actions {
			ext.BusinessHandlers = append(ext.BusinessHandlers, projectCheckBusinessHandler{descriptor: d})
		}
		return ext, nil
	}
	return opts
}

func TestCheckProjectRecordTimerRejectsUnsafeBindings(t *testing.T) {
	type actions = []runtimeext.HandlerDescriptor
	for name, change := range map[string]func(actions){
		"cross_object":      func(d actions) { d[0].RecordTimer.TargetAction = "customer.close" },
		"unknown_target":    func(d actions) { d[0].RecordTimer.TargetAction = "quote.other" },
		"unknown_purpose":   func(d actions) { d[1].RecordTimer.Purpose = "renewal" },
		"invalid_purpose":   func(d actions) { d[0].RecordTimer.Purpose = "bad:purpose" },
		"no_scheduler":      func(d actions) { d[0].RecordTimer = nil },
		"unknown_operation": func(d actions) { d[0].RecordTimer.Operation = "retry" },
		"caller_as_worker":  func(d actions) { d[0].PermissionGrantMode = runtimeext.PermissionGrantInternal },
		"not_replay_safe":   func(d actions) { d[2].RecordTimerReplaySafe = false },
		"public_target":     func(d actions) { d[2].PermissionGrantMode = runtimeext.PermissionGrantDirect },
		"unbound_target":    func(d actions) { d[2].RecordTimer = nil },
		"other_grant":       func(d actions) { d[2].ObjectCapabilities[0].ObjectKey = "customer" },
		"delete_target":     func(d actions) { d[2].ObjectCapabilities[0].Operations = []string{runtimeext.ObjectCapabilityDelete} },
		"nested_job":        func(d actions) { d[2].FileCapabilities = []string{runtimeext.FileOperationRunJob} },
		"object_action":     func(d actions) { d[0].Kind = runtimeext.HandlerKindObjectOperation },
	} {
		t.Run(name, func(t *testing.T) {
			d := timerCheckActions()
			change(d)
			res := CheckProject(timerProjectOptions(t, d))
			if res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 {
				t.Fatalf("invalid timer accepted: %+v", res)
			}
		})
	}
}
func TestCheckProjectRecordTimerIdentity(t *testing.T) {
	fingerprint := func(d []runtimeext.HandlerDescriptor) string {
		t.Helper()
		opts := timerProjectOptions(t, d)
		if res := CheckProject(opts); res.State != projectCheckStateValid {
			t.Fatal(res.Diagnostics)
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
	d := timerCheckActions()
	initial := fingerprint(d)
	if initial == "" || fingerprint(d) != initial {
		t.Fatal("unstable release identity")
	}
	for _, h := range d {
		h.RecordTimer.Purpose = "renewal"
	}
	if fingerprint(d) == initial {
		t.Fatal("timer purpose missing from release identity")
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterBusinessHandler(projectCheckBusinessHandler{descriptor: d[0]}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	d[0].RecordTimer.Purpose = "changed"
	binding, _ := registry.BusinessHandlerBinding(d[0].ActionKey)
	binding.Descriptor.RecordTimer.Purpose = "changed_again"
	if registry.BusinessHandlerDescriptors()[0].RecordTimer.Purpose != "renewal" {
		t.Fatal("mutable record timer grant")
	}
}
