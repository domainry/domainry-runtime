package projectmodel

import (
	"slices"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// The restore planner clears both markers and writes a single status. Reject
// definitions where that operation could never produce a valid record.
func validateRestorePolicy(object Object, path string, add func(string, string, string)) {
	p := object.LifecyclePolicy
	if p == nil {
		return
	}
	base := path + "/lifecycle_policy"
	invalid := func(location, message string) { add("project_model.restore_policy_invalid", location, message) }
	if strings.TrimSpace(p.Mode) != p.Mode {
		invalid(base+"/mode", "lifecycle mode cannot contain surrounding whitespace")
		return
	}
	if p.Mode != definitionmodel.ObjectLifecycleSoftDeleteOnly {
		if p.RestoreStatus != "" {
			invalid(base+"/restore_status", "restore_status requires soft_delete_only")
		}
		return
	}
	status := object.Fields["status"]
	if status.Type != "select" || !status.Required || !slices.Contains(status.Validation.Options, "deleted") || string(status.Default) == `"deleted"` {
		invalid(path+"/fields/status", "status must be a required select with a deleted option and a live initial status")
	}
	if target := p.RestoreTarget(); target == "deleted" || !slices.Contains(status.Validation.Options, target) {
		invalid(base+"/restore_status", "restore target must be a live option of status, defaulting to active")
	}
	for _, marker := range []struct{ key, kind string }{{"deleted_at", "datetime"}, {"deleted_by", "text"}} {
		key, kind := marker.key, marker.kind
		field := object.Fields[key]
		if field.Type != kind || field.Required || field.Unique || len(field.Default) > 0 {
			invalid(path+"/fields/"+key, "soft_delete_only requires an optional "+kind+" marker without a default or uniqueness")
		}
	}
}
