package workorder

import (
	"context"

	domain "github.com/domainry/domainry-runtime/examples/servicedesk/internal/domain/workorder"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

const object = "work_order"

type opening struct{ writer recordop.Writer }

func (b opening) Create(ctx context.Context, o domain.Order) (string, error) {
	return recordop.Create(ctx, b.writer, object, map[string]any{
		"customer": o.Customer, "equipment": o.Equipment, "revision": o.Revision,
	})
}

type assignment struct {
	reader    recordop.Reader
	writer    recordop.Writer
	id, actor string
}

func (b assignment) ActorID() string { return b.actor }

func decode(r runtimeext.Record) (domain.Order, error) {
	var o domain.Order
	o.Customer, _ = r.Fields["customer"].(string)
	o.Equipment, _ = r.Fields["equipment"].(string)
	status, _ := r.Fields["status"].(string)
	o.Status = domain.Status(status)
	if field := r.Fields["technician"]; field != nil {
		tech, ok := field.(string)
		if !ok {
			return domain.Order{}, domain.ErrIncomplete
		}
		o.Technician = tech
	}
	o.Revision, _ = recordop.Integer(r.Fields["revision"])
	if !o.Valid() {
		return domain.Order{}, domain.ErrIncomplete
	}
	return o, nil
}

func (b assignment) Load(ctx context.Context) (domain.Order, error) {
	return recordop.GetForUpdate(ctx, b.reader, object, b.id, decode)
}

func (b assignment) Save(ctx context.Context, before, next domain.Order) (string, error) {
	fields := map[string]any{"revision": next.Revision, "status": string(next.Status), "technician": next.Technician}
	guard := recordop.Guard{Predicates: []runtimeext.Predicate{
		{Field: "revision", Operator: "eq", Value: before.Revision, ErrorCode: "work_order.revision_conflict"},
		{Field: "status", Operator: "eq", Value: string(before.Status), ErrorCode: "work_order.revision_conflict"},
	}}
	if before.Status == domain.Assigned {
		guard.Predicates = append(guard.Predicates, runtimeext.Predicate{Field: "technician", Operator: "eq", Value: b.actor, ErrorCode: "work_order.not_assigned"})
	}
	if err := recordop.UpdateIf(ctx, b.writer, object, b.id, fields, guard); err != nil {
		return "", err
	}
	return b.id, nil
}
