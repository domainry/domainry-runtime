package runtimeext

import (
	"context"
	"regexp"
	"strings"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
)

type RecordTimerCapability = definitionmodel.RecordTimerCapability
type RecordTimerReference = recordtimermodel.Reference

const (
	RecordTimerSchedule = definitionmodel.RecordTimerSchedule
	RecordTimerCancel   = definitionmodel.RecordTimerCancel
	RecordTimerFire     = definitionmodel.RecordTimerFire
)

// StageRecordTimer schedules the current record's registered purpose at an
// absolute instant. Use a zero reference for creation, or the previous
// reference for replacement. Persist the new reference with the record.
func StageRecordTimer(ctx context.Context, execution ActionExecution, dueAt time.Time, expected RecordTimerReference) (RecordTimerReference, error) {
	if owner, ok := execution.(interface {
		StageRecordTimer(context.Context, time.Time, RecordTimerReference) (RecordTimerReference, error)
	}); ok {
		return owner.StageRecordTimer(ctx, dueAt, expected)
	}
	return RecordTimerReference{}, timerUnavailable()
}

// CancelRecordTimer can retire only the scheduled revision identified by
// expected. A leased, replaced or completed timer cannot be withdrawn.
func CancelRecordTimer(ctx context.Context, execution ActionExecution, expected RecordTimerReference) error {
	if owner, ok := execution.(interface {
		CancelRecordTimer(context.Context, RecordTimerReference) error
	}); ok {
		return owner.CancelRecordTimer(ctx, expected)
	}
	return timerUnavailable()
}

func timerUnavailable() error {
	return &BusinessError{Class: BusinessErrorInternal, Code: "backend.record_timer.unavailable", Message: "Record timer is unavailable"}
}

var timerPurpose = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

func (d HandlerDescriptor) validRecordTimer() bool {
	g := d.RecordTimer
	if g == nil {
		return true
	}
	ownAction := func(key string) bool {
		name, ok := strings.CutPrefix(key, d.ObjectKey+".")
		return ok && name != "" && key == strings.TrimSpace(key)
	}
	if d.Kind != HandlerKindRecordOperation || d.ObjectKey == "" || !ownAction(d.ActionKey) || !ownAction(g.TargetAction) ||
		!timerPurpose.MatchString(g.Purpose) || d.TargetOrganization != nil || d.OrderedClaim != nil {
		return false
	}
	switch g.Operation {
	case RecordTimerSchedule, RecordTimerCancel:
		return strings.TrimSpace(d.PermissionGrantMode) != PermissionGrantInternal && !d.RecordTimerReplaySafe && g.TargetAction != d.ActionKey
	case RecordTimerFire:
		// The only effect of a timer target is an update to its own record.
		// No nested dispatch or external effect can escape the lease fence.
		if d.ActionKey != g.TargetAction || !d.RecordTimerReplaySafe || d.PermissionGrantMode != PermissionGrantInternal ||
			len(d.PayloadFields) > 0 || len(d.Defaults) > 0 || len(d.ObjectCapabilities) != 1 || len(d.ConnectorCapabilities) > 0 ||
			len(d.FileCapabilities) > 0 || len(d.NotificationEventTypes) > 0 || len(d.Workflows) > 0 || len(d.CrossTenantAggregates) > 0 ||
			d.IdentityHandlerDelivery != nil || d.AccountErasure != nil || d.OrganizationUnitDelivery != nil ||
			d.OrganizationUnitCatalog != nil || d.TenantIdentityUsage != nil || d.AssurancePolicy != nil {
			return false
		}
		c := d.ObjectCapabilities[0]
		if c.ObjectKey != d.ObjectKey {
			return false
		}
		writes := false
		for _, operation := range c.Operations {
			switch operation {
			case ObjectCapabilityGet, ObjectCapabilityGetForUpdate:
			case ObjectCapabilityUpdate, ObjectCapabilityConditionalUpdate:
				writes = true
			default:
				return false
			}
		}
		return writes
	}
	return false
}
