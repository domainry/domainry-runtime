package record

import (
	"errors"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

func TestRecordLifecyclePolicies(t *testing.T) {
	softDelete := definitionmodel.ObjectSchema{
		Fields:          []definitionmodel.FieldSchema{{Key: "status"}, {Key: "deleted_at"}, {Key: "deleted_by"}},
		LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{Mode: definitionmodel.ObjectLifecycleSoftDeleteOnly, RestoreStatus: "enabled"},
	}
	if !recordpolicy.RecordUsesSoftDelete(softDelete) || recordpolicy.RecordRestoreStatus(softDelete) != "enabled" {
		t.Fatalf("soft delete lifecycle = uses %v restore %q", recordpolicy.RecordUsesSoftDelete(softDelete), recordpolicy.RecordRestoreStatus(softDelete))
	}
	if recordpolicy.RecordUsesSoftDelete(definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{{Key: "status"}}}) {
		t.Fatal("incomplete lifecycle fields enabled soft delete")
	}
	softDelete.LifecyclePolicy.RestoreStatus = ""
	if recordpolicy.RecordRestoreStatus(softDelete) != "active" {
		t.Fatal("default restore status changed")
	}

	if !recordpolicy.RecordAutomationTransitionCandidate(definitionmodel.ObjectSchema{}, map[string]any{"status": "draft"}, map[string]any{"status": "active"}) {
		t.Fatal("status transition was not detected")
	}
	if recordpolicy.RecordAutomationTransitionCandidate(definitionmodel.ObjectSchema{}, map[string]any{"name": "before"}, map[string]any{"name": "after"}) {
		t.Fatal("ordinary update was classified as a transition")
	}
}

func TestValidateSchedulerOperationalCRUD(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "record_timer", Config: map[string]any{"record_timer_runtime": true}}
	err := recordpolicy.RecordValidateRuntimeOwnedCRUD(object, "create")
	var appErr *apperror.AppError
	if !errors.As(err, &appErr) || appErr.Kind != apperror.KindForbidden || appErr.Code != "backend.record_timer.runtime_api_required" {
		t.Fatalf("scheduler CRUD error = %#v", err)
	}
	if appErr.Params["object"] != "record_timer" || appErr.Params["operation"] != "create" {
		t.Fatalf("scheduler CRUD params = %#v", appErr.Params)
	}
	if err := recordpolicy.RecordValidateRuntimeOwnedCRUD(definitionmodel.ObjectSchema{Key: "customer"}, "update"); err != nil {
		t.Fatalf("unrelated object update rejected: %v", err)
	}
}

func TestRelationDeletePolicyDefaultsToRestrict(t *testing.T) {
	if got := recordpolicy.RecordRelationDeletePolicy(definitionmodel.FieldSchema{}); got != "restrict" {
		t.Fatalf("default policy = %q", got)
	}
	if got := recordpolicy.RecordRelationDeletePolicy(definitionmodel.FieldSchema{Config: map[string]any{"on_delete": "cascade"}}); got != "cascade" {
		t.Fatalf("configured policy = %q", got)
	}
}

func TestApplyGeneratedCodes(t *testing.T) {
	object := definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{
		{Key: "order_no", GeneratedCode: definitionmodel.GeneratedCode{Prefix: "SO", TimeZone: "UTC"}},
		{Key: "external_no", GeneratedCode: definitionmodel.GeneratedCode{Prefix: "EXT", TimeZone: "UTC"}},
		{Key: "manual_no"},
	}}
	data := map[string]any{"manual_no": "manual"}
	codes, err := recordpolicy.RecordGenerateCodes(object, data, "customer_123456789", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(codes) != 2 || codes["order_no"] == codes["external_no"] || data["manual_no"] != "manual" {
		t.Fatalf("generated fields: %v, err=%v", data, err)
	}
	if err := recordvalidation.RecordValidateGeneratedValues(codes, data); err != nil {
		t.Fatal(err)
	}
	data["order_no"] = "MANUAL"
	if err := recordvalidation.RecordValidateGeneratedValues(codes, data); err == nil {
		t.Fatal("overridden code accepted")
	}
	if err := recordvalidation.RecordValidateGeneratedInput(object, data); err == nil {
		t.Fatal("caller supplied code accepted")
	}
}
