package service

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	"github.com/shopspring/decimal"
)

type Ledger struct {
	stream  recordmodel.LedgerStream
	journal recordcontract.LedgerJournal
	secret  []byte
	amount  recordmodel.RecordDecimalConfig
	now     func() time.Time
}

func NewLedger(stream recordmodel.LedgerStream, journal recordcontract.LedgerJournal, secret []byte, now func() time.Time) (*Ledger, error) {
	obj := stream.Object
	if journal == nil || now == nil || stream.TenantID == "" || stream.ApplicationKey == "" || obj.Key == "" || obj.LedgerPolicy == nil || obj.LifecyclePolicy == nil || obj.LifecyclePolicy.Mode != definitionmodel.ObjectLifecycleAppendOnly || obj.LedgerPolicy.Integrity != definitionmodel.ObjectLedgerIntegritySHA256Chain {
		return nil, apperror.New(apperror.KindInternal, "backend.ledger.policy_required", nil, nil)
	}
	switch obj.LedgerPolicy.Signature {
	case definitionmodel.ObjectLedgerSignatureHMACSHA256:
		if len(secret) < 32 {
			return nil, apperror.New(apperror.KindInternal, "backend.ledger.signature_key_required", nil, nil)
		}
	case definitionmodel.ObjectLedgerSignatureNone:
		secret = nil
	default:
		return nil, apperror.New(apperror.KindInternal, "backend.ledger.signature_invalid", nil, nil)
	}
	field := recordLedgerObjectField(obj, "amount")
	cfg, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
	if err != nil || field.Type != "currency" || !field.Required {
		return nil, apperror.New(apperror.KindInternal, "backend.ledger.amount_policy_invalid", err, nil)
	}
	return &Ledger{stream: stream, journal: journal, secret: secret, amount: cfg, now: now}, nil
}

var ledgerMoney = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
var ledgerCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func validLedgerText(values ...string) bool {
	for _, s := range values {
		if s == "" || len(s) > 191 || strings.TrimSpace(s) != s || strings.ContainsRune(s, 0) {
			return false
		}
	}
	return true
}

func (l *Ledger) normalizePosting(p *recordmodel.LedgerPosting) error {
	if !validLedgerText(p.AccountID, p.ActorID, p.BusinessKey, p.SourceReference, p.RuleVersion) || p.BusinessAt.IsZero() {
		return apperror.New(apperror.KindBadRequest, "backend.ledger.entry_invalid", nil, nil)
	}
	p.BusinessAt = p.BusinessAt.UTC().Truncate(time.Millisecond)
	if p.ReversalOf != "" {
		if !validLedgerText(p.ReversalOf) || p.EntryKind != "" || p.Amount != "" || p.Currency != "" || p.Direction != "" || p.BalanceBucket != "" {
			return apperror.New(apperror.KindBadRequest, "backend.ledger.reversal_invalid", nil, nil)
		}
		return nil
	}
	if !validLedgerText(p.EntryKind, p.BalanceBucket) || p.EntryKind == recordmodel.RecordLedgerKindReversal || (p.Direction != recordmodel.RecordLedgerDirectionIncrease && p.Direction != recordmodel.RecordLedgerDirectionDecrease) {
		return apperror.New(apperror.KindBadRequest, "backend.ledger.entry_invalid", nil, nil)
	}
	if !ledgerCurrency.MatchString(p.Currency) || (l.amount.CurrencyCode != recordmodel.RecordDecimalDefaultCurrencyCode && l.amount.CurrencyCode != p.Currency) {
		return apperror.New(apperror.KindBadRequest, "backend.ledger.currency_invalid", nil, nil)
	}
	amount, err := exactLedgerAmount(p.Amount, l.amount)
	if err != nil {
		return apperror.New(apperror.KindBadRequest, "backend.ledger.amount_invalid", err, nil)
	}
	p.Amount = amount
	return nil
}

