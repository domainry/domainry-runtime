package projectvalidation

import (
	"slices"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func validateRecordTimers(objects map[string]definitionmodel.ObjectSchema, handlers map[string]runtimeext.HandlerDescriptor, add func(string, string, string)) {
	type slot struct{ object, purpose string }
	targets := map[slot]string{}
	schedules := map[slot]bool{}
	keys := make([]string, 0)
	for key, handler := range handlers {
		if g := handler.RecordTimer; g != nil {
			keys = append(keys, key)
			if g.Operation == runtimeext.RecordTimerSchedule {
				schedules[slot{handler.ObjectKey, g.Purpose}] = true
			}
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		handler := handlers[key]
		grant := handler.RecordTimer
		object := objects[handler.ObjectKey]
		timer := slot{handler.ObjectKey, grant.Purpose}
		target := handlers[grant.TargetAction]
		invalid := func(message string) {
			add("project_definition.record_timer_invalid", "/definitions/handlers/"+key, message)
		}
		switch {
		case object.Key == "" || object.AuthorizationParent != nil || object.LedgerPolicy != nil ||
			object.LifecyclePolicy != nil && object.LifecyclePolicy.Mode == definitionmodel.ObjectLifecycleAppendOnly:
			invalid("record timers require an independently authorized, updatable object")
		case !schedules[timer]:
			invalid("record timer purpose has no scheduling Action")
		case target.ObjectKey != handler.ObjectKey || target.RecordTimer == nil || target.RecordTimer.Operation != runtimeext.RecordTimerFire ||
			target.RecordTimer.Purpose != grant.Purpose || target.PermissionGrantMode != runtimeext.PermissionGrantInternal || !target.RecordTimerReplaySafe:
			invalid("record timer requires a matching internal replay-safe target")
		case targets[timer] != "" && targets[timer] != grant.TargetAction:
			invalid("record timer purpose must have a single target")
		default:
			targets[timer] = grant.TargetAction
		}
	}
}
