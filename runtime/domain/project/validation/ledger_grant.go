package projectvalidation

import (
	"strings"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func validLedgerGrant(handler runtimeext.HandlerDescriptor, object definitionmodel.ObjectSchema, operation string) bool {
	p := object.LedgerPolicy
	if p != nil && !strings.HasPrefix(handler.ActionKey, handler.ObjectKey+".") {
		return false
	}
	switch operation {
	case runtimeext.ObjectCapabilityLedgerPost, runtimeext.ObjectCapabilityLedgerReverse, runtimeext.ObjectCapabilityLedgerBalance:
		return p != nil && p.AccountObject == handler.ObjectKey && handler.Kind == runtimeext.HandlerKindRecordOperation
	case runtimeext.ObjectCapabilityLedgerReplay:
		return p != nil && p.AccountObject == handler.ObjectKey && handler.Kind == runtimeext.HandlerKindObjectOperation
	default:
		return p == nil
	}
}
