package service

import (
	"context"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const (
	ledgerSynchronousLimit = 10000
	ledgerReplayPageSize   = 256
)

// LedgerRead is constructed by the Action host. Neither the account boundary
// nor eligibility for a scheduled scan comes from the request payload.
type LedgerRead struct {
	AsOf      time.Time
	AccountID string
	Scheduled bool
}

// Replay checks the stream through its locked head. Page boundaries, accounts
// and the requested cutoff never reset the sequence or previous hash.
func (l *Ledger) Replay(ctx context.Context, request LedgerRead) (recordmodel.RecordLedgerReplayResult, error) {
	var empty recordmodel.RecordLedgerReplayResult
	head, err := l.journal.Head(ctx, false)
	if err != nil {
		return empty, err
	}
	if !request.Scheduled && head.Sequence > ledgerSynchronousLimit {
		return empty, apperror.New(apperror.KindConflict, "backend.ledger.scheduled_replay_required", nil, nil)
	}
	replay := newLedgerReplay(l.amount)
	for {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		rows, err := l.journal.Records(ctx, replay.last.Sequence, ledgerReplayPageSize)
		if err != nil {
			return empty, err
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return empty, err
			}
			e, err := l.parseEntry(row)
			if err != nil || e.Sequence > head.Sequence {
				return empty, ledgerCorrupt()
			}
			include := (request.AsOf.IsZero() || !e.OccurredAt.After(request.AsOf)) && (request.AccountID == "" || e.AccountID == request.AccountID)
			if err := replay.accept(l.stream.Object, e, l.secret, include); err != nil {
				if issue, ok := err.(*RecordLedgerError); ok && issue.Code == "backend.ledger.balance_invalid" {
					return empty, apperror.New(apperror.KindConflict, issue.Code, nil, nil)
				}
				return empty, ledgerCorrupt()
			}
		}
		if len(rows) < ledgerReplayPageSize {
			break
		}
	}
	if replay.last != head {
		return empty, ledgerCorrupt()
	}
	return replay.result(), nil
}
