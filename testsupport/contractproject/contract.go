// Package contractproject defines the same protected records and project
// action for the project checker, owner and transport tests.
package contractproject

import (
	"context"
	"encoding/json"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const Model = `{
 "schema_version":"1",
 "project":{"key":"agreements","name":"Agreements","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "contract":{"name":"Contract","fields":{
    "subject":"text!;lifecycle_subject_identity;lifecycle_erase=retain","contact":"text;lifecycle_erase=delete"},
    "lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.contract.v1"}}},
  "notice":{"name":"Notice","fields":{
    "title":"text!","status":"select![active|deleted]=active","deleted_by":"text","deleted_at":"datetime"},
    "lifecycle_policy":{"mode":"soft_delete_only","retention":{"policy_key":"record.contract.v1"}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

type retireContract struct{}

func (retireContract) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "contract.retire", ObjectKey: "contract", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/legal.Input", OutputType: "example.com/legal.Output",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "contract", Operations: []string{runtimeext.ObjectCapabilityDelete}}},
	}
}

func (retireContract) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationDelete, ObjectKey: "contract", RecordID: exec.Identity().RecordID})
	return json.RawMessage(`{}`), err
}

func Extensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{retireContract{}}}
}
