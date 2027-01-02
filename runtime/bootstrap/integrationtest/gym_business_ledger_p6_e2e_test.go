package integrationtest

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	querymodel "github.com/domainry/domainry-query-sdk/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"

	"github.com/domainry/domainry-orm/query"
	"github.com/shopspring/decimal"

	reportmodel "github.com/domainry/domainry-report-sdk/model"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestGymLedgerReplaysExactBalancesAndLocatesTampering(t *testing.T) {
	store, err := persistence.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "gym-ledger-p6.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	object := gymLedgerP6Object()
	planToProduceCreateTable(t, store, object)
	// Finance reports can see amount, direction and bucket, but cannot read
	// account IDs, actor IDs, source references or the journal itself.
	movement := definitionmodel.ObjectSchema{Key: "gym_movement"}
	for _, field := range object.Fields {
		switch field.Key {
		case "balance_bucket", "amount", "direction":
			movement.Fields = append(movement.Fields, field)
		}
	}
	planToProduceCreateTable(t, store, movement)
	repository := recordpersistence.NewRecordStore(store)
	secret := []byte("gym-fixture-ledger-signing-key")
	entries := []map[string]any{
		gymLedgerP6Data("payment-1", "payment", "increase", "principal", "100.00", "payment:1", 1, "2026-07-21T09:00:00Z", ""),
		gymLedgerP6Data("bonus-1", "grant", "increase", "bonus", "20.00", "campaign:1", 2, "2026-07-21T09:01:00Z", ""),
		gymLedgerP6Data("entry-1-spend", "spend", "decrease", "principal", "30.00", "entry:1", 3, "2026-07-21T09:02:00Z", ""),
		gymLedgerP6Data("refund-1", "reversal", "increase", "refund", "10.00", "refund:1", 4, "2026-07-21T09:03:00Z", "ledger-1"),
		gymLedgerP6Data("cash-in-1", "payment", "increase", "cashflow", "100.00", "payment:1", 5, "2026-07-21T09:04:00Z", ""),
		gymLedgerP6Data("cash-out-1", "reversal", "decrease", "cashflow", "10.00", "refund:1", 6, "2026-07-21T09:05:00Z", "ledger-5"),
	}
	// This low-level report fixture uses the journal adapter. Public Action
	// authorization, staging, deduplication and rollback have separate tests.
	tx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	journal := recordpersistence.NewLedgerJournal(store, tx, recordmodel.LedgerStream{TenantID: "tenant-primary", ApplicationKey: "gym", Object: object})
	head, err := journal.Head(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	for index, data := range entries {
		data["balance_after"] = []string{"100.00", "20.00", "70.00", "10.00", "100.00", "90.00"}[index]
		now := fmt.Sprintf("2026-07-21T09:%02d:00Z", index)
		record, buildErr := recordservice.RecordLedgerBuildEvidence(object, recordmodel.Record{RecordID: fmt.Sprintf("ledger-%d", index+1), Data: data, CreatedAt: now, UpdatedAt: now}, head.Hash, secret)
		if buildErr != nil {
			t.Fatalf("build entry %d: %v", index+1, buildErr)
		}
		posted, _ := time.Parse(time.RFC3339, now)
		next := recordmodel.LedgerHead{Sequence: int64(index + 1), EntryID: record.RecordID, Hash: fmt.Sprint(record.Data["entry_hash"]), PostedMillis: posted.UnixMilli()}
		if insertErr := journal.Append(t.Context(), head, record, next); insertErr != nil {
			t.Fatalf("insert entry %d: %v", index+1, insertErr)
		}
		if err := repository.InsertRecord(recordpersistence.WithActionExecutionTransaction(t.Context(), tx), "tenant-primary", movement, recordmodel.Record{
			RecordID: record.RecordID, CreatedAt: now, UpdatedAt: now, Data: map[string]any{"amount": data["amount"], "direction": data["direction"], "balance_bucket": data["balance_bucket"]},
		}); err != nil {
			t.Fatal(err)
		}
		head = next
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	page, err := repository.ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 20), Sort: []recordmodel.RecordSortRule{{Field: "sequence", Direction: "asc"}}, AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted})
	if err != nil {
		t.Fatal(err)
	}
	full, err := recordservice.RecordLedgerReplay(object, page.Items, nil, secret)
	if err != nil || full.Entries != 6 || full.LastHash != head.Hash {
		t.Fatalf("full replay=%#v err=%v", full, err)
	}
	gymLedgerP6AssertBalances(t, full, map[string]string{"bonus": "20.00", "cashflow": "90.00", "principal": "70.00", "refund": "10.00"})
	role := accessfixture.Bundle{Key: "finance", Permissions: []string{"report.summary.get", "gym_movement.read"}, DataPolicies: []accessfixture.DataPolicyFixture{{ObjectKey: movement.Key, Scope: "all", Read: true}}}
	report := reportmodel.ReportSchema{Key: "gym_ledger_reconciliation", RequiredPermissions: []string{"gym_movement.read"}, ObjectSQLV1: &querymodel.Schema{
		SQL:           "SELECT ledger.balance_bucket AS bucket, ledger.direction AS direction, COUNT(ledger.id) AS entries, SUM(ledger.amount) AS amount FROM gym_movement ledger GROUP BY ledger.balance_bucket, ledger.direction ORDER BY ledger.balance_bucket, ledger.direction LIMIT 100",
		SourceObjects: []string{movement.Key},
		ResultSchema:  []querymodel.ResultColumn{{Key: "bucket", Type: "text", Kind: "dimension"}, {Key: "direction", Type: "text", Kind: "dimension"}, {Key: "entries", Type: "integer", Kind: "measure"}, {Key: "amount", Type: "currency", Kind: "measure", Precision: 19, Scale: 2}},
	}}
	services := runtimetestkit.NewRuntimeServices(t.Context(), runtimetestkit.RuntimeServicesConfig{ProjectKey: "gym-ledger-report-p7", SchemaVersion: "1", Name: "Gym Ledger Report P7", Objects: []definitionmodel.ObjectSchema{object, movement}, Reports: []reportmodel.ReportSchema{report}, Integrations: connectormodel.IntegrationSchema{}, Store: store})
	summary, err := integrationReportSummary(t.Context(), services, report.Key, "realtime", accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "finance", TenantID: "tenant-primary"}}, role))
	if err != nil {
		t.Fatal(err)
	}
	reportBalances := map[string]decimal.Decimal{}
	for _, row := range summary.Rows {
		amount, parseErr := decimal.NewFromString(row.Measures["amount"])
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if row.Dimensions["direction"] == "decrease" {
			amount = amount.Neg()
		}
		bucket := row.Dimensions["bucket"]
		reportBalances[bucket] = reportBalances[bucket].Add(amount)
	}
	for _, balance := range full.Balances {
		if reportBalances[balance.Key.Bucket].StringFixed(2) != balance.Amount {
			t.Fatalf("report/ledger mismatch bucket=%s report=%s replay=%s", balance.Key.Bucket, reportBalances[balance.Key.Bucket].StringFixed(2), balance.Amount)
		}
	}
	asOf := time.Date(2026, 7, 21, 9, 2, 30, 0, time.UTC)
	partial, err := recordservice.RecordLedgerReplay(object, page.Items, &asOf, secret)
	if err != nil || partial.Entries != 3 {
		t.Fatalf("partial replay=%#v err=%v", partial, err)
	}
	gymLedgerP6AssertBalances(t, partial, map[string]string{"bonus": "20.00", "principal": "70.00"})

	stmt, args, err := query.NewTenantUpdateBuilder(store.SQLRenderer, object.Key, "tenant-primary").Set("source_reference", "tampered-source").Where(query.Equal("gym_financial_ledger_id", "ledger-4")).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), stmt, args...); err != nil {
		t.Fatal(err)
	}
	tampered, err := repository.ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 20), Sort: []recordmodel.RecordSortRule{{Field: "sequence", Direction: "asc"}}, AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted})
	if err != nil {
		t.Fatal(err)
	}
	_, err = recordservice.RecordLedgerReplay(object, tampered.Items, nil, secret)
	ledgerErr, ok := err.(*recordservice.RecordLedgerError)
	if !ok || ledgerErr.Code != "backend.ledger.integrity_mismatch" || ledgerErr.RecordID != "ledger-4" || ledgerErr.Sequence != 4 {
		t.Fatalf("tamper error=%#v", err)
	}
}

