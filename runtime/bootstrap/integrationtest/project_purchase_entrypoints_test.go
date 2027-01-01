package integrationtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordhttp "github.com/domainry/domainry-runtime/runtime/transport/http/records"
)

// Supply the authenticated principal at the same boundary as the dictionary
// HTTP fixture. URL dispatch, payload decoding, authorization, Action handling,
// data policies, transaction and persistence remain active.
func (p purchaseFixture) post(actor principalmodel.Principal, path, key string, data map[string]any, want int) string {
	p.t.Helper()
	return p.postRecord(actor, "purchase", path, key, data, want)
}

func (p purchaseFixture) postRecord(actor principalmodel.Principal, object, path, key string, data map[string]any, want int) string {
	p.t.Helper()
	mux := http.NewServeMux()
	handler := recordhttp.NewRecordsHandler(recordhttp.RecordsDependencies{
		Actions: p.app.Actions, Queries: p.app.Records, Principal: func(*http.Request) principalmodel.Principal { return actor },
		DecodeJSON: func(_ http.ResponseWriter, r *http.Request, body any) bool {
			if err := json.NewDecoder(r.Body).Decode(body); err != nil {
				p.t.Fatal(err)
			}
			return true
		},
		WriteJSON: func(w http.ResponseWriter, status int, value any) {
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(value); err != nil {
				p.t.Fatal(err)
			}
		},
		WriteServiceError: func(w http.ResponseWriter, _ *http.Request, err error) {
			status := map[apperror.ErrorKind]int{apperror.KindForbidden: 403, apperror.KindBadRequest: 400, apperror.KindConflict: 409}[apperror.KindOf(err)]
			if status == 0 {
				p.t.Fatalf("unexpected HTTP error: %s %v", apperror.CodeOf(err), err)
			}
			http.Error(w, apperror.CodeOf(err), status)
		},
	})
	handler.RegisterRoutes(mux)
	body, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		p.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/records/"+object+"/"+path, strings.NewReader(string(body)))
	req.Header.Set("Idempotency-Key", key)
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	if resp.Code != want {
		p.t.Fatalf("POST %s as %s: got %d expected %d, %s", path, actor.RoleKey, resp.Code, want, resp.Body.String())
	}
	return strings.TrimSpace(resp.Body.String())
}

func TestPurchaseApprovalHTTP(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	input := purchaseInput()
	input["lines"].([]any)[1] = lineItem("SSD", 1, 499701)
	input["status"] = "approved"
	if got := p.post(p.buyer, "actions/purchase.open_draft", "pre-approved", input, 400); got != "backend.validation.unknown_field" {
		t.Fatal(got)
	}
	delete(input, "status")
	var id string
	for range 2 {
		raw := p.post(p.buyer, "actions/purchase.open_draft", "http-open", input, 200)
		var receipt struct {
			Output struct {
				ID string `json:"id"`
			} `json:"output"`
		}
		if err := json.Unmarshal([]byte(raw), &receipt); err != nil || receipt.Output.ID == "" || id != "" && receipt.Output.ID != id {
			t.Fatalf("HTTP receipt: %s", raw)
		}
		id = receipt.Output.ID
	}
	if len(p.rows("purchase")) != 1 || len(p.rows("purchase_line")) != 2 {
		t.Fatal("duplicate HTTP order")
	}
	path := "items/" + id + "/actions/purchase."
	p.post(p.buyer, path+"submit", "http-submit", purchaseRevision(1), 200)
	p.terms(id, "pending_manager", 2, 1, 500000, 500001)
	direct := p.post(p.buyer, path+"approve", "http-direct", purchaseRevision(2), 403)
	self := p.post(p.actor("manager", p.buyer.UserID), path+"approve", "http-self", purchaseRevision(2), 403)
	if direct != "backend.action.permission_denied" || self != "purchase.self_approval" {
		t.Fatalf("approval errors: %s %s", direct, self)
	}
	unchanged := p.terms(id, "pending_manager", 2, 1, 500000, 500001)
	purchaseObservation(t, "T2-N1", map[string]any{
		"direct_error": direct, "self_error": self, "status": unchanged.Data["status"],
		"revision": unchanged.Data["revision"], "decision_count": len(p.rows("purchase_decision")),
	})
	if len(p.rows("purchase_decision")) != 1 {
		t.Fatal("forbidden request created approval")
	}
	for range 2 {
		p.post(p.actor("manager", "other"), path+"approve", "http-approve", purchaseRevision(2), 200)
	}
	p.terms(id, "approved", 3, 1, 500000, 500001)
	if len(p.rows("purchase_decision")) != 2 {
		t.Fatal("duplicate approval log")
	}
}

