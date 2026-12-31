package integrationtest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

type authoringCheck struct {
	Model         json.RawMessage                `json:"model"`
	Policies      []runtimeext.RecordPolicySet   `json:"record_policies,omitempty"`
	Handlers      []runtimeext.HandlerDescriptor `json:"handlers,omitempty"`
	ModelResult   runtimehost.ProjectCheckResult `json:"check_model"`
	ProjectResult runtimehost.ProjectCheckResult `json:"check_project"`
}

func (input authoringInput) check(t *testing.T) authoringCheck {
	t.Helper()
	file := filepath.Join(t.TempDir(), "model.json")
	if !json.Valid([]byte(input.model)) {
		t.Fatal("expected well-formed project JSON")
	}
	if err := os.WriteFile(file, []byte(input.model), 0600); err != nil {
		t.Fatal(err)
	}
	options := runtimehost.Options{
		ModelFile: file,
		Identity: runtimehost.BuildIdentity{
			RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion,
		},
		ProjectExtensions: func(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) { return input.extensions, nil },
	}
	evidence := authoringCheck{Model: json.RawMessage(input.model), Policies: input.extensions.Definitions.RecordPolicies}
	for _, h := range input.extensions.BusinessHandlers {
		evidence.Handlers = append(evidence.Handlers, h.Descriptor())
	}
	evidence.ModelResult = runtimehost.CheckModel(options)
	evidence.ProjectResult = runtimehost.CheckProject(options)
	return evidence
}

type capabilityEvidence struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Access   string         `json:"access"`
	Entry    string         `json:"entry"`
	Test     string         `json:"test"`
	File     string         `json:"file"`
	Control  authoringCheck `json:"control"`
	Rejected authoringCheck `json:"rejected"`
}

func (tc capabilityCase) verify(t *testing.T) capabilityEvidence {
	t.Helper()
	control := tc.inputs.control.check(t)
	model, project := control.ModelResult, control.ProjectResult
	if model.State != "valid" || project.State != "valid" || model.ModelContentHash == "" || model.ModelContentHash != project.ModelContentHash {
		t.Fatalf("invalid control: model=%+v project=%+v", model, project)
	}
	rejected := tc.inputs.rejected.check(t)
	model, project = rejected.ModelResult, rejected.ProjectResult
	if tc.inputs.projectOnly {
		if model.State != "valid" || model.ModelContentHash == "" {
			t.Fatalf("code-owned error rejected in CheckModel: %+v", model)
		}
	} else if model.State != "invalid" || len(model.Diagnostics) == 0 {
		t.Fatalf("expected invalid model: %+v", model)
	}
	if project.State != "invalid" || len(project.Diagnostics) == 0 {
		t.Fatalf("unexpected project result %+v", project)
	}
	d := project.Diagnostics[0]
	want, ok := rejectionByID[tc.id]
	if !ok || d.Code != want.code || d.Path != want.path || !strings.Contains(d.Message, want.reason) {
		t.Fatalf("expected rejection %+v, got %+v", want, d)
	}
	if !tc.inputs.projectOnly && (model.Diagnostics[0].Code != d.Code || model.Diagnostics[0].Path != d.Path) {
		t.Fatalf("model and project disagree: %+v / %+v", model.Diagnostics[0], d)
	}
	if (tc.access == internalOnly || tc.access == missingPrimitive) != (tc.behavior == nil) {
		t.Fatal("open cases require a behavior test, closed controls cannot imply support")
	}
	_, auditFile, _, _ := runtime.Caller(0)
	out := capabilityEvidence{
		ID: tc.id, Name: tc.name, Access: tc.access, Entry: tc.entry,
		Control: control, Rejected: rejected, Test: t.Name(), File: filepath.Base(auditFile),
	}
	if tc.behavior != nil {
		fn := runtime.FuncForPC(reflect.ValueOf(tc.behavior).Pointer())
		file, _ := fn.FileLine(fn.Entry())
		out.Test = fn.Name()[strings.LastIndex(fn.Name(), ".")+1:]
		out.File = filepath.Base(file)
	}
	return out
}

