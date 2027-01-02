package integrationtest

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-orm/query"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/schema"
)

func (p ledgerProject) expectError(t *testing.T, action, id, key string, input map[string]any, code string) {
	t.Helper()
	if _, err := p.invoke(t.Context(), action, id, key, input); err == nil || (code != "" && apperror.CodeOf(err) != code) {
		t.Fatalf("%s (%s) expected rejection %q got %v (%q)", action, key, code, err, apperror.CodeOf(err))
	}
}

// Inspect durable state independently of Action outputs, using the same ORM
// tenant boundary as the implementation.
func (p ledgerProject) counts(t *testing.T, entries, heads int) {
	t.Helper()
	for table, want := range map[string]int{"journal": entries, schema.LedgerHeadsTable: heads} {
		sql, args, err := query.NewTenantSelectBuilder(p.store.SQLRenderer, table, p.actor.TenantID).Projections(query.Project(query.CountAll())).Build()
		if err != nil {
			t.Fatal(err)
		}
		var got int
		if err = p.store.DB().QueryRowContext(t.Context(), sql, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d want %d: %v", table, got, want, err)
		}
	}
}

func TestProjectLedgerRollbackAndFailClosed(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	id := p.wallet(t, "A")
	ctx := actionmodel.WithAcceptanceFailurePoint(t.Context(), actionmodel.AcceptanceFailureBeforeCommit)
	input := map[string]any{"source": "p-1", "amount": "17.20", "note": "approved"}
	if _, err := p.invoke(ctx, "post", id, "interrupted", input); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatalf("injected error: %v", err)
	}
	p.counts(t, 0, 0)
	row, err := p.app.Records.GetRecord(t.Context(), "wallet", id, p.actor)
	if err != nil || row.Data["note"] != "original" {
		t.Fatalf("partial commit: %v %v", row, err)
	}
	p.expectError(t, "post", id, "ignored", map[string]any{"source": "p-1", "amount": "17.20", "mode": "ignore_error"}, "backend.ledger.amount_invalid")
	p.counts(t, 0, 0)
	// Same idempotency key must be retryable after the injected rollback.
	ref := p.entry(t, "post", id, "interrupted", input)
	p.counts(t, 1, 1)
	p.expectError(t, "post", id, "conflict", map[string]any{"source": "p-1", "amount": "17.21"}, "backend.ledger.source_conflict")
	p.expectError(t, "post", id, "duplicate-change", map[string]any{"source": "p-1", "amount": "17.20", "note": "overwritten", "mode": "force_duplicate"}, "backend.ledger.replay_with_mutations")
	row, err = p.app.Records.GetRecord(t.Context(), "wallet", id, p.actor)
	if err != nil || row.Data["note"] != "approved" {
		t.Fatalf("committed record changed on replay: %v %v", row, err)
	}
	if replay := p.replay(t, "after-rollback", nil); replay.Entries != 1 || replay.Balances[0].Amount != "17.20" {
		t.Fatalf("partial ledger: %+v", replay)
	}
	if _, err := p.invoke(ctx, "reverse", id, "reversal-interrupted", map[string]any{"source": "refund", "reference": ref}); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatal(err)
	}
	p.counts(t, 1, 1)
	p.entry(t, "reverse", id, "reversal-retry", map[string]any{"source": "refund", "reference": ref})
	p.counts(t, 2, 1)
	if result := p.replay(t, "after-reverse", nil); result.Entries != 2 || result.Balances[0].Amount != "0.00" {
		t.Fatal(result)
	}
}