// Use the same exactness check before signing and when reading evidence.
// Rounding on either path can make distinct amounts verify as identical.
func exactLedgerAmount(amount string, config recordmodel.RecordDecimalConfig) (string, error) {
	if len(amount) > 128 || !ledgerMoney.MatchString(amount) {
		return "", errors.New("invalid ledger amount")
	}
	v, err := decimal.NewFromString(amount)
	if err != nil || !v.IsPositive() || !v.Equal(v.Truncate(config.Scale)) {
		return "", errors.New("ledger amount must be positive and exact at the configured scale")
	}
	return recordmodel.RecordNormalizeDecimal(amount, config)
}

func (l *Ledger) checkedEntry(row recordmodel.Record) (recordmodel.RecordLedgerEntry, error) {
	e, err := l.parseEntry(row)
	if err != nil || verifyLedgerEvidence(l.stream.Object, e, l.secret) != nil {
		return e, ledgerCorrupt()
	}
	return e, nil
}

func (l *Ledger) parseEntry(row recordmodel.Record) (recordmodel.RecordLedgerEntry, error) {
	e, err := RecordLedgerEntryFromRecord(l.stream.Object, row)
	if err != nil || e.ApplicationKey != l.stream.ApplicationKey || e.BusinessAt.IsZero() {
		return e, ledgerCorrupt()
	}
	expected, err := l.entryID(e.SourceReference, e.BusinessKey)
	if err != nil || e.ID != expected {
		return e, ledgerCorrupt()
	}
	return e, nil
}

func ledgerCorrupt() error {
	return apperror.New(apperror.KindConflict, "backend.ledger.integrity_mismatch", nil, nil)
}

func (l *Ledger) entryID(source, businessKey string) (string, error) {
	return entityid.Derive("rec", "runtime.ledger.entry", l.stream.TenantID, l.stream.ApplicationKey, l.stream.Object.Key, source, businessKey)
}

func (l *Ledger) reverse(ctx context.Context, p *recordmodel.LedgerPosting, head recordmodel.LedgerHead) error {
	row, found, err := l.journal.Entry(ctx, p.ReversalOf)
	if err != nil {
		return err
	}
	if !found || row.Data["account_id"] != p.AccountID {
		return apperror.New(apperror.KindNotFound, "backend.ledger.entry_not_found", nil, nil)
	}
	original, err := l.checkedEntry(row)
	if err != nil {
		return err
	}
	if original.ReversalOf != "" || original.Sequence > head.Sequence {
		return apperror.New(apperror.KindConflict, "backend.ledger.reversal_invalid", nil, nil)
	}
	p.EntryKind = recordmodel.RecordLedgerKindReversal
	p.Amount, p.Currency, p.BalanceBucket = original.Amount, original.Currency, original.BalanceBucket
	p.Direction = recordmodel.RecordLedgerDirectionDecrease
	if original.Direction == recordmodel.RecordLedgerDirectionDecrease {
		p.Direction = recordmodel.RecordLedgerDirectionIncrease
	}
	return nil
}

// The stream head is locked before this read. An accepted entry must always
// be replayable with the precision declared by the project, including reversals.
func (l *Ledger) balanceAfter(ctx context.Context, p recordmodel.LedgerPosting, head recordmodel.LedgerHead) (string, error) {
	key := recordmodel.RecordLedgerBalanceKey{AccountID: p.AccountID, Currency: p.Currency, Bucket: p.BalanceBucket}
	row, found, err := l.journal.LastEntry(ctx, key)
	if err != nil {
		return "", err
	}
	var current string
	if found {
		last, err := l.checkedEntry(row)
		if err != nil || last.Sequence > head.Sequence || last.BalanceKey() != key {
			return "", ledgerCorrupt()
		}
		current = last.BalanceAfter
	}
	next, err := nextLedgerBalance(l.amount, current, p.Direction, p.Amount)
	if err != nil {
		return "", apperror.New(apperror.KindConflict, "backend.ledger.balance_invalid", nil, nil)
	}
	return next, nil
}

