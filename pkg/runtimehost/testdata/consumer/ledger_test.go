package consumer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

const walletModel = `{
 "schema_version":"1",
 "project":{"key":"wallets","name":"Wallets","time_zone":"UTC","initial_tenant_administrator_role":"buyer"},
 "objects":{
   "wallet":{"name":"Wallet","fields":{"name":"text!"}},
   "journal":{"name":"Journal","fields":{"amount":"currency!"},"capabilities":{},
     "lifecycle_policy":{"mode":"append_only"},
     "ledger_policy":{"account_object":"wallet","integrity":"sha256_chain","signature":"none"},
     "field_policies":{"amount":{"numeric":{"precision":3,"scale":2,"currency_code":"XXX"}}}}
 },
 "roles":{"buyer":{"name":"Buyer","permissions":["wallet.create;all","wallet.read;all","wallet.post;all","wallet.balance;all"]}}
}`

type movement struct {
	Source    string `json:"source,omitempty"`
	Amount    string `json:"amount,omitempty"`
	Direction string `json:"direction,omitempty"`
	Currency  string `json:"currency,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
}

type walletAction struct{ key, grant string }

func (a walletAction) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: a.key, ObjectKey: "wallet", Kind: runtimeext.HandlerKindRecordOperation,
		HandlerRevision: "1", InputType: runtimeext.TypeIdentity[movement](), OutputType: "example.com/purchase.WalletResult",
		PayloadFields:      runtimeext.TypedPayloadFields[movement](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "journal", Operations: []string{a.grant}}},
	}
}

func (a walletAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, payload json.RawMessage) (json.RawMessage, error) {
	if a.key == "wallet.balance" {
		rows, err := runtimeext.ReadLedgerBalance(ctx, exec, runtimeext.LedgerReadRequest{LedgerKey: "journal"})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"balances": rows})
	}
	var in movement
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	if in.Bucket == "" {
		in.Bucket = "cash"
	}
	if in.Currency == "" {
		in.Currency = "CNY"
	}
	receipt, err := runtimeext.StageLedgerEntry(ctx, exec, runtimeext.LedgerEntryRequest{
		LedgerKey: "journal", SourceReference: in.Source, BusinessKey: "line", EntryKind: "transfer",
		BalanceBucket: in.Bucket, Direction: in.Direction, Currency: in.Currency, Amount: in.Amount,
		RuleVersion: "1", BusinessAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"id": receipt.EntryID})
}

func TestLedgerBalanceLimit(t *testing.T) {
	options := projectWithModel(t, walletModel)
	options.ProjectExtensions = func(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{
			walletAction{"wallet.post", runtimeext.ObjectCapabilityLedgerPost},
			walletAction{"wallet.balance", runtimeext.ObjectCapabilityLedgerBalance},
		}}, nil
	}
	var path string
	for pass := range 2 {
		err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
			buyer := (response{}).request(t, h, "auth/login", "", `{"login":"buyer@example.com","password":"`+password+`"}`, http.StatusOK)
			if pass == 0 {
				wallet := buyer.request(t, h, "records/wallet", "create", `{"data":{"name":"Test"}}`, http.StatusCreated)
				if wallet.ID == "" {
					t.Fatal("missing wallet id")
				}
				path = "records/wallet/items/" + wallet.ID + "/actions/wallet."
				buyer.request(t, h, path+"post", "initial", `{"data":{"source":"one","direction":"increase","amount":"9.99"}}`, http.StatusOK)
				rejected := buyer.request(t, h, path+"post", "overflow", `{"data":{"source":"two","direction":"increase","amount":"0.01"}}`, http.StatusConflict)
				if rejected.Code != "backend.ledger.balance_invalid" {
					t.Fatalf("unexpected rejection: %s", rejected.Code)
				}
				return nil
			}
			balance := buyer.request(t, h, path+"balance", "check", `{"data":{}}`, http.StatusOK)
			rows, ok := balance.Output["balances"].([]any)
			if !ok || len(rows) != 1 || rows[0].(map[string]any)["amount"] != "9.99" {
				t.Fatalf("after reopen: %+v", balance.Output)
			}
			// Negative balances are a project decision. Only the configured
			// precision limits either direction, separately by currency and bucket.
			buyer.request(t, h, path+"post", "credit", `{"data":{"source":"credit","direction":"decrease","amount":"9.99","bucket":"credit"}}`, http.StatusOK)
			buyer.request(t, h, path+"post", "other", `{"data":{"source":"usd","direction":"increase","amount":"0.01","currency":"USD"}}`, http.StatusOK)
			got := buyer.request(t, h, path+"post", "debit", `{"data":{"source":"debit","direction":"decrease","amount":"0.01","bucket":"credit"}}`, http.StatusConflict)
			if got.Code != "backend.ledger.balance_invalid" {
				t.Fatalf("unexpected debit rejection: %s", got.Code)
			}
			got = buyer.request(t, h, path+"balance", "all", `{"data":{}}`, http.StatusOK)
			rows, ok = got.Output["balances"].([]any)
			if !ok || len(rows) != 3 {
				t.Fatalf("unexpected balances: %+v", got.Output)
			}
			for i, want := range []string{"9.99", "-9.99", "0.01"} {
				if rows[i].(map[string]any)["amount"] != want {
					t.Fatalf("unexpected balances: %+v", rows)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
