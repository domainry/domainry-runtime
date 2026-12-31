package runtimeext

import (
	"context"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// OrderedClaimCapability fixes the queue, eligibility and assignment fields
// when the Handler is registered. The caller cannot choose a record or actor.
type OrderedClaimCapability = definitionmodel.OrderedClaim

// ClaimResult identifies a staged assignment. A successful empty queue has
// Claimed=false. The result becomes durable only when the Action commits.
type ClaimResult struct {
	Claimed  bool   `json:"claimed"`
	RecordID string `json:"record_id,omitempty"`
}

// ClaimNext stages the highest priority authorized item in the Action's queue.
// Ties use ascending sequence, creation time and row ID.
func ClaimNext(ctx context.Context, execution ActionExecution) (ClaimResult, error) {
	if owner, ok := execution.(interface {
		ClaimNext(context.Context) (ClaimResult, error)
	}); ok {
		return owner.ClaimNext(ctx)
	}
	return ClaimResult{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.claim.unavailable", Message: "Ordered claim is unavailable"}
}

func (d HandlerDescriptor) validOrderedClaim() bool {
	if d.OrderedClaim == nil {
		return true
	}
	if d.Kind != HandlerKindObjectOperation || d.ObjectKey == "" || !strings.HasPrefix(d.ActionKey, d.ObjectKey+".") ||
		d.ActionKey == d.ObjectKey+"." || d.PermissionGrantMode == PermissionGrantInternal ||
		d.TargetOrganization != nil || !d.OrderedClaim.Valid() {
		return false
	}
	// The assignment and its receipt must identify exactly one row. Never
	// allow an unrestricted update or a second write to the queue object.
	for _, grant := range d.ObjectCapabilities {
		if strings.TrimSpace(grant.ObjectKey) == d.ObjectKey {
			return false
		}
	}
	return true
}