func TestProjectLedgerBalanceOverflowRollsBackBeforeCommit(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	a, b := p.wallet(t, "A"), p.wallet(t, "B")
	const max = "9999999999999999999.99"
	first := map[string]any{"source": "a-first", "amount": max}
	ref := p.entry(t, "post", a, "first", first)
	p.entry(t, "post", b, "other", map[string]any{"source": "b-first", "amount": "0.01"})
	if got := p.entry(t, "post", a, "retry", first); got != ref {
		t.Fatalf("replaying at capacity produced another entry: %s", got)
	}
	over := map[string]any{"source": "a-next", "amount": "0.01", "note": "changed"}
	p.expectError(t, "post", a, "over", over, "backend.ledger.balance_invalid")
	p.counts(t, 2, 1)
	row, err := p.app.Records.GetRecord(t.Context(), "wallet", a, p.actor)
	if err != nil || row.Data["note"] != "original" {
		t.Fatalf("partial account mutation: %v %v", row, err)
	}
	if got := p.replay(t, "before-reversal", nil); got.Entries != 2 || len(got.Balances) != 2 {
		t.Fatalf("overflow made the journal unreadable: %+v", got)
	}
	p.entry(t, "reverse", a, "undo", map[string]any{"source": "a-reverse", "reference": ref})
	p.entry(t, "post", a, "retry-after-reversal", over)
	got := p.replay(t, "after-reversal", nil)
	if got.Entries != 4 || len(got.Balances) != 2 || got.Balances[0].Amount != "0.01" || got.Balances[1].Amount != "0.01" {
		t.Fatalf("unexpected final balances: %+v", got)
	}
}

func TestProjectLedgerConcurrentBalanceLimit(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	id := p.wallet(t, "A")
	p.entry(t, "post", id, "initial", map[string]any{"amount": "9999999999999999999.98", "source": "initial"})
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			key := fmt.Sprintf("payment-%d", i)
			<-start
			_, err := p.invoke(t.Context(), "post", id, key, map[string]any{"amount": "0.01", "source": key})
			results <- err
		}()
	}
	close(start)
	var accepted, rejected int
	for range 2 {
		if err := <-results; err == nil {
			accepted++
		} else if apperror.CodeOf(err) == "backend.ledger.balance_invalid" {
			rejected++
		} else {
			t.Errorf("unexpected competing error: %v", err)
		}
	}
	got := p.replay(t, "after-race", nil)
	if accepted != 1 || rejected != 1 || got.Entries != 2 || len(got.Balances) != 1 || got.Balances[0].Amount != "9999999999999999999.99" {
		t.Fatalf("accepted=%d rejected=%d replay=%+v", accepted, rejected, got)
	}
}

