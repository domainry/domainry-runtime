package stock

import (
	"context"
	"strings"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	handler "github.com/domainry/domainry-runtime/examples/inventory/internal/handlers/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

const (
	stockObject = "stock"
	holdObject  = "stock_hold"
	moveObject  = "stock_move"
	ledger      = "stock_value"
)

type binding struct {
	exec           runtimeext.ActionExecution
	stockID, actor string
	clock          func() time.Time
}

func (b binding) ActorID() string { return b.actor }
func (b binding) Now() time.Time  { return b.clock().UTC().Truncate(time.Millisecond) }

func businessError(err error) error {
	class, code := runtimeext.BusinessErrorConflict, ""
	switch err {
	case domain.ErrInvalid:
		class, code = runtimeext.BusinessErrorBadRequest, "stock.invalid"
	case domain.ErrInsufficient:
		code = "stock.insufficient"
	case domain.ErrApproval:
		code = "stock.purchase_not_approved"
	case domain.ErrMismatch:
		code = "stock.supply_mismatch"
	case domain.ErrReturn:
		code = "stock.return_exceeds_shipment"
	case domain.ErrUnshipped:
		code = "stock.not_shipped"
	case domain.ErrConflict:
		code = "stock.request_conflict"
	case domain.ErrFinal:
		code = "stock.already_settled"
	case domain.ErrExpired:
		code = "stock.expired"
	case domain.ErrEarly:
		code = "stock.not_due"
	case domain.ErrUnavailable:
		class, code = runtimeext.BusinessErrorForbidden, "stock.unavailable"
	case domain.ErrInconsistent, recordop.ErrInvalidResult:
		code = "stock.inconsistent"
	default:
		return err
	}
	return &runtimeext.BusinessError{Code: code, Class: class, Message: err.Error(), Cause: err}
}

func register[C, I, O any](clock func() time.Time, operation, kind string, grants []runtimeext.ActionObjectCapability, narrow func(binding) C, run runtimeext.Handler[C, I, O]) (runtimeext.BusinessHandler, error) {
	action := stockObject + "." + operation
	d := runtimeext.HandlerDescriptor{
		ActionKey: action, ObjectKey: stockObject, Kind: kind, HandlerRevision: "1",
		InputType: runtimeext.TypeIdentity[I](), OutputType: runtimeext.TypeIdentity[O](), PayloadFields: runtimeext.TypedPayloadFields[I](),
		ObjectCapabilities: grants,
	}
	return runtimeext.NewTypedBusinessHandler(d, func(exec runtimeext.ActionExecution) (C, error) {
		var zero C
		id, actor := exec.Identity(), exec.Principal()
		if !actor.Known || strings.TrimSpace(actor.UserID) == "" || id.ActionKey != action || id.ObjectKey != stockObject || (kind == runtimeext.HandlerKindRecordOperation) != (id.RecordID != "") {
			return zero, businessError(domain.ErrUnavailable)
		}
		if strings.TrimSpace(id.IdempotencyKey) == "" {
			return zero, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorBadRequest, Code: "stock.idempotency_required"}
		}
		return narrow(binding{exec: exec, stockID: id.RecordID, actor: actor.UserID, clock: clock}), nil
	}, func(ctx context.Context, c C, in I) (O, error) {
		out, err := run(ctx, c, in)
		return out, businessError(err)
	})
}

func grant(key string, ops ...string) runtimeext.ActionObjectCapability {
	return runtimeext.ActionObjectCapability{ObjectKey: key, Operations: ops}
}

func Handlers(clock func() time.Time) ([]runtimeext.BusinessHandler, error) {
	return handlers(clock, false)
}

// TradeHandlers replaces free opening balances with approved purchases.
func TradeHandlers(clock func() time.Time) ([]runtimeext.BusinessHandler, error) {
	return handlers(clock, true)
}

func handlers(clock func() time.Time, trade bool) ([]runtimeext.BusinessHandler, error) {
	const (
		record      = runtimeext.HandlerKindRecordOperation
		list        = runtimeext.ObjectCapabilityList
		lock        = runtimeext.ObjectCapabilityGetForUpdate
		conditional = runtimeext.ObjectCapabilityConditionalUpdate
		create      = runtimeext.ObjectCapabilityCreate
		post        = runtimeext.ObjectCapabilityLedgerPost
		reverse     = runtimeext.ObjectCapabilityLedgerReverse
	)
	type grants = []runtimeext.ActionObjectCapability
	var result []runtimeext.BusinessHandler
	auditGrants := grants{grant(stockObject, lock), grant(holdObject, list), grant(moveObject, list), grant(ledger, runtimeext.ObjectCapabilityLedgerBalance)}
	if trade {
		source := grants{grant("purchase", lock), grant("purchase_line", lock)}
		card, err := register(clock, "register", runtimeext.HandlerKindObjectOperation, append(source, grant(stockObject, create)), func(b binding) handler.Registration { return b }, handler.Register)
		if err != nil {
			return nil, err
		}
		receiveGrants := append(source, grant(stockObject, lock, conditional), grant(moveObject, list, create), grant(ledger, post))
		receive, err := register(clock, "receive", record, receiveGrants, func(b binding) handler.Receiving { return b }, handler.Receive)
		if err != nil {
			return nil, err
		}
		result = append(result, card, receive)
		auditGrants = append(auditGrants, source...)
	} else {
		open, err := register(clock, "open", runtimeext.HandlerKindObjectOperation, grants{grant(stockObject, create)}, func(b binding) handler.Opening { return b }, handler.Open)
		if err != nil {
			return nil, err
		}
		result = append(result, open)
	}
	adjust := func(b binding) handler.Adjustment { return b }
	changes := func(holdOp string, ops ...string) grants {
		return grants{grant(stockObject, lock, conditional), grant(holdObject, list, holdOp), grant(moveObject, create), grant(ledger, ops...)}
	}
	reserve, err := register(clock, "reserve", record, changes(create, post), adjust, handler.Reserve)
	if err != nil {
		return nil, err
	}
	confirm, err := register(clock, "confirm", record, changes(conditional, reverse, post), adjust, handler.Settle(domain.Consumed))
	if err != nil {
		return nil, err
	}
	release, err := register(clock, "release", record, changes(conditional, reverse), adjust, handler.Settle(domain.Released))
	if err != nil {
		return nil, err
	}
	expire, err := register(clock, "expire", record, changes(conditional, reverse), adjust, handler.Settle(domain.Expired))
	if err != nil {
		return nil, err
	}
	returnGrants := grants{grant(stockObject, lock, conditional), grant(holdObject, list, conditional), grant(moveObject, list, create), grant(ledger, post)}
	goodsReturn, err := register(clock, "return", record, returnGrants, func(b binding) handler.Returning { return b }, handler.Return)
	if err != nil {
		return nil, err
	}
	audit, err := register(clock, "reconcile", record, auditGrants, func(b binding) handler.Audit { return b }, handler.Reconcile)
	if err != nil {
		return nil, err
	}
	return append(result, reserve, confirm, release, expire, goodsReturn, audit), nil
}
