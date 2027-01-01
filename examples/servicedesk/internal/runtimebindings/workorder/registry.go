package workorder

import (
	"context"
	"strings"

	domain "github.com/domainry/domainry-runtime/examples/servicedesk/internal/domain/workorder"
	handler "github.com/domainry/domainry-runtime/examples/servicedesk/internal/handlers/workorder"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

const (
	openAction    = object + ".open"
	claimAction   = object + ".claim"
	releaseAction = object + ".release"
	finishAction  = object + ".finish"
)

func Policy() runtimeext.RecordPolicySet {
	terms := []string{"customer", "equipment"}
	return runtimeext.RecordPolicySet{ObjectKey: object, StateMachine: &runtimeext.StateMachine{
		Key: "work_order_flow", Field: "status", Initial: string(domain.Pending),
		Transitions: []runtimeext.Transition{
			{From: string(domain.Pending), To: string(domain.Assigned), ActionKey: claimAction, RequiredFields: []string{"technician"}, UnchangedFields: terms},
			{From: string(domain.Assigned), To: string(domain.Pending), ActionKey: releaseAction, UnchangedFields: terms},
			{From: string(domain.Assigned), To: string(domain.Finished), ActionKey: finishAction, UnchangedFields: []string{"customer", "equipment", "technician"}},
		},
	}}
}

func businessError(err error) error {
	class, code := runtimeext.BusinessErrorConflict, ""
	switch err {
	case domain.ErrInvalid:
		class, code = runtimeext.BusinessErrorBadRequest, "work_order.invalid"
	case domain.ErrTechnician:
		class, code = runtimeext.BusinessErrorForbidden, "work_order.not_assigned"
	case domain.ErrConflict:
		code = "work_order.revision_conflict"
	case domain.ErrTransition:
		code = "work_order.transition_denied"
	case domain.ErrIncomplete, recordop.ErrInvalidResult:
		code = "work_order.incomplete_snapshot"
	default:
		return err
	}
	return &runtimeext.BusinessError{Class: class, Code: code, Message: err.Error(), Cause: err}
}

func register[C, I any](action, kind string, operations []string, narrow func(runtimeext.ActionExecution) C, run runtimeext.Handler[C, I, handler.Receipt]) (runtimeext.BusinessHandler, error) {
	d := runtimeext.HandlerDescriptor{
		ObjectKey: object, ActionKey: action, Kind: kind, HandlerRevision: "1",
		InputType: runtimeext.TypeIdentity[I](), OutputType: runtimeext.TypeIdentity[handler.Receipt](), PayloadFields: runtimeext.TypedPayloadFields[I](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: object, Operations: operations}},
	}
	return runtimeext.NewTypedBusinessHandler(d, func(exec runtimeext.ActionExecution) (C, error) {
		var empty C
		id, actor := exec.Identity(), exec.Principal()
		if !actor.Known || strings.TrimSpace(actor.UserID) == "" || id.ActionKey != action || id.ObjectKey != object || (kind == runtimeext.HandlerKindRecordOperation) != (id.RecordID != "") {
			return empty, &runtimeext.BusinessError{Code: "work_order.invalid_target", Class: runtimeext.BusinessErrorForbidden}
		}
		if strings.TrimSpace(id.IdempotencyKey) == "" {
			return empty, &runtimeext.BusinessError{Code: "work_order.idempotency_required", Class: runtimeext.BusinessErrorBadRequest}
		}
		return narrow(exec), nil
	}, func(ctx context.Context, c C, in I) (handler.Receipt, error) {
		out, err := run(ctx, c, in)
		return out, businessError(err)
	})
}

func Handlers() ([]runtimeext.BusinessHandler, error) {
	open, err := register(openAction, runtimeext.HandlerKindObjectOperation, []string{runtimeext.ObjectCapabilityCreate},
		func(exec runtimeext.ActionExecution) handler.Opening { return opening{writer: exec} }, handler.Open)
	if err != nil {
		return nil, err
	}
	handlers := []runtimeext.BusinessHandler{open}
	for _, step := range []struct {
		action string
		target domain.Status
	}{
		{claimAction, domain.Assigned}, {releaseAction, domain.Pending}, {finishAction, domain.Finished},
	} {
		h, err := register(step.action, runtimeext.HandlerKindRecordOperation,
			[]string{runtimeext.ObjectCapabilityGetForUpdate, runtimeext.ObjectCapabilityConditionalUpdate},
			func(exec runtimeext.ActionExecution) handler.Assignment {
				return assignment{reader: exec, writer: exec, id: exec.Identity().RecordID, actor: exec.Principal().UserID}
			}, handler.Move(step.target))
		if err != nil {
			return nil, err
		}
		handlers = append(handlers, h)
	}
	return handlers, nil
}