func TestPurchaseApprovalEntryPoints(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	// Even an import-capable principal cannot insert a pre-approved order.
	csv := []byte("supplier,applicant,status,revision,line_count,total_cents\nA,buyer-user,approved,1,1,500001\n")
	preview, err := p.app.Records.PreviewImport(t.Context(), "purchase", csv, p.user)
	if err != nil || preview.CanApply || len(preview.Rows) != 1 || len(preview.Rows[0].Issues) != 1 || preview.Rows[0].Issues[0].Code != "backend.transition.initial_state_required" {
		t.Fatalf("preview: %v %+v", err, preview)
	}
	if _, err := p.app.Records.ApplyImport(t.Context(), "purchase", csv, p.user); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("invalid import: %v", err)
	}
	if _, err := p.app.Records.ApplyImport(t.Context(), "purchase", csv, p.buyer); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("buyer import: %v", err)
	}
	if len(p.rows("purchase")) != 0 {
		t.Fatal("import bypassed draft state")
	}
	id := p.openAmount("normal", 500001)
	if err := p.update("purchase", id, map[string]any{"status": "approved"}); apperror.CodeOf(err) != "backend.transition.invalid_transition" {
		t.Fatalf("raw update: %v", err)
	}
	if got := p.post(p.actor("manager", "manager"), "items/"+id+"/actions/purchase.approve", "draft-approve", purchaseRevision(1), 403); got != "purchase.wrong_approver" {
		t.Fatal(got)
	}
	for _, source := range []actionmodel.ActionSource{actionmodel.ActionSourceAgent, actionmodel.ActionSourceScheduler, actionmodel.ActionSourceWorkflow} {
		_, err := p.app.Actions.Invoke(t.Context(), source, actionmodel.ActionInvocation{ObjectKey: "purchase", ActionKey: "purchase.approve", RecordID: id, Input: purchaseRevision(1), Principal: p.actor("manager", "manager"), IdempotencyKey: "draft-" + string(source)})
		if apperror.CodeOf(err) != "purchase.wrong_approver" {
			t.Fatalf("%s approved draft: %s %v", source, apperror.CodeOf(err), err)
		}
	}
	// The scheduler adapter supplies only object-level input, never a record ID.
	// A record action cannot be promoted to an object action by the payload.
	if _, err := p.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceScheduler, actionmodel.ActionInvocation{ObjectKey: "purchase", ActionKey: "purchase.approve", Input: map[string]any{"revision": 1, "record_id": id}, Principal: p.actor("manager", "manager"), IdempotencyKey: "object-only"}); err == nil {
		t.Fatal("scheduler payload supplied the target")
	}
	if len(p.rows("purchase_decision")) != 0 {
		t.Fatal("approval bypassed submission")
	}
	p.apply("submit", id, "submit", purchaseRevision(1))
	if err := p.update("purchase", id, map[string]any{"status": "approved"}); apperror.CodeOf(err) != "backend.transition.action_required" {
		t.Fatalf("approval without action: %v", err)
	}
	if err := p.update("purchase", id, map[string]any{"total_cents": 1}); apperror.CodeOf(err) != "backend.policy.immutable_after_status" {
		t.Fatalf("changed frozen amount: %v", err)
	}
	p.terms(id, "pending_manager", 2, 1, 500000, 500001)
	if len(p.rows("purchase_decision")) != 1 {
		t.Fatal("invalid approval wrote history")
	}
	// A legitimate workflow invocation must still pass the same checks.
	_, err = p.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceWorkflow, actionmodel.ActionInvocation{ObjectKey: "purchase", ActionKey: "purchase.approve", RecordID: id, Input: purchaseRevision(2), Principal: p.actor("manager", "other"), IdempotencyKey: "workflow-approval"})
	if err != nil {
		t.Fatal(err)
	}
	p.terms(id, "approved", 3, 1, 500000, 500001)
	if _, err := p.invoke(p.buyer, "amend_draft", id, "after-approval", map[string]any{"revision": 3, "changes": map[string]any{"add": []any{lineItem("C", 1, 1)}}}); apperror.CodeOf(err) != "purchase.not_draft" {
		t.Fatal(err)
	}
	if len(p.rows("purchase_decision")) != 2 || len(p.lines(id)) != 2 {
		t.Fatal("approved purchase modified")
	}

}