// Post only stages transaction-local writes. The owner completes the Action
// receipt, ordinary mutations and this journal under a single commit.
func (l *Ledger) Post(ctx context.Context, p recordmodel.LedgerPosting) (recordmodel.LedgerPostingResult, error) {
	if err := l.normalizePosting(&p); err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	id, err := l.entryID(p.SourceReference, p.BusinessKey)
	if err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	head, err := l.journal.Head(ctx, true)
	if err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	if err := l.checkHead(ctx, head); err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	if p.ReversalOf != "" {
		if err := l.reverse(ctx, &p, head); err != nil {
			return recordmodel.LedgerPostingResult{}, err
		}
	}
	row, found, err := l.journal.Entry(ctx, id)
	if err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	if found {
		old, err := l.checkedEntry(row)
		if err != nil || old.Sequence > head.Sequence {
			return recordmodel.LedgerPostingResult{}, ledgerCorrupt()
		}
		if old.ActorID != p.ActorID || old.AccountID != p.AccountID || old.EntryKind != p.EntryKind || old.BalanceBucket != p.BalanceBucket || old.Direction != p.Direction || old.Amount != p.Amount || old.Currency != p.Currency || old.RuleVersion != p.RuleVersion || old.ReversalOf != p.ReversalOf || !old.BusinessAt.Equal(p.BusinessAt) {
			return recordmodel.LedgerPostingResult{}, apperror.New(apperror.KindConflict, "backend.ledger.source_conflict", nil, nil)
		}
		return recordmodel.LedgerPostingResult{EntryID: id, Replayed: true}, nil
	}
	if p.ReversalOf != "" {
		reversed, err := l.journal.Reversed(ctx, p.ReversalOf)
		if err != nil {
			return recordmodel.LedgerPostingResult{}, err
		}
		if reversed {
			return recordmodel.LedgerPostingResult{}, apperror.New(apperror.KindConflict, "backend.ledger.already_reversed", nil, nil)
		}
	}
	balance, err := l.balanceAfter(ctx, p, head)
	if err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	posted := l.now().UTC().Truncate(time.Millisecond)
	if posted.UnixMilli() < head.PostedMillis {
		return recordmodel.LedgerPostingResult{}, apperror.New(apperror.KindConflict, "backend.ledger.clock_regressed", nil, nil)
	}
	at := posted.Format(time.RFC3339Nano)
	row = recordmodel.Record{TenantID: l.stream.TenantID, RecordID: id, CreatedAt: at, UpdatedAt: at, CreateBy: p.ActorID, UpdateBy: p.ActorID,
		Data: map[string]any{"application_key": l.stream.ApplicationKey, "account_id": p.AccountID, "business_key": p.BusinessKey,
			"source_reference": p.SourceReference, "entry_kind": p.EntryKind, "direction": p.Direction, "balance_bucket": p.BalanceBucket,
			"currency": p.Currency, "amount": p.Amount, "actor_id": p.ActorID, "rule_version": p.RuleVersion, "occurred_at": at,
			"business_at": p.BusinessAt.Format(time.RFC3339Nano), "sequence": head.Sequence + 1, "balance_after": balance,
		}}
	if p.ReversalOf != "" {
		row.Data["reversal_of"] = p.ReversalOf
	}
	row, err = RecordLedgerBuildEvidence(l.stream.Object, row, head.Hash, l.secret)
	if err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	next := recordmodel.LedgerHead{EntryID: id, Sequence: head.Sequence + 1, Hash: row.Data["entry_hash"].(string), PostedMillis: posted.UnixMilli()}
	if err := l.journal.Append(ctx, head, row, next); err != nil {
		return recordmodel.LedgerPostingResult{}, err
	}
	return recordmodel.LedgerPostingResult{EntryID: id}, nil
}

func (l *Ledger) checkHead(ctx context.Context, head recordmodel.LedgerHead) error {
	if head == (recordmodel.LedgerHead{}) {
		rows, err := l.journal.Records(ctx, 0, 1)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			return ledgerCorrupt()
		}
		return nil
	}
	if head.Sequence < 1 || head.Sequence == math.MaxInt64 || head.EntryID == "" {
		return ledgerCorrupt()
	}
	row, found, err := l.journal.Entry(ctx, head.EntryID)
	if err != nil {
		return err
	}
	if !found {
		return ledgerCorrupt()
	}
	e, err := l.checkedEntry(row)
	if err != nil || e.Sequence != head.Sequence || e.EntryHash != head.Hash || e.OccurredAt.UnixMilli() != head.PostedMillis {
		return ledgerCorrupt()
	}
	return nil
}
