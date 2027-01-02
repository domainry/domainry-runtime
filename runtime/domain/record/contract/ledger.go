package contract

import (
	"context"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// LedgerJournal is confined to one stream in an already open Action transaction.
// Implementations neither commit nor obtain another database connection.
type LedgerJournal interface {
	Head(context.Context, bool) (recordmodel.LedgerHead, error)
	Entry(context.Context, string) (recordmodel.Record, bool, error)
	LastEntry(context.Context, recordmodel.RecordLedgerBalanceKey) (recordmodel.Record, bool, error)
	Reversed(context.Context, string) (bool, error)
	Records(context.Context, int64, int) ([]recordmodel.Record, error)
	Append(context.Context, recordmodel.LedgerHead, recordmodel.Record, recordmodel.LedgerHead) error
}
