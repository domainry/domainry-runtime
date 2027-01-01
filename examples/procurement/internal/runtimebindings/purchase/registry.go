package purchase

import (
	"context"
	"errors"
	"strings"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	handler "github.com/domainry/domainry-runtime/examples/procurement/internal/handlers/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

const (
	handlerRevision         = "1"
	codeInvalidTarget       = "purchase.invalid_target"
	codeIdempotencyRequired = "purchase.idempotency_required"
	codeActorRequired       = "purchase.actor_required"
)

func asBusinessError(err error) error {
	if err == nil {
		return nil
	}
	class, code := runtimeext.BusinessErrorBadRequest, ""
	switch {
	case errors.Is(err, domain.ErrInvalidContract):
		code = "purchase.invalid_contract"
	case errors.Is(err, domain.ErrInvalidInstant):
		code = "purchase.invalid_instant"
	case errors.Is(err, domain.ErrNoContract):
		class, code = runtimeext.BusinessErrorConflict, "purchase.contract_unavailable"
	case errors.Is(err, domain.ErrContractSnapshot):
		class, code = runtimeext.BusinessErrorConflict, "purchase.contract_inconsistent"
	case errors.Is(err, domain.ErrInvalidOrder):
		code = "purchase.invalid_order"
	case errors.Is(err, domain.ErrInvalidQuote):
		code = "purchase.invalid_quote"
	case errors.Is(err, domain.ErrInvalidLine):
		code = "purchase.invalid_line"
	case errors.Is(err, domain.ErrDuplicateSKU):
		code = "purchase.duplicate_sku"
	case errors.Is(err, domain.ErrLineScope):
		code = "purchase.invalid_line_reference"
	case errors.Is(err, domain.ErrRuleVersion):
		class, code = runtimeext.BusinessErrorConflict, "purchase.rule_conflict"
	case errors.Is(err, domain.ErrInvalidRule):
		code = "purchase.invalid_limit"
	case errors.Is(err, domain.ErrNoRule):
		class, code = runtimeext.BusinessErrorConflict, "purchase.rule_missing"
	case errors.Is(err, domain.ErrSelfApproval):
		class, code = runtimeext.BusinessErrorForbidden, "purchase.self_approval"
	case errors.Is(err, domain.ErrWrongApprover):
		class, code = runtimeext.BusinessErrorForbidden, "purchase.wrong_approver"
	case errors.Is(err, domain.ErrNotApplicant):
		class, code = runtimeext.BusinessErrorForbidden, "purchase.not_applicant"
	case errors.Is(err, domain.ErrNoChange):
		code = "purchase.no_change"
	case errors.Is(err, domain.ErrRevision):
		class, code = runtimeext.BusinessErrorConflict, "purchase.revision_conflict"
	case errors.Is(err, domain.ErrNotDraft):
		class, code = runtimeext.BusinessErrorConflict, "purchase.not_draft"
	case errors.Is(err, domain.ErrIncomplete), errors.Is(err, recordop.ErrInvalidResult):
		class, code = runtimeext.BusinessErrorConflict, "purchase.incomplete_snapshot"
	default:
		return err
	}
	return &runtimeext.BusinessError{Class: class, Code: code, Message: err.Error(), Cause: err}
}

func register[C, I, O any](action, kind string, grants []runtimeext.ActionObjectCapability, narrow func(*binding) C, run runtimeext.Handler[C, I, O]) (runtimeext.BusinessHandler, error) {
	object, _, _ := strings.Cut(action, ".")
	d := runtimeext.HandlerDescriptor{
		ActionKey: action, ObjectKey: object, Kind: kind, HandlerRevision: handlerRevision,
		InputType: runtimeext.TypeIdentity[I](), OutputType: runtimeext.TypeIdentity[O](),
		PayloadFields:      runtimeext.TypedPayloadFields[I](),
		ObjectCapabilities: grants,
	}
	if action == domain.OpenAction {
		d.FileCapabilities = []string{runtimeext.FileOperationInspectUpload}
	}
	return runtimeext.NewTypedBusinessHandler(d, func(exec runtimeext.ActionExecution) (C, error) {
		var empty C
		identity := exec.Identity()
		if identity.ActionKey != action || identity.ObjectKey != object || (kind == runtimeext.HandlerKindRecordOperation) != (identity.RecordID != "") {
			return empty, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorForbidden, Code: codeInvalidTarget}
		}
		if strings.TrimSpace(identity.IdempotencyKey) == "" {
			return empty, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorBadRequest, Code: codeIdempotencyRequired}
		}
		actor := exec.Principal()
		if !actor.Known || strings.TrimSpace(actor.UserID) == "" {
			return empty, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorForbidden, Code: codeActorRequired}
		}
		b := &binding{records: exec, orderID: identity.RecordID, actor: actor.UserID}
		if action == domain.OpenAction {
			b.inspect = func(ctx context.Context, request runtimeext.UploadedFileInspection) (runtimeext.FileVerificationEvidence, error) {
				return runtimeext.InspectUploadedFile(ctx, exec, request)
			}
		}
		return narrow(b), nil
	}, func(ctx context.Context, capabilities C, in I) (O, error) {
		out, err := run(ctx, capabilities, in)
		return out, asBusinessError(err)
	})
}

