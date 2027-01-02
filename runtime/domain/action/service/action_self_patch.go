package service

import (
	"reflect"
	"strings"

	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func ActionApplyTransitionSelfPatch(transition map[string]any, candidate recordmodel.Record, principal principalmodel.Principal) bool {
	changed := applySelfPatchMap(mapValue(transition["patch"]), candidate, principal)
	if applySelfPatchMap(mapValue(transition["self_patch"]), candidate, principal) {
		changed = true
	}
	for _, effect := range actionpolicy.ActionTransitionEffects(transition) {
		effectMap := mapValue(effect)
		effectType := actionpolicy.ActionNormalizedValue(effectMap["type"])
		if effectType == "" {
			effectType = actionpolicy.ActionNormalizedValue(effectMap["kind"])
		}
		if effectType != "patch_self" && effectType != "update_self" && effectType != "set_fields" {
			continue
		}
		patch := mapValue(effectMap["patch"])
		if len(patch) == 0 {
			if field := actionpolicy.ActionNormalizedValue(effectMap["field"]); field != "" {
				patch = map[string]any{field: effectMap["value"]}
			}
		}
		if applySelfPatchMap(patch, candidate, principal) {
			changed = true
		}
	}
	return changed
}

// Each patch reads one snapshot. Later patches see the preceding step in full.
func applySelfPatchMap(patch map[string]any, candidate recordmodel.Record, principal principalmodel.Principal) bool {
	if len(patch) == 0 {
		return false
	}
	changed := false
	for key, value := range ActionRenderRecordData(patch, candidate, principal) {
		previous, exists := candidate.Data[key]
		if a, ok := previous.(string); ok {
			if b, ok := value.(string); ok && strings.TrimSpace(a) == strings.TrimSpace(b) {
				continue
			}
		}
		if !exists || !reflect.DeepEqual(previous, value) {
			candidate.Data[key] = value
			changed = true
		}
	}
	return changed
}
