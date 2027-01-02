package recordmodel

import (
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const (
	RecordLedgerDirectionIncrease = "increase"
	RecordLedgerDirectionDecrease = "decrease"
	RecordLedgerKindReversal      = "reversal"
	RecordLedgerKindAdjustment    = "adjustment"
)

// RecordLedgerEntry is the canonical business-neutral view of a ledger record.
// Domain-specific classifications belong in BusinessKey, EntryKind and
// BalanceBucket; Runtime owns only ordering, exact amount and evidence fields.
type RecordLedgerEntry struct {
	ApplicationKey  string
	BusinessAt      time.Time
	ID              string
	AccountID       string
	BusinessKey     string
	EntryKind       string
	Direction       string
	BalanceBucket   string
	BalanceAfter    string
	Amount          string
	Currency        string
	SourceReference string
	ActorID         string
	RuleVersion     string
	OccurredAt      time.Time
	Sequence        int64
	ReversalOf      string
	PreviousHash    string
	EntryHash       string
	Signature       string
}

type RecordLedgerBalanceKey struct {
	AccountID string `json:"account_id"`
	Currency  string `json:"currency"`
	Bucket    string `json:"bucket"`
}

func (e RecordLedgerEntry) BalanceKey() RecordLedgerBalanceKey {
	return RecordLedgerBalanceKey{AccountID: e.AccountID, Currency: e.Currency, Bucket: e.BalanceBucket}
}

type RecordLedgerBalance struct {
	Key    RecordLedgerBalanceKey `json:"key"`
	Amount string                 `json:"amount"`
}

type RecordLedgerReplayResult struct {
	Entries  int                   `json:"entries"`
	LastHash string                `json:"last_hash"`
	Balances []RecordLedgerBalance `json:"balances"`
}

// LedgerStream is bound once by the host for one authorized Action transaction.
type LedgerStream struct {
	TenantID, ApplicationKey string
	Object                   definitionmodel.ObjectSchema
}

// LedgerPosting contains business facts. Ordering and evidence are assigned
// only after the durable stream head has been locked.
type LedgerPosting struct {
	AccountID, ActorID                                    string
	SourceReference, BusinessKey, RuleVersion             string
	BusinessAt                                            time.Time
	EntryKind, Direction, BalanceBucket, Currency, Amount string
	ReversalOf                                            string
}

type LedgerHead struct {
	Sequence      int64
	EntryID, Hash string
	PostedMillis  int64
}

// LedgerPostingResult distinguishes a duplicate source from a new business effect.
type LedgerPostingResult struct {
	EntryID  string
	Replayed bool
}
