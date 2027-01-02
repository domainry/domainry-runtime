package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const ledgerProjectModel = `{
 "schema_version":"1",
 "project":{"key":"payments","name":"Payments","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "wallet":{"name":"Wallet","fields":{"name":"text!","note":"text"}},
  "journal":{"name":"Journal","fields":{"amount":"currency!"},"capabilities":{},
     "lifecycle_policy":{"mode":"append_only"},
     "ledger_policy":{"account_object":"wallet","integrity":"sha256_chain","signature":"hmac_sha256"},
     "field_policies":{"amount":{"numeric":{"precision":21,"scale":2,"currency_code":"CNY"}}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

const ledgerTestKey = "test-only-ledger-signing-key-32-bytes"

type walletActionInput struct {
	Source    string `json:"source,omitempty"`
	Amount    string `json:"amount,omitempty"`
	Reference string `json:"reference,omitempty"`
	Note      string `json:"note,omitempty"`
	Cutoff    string `json:"cutoff,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Currency  string `json:"currency,omitempty"`
	Line      string `json:"line,omitempty"`
}

type walletHandler struct{ action, grant string }

func (h walletHandler) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{
		ActionKey: "wallet." + h.action, ObjectKey: "wallet", Kind: runtimeext.HandlerKindRecordOperation,
		HandlerRevision: "1", InputType: "example.com/wallet.Request", OutputType: "example.com/wallet.Response",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "journal", Operations: []string{h.grant}}},
	}
	if h.action == "replay" {
		d.Kind = runtimeext.HandlerKindObjectOperation
	}
	if h.action == "post" {
		d.ObjectCapabilities = append(d.ObjectCapabilities, runtimeext.ActionObjectCapability{ObjectKey: "wallet", Operations: []string{runtimeext.ObjectCapabilityUpdate}})
	}
	d.PayloadFields = runtimeext.TypedPayloadFields[walletActionInput]()
	return d
}

func (h walletHandler) Invoke(ctx context.Context, execution runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	var input walletActionInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	at := time.Date(2025, 10, 1, 8, 0, 0, 0, time.UTC)
	read := runtimeext.LedgerReadRequest{LedgerKey: "journal"}
	if input.Cutoff != "" {
		var err error
		read.AsOf, err = time.Parse(time.RFC3339Nano, input.Cutoff)
		if err != nil {
			return nil, err
		}
	}
	switch h.action {
	case "replay":
		result, err := runtimeext.ReplayLedger(ctx, execution, read)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	case "balance":
		result, err := runtimeext.ReadLedgerBalance(ctx, execution, read)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"balances": result})
	}
	line := input.Line
	if line == "" {
		line = "principal"
	}
	var receipt runtimeext.LedgerReceipt
	var err error
	if h.action == "reverse" {
		receipt, err = runtimeext.StageLedgerReversal(ctx, execution, runtimeext.LedgerReversalRequest{
			LedgerKey: "journal", SourceReference: input.Source, BusinessKey: line, OriginalEntryID: input.Reference, BusinessAt: at, RuleVersion: "refund-v1",
		})
	} else {
		currency := input.Currency
		if currency == "" {
			currency = "CNY"
		}
		request := runtimeext.LedgerEntryRequest{LedgerKey: "journal", SourceReference: input.Source, BusinessKey: line,
			EntryKind: "payment", BalanceBucket: "cash", Direction: "increase", Currency: currency, Amount: input.Amount, BusinessAt: at, RuleVersion: "payment-v1"}
		receipt, err = runtimeext.StageLedgerEntry(ctx, execution, request)
		if err == nil && input.Mode == "many_lines" {
			for line := 2; line <= 257; line++ {
				request.BusinessKey = fmt.Sprintf("line-%d", line)
				if _, err := runtimeext.StageLedgerEntry(ctx, execution, request); err != nil {
					return nil, err
				}
			}
		}
		if err == nil && input.Mode == "ignore_error" {
			request.Amount = "0"
			_, _ = runtimeext.StageLedgerEntry(ctx, execution, request)
		}
	}
	if err != nil {
		return nil, err
	}
	if input.Note != "" && (!receipt.Replayed || input.Mode == "force_duplicate") {
		_, err = execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{ObjectKey: "wallet", Operation: runtimeext.MutationUpdate, RecordID: execution.Identity().RecordID, Fields: map[string]any{"note": input.Note}})
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]string{"entry_id": receipt.EntryID})
}

