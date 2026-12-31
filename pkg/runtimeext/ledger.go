package runtimeext

import (
	"context"
	"time"
)

const (
	ObjectCapabilityLedgerPost    = "ledger_post"
	ObjectCapabilityLedgerReverse = "ledger_reverse"
	ObjectCapabilityLedgerBalance = "ledger_balance"
	ObjectCapabilityLedgerReplay  = "ledger_replay"
)

// LedgerEntryRequest is bound to the current account record. Runtime supplies
// the actor, entry ID, ordering, posting time and integrity evidence.
type LedgerEntryRequest struct {
	LedgerKey, SourceReference, BusinessKey string
	EntryKind, Direction, BalanceBucket     string
	Amount, Currency, RuleVersion           string
	BusinessAt                              time.Time
}

// A reversal references a single entry. Its amount, currency and opposite
// direction are determined by Runtime from that entry.
type LedgerReversalRequest struct {
	LedgerKey, SourceReference, BusinessKey string
	OriginalEntryID, RuleVersion            string
	BusinessAt                              time.Time
}

// LedgerReceipt is a staged reference. It becomes durable with the Action.
// On a replay under a new Action key, return the existing reference without
// staging additional changes to ordinary records.
type LedgerReceipt struct {
	EntryID  string
	Replayed bool
}

type LedgerReadRequest struct {
	LedgerKey string
	// AsOf is a posting-time cutoff. Zero requests the committed stream head.
	AsOf time.Time
}

type LedgerBalance struct {
	AccountID string `json:"account_id"`
	Currency  string `json:"currency"`
	Bucket    string `json:"bucket"`
	Amount    string `json:"amount"`
}

type LedgerReplayResult struct {
	Entries  int             `json:"entries"`
	LastHash string          `json:"last_hash"`
	Balances []LedgerBalance `json:"balances"`
}

func StageLedgerEntry(ctx context.Context, execution ActionExecution, request LedgerEntryRequest) (LedgerReceipt, error) {
	if c, ok := execution.(interface {
		StageLedgerEntry(context.Context, LedgerEntryRequest) (LedgerReceipt, error)
	}); ok {
		return c.StageLedgerEntry(ctx, request)
	}
	return LedgerReceipt{}, ledgerUnavailable()
}
func StageLedgerReversal(ctx context.Context, execution ActionExecution, request LedgerReversalRequest) (LedgerReceipt, error) {
	if c, ok := execution.(interface {
		StageLedgerReversal(context.Context, LedgerReversalRequest) (LedgerReceipt, error)
	}); ok {
		return c.StageLedgerReversal(ctx, request)
	}
	return LedgerReceipt{}, ledgerUnavailable()
}
func ReadLedgerBalance(ctx context.Context, execution ActionExecution, request LedgerReadRequest) ([]LedgerBalance, error) {
	if c, ok := execution.(interface {
		ReadLedgerBalance(context.Context, LedgerReadRequest) ([]LedgerBalance, error)
	}); ok {
		return c.ReadLedgerBalance(ctx, request)
	}
	return nil, ledgerUnavailable()
}
func ReplayLedger(ctx context.Context, execution ActionExecution, request LedgerReadRequest) (LedgerReplayResult, error) {
	if c, ok := execution.(interface {
		ReplayLedger(context.Context, LedgerReadRequest) (LedgerReplayResult, error)
	}); ok {
		return c.ReplayLedger(ctx, request)
	}
	return LedgerReplayResult{}, ledgerUnavailable()
}
func ledgerUnavailable() error {
	return &BusinessError{Class: BusinessErrorInternal, Code: "backend.ledger.unavailable", Message: "Ledger execution is unavailable"}
}