func TestProjectLedgerGuards(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	a, b := p.wallet(t, "Alice"), p.wallet(t, "Bob")
	for i, amount := range []string{"0", "-1", "1.001", "2e3", "99999999999999999999.00", "NaN", "1/2"} {
		p.expectError(t, "post", a, fmt.Sprintf("money-%d", i), map[string]any{"source": "payment", "amount": amount}, "backend.ledger.amount_invalid")
	}
	p.expectError(t, "post", a, "currency", map[string]any{"source": "payment", "amount": "1.00", "currency": "EUR"}, "backend.ledger.currency_invalid")
	p.expectError(t, "ungranted", a, "wrong-grant", map[string]any{"source": "payment", "amount": "1.00"}, "backend.ledger.grant_denied")
	p.counts(t, 0, 0)
	input := map[string]any{"source": "payment", "amount": "9007199254740993.21"}
	first := p.entry(t, "post", a, "ok", input)
	p.expectError(t, "reverse", b, "wrong-account", map[string]any{"reference": first, "source": "refund"}, "backend.ledger.entry_not_found")
	p.expectError(t, "post", b, "source-conflict", input, "backend.ledger.source_conflict")
	p.must(t, "balance", a, "before-revoke", nil)
	p.replay(t, "full", nil)
	limited := p
	limited.actor = ledgerActor("tenant-primary", "cashier", "wallet.balance")
	limited.expectError(t, "balance", a, "before-revoke", nil, "")
	limited.expectError(t, "balance", a, "unreadable", nil, "")
	limited.expectError(t, "replay", "", "full", nil, "")
	limited.expectError(t, "post", a, "ok", input, "")
	other := p
	other.actor = ledgerActor("tenant-other", "cashier", "wallet.read", "wallet.create", "wallet.reverse", "wallet.post", "wallet.replay")
	c := other.wallet(t, "Other")
	other.expectError(t, "reverse", c, "foreign-ref", map[string]any{"reference": first, "source": "refund"}, "backend.ledger.entry_not_found")
	foreign := other.entry(t, "post", c, "ok", input)
	if foreign == first {
		t.Fatal("entry identity leaked between tenants")
	}
	for i, client := range []ledgerProject{p, other} {
		state := client.replay(t, fmt.Sprintf("tenant-%d", i), nil)
		if state.Entries != 1 || len(state.Balances) != 1 || state.Balances[0].Amount != "9007199254740993.21" || state.Balances[0].AccountID != []string{a, c}[i] {
			t.Fatalf("bad tenant isolation or amount precision: %+v", state)
		}
	}
	// Even a caller holding ordinary object grants must use the dedicated APIs.
	direct := ledgerActor("tenant-primary", "cashier", "journal.read", "journal.create", "journal.update", "journal.import", "journal.delete")
	if _, err := p.app.Records.CreateRecord(t.Context(), "journal", map[string]any{"amount": "100.00"}, direct); err == nil {
		t.Fatal("ordinary create bypassed journal")
	}
	if _, err := p.app.Records.GetRecord(t.Context(), "journal", first, direct); err == nil {
		t.Fatal("generic read disclosed entry")
	}
	if _, err := p.app.Records.ApplyImport(t.Context(), "journal", []byte("amount\n45.00\n"), direct); err == nil {
		t.Fatal("import bypassed journal")
	}
	p.counts(t, 1, 1)
}

func TestProjectLedgerConcurrentReversals(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	id := p.wallet(t, "Alice")
	original := p.entry(t, "post", id, "original", map[string]any{"source": "payment", "amount": "17.50"})
	start := make(chan struct{})
	result := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			key := fmt.Sprintf("reverse-%d", i)
			_, err := p.invoke(t.Context(), "reverse", id, key, map[string]any{"source": key, "reference": original})
			result <- err
		}()
	}
	close(start)
	var succeeded, rejected int
	for range 2 {
		if err := <-result; err == nil {
			succeeded++
		} else if apperror.CodeOf(err) == "backend.ledger.already_reversed" {
			rejected++
		} else {
			t.Errorf("unexpected competing error %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("succeeded=%d rejected=%d", succeeded, rejected)
	}
	p.counts(t, 2, 1)
	final := p.replay(t, "reversed", nil)
	if final.Entries != 2 || len(final.Balances) != 1 || final.Balances[0].Amount != "0.00" {
		t.Fatalf("wrong balance: %+v", final)
	}
}

func TestProjectLedgerAsOfAndCorruption(t *testing.T) {
	for _, fault := range []string{"amount", "balance_after", "deleted", "sequence", "signature", "truncation", "head"} {
		t.Run(fault, func(t *testing.T) {
			p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
			a := p.wallet(t, "Alice")
			p.entry(t, "post", a, "one", map[string]any{"source": "payment", "amount": "10.01", "line": "1"})
			stmt, args, err := query.NewTenantSelectBuilder(p.store.SQLRenderer, schema.LedgerHeadsTable, p.actor.TenantID).Columns("posted_millis").Build()
			if err != nil {
				t.Fatal(err)
			}
			var millis int64
			if err := p.store.DB().QueryRowContext(t.Context(), stmt, args...).Scan(&millis); err != nil {
				t.Fatal(err)
			}
			cutoff := map[string]any{"cutoff": time.UnixMilli(millis).UTC().Format(time.RFC3339Nano)}
			for time.Now().UnixMilli() <= millis {
				time.Sleep(time.Millisecond)
			}
			second := p.entry(t, "post", a, "two", map[string]any{"source": "payment", "amount": "0.03", "line": "2"})
			state := p.replay(t, "partial", cutoff)
			if state.Entries != 1 || len(state.Balances) != 1 || state.Balances[0].Amount != "10.01" {
				t.Fatal(state)
			}
			pred := query.Equal("journal_id", second)
			switch fault {
			case "amount":
				// A generic decimal reader could round this to the signed 0.03.
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Set("amount", "0.031").Where(pred).Build()
			case "balance_after":
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Set("balance_after", "10.05").Where(pred).Build()
			case "deleted":
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Set("deleted", true).Where(pred).Build()
			case "sequence":
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Set("sequence", 3).Where(pred).Build()
			case "signature":
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Set("signature", "invalid").Where(pred).Build()
			case "truncation":
				stmt, args, err = query.NewTenantDeleteBuilder(p.store.SQLRenderer, "journal", p.actor.TenantID).Where(pred).Build()
			case "head":
				stmt, args, err = query.NewTenantUpdateBuilder(p.store.SQLRenderer, schema.LedgerHeadsTable, p.actor.TenantID).Set("entry_hash", "invalid").Where(query.Equal("entry_id", second)).Build()
			}
			if err != nil {
				t.Fatal(err)
			}
			res, err := p.store.DB().ExecContext(t.Context(), stmt, args...)
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				t.Fatal("fault injection missed journal")
			}
			p.expectError(t, "replay", "", "corrupt", nil, "backend.ledger.integrity_mismatch")
			p.expectError(t, "balance", a, "corrupt-partial", cutoff, "backend.ledger.integrity_mismatch")
		})
	}
}

