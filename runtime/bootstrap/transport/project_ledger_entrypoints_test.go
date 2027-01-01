package transport_test

import (
	"fmt"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestLedgerEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			// Scheduler only returns an execution receipt. Observe the actual
			// principal and the committed stream from inside the replay handler.
			var actor string
			var replay runtimeext.LedgerReplayResult
			var calls int
			p := collections(t, func(user string, got runtimeext.LedgerReplayResult) {
				actor, replay = user, got
				calls++
			})
			id := p.invoice(t, 1, 10)
			wantActor := p.operator.UserID
			switch entry {
			case "scheduler":
				// A scheduled object operation cannot select an account to post to.
				if r, err := p.schedule(t, "collect", "injected", map[string]any{"record_id": id, "source": "forged"}); apperror.CodeOf(err) != "backend.action.object_action_required" || r.ID != "" {
					t.Fatalf("scheduled posting: %s %v %+v", apperror.CodeOf(err), err, r)
				}
				if _, err := p.invoke(t, p.operator, "agent", "collect", id, "pay", map[string]any{"source": "p1"}); err != nil {
					t.Fatal(err)
				}
				wantActor = string(identitysdk.WorkflowWorkloadSubjectID("scheduler:reconcile"))
				r, err := p.schedule(t, "reconcile", "review", map[string]any{})
				if err != nil || r.Owner != "business_action" || r.ID == "" {
					t.Fatalf("scheduled reconciliation: %s %v %+v", apperror.CodeOf(err), err, r)
				}
				if again, err := p.schedule(t, "reconcile", "review", map[string]any{}); err != nil || again != r {
					t.Fatalf("scheduled replay: %v %+v", err, again)
				}
				p.revokeSchedules(t)
				for _, key := range []string{"review", "new-review"} {
					if r, err := p.schedule(t, "reconcile", key, map[string]any{}); apperror.CodeOf(err) != "backend.workload.release_not_active" || r.ID != "" {
						t.Fatalf("revoked reconciliation: %s %v %+v", apperror.CodeOf(err), err, r)
					}
				}
			case "workflow":
				input := map[string]any{"target": id, "source": "p1", "initiating_user_id": "other"}
				first := p.workflow(t, p.operator, "receive", "pay", input, "")
				if got := p.workflow(t, p.operator, "receive", "pay", input, ""); got != first {
					t.Fatal("duplicate payment process")
				}
				p.workflow(t, p.incomplete, "receive", "invalid", map[string]any{"target": id, "source": "p2"}, "auth.permission_denied")
				p.workflow(t, p.restricted, "receive", "no-post", map[string]any{"target": id, "source": "p2"}, "backend.record.not_found")
				p.workflow(t, p.operator, "check_payments", "review", nil, "")
				p.workflow(t, p.incomplete, "check_payments", "invalid-scope", nil, "auth.permission_denied")
				p.workflow(t, p.restricted, "check_payments", "limited", nil, "backend.ledger.grant_denied")
			default:
				var receipt string
				for i := range 2 {
					out, err := p.invoke(t, p.operator, entry, "collect", id, "pay", map[string]any{"source": "p1"})
					ref, _ := out["entry_id"].(string)
					if err != nil || ref == "" || (i == 1 && receipt != ref) {
						t.Fatalf("payment: %s %v %v", apperror.CodeOf(err), err, out)
					}
					receipt = ref
				}
				for range 2 {
					out, err := p.invoke(t, p.operator, entry, "reconcile", "", "review", map[string]any{})
					if err != nil || fmt.Sprint(out["entries"]) != "1" || out["last_hash"] != replay.LastHash {
						t.Fatalf("reconciliation: %s %v %v", apperror.CodeOf(err), err, out)
					}
				}
				for _, prefix := range []string{"", "new-"} {
					want := "backend.action.receipt_read_denied"
					if prefix != "" {
						want = "backend.record.not_found"
					}
					if _, err := p.invoke(t, p.incomplete, entry, "collect", id, prefix+"pay", map[string]any{"source": "p1"}); apperror.KindOf(err) != apperror.KindForbidden {
						t.Fatalf("invalid scope: %s %v", apperror.CodeOf(err), err)
					}
					if _, err := p.invoke(t, p.restricted, entry, "collect", id, prefix+"pay", map[string]any{"source": "p1"}); apperror.CodeOf(err) != want {
						t.Fatalf("restricted payment: %s %v", apperror.CodeOf(err), err)
					}
					if _, err := p.invoke(t, p.restricted, entry, "reconcile", "", prefix+"review", map[string]any{}); apperror.KindOf(err) != apperror.KindForbidden {
						t.Fatalf("restricted replay: %s %v", apperror.CodeOf(err), err)
					}
				}
			}
			if calls != 1 || actor != wantActor || replay.Entries != 1 || replay.LastHash == "" || len(replay.Balances) != 1 ||
				replay.Balances[0].AccountID != id || replay.Balances[0].Amount != "17.20" {
				t.Fatalf("replay count=%d actor=%q stream=%+v", calls, actor, replay)
			}
		})
	}
}