type ledgerProject struct {
	app   composition.RuntimeApplications
	store *persistence.RuntimeStore
	actor principalmodel.Principal
}

func ledgerActor(tenant, user string, perms ...string) principalmodel.Principal {
	b := accessfixture.Bundle{Key: "cashier", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	for _, key := range []string{"name", "note"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "wallet", FieldKey: key, Read: true, Write: true})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: user, RoleKey: b.Key, OrgID: "sales"}}, b)
}

func walletExtensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{
		walletHandler{"post", runtimeext.ObjectCapabilityLedgerPost}, walletHandler{"reverse", runtimeext.ObjectCapabilityLedgerReverse},
		walletHandler{"balance", runtimeext.ObjectCapabilityLedgerBalance}, walletHandler{"replay", runtimeext.ObjectCapabilityLedgerReplay},
		walletHandler{"ungranted", runtimeext.ObjectCapabilityLedgerBalance},
	}}
}

func openLedgerProject(t *testing.T, path, secret string) ledgerProject {
	t.Helper()
	model, err := projectmodel.Decode([]byte(ledgerProjectModel))
	if err != nil {
		t.Fatal(err)
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(walletExtensions()); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	store, err := persistence.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: path, LedgerSigningKey: secret})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchemaFor(t.Context(), persistence.RuntimeSchemaCapabilities{Ledger: true}); err != nil {
		t.Fatal(err)
	}
	app := testkit.NewRuntimeServices(t.Context(), testkit.RuntimeServicesConfig{ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: compiled.Objects, ProjectExtensions: registry, Store: store}).Applications()
	if errs := app.Actions.CatalogValidationErrors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	actor := ledgerActor("tenant-primary", "cashier", "wallet.read", "wallet.update", "wallet.create", "wallet.post", "wallet.reverse", "wallet.replay", "wallet.balance", "wallet.ungranted")
	return ledgerProject{app: app, store: store, actor: actor}
}

func (p ledgerProject) wallet(t *testing.T, name string) string {
	t.Helper()
	row, err := p.app.Records.CreateRecord(t.Context(), "wallet", map[string]any{"name": name, "note": "original"}, p.actor)
	if err != nil {
		t.Fatal(err)
	}
	return row.RecordID
}

