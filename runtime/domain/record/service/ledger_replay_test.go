package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// Only the replay cursor is simulated. Evidence is built and verified by the
// same domain code used by the SQLite adapter.
type replayJournal struct {
	recordcontract.LedgerJournal
	rows  []recordmodel.Record
	head  recordmodel.LedgerHead
	pages int
}

func (j *replayJournal) Head(context.Context, bool) (recordmodel.LedgerHead, error) {
	return j.head, nil
}
func (j *replayJournal) Records(_ context.Context, after int64, limit int) ([]recordmodel.Record, error) {
	j.pages++
	return j.rows[after:min(len(j.rows), int(after)+limit)], nil
}

func TestLedgerScheduledReplayValidatesAcrossPagesAndFailsClosed(t *testing.T) {
	object := recordLedgerTestObject()
	for i, field := range object.Fields {
		if field.Key == "amount" {
			object.Fields[i].Required = true
		}
	}
	stream := recordmodel.LedgerStream{TenantID: "tenant", ApplicationKey: "project", Object: object}
	journal := &replayJournal{}
	key := []byte("test-only-ledger-signing-key-32-bytes")
	l, err := NewLedger(stream, journal, key, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= ledgerSynchronousLimit+1; i++ {
		source := fmt.Sprintf("purchase-%d", i)
		id, err := l.entryID(source, "total")
		if err != nil {
			t.Fatal(err)
		}
		data := recordLedgerConditionData()
		data["entry_kind"], data["amount"], data["direction"] = "payment", "0.01", "increase"
		data["balance_after"] = fmt.Sprintf("%d.%02d", i/100, i%100)
		data["sequence"], data["application_key"], data["business_at"] = i, stream.ApplicationKey, at.Format(time.RFC3339Nano)
		data["source_reference"], data["business_key"], data["occurred_at"] = source, "total", at.Format(time.RFC3339Nano)
		row, err := RecordLedgerBuildEvidence(object, recordmodel.Record{RecordID: id, Data: data}, journal.head.Hash, key)
		if err != nil {
			t.Fatal(err)
		}
		journal.rows = append(journal.rows, row)
		journal.head = recordmodel.LedgerHead{Sequence: int64(i), Hash: row.Data["entry_hash"].(string), EntryID: id, PostedMillis: at.UnixMilli()}
	}
	if result, err := l.Replay(t.Context(), LedgerRead{}); apperror.CodeOf(err) != "backend.ledger.scheduled_replay_required" || result.Entries != 0 || journal.pages != 0 {
		t.Fatalf("inline budget %+v err=%v pages=%d", result, err, journal.pages)
	}
	result, err := l.Replay(t.Context(), LedgerRead{Scheduled: true})
	if err != nil || journal.pages < 2 || result.Entries != len(journal.rows) || len(result.Balances) != 1 || result.Balances[0].Amount != "100.01" || result.LastHash != journal.head.Hash {
		t.Fatalf("scheduled replay: %+v err=%v", result, err)
	}
	journal.rows[ledgerReplayPageSize].Data["business_at"] = at.Add(time.Hour).Format(time.RFC3339Nano)
	result, err = l.Replay(t.Context(), LedgerRead{Scheduled: true})
	if apperror.CodeOf(err) != "backend.ledger.integrity_mismatch" || result.Entries != 0 || len(result.Balances) != 0 {
		t.Fatalf("invalid page returned output: %+v err=%v", result, err)
	}
}