func TestProjectCapabilityAudit(t *testing.T) {
	cases := capabilityCases()
	if len(cases) != 32 || len(rejectionByID) != len(cases) || cases[31].id != "conditional_update" {
		t.Fatal("expected R01 through R31 plus conditional update")
	}
	var report struct {
		Schema   string               `json:"schema"`
		Contract string               `json:"runtimeext_contract"`
		Cases    []capabilityEvidence `json:"cases"`
	}
	report.Schema = "domainry-project-audit-v1"
	report.Contract = runtimeext.ContractVersion
	for index, tc := range cases {
		if index < 31 && tc.id != fmt.Sprintf("R%02d", index+1) {
			t.Fatalf("invalid ID at %d: %s", index, tc.id)
		}
		t.Run(tc.id, func(t *testing.T) {
			report.Cases = append(report.Cases, tc.verify(t))
		})
	}
	if file := os.Getenv("RUNTIME_PROJECT_AUDIT_FILE"); file != "" && !t.Failed() {
		if len(report.Cases) != len(cases) {
			t.Fatal("refusing to write an incomplete audit")
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, append(data, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// A malformed fixture or a different validation error must not count as
// evidence of the feature being exercised.
var rejectionByID = map[string]struct{ code, path, reason string }{
	"R01":                {"project_model.field_policy_invalid", "/objects/purchase/field_policies/reference", ""},
	"R02":                {"project_model.field_policy_invalid", "/objects/purchase/field_policies/amount", ""},
	"R03":                {"project_model.index_fields_invalid", "/objects/purchase/indexes/organization_status_day/fields", ""},
	"R04":                {"project_model.field_policy_invalid", "/objects/case_note/field_policies/customer", ""},
	"R05":                {"project_model.restore_policy_invalid", "/objects/booking/lifecycle_policy/restore_status", ""},
	"R06":                {"project_model.field_policy_invalid", "/objects/product/field_policies/sku", ""},
	"R07":                {"project_model.field_policy_invalid", "/objects/purchase/field_policies/contract", ""},
	"R08":                {"project_model.decode_failed", "/", "max_items"},
	"R09":                {"project_model.decode_failed", "/", "dictionary options"},
	"R10":                {"project_model.conditional_unique_invalid", "/objects/purchase/constraints/live_code/conditional_unique", ""},
	"R11":                {"project_model.temporal_exclusion_invalid", "/objects/booking/constraints/room_slot/temporal_exclusion", ""},
	"R12":                {"project_model.related_aggregate_invalid", "/objects/refund/constraints/paid_limit/related_aggregate", ""},
	"R13":                {"project_definition.record_policy_invalid", "/definitions/record_policies/purchase/require_when/0/required_fields/0", ""},
	"R14":                {"project_definition.record_policy_invalid", "/definitions/record_policies/allocation/compare_fields/0", ""},
	"R15":                {"project_definition.record_policy_invalid", "/definitions/record_policies/allocation/require_true/0/field", ""},
	"R16":                {"project_model.decode_failed", "/", "unknown field \"validations\""},
	"R17":                {"project_definition.record_policy_invalid", "/definitions/record_policies/purchase/state_machine/transitions/1/action_key", ""},
	"R18":                {"project_definition.record_policy_invalid", "/definitions/record_policies/purchase/threshold_permissions/0/permission", ""},
	"R19":                {"project_definition.record_policy_invalid", "/definitions/record_policies/purchase/field_locks/0/states", ""},
	"R20":                {"project_model.related_state_invalid", "/objects/purchase/constraints/approved_supplier/related_state", "allowed_values"},
	"R21":                {"project_model.related_limit_invalid", "/objects/purchase/constraints/per_purchase/related_limit", ""},
	"R22":                {"project_model.related_state_invalid", "/objects/purchase/constraints/approved_supplier/related_state", "included_statuses"},
	"R23":                {"project_definition.record_policy_invalid", "/definitions/record_policies/case_note/at_least_one_of/0/fields/1", ""},
	"R24":                {"project_model.decode_failed", "/", "unknown field \"validations\""},
	"R25":                {"project_model.record_retention_invalid", "/objects/contract/lifecycle_policy/retention", ""},
	"R26":                {"project_model.decode_failed", "/", "unknown field \"validations\""},
	"R27":                {"project_model.ledger_invalid", "/objects/journal/ledger_policy", ""},
	"R28":                {"project_definition.ordered_claim_invalid", "/definitions/handlers/ticket.take/ordered_claim", ""},
	"R29":                {"project_model.decode_failed", "/", "unknown field \"validations\""},
	"R30":                {"project_definition.record_timer_invalid", "/definitions/handlers/quote.cancel", ""},
	"R31":                {"project_model.decode_failed", "/", "unknown field \"field_upgrade_rules\""},
	"conditional_update": {"runtime_project.composition_invalid", "/definitions", "capability is invalid"},
}