func (p ledgerProject) invoke(ctx context.Context, action, id, key string, input map[string]any) (actionmodel.ActionInvocationResult, error) {
	return p.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "wallet", RecordID: id, ActionKey: "wallet." + action, Principal: p.actor, IdempotencyKey: key, Input: input})
}
func (p ledgerProject) must(t *testing.T, action, id, key string, input map[string]any) map[string]any {
	t.Helper()
	result, err := p.invoke(t.Context(), action, id, key, input)
	if err != nil {
		t.Fatalf("wallet.%s: %s %v (%+v)", action, apperror.CodeOf(err), err, result)
	}
	data, ok := result.Output["data"].(map[string]any)
	if !ok {
		t.Fatalf("wallet.%s output: %+v", action, result.Output)
	}
	return data
}
func (p ledgerProject) replay(t *testing.T, key string, input map[string]any) runtimeext.LedgerReplayResult {
	t.Helper()
	var result runtimeext.LedgerReplayResult
	raw, err := json.Marshal(p.must(t, "replay", "", key, input))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func (p ledgerProject) entry(t *testing.T, action, id, key string, fields map[string]any) string {
	t.Helper()
	result := p.must(t, action, id, key, fields)
	ref, _ := result["entry_id"].(string)
	if ref == "" {
		t.Fatalf("wallet.%s omitted reference: %+v", action, result)
	}
	return ref
}

func TestProjectLedgerPostingThroughAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.db")
	p := openLedgerProject(t, path, ledgerTestKey)
	a, b := p.wallet(t, "A"), p.wallet(t, "B")
	post := map[string]any{"source": "pay-1", "amount": "100.21", "note": "paid"}
	first := p.entry(t, "post", a, "post-1", post)
	for _, key := range []string{"post-1", "post-1-new-action"} {
		if id := p.entry(t, "post", a, key, post); id != first {
			t.Fatalf("duplicate posted as %q", id)
		}
	}
	row, err := p.app.Records.GetRecord(t.Context(), "wallet", a, p.actor)
	if err != nil || row.Data["note"] != "paid" {
		t.Fatalf("business record: %v %v", row, err)
	}
	p.entry(t, "post", b, "post-2", map[string]any{"source": "pay-2", "amount": "20.99"})
	all := p.replay(t, "all", nil)
	if all.Entries != 2 || all.LastHash == "" || len(all.Balances) != 2 {
		t.Fatalf("full stream %+v", all)
	}
	bal := p.must(t, "balance", a, "a", nil)
	items, ok := bal["balances"].([]any)
	if !ok || len(items) != 1 || fmt.Sprint(items[0].(map[string]any)["account_id"]) != a || items[0].(map[string]any)["amount"] != "100.21" {
		t.Fatalf("balance leak or rounding: %v", bal)
	}
	reversal := map[string]any{"source": "refund-1", "reference": first}
	r := p.entry(t, "reverse", a, "reverse-1", reversal)
	if r == first || p.entry(t, "reverse", a, "reverse-2", reversal) != r {
		t.Fatal("reversal references are not stable")
	}
	result := p.replay(t, "final", nil)
	if result.Entries != 3 || result.LastHash == all.LastHash || len(result.Balances) != 2 {
		t.Fatalf("reversal %+v", result)
	}
	for _, balance := range result.Balances {
		if balance.AccountID == a && balance.Amount != "0.00" || balance.AccountID == b && balance.Amount != "20.99" {
			t.Fatalf("wrong balance %+v", balance)
		}
	}
	if err := p.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openLedgerProject(t, path, ledgerTestKey)
	after := reopened.replay(t, "after-reopen", nil)
	if after.Entries != result.Entries || after.LastHash != result.LastHash {
		t.Fatalf("reopened stream %+v", after)
	}
}

func ownerOnlyLedgerActor() principalmodel.Principal {
	perms := []string{"wallet.post", "wallet.balance", "wallet.replay"}
	b := accessfixture.Bundle{Key: "cashier", Permissions: append(perms, "wallet.read"), DataPolicies: append(accessfixture.DataPoliciesForPermissions(perms, identitysdk.DataScopeOwner), accessfixture.DataPoliciesForPermissions([]string{"wallet.read"}, identitysdk.DataScopeAll)...)}
	for _, key := range []string{"name", "note"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "wallet", FieldKey: key, Read: true, Write: true})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: "other", RoleKey: b.Key, OrgID: "sales"}}, b)
}

func TestProjectLedgerOneActionPostsAcrossReplayPages(t *testing.T) {
	p := openLedgerProject(t, filepath.Join(t.TempDir(), "wallet.db"), ledgerTestKey)
	id := p.wallet(t, "Alice")
	// The second line cannot fit. The first line and the head must roll back too.
	p.expectError(t, "post", id, "overflow", map[string]any{"amount": "5000000000000000000.00", "source": "payout", "mode": "many_lines"}, "backend.ledger.balance_invalid")
	p.counts(t, 0, 0)
	p.entry(t, "post", id, "batch", map[string]any{"amount": "0.01", "source": "payout", "mode": "many_lines"})
	state := p.replay(t, "replay", nil)
	if state.Entries != 257 || len(state.Balances) != 1 || state.Balances[0].Amount != "2.57" {
		t.Fatalf("paged replay: %+v", state)
	}
}