func grant(object string, ops ...string) runtimeext.ActionObjectCapability {
	return runtimeext.ActionObjectCapability{ObjectKey: object, Operations: ops}
}

func Handlers() ([]runtimeext.BusinessHandler, error) {
	const (
		create       = runtimeext.ObjectCapabilityCreate
		update       = runtimeext.ObjectCapabilityUpdate
		remove       = runtimeext.ObjectCapabilityDelete
		get          = runtimeext.ObjectCapabilityGetForUpdate
		list         = runtimeext.ObjectCapabilityList
		conditional  = runtimeext.ObjectCapabilityConditionalUpdate
		objectAction = runtimeext.HandlerKindObjectOperation
		recordAction = runtimeext.HandlerKindRecordOperation
	)
	type grants = []runtimeext.ActionObjectCapability
	open, err := register(domain.OpenAction, objectAction, grants{
		grant(domain.OrderObject, create), grant(domain.LineObject, create),
		grant(domain.QuoteObject, runtimeext.ObjectCapabilityGet),
	}, func(b *binding) handler.OpenCapabilities { return b }, handler.Open)
	if err != nil {
		return nil, err
	}

	amend, err := register(domain.AmendAction, recordAction, grants{
		grant(domain.OrderObject, get, conditional), grant(domain.LineObject, list, remove, create, update),
	}, func(b *binding) handler.AmendCapabilities { return b }, handler.Amend)
	if err != nil {
		return nil, err
	}

	discard, err := register(domain.DiscardAction, recordAction, grants{
		grant(domain.OrderObject, get, remove), grant(domain.LineObject, list, remove),
	}, func(b *binding) handler.DiscardCapabilities { return b }, handler.Discard)
	if err != nil {
		return nil, err
	}

	publish, err := register(domain.PublishAction, objectAction, grants{
		grant(domain.RuleObject, list, create),
	}, func(b *binding) handler.PublishCapabilities { return b }, handler.Publish)
	if err != nil {
		return nil, err
	}

	decisions := grants{
		grant(domain.OrderObject, get, conditional), grant(domain.LineObject, list), grant(domain.DecisionObject, create),
	}
	submit, err := register(domain.SubmitAction, recordAction, append(decisions, grant(domain.RuleObject, list)),
		func(b *binding) handler.SubmitCapabilities { return b }, handler.Submit)
	if err != nil {
		return nil, err
	}

	reviewer := func(b *binding) handler.DecisionCapabilities { return b }
	review, err := register(domain.ReviewAction, recordAction, decisions, reviewer, handler.Review)
	if err != nil {
		return nil, err
	}
	approve, err := register(domain.ApproveAction, recordAction, decisions, reviewer, handler.Approve)
	if err != nil {
		return nil, err
	}
	publishContract, err := register(domain.PublishContractAction, objectAction, grants{
		grant(domain.ContractObject, create),
	}, func(b *binding) handler.PublishContractCapabilities { return b }, handler.PublishContract)
	if err != nil {
		return nil, err
	}

	asOf, err := register(domain.ContractAtAction, objectAction, grants{
		grant(domain.ContractObject, list),
	}, func(b *binding) handler.ContractAtCapabilities { return b }, handler.ContractAt)
	if err != nil {
		return nil, err
	}

	contractDraft, err := register(domain.ContractDraftAction, objectAction, grants{
		grant(domain.OrderObject, create), grant(domain.LineObject, create), grant(domain.ContractObject, list),
	}, func(b *binding) handler.ContractDraftCapabilities { return b }, handler.OpenContractDraft)
	if err != nil {
		return nil, err
	}

	return []runtimeext.BusinessHandler{open, amend, discard, publish, submit, review, approve, publishContract, asOf, contractDraft}, nil
}
