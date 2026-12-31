package projectmodel

import (
	"regexp"
	"slices"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

var retentionKey = regexp.MustCompile(`^record\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

func validateRecordRetention(model Model, object Object, path string, add func(string, string, string)) {
	p := object.LifecyclePolicy
	if p == nil || p.Retention == nil {
		return
	}
	fail := func(message string) {
		add("project_model.record_retention_invalid", path+"/lifecycle_policy/retention", message)
	}
	key := p.Retention.PolicyKey
	if !retentionKey.MatchString(key) || len(key) > 128 {
		fail("a record.* policy_key is required")
	}
	switch p.Mode {
	case definitionmodel.ObjectLifecycleSoftDeleteOnly:
		// These fields are the cleanup clock and proof of a soft deletion.
		for _, key := range []string{"status", "deleted_at", "deleted_by"} {
			mode := object.Fields[key].LifecycleErase
			if mode == "" {
				mode = strings.TrimSpace(model.Project.SubjectErasureDefault)
			}
			if mode != "" && mode != "retain" {
				fail("soft deletion markers must use lifecycle_erase=retain: " + key)
			}
		}
	case definitionmodel.ObjectLifecycleMutable, definitionmodel.ObjectLifecycleImmutableAfterState:
		if _, exists := object.Fields["deleted_at"]; exists {
			fail("deletion markers require soft_delete_only")
		}
		if _, exists := object.Fields["deleted_by"]; exists || slices.Contains(object.Fields["status"].Validation.Options, "deleted") {
			fail("deletion markers require soft_delete_only")
		}
	default:
		fail("retention requires a mutable, immutable_after_state or soft_delete_only object")
	}
	for _, field := range []string{"legal_hold", "retain_until"} {
		if _, exists := object.Fields[field]; exists {
			fail("Lifecycle owns protection and release, remove the writable " + field + " field")
		}
	}
}
