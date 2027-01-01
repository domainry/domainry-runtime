package purchase

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
)

type PublishContractInput struct {
	Supplier   string `json:"supplier"`
	ContractNo string `json:"contract_no"`
	Edition    string `json:"edition"`
	ValidFrom  string `json:"valid_from"`
	ValidUntil string `json:"valid_until"`
	Terms      string `json:"terms"`
}

type ContractAtInput struct {
	Supplier   string `json:"supplier"`
	ContractNo string `json:"contract_no"`
	AsOf       string `json:"as_of"`
}

type ContractDraftInput struct {
	Supplier   string        `json:"supplier"`
	ContractNo string        `json:"contract_no"`
	DeliveryAt string        `json:"delivery_at"`
	Lines      []domain.Item `json:"lines"`
}

type ContractReceipt struct {
	ID         string `json:"id"`
	Edition    string `json:"edition"`
	ValidFrom  string `json:"valid_from"`
	ValidUntil string `json:"valid_until"`
	// Terms may only be returned by a non-persisted display read.
	Terms string `json:"terms,omitempty"`
}

type PublishContractCapabilities interface {
	AppendContract(context.Context, domain.ContractVersion, string) (string, error)
}
type ContractAtCapabilities interface {
	DisplayContract(context.Context, domain.ContractSelection) (domain.ContractVersion, string, error)
}
type ContractDraftCapabilities interface {
	CreateDraft(context.Context, domain.Plan) (Receipt, error)
	FindContract(context.Context, domain.ContractSelection) (domain.ContractVersion, error)
}

func contractReceipt(v domain.ContractVersion) ContractReceipt {
	return ContractReceipt{ID: v.ID, Edition: v.Edition, ValidFrom: v.From.Format(time.RFC3339Nano), ValidUntil: v.Until.Format(time.RFC3339Nano)}
}

func PublishContract(ctx context.Context, c PublishContractCapabilities, in PublishContractInput) (ContractReceipt, error) {
	key, err := domain.NewContractKey(in.Supplier, in.ContractNo)
	if err != nil {
		return ContractReceipt{}, err
	}
	version, err := domain.NewContractVersion(key, in.Edition, in.ValidFrom, in.ValidUntil)
	if err != nil {
		return ContractReceipt{}, err
	}
	if strings.TrimSpace(in.Terms) == "" || utf8.RuneCountInString(in.Terms) > 2000 {
		return ContractReceipt{}, domain.ErrInvalidContract
	}
	version.ID, err = c.AppendContract(ctx, version, in.Terms)
	if err != nil {
		return ContractReceipt{}, err
	}
	return contractReceipt(version), nil
}

func ContractAt(ctx context.Context, c ContractAtCapabilities, in ContractAtInput) (ContractReceipt, error) {
	selection, err := domain.SelectContract(in.Supplier, in.ContractNo, in.AsOf)
	if err != nil {
		return ContractReceipt{}, err
	}
	v, terms, err := c.DisplayContract(ctx, selection)
	if err != nil {
		return ContractReceipt{}, err
	}
	if !selection.Matches(v) {
		return ContractReceipt{}, domain.ErrContractSnapshot
	}
	out := contractReceipt(v)
	out.Terms = terms
	return out, nil
}

func OpenContractDraft(ctx context.Context, c ContractDraftCapabilities, in ContractDraftInput) (Receipt, error) {
	plan, err := domain.Open(in.Supplier, in.Lines)
	if err != nil {
		return Receipt{}, err
	}
	selection, err := domain.SelectContract(in.Supplier, in.ContractNo, in.DeliveryAt)
	if err != nil {
		return Receipt{}, err
	}
	v, err := c.FindContract(ctx, selection)
	if err != nil {
		return Receipt{}, err
	}
	plan, err = plan.WithContract(selection, v)
	if err != nil {
		return Receipt{}, err
	}
	return c.CreateDraft(ctx, plan)
}
