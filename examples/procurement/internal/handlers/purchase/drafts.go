package purchase

import (
	"context"
	"strings"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
)

type OpenInput struct {
	Supplier string        `json:"supplier"`
	QuoteID  string        `json:"quote_id,omitempty"`
	Lines    []domain.Item `json:"lines"`
}
type AmendInput struct {
	Revision int64          `json:"revision"`
	Changes  domain.Changes `json:"changes"`
}
type DiscardInput struct {
	Revision int64 `json:"revision"`
}

type Receipt struct {
	ContractVersion string   `json:"contract_version,omitempty"`
	ID              string   `json:"id"`
	Revision        int64    `json:"revision"`
	LineCount       int      `json:"line_count"`
	TotalCents      int64    `json:"total_cents"`
	AddedIDs        []string `json:"added_ids,omitempty"`
}
type DiscardReceipt struct {
	Discarded bool `json:"discarded"`
}

type OpenCapabilities interface {
	CreateDraft(context.Context, domain.Plan) (Receipt, error)
	OwnQuote(context.Context, string) (domain.Quote, error)
}
type AmendCapabilities interface {
	LoadForUpdate(context.Context) (domain.Order, error)
	SaveDraft(context.Context, domain.Plan) (Receipt, error)
}
type DiscardCapabilities interface {
	LoadForUpdate(context.Context) (domain.Order, error)
	DiscardDraft(context.Context) error
}

func Open(ctx context.Context, c OpenCapabilities, in OpenInput) (Receipt, error) {
	plan, err := domain.Open(in.Supplier, in.Lines)
	if err != nil {
		return Receipt{}, err
	}
	if in.QuoteID != "" {
		if strings.TrimSpace(in.QuoteID) != in.QuoteID {
			return Receipt{}, domain.ErrInvalidQuote
		}
		quote, err := c.OwnQuote(ctx, in.QuoteID)
		if err != nil {
			return Receipt{}, err
		}
		if quote.ID != in.QuoteID {
			return Receipt{}, domain.ErrInvalidQuote
		}
		plan, err = plan.WithQuote(quote)
		if err != nil {
			return Receipt{}, err
		}
	}
	return c.CreateDraft(ctx, plan)
}

func Amend(ctx context.Context, c AmendCapabilities, in AmendInput) (Receipt, error) {
	current, err := c.LoadForUpdate(ctx)
	if err != nil {
		return Receipt{}, err
	}
	plan, err := current.Amend(in.Revision, in.Changes)
	if err != nil {
		return Receipt{}, err
	}
	return c.SaveDraft(ctx, plan)
}

func Discard(ctx context.Context, c DiscardCapabilities, in DiscardInput) (DiscardReceipt, error) {
	current, err := c.LoadForUpdate(ctx)
	if err != nil {
		return DiscardReceipt{}, err
	}
	if err := current.CheckDraft(in.Revision); err != nil {
		return DiscardReceipt{}, err
	}
	if err := c.DiscardDraft(ctx); err != nil {
		return DiscardReceipt{}, err
	}
	return DiscardReceipt{Discarded: true}, nil
}