func TestProjectLedgerPermissionScopeAppliesToNewAndCachedResults(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	a := p.wallet(t, "Alice")
	other := p
	other.actor = ledgerActor("tenant-primary", "other", "wallet.read", "wallet.balance", "wallet.post", "wallet.replay")
	input := map[string]any{"source": "p1", "amount": "2.00"}
	other.entry(t, "post", a, "granted", input)
	other.must(t, "balance", a, "prior", nil)
	other.replay(t, "all", nil)
	other.actor = ownerOnlyLedgerActor()
	for _, key := range []string{"prior", "fresh"} {
		other.expectError(t, "balance", a, key, nil, "")
	}
	for _, key := range []string{"all", "fresh-replay"} {
		other.expectError(t, "replay", "", key, nil, "")
	}
	other.expectError(t, "post", a, "granted", input, "")
	other.expectError(t, "post", a, "new", map[string]any{"source": "p2", "amount": "3.00"}, "backend.ledger.grant_denied")
	p.counts(t, 1, 1)
}

func TestProjectLedgerConcurrentSourceAndReversalOfReversal(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "ledger.db"), ledgerTestKey)
	a := p.wallet(t, "Alice")
	type attempt struct {
		entry string
		err   error
	}
	start := make(chan struct{})
	results := make(chan attempt, 4)
	for i := range cap(results) {
		go func() {
			<-start
			result, err := p.invoke(t.Context(), "post", a, fmt.Sprintf("post-%d", i), map[string]any{"source": "sale", "amount": "5.25"})
			data, _ := result.Output["data"].(map[string]any)
			id, _ := data["entry_id"].(string)
			results <- attempt{id, err}
		}()
	}
	close(start)
	var entry string
	for range cap(results) {
		result := <-results
		if result.err != nil || result.entry == "" || entry != "" && result.entry != entry {
			t.Errorf("competing receipt %q: %v", result.entry, result.err)
		}
		entry = result.entry
	}
	p.counts(t, 1, 1)
	ref := p.entry(t, "reverse", a, "reverse", map[string]any{"source": "return", "reference": entry})
	p.expectError(t, "reverse", a, "nested", map[string]any{"source": "return-2", "reference": ref}, "backend.ledger.reversal_invalid")
	p.counts(t, 2, 1)
}
