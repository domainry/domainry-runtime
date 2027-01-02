package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/schema"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
)

type ledgerJournal struct {
	records RecordStore
	tx      TransactionExecutor
	stream  recordmodel.LedgerStream
}

func NewLedgerJournal(store *database.RuntimeStore, tx TransactionExecutor, stream recordmodel.LedgerStream) recordcontract.LedgerJournal {
	return &ledgerJournal{records: NewRecordStore(store), tx: tx, stream: stream}
}

func (j *ledgerJournal) scope() query.Predicate {
	return query.And(query.Equal("application_key", j.stream.ApplicationKey), query.Equal("object_key", j.stream.Object.Key))
}

func (j *ledgerJournal) Head(ctx context.Context, writing bool) (recordmodel.LedgerHead, error) {
	var h recordmodel.LedgerHead
	s := j.records.store
	if writing {
		statement, args, err := query.NewTenantInsertBuilder(s.SQLRenderer, schema.LedgerHeadsTable, j.stream.TenantID).
			Columns("application_key", "object_key", "last_sequence", "entry_id", "entry_hash", "posted_millis").
			Values(j.stream.ApplicationKey, j.stream.Object.Key, int64(0), "", "", int64(0)).
			OnConflictDoNothing("tenant_id", "application_key", "object_key").Build()
		if err != nil {
			return h, err
		}
		if _, err = j.tx.ExecContext(ctx, statement, args...); err != nil {
			return h, fmt.Errorf("initialize ledger head: %w", err)
		}
	}
	b := query.NewTenantSelectBuilder(s.SQLRenderer, schema.LedgerHeadsTable, j.stream.TenantID).
		Columns("last_sequence", "entry_id", "entry_hash", "posted_millis").Where(j.scope()).Limit(1)
	if s.RuntimeEngine.Capabilities().RowLock {
		b.ForUpdate()
	}
	statement, args, err := b.Build()
	if err != nil {
		return h, err
	}
	err = j.tx.QueryRowContext(ctx, statement, args...).Scan(&h.Sequence, &h.EntryID, &h.Hash, &h.PostedMillis)
	if !writing && errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	return h, err
}

func (j *ledgerJournal) Entry(ctx context.Context, id string) (recordmodel.Record, bool, error) {
	row, found, err := j.records.GetRecord(WithActionExecutionTransaction(ctx, j.tx), j.stream.TenantID, j.stream.Object, id)
	if err != nil || !found || row.Data["application_key"] != j.stream.ApplicationKey {
		return recordmodel.Record{}, false, err
	}
	return row, true, nil
}

// Earlier lines of a multi-line Action are visible on this transaction.
// Read exact stored values, since SQLite uses ordered text for decimals.
func (j *ledgerJournal) LastEntry(ctx context.Context, key recordmodel.RecordLedgerBalanceKey) (recordmodel.Record, bool, error) {
	filter := query.And(
		query.Equal("application_key", j.stream.ApplicationKey), query.Equal("account_id", key.AccountID),
		query.Equal("currency", key.Currency), query.Equal("balance_bucket", key.Bucket),
	)
	b := j.entries(filter).OrderBy(query.Descending("sequence")).Limit(1)
	if j.records.store.RuntimeEngine.Capabilities().RowLock {
		// Use a current read after waiting for the stream head on MySQL.
		b.ForUpdate()
	}
	records, err := j.readEntries(ctx, b)
	if err != nil || len(records) == 0 {
		return recordmodel.Record{}, false, err
	}
	return records[0], true, nil
}

func (j *ledgerJournal) Reversed(ctx context.Context, id string) (bool, error) {
	statement, args, err := query.NewTenantSelectBuilder(j.records.store.SQLRenderer, j.stream.Object.Key, j.stream.TenantID).
		Columns("sequence").Where(query.And(query.Equal("application_key", j.stream.ApplicationKey), query.Equal("reversal_of", id))).Limit(1).Build()
	if err != nil {
		return false, err
	}
	var sequence int64
	err = j.tx.QueryRowContext(ctx, statement, args...).Scan(&sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (j *ledgerJournal) Records(ctx context.Context, after int64, limit int) ([]recordmodel.Record, error) {
	filter := query.Equal("application_key", j.stream.ApplicationKey)
	if after != 0 {
		filter = query.And(filter, query.GreaterThan("sequence", after))
	}
	return j.readEntries(ctx, j.entries(filter).OrderBy(query.Ascending("sequence")).Limit(limit))
}

func (j *ledgerJournal) entries(filter query.Predicate) *query.SelectBuilder {
	return query.NewTenantSelectBuilder(j.records.store.SQLRenderer, j.stream.Object.Key, j.stream.TenantID).
		Projections(query.Project(query.Star())).Where(filter)
}

func (j *ledgerJournal) readEntries(ctx context.Context, b *query.SelectBuilder) ([]recordmodel.Record, error) {
	statement, args, err := b.Build()
	if err != nil {
		return nil, err
	}
	rows, err := j.tx.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return recordsFromRows(j.records.store.RuntimeEngine, j.stream.Object, rows)
}

func (j *ledgerJournal) Append(ctx context.Context, previous recordmodel.LedgerHead, row recordmodel.Record, next recordmodel.LedgerHead) error {
	if err := j.records.insertRecord(WithActionExecutionTransaction(ctx, j.tx), j.stream.TenantID, j.stream.Object, row); err != nil {
		return err
	}
	statement, args, err := query.NewTenantUpdateBuilder(j.records.store.SQLRenderer, schema.LedgerHeadsTable, j.stream.TenantID).
		Set("last_sequence", next.Sequence).Set("entry_id", next.EntryID).Set("entry_hash", next.Hash).Set("posted_millis", next.PostedMillis).
		Where(query.And(j.scope(), query.Equal("last_sequence", previous.Sequence), query.Equal("entry_hash", previous.Hash))).Build()
	if err != nil {
		return err
	}
	result, err := j.tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return apperror.New(apperror.KindConflict, "backend.ledger.head_changed", nil, nil)
	}
	return nil
}

// Journal amounts must preserve the stored value through verification. In
// particular, malformed ordered text must never fall back to decimal rounding.
func decodeLedgerAmount(profile persistencedriver.EngineProfile, field definitionmodel.FieldSchema, raw any) (string, error) {
	corrupt := func() error {
		return apperror.New(apperror.KindConflict, "backend.ledger.integrity_mismatch", nil, nil)
	}
	var text string
	switch v := raw.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	default:
		return "", corrupt()
	}
	if !profile.OrderedDecimalTextStorage() {
		return text, nil
	}
	cfg, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
	if err != nil || len(text) != cfg.Precision+1 {
		return "", corrupt()
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return "", corrupt()
		}
	}
	amount, err := recordmodel.RecordDecodeSQLiteDecimal(text, cfg)
	if err != nil {
		return "", corrupt()
	}
	return amount, nil
}
