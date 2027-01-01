package integrationtest

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

const (
	contractStart = "2027-01-01T00:00:00+08:00"
	contractCut   = "2027-07-01T00:00:00.001+08:00"
	contractEnd   = "2028-01-01T00:00:00+08:00"
	lastOld       = "2027-06-30T16:00:00Z"
	firstNew      = "2027-06-30T16:00:00.001Z"
)

func contractInput(edition, start, end string) map[string]any {
	return map[string]any{
		"supplier": "示例供应商", "contract_no": "C-17", "edition": edition,
		"valid_from": start, "valid_until": end, "terms": "交付条件-" + edition,
	}
}
func contractQuery(at string) map[string]any {
	return map[string]any{"supplier": "示例供应商", "contract_no": "C-17", "as_of": at}
}
func contractDraft(at string) map[string]any {
	input := purchaseInput()
	input["contract_no"] = "C-17"
	input["delivery_at"] = at
	return input
}

func (p purchaseFixture) contract(actor principalmodel.Principal, operation, key string, input map[string]any) (actionmodel.ActionInvocationResult, error) {
	return p.app.Actions.Invoke(p.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "purchase_contract", ActionKey: "purchase_contract." + operation, Principal: actor, Input: input, IdempotencyKey: key,
	})
}

func (p purchaseFixture) publishContract(key string, input map[string]any) string {
	p.t.Helper()
	r, err := p.contract(p.actor("contract_admin", "publisher"), "publish", key, input)
	if err != nil {
		p.t.Fatalf("publish %s: %s %v %v", key, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	data, _ := r.Output["data"].(map[string]any)
	id, _ := data["id"].(string)
	if id == "" || data["terms"] != nil {
		p.t.Fatalf("invalid publication receipt: %v", data)
	}
	return id
}

func (p purchaseFixture) assertContract(id, version string) {
	p.t.Helper()
	order, err := p.app.Records.GetRecord(p.t.Context(), "purchase", id, p.buyer)
	if err != nil || order.Data["contract_version"] != version || order.Data["delivery_at"] == nil {
		p.t.Fatalf("purchase %s expected %s, got %v %v", id, version, order.Data, err)
	}
}

func TestPurchaseContractHistory(t *testing.T) {
	p := purchases(t, nil)
	old := p.publishContract("first", contractInput("V1", contractStart, contractCut))
	before := p.purchaseID(p.apply("open_contract_draft", "", "old-order", contractDraft(lastOld)))
	p.assertContract(before, old)
	if _, err := p.invoke(p.buyer, "open_contract_draft", "", "gap", contractDraft(firstNew)); apperror.CodeOf(err) != "purchase.contract_unavailable" {
		t.Fatalf("gap: %s %v", apperror.CodeOf(err), err)
	}
	if len(p.rows("purchase")) != 1 || len(p.rows("purchase_line")) != 2 {
		t.Fatal("missing contract left a partial order")
	}
	next := p.publishContract("next", contractInput("V2", contractCut, contractEnd))
	after := p.purchaseID(p.apply("open_contract_draft", "", "new-order", contractDraft(firstNew)))
	if old == next || before == after {
		t.Fatal("edition or order identity was reused")
	}
	p.assertContract(after, next)
	p.assertContract(before, old)
	for field, value := range map[string]any{"contract_version": next, "delivery_at": firstNew, "supplier": "other", "applicant": "other"} {
		if err := p.update("purchase", before, map[string]any{field: value}); apperror.CodeOf(err) != "backend.policy.immutable_after_status" {
			t.Fatalf("rewrote %s on a draft: %v", field, err)
		}
	}
	for _, tc := range []struct{ at, id, edition string }{
		{contractStart, old, "V1"}, {lastOld, old, "V1"}, {contractCut, next, "V2"}, {firstNew, next, "V2"},
	} {
		key := "lookup-" + tc.at
		result, err := p.contract(p.buyer, "as_of", key, contractQuery(tc.at))
		data, _ := result.Output["data"].(map[string]any)
		if err != nil || !result.NoStore || data["id"] != tc.id || data["edition"] != tc.edition || data["terms"] != "交付条件-"+tc.edition {
			t.Fatalf("lookup at %s: %s %v %v %+v", tc.at, apperror.CodeOf(err), err, apperror.ParamsOf(err), data)
		}
		replay, err := p.contract(p.buyer, "as_of", key, contractQuery(tc.at))
		raw, _ := json.Marshal(replay)
		if err != nil || replay.InvocationID != result.InvocationID || strings.Contains(string(raw), "交付条件-") {
			t.Fatalf("stored display data: %s %v", raw, err)
		}
	}
	for _, at := range []string{"2026-12-31T15:59:59.999Z", contractEnd} {
		if _, err := p.contract(p.buyer, "as_of", "out-"+at, contractQuery(at)); apperror.CodeOf(err) != "purchase.contract_unavailable" {
			t.Fatalf("outside coverage: %s %v", apperror.CodeOf(err), err)
		}
	}
	// Even a later change and approval must use the stored relation.
	p.apply("amend_draft", before, "keep-version", map[string]any{"revision": 1, "changes": map[string]any{"add": []any{lineItem("CPU", 1, 1)}}})
	p.publish(0, 500000)
	p.apply("submit", before, "submit-old", purchaseRevision(2))
	p.perform(p.actor("manager", "manager"), "approve", before, "approve-old", purchaseRevision(3))
	p.assertContract(before, old)
	original, err := p.app.Records.GetRecord(t.Context(), "purchase_contract", old, p.buyer)
	if err != nil || original.Data["terms"] != "交付条件-V1" || original.Data["published_by"] != "publisher" {
		t.Fatalf("old terms: %v %v", original.Data, err)
	}
}

func TestPurchaseContractScopeAndImmutability(t *testing.T) {
	p := purchases(t, nil)
	admin := p.actor("contract_admin", "publisher")
	first := contractInput("base", contractStart, contractCut)
	if _, err := p.contract(p.buyer, "publish", "unauthorized", first); apperror.CodeOf(err) != "backend.action.permission_denied" {
		t.Fatalf("buyer publication: %v", err)
	}
	if _, err := p.contract(p.viewer, "as_of", "viewer", contractQuery(lastOld)); apperror.CodeOf(err) != "backend.action.permission_denied" {
		t.Fatalf("viewer read terms: %v", err)
	}
	id := p.publishContract("first", first)
	if replay := p.publishContract("first", first); replay != id {
		t.Fatal("duplicate edition on retry")
	}
	if _, err := p.contract(admin, "publish", "overlap", contractInput("conflict", lastOld, contractEnd)); apperror.CodeOf(err) != "backend.policy.temporal_exclusion" {
		t.Fatalf("overlap: %s %v", apperror.CodeOf(err), err)
	}
	if _, err := p.contract(admin, "publish", "same-edition", contractInput("base", contractCut, contractEnd)); apperror.CodeOf(err) != "backend.unique.combination" {
		t.Fatalf("reused edition label: %v", err)
	}
	if err := p.update("purchase_contract", id, map[string]any{"terms": "changed"}); apperror.CodeOf(err) != "backend.record.lifecycle_append_only" {
		t.Fatalf("mutated published terms: %v", err)
	}
	if err := p.app.Records.DeleteRecord(t.Context(), "purchase_contract", id, p.user); apperror.CodeOf(err) != "backend.record.lifecycle_append_only" {
		t.Fatalf("deleted published version: %v", err)
	}
	for _, field := range []string{"contract_no", "supplier"} {
		data := contractDraft(lastOld)
		data[field] = "different"
		if _, err := p.invoke(p.buyer, "open_contract_draft", "", "invalid-"+field, data); apperror.CodeOf(err) != "purchase.contract_unavailable" {
			t.Fatalf("foreign %s: %s %v", field, apperror.CodeOf(err), err)
		}
		another := contractInput("base", contractStart, contractCut)
		another[field] = "different"
		p.publishContract(field, another)
	}
	injected := contractDraft(lastOld)
	injected["contract_version"] = id
	if _, err := p.invoke(p.buyer, "open_contract_draft", "", "injected", injected); apperror.CodeOf(err) != "backend.validation.unknown_field" {
		t.Fatalf("injected reference: %v", err)
	}
	other := p
	other.buyer = p.actorFor("tenant-other", "buyer", p.buyer.UserID)
	if _, err := other.contract(other.buyer, "as_of", "hidden", contractQuery(lastOld)); apperror.CodeOf(err) != "purchase.contract_unavailable" {
		t.Fatalf("tenant read another's contract: %v", err)
	}
	otherID := other.publishContract("first", first)
	if otherID == id {
		t.Fatal("tenants shared a version")
	}
	order := other.purchaseID(other.apply("open_contract_draft", "", "other-order", contractDraft(lastOld)))
	other.assertContract(order, otherID)
	if len(p.rows("purchase")) != 0 || len(p.rows("purchase_contract")) != 3 {
		t.Fatal("cross-scope data leak or invalid write")
	}
}

func TestPurchaseContractConcurrentPublication(t *testing.T) {
	p := purchases(t, nil)
	admin := p.actor("contract_admin", "publisher")
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 4)
	for i := range 4 {
		wg.Go(func() {
			<-start
			key := fmt.Sprintf("version-%d", i)
			_, err := p.contract(admin, "publish", key, contractInput(key, contractStart, contractEnd))
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for err := range results {
		if err == nil {
			winners++
		} else if apperror.CodeOf(err) != "backend.policy.temporal_exclusion" {
			t.Fatalf("unexpected conflict: %s %v", apperror.CodeOf(err), err)
		}
	}
	if winners != 1 || len(p.rows("purchase_contract")) != 1 {
		t.Fatalf("published %d overlapping versions", winners)
	}
}