func gymLedgerP6Object() definitionmodel.ObjectSchema {
	fields := []definitionmodel.FieldSchema{}
	for _, key := range []string{"application_key", "account_id", "business_key", "entry_kind", "direction", "balance_bucket", "balance_after", "currency", "source_reference", "actor_id", "rule_version", "reversal_of", "previous_hash", "entry_hash", "signature"} {
		fields = append(fields, definitionmodel.FieldSchema{Key: key, Type: "text", Required: key != "reversal_of"})
	}
	fields = append(fields, definitionmodel.FieldSchema{Key: "amount", Type: "currency", Required: true, Config: map[string]any{"precision": 19, "scale": 2, "currency_code": "CNY"}}, definitionmodel.FieldSchema{Key: "occurred_at", Type: "datetime", Required: true}, definitionmodel.FieldSchema{Key: "business_at", Type: "datetime", Required: true}, definitionmodel.FieldSchema{Key: "sequence", Type: "number", Required: true})
	return definitionmodel.ObjectSchema{Key: "gym_financial_ledger", Fields: fields, LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{Mode: definitionmodel.ObjectLifecycleAppendOnly}, LedgerPolicy: &definitionmodel.ObjectLedgerPolicy{Integrity: definitionmodel.ObjectLedgerIntegritySHA256Chain, Signature: definitionmodel.ObjectLedgerSignatureHMACSHA256}}
}

func gymLedgerP6Data(businessKey, kind, direction, bucket, amount, source string, sequence int, occurredAt, reversalOf string) map[string]any {
	return map[string]any{"application_key": "gym", "account_id": "member-account-1", "business_key": businessKey, "entry_kind": kind, "direction": direction, "balance_bucket": bucket, "amount": amount, "currency": "CNY", "source_reference": source, "actor_id": "finance-operator", "rule_version": "3", "occurred_at": occurredAt, "business_at": occurredAt, "sequence": sequence, "reversal_of": reversalOf}
}

func gymLedgerP6AssertBalances(t *testing.T, result recordmodel.RecordLedgerReplayResult, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for _, balance := range result.Balances {
		if balance.Key.AccountID != "member-account-1" || balance.Key.Currency != "CNY" {
			t.Fatalf("unexpected balance key=%#v", balance.Key)
		}
		got[balance.Key.Bucket] = balance.Amount
	}
	if len(got) != len(want) {
		t.Fatalf("balances=%v want=%v", got, want)
	}
	for key, amount := range want {
		if got[key] != amount {
			t.Fatalf("balance %s=%s want=%s", key, got[key], amount)
		}
	}
}
