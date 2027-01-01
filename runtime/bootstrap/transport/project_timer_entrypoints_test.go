package transport_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

func TestRecordTimerEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			ext := quoteproject.Extensions()
			ext.Definitions.Workflows = []schema.WorkflowSchema{
				transactionWorkflow("deadline", "quote", "schedule", true, "due"),
				transactionWorkflow("withdraw", "quote", "cancel", true, "timer_id", "revision"),
			}
			p := newTransactionProject(t, quoteproject.Model, "quote", ext, "schedule", "cancel")
			id := p.create(t, map[string]any{"status": "draft"})
			due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
			input := map[string]any{"due": due.Format(time.RFC3339Nano)}
			runWorker := func(want int) {
				t.Helper()
				scope := principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "test quote expiration")
				done, err := p.app.RecordTimers.ProcessDueRecordTimers(transactionContext(t), p.creator.TenantID, due, 10, scope)
				if err != nil || done != want {
					t.Fatalf("expected %d completions, got %d: %s %v", want, done, apperror.CodeOf(err), err)
				}
			}
			switch entry {
			case "scheduler":
				// A managed workload cannot manufacture a record target or a timer lease.
				input["record_id"] = id
				if r, err := p.schedule(t, "schedule", "job", input); apperror.CodeOf(err) != "backend.action.object_action_required" || r.ID != "" {
					t.Fatalf("scheduled record operation: %s %v %+v", apperror.CodeOf(err), err, r)
				}
				runWorker(0)
				if row := p.read(t, id); row.Data["status"] != "draft" || row.Data["timer_ref"] != nil {
					t.Fatalf("scheduler wrote a timer: %+v", row.Data)
				}
				return
			case "workflow":
				payload := map[string]any{"target": id, "due": input["due"]}
				first := p.workflow(t, p.operator, "deadline", "set", payload, "")
				if got := p.workflow(t, p.operator, "deadline", "set", payload, ""); got != first {
					t.Fatal("duplicate schedule workflow")
				}
			default:
				var timerID string
				for i := range 2 {
					out, err := p.invoke(t, p.operator, entry, "schedule", id, "set", input)
					ref, _ := out["timer_id"].(string)
					if err != nil || ref == "" || fmt.Sprint(out["revision"]) != "1" || (i == 1 && timerID != ref) {
						t.Fatalf("schedule: %s %v %v", apperror.CodeOf(err), err, out)
					}
					timerID = ref
				}
				if _, err := p.invoke(t, p.restricted, entry, "schedule", id, "set", input); apperror.KindOf(err) != apperror.KindForbidden {
					t.Fatalf("revoked schedule receipt: %s %v", apperror.CodeOf(err), err)
				}
				if _, err := p.invoke(t, p.operator, entry, "fire", id, timerID, nil); apperror.CodeOf(err) != "backend.record_timer.denied" {
					t.Fatalf("unleased fire: %s %v", apperror.CodeOf(err), err)
				}
			}
			open := p.read(t, id)
			ref, _ := open.Data["timer_ref"].(string)
			if open.Data["status"] != "open" || ref == "" || fmt.Sprint(open.Data["revision"]) != "1" {
				t.Fatalf("invalid pending deadline: %+v", open.Data)
			}
			cancel := map[string]any{"timer_id": ref, "revision": 1}
			if entry == "workflow" {
				cancel["target"] = id
				p.workflow(t, p.incomplete, "withdraw", "invalid", cancel, "auth.permission_denied")
				p.workflow(t, p.restricted, "withdraw", "no-access", cancel, "backend.record.not_found")
			} else {
				if _, err := p.invoke(t, p.incomplete, entry, "cancel", id, "invalid", cancel); apperror.KindOf(err) != apperror.KindForbidden {
					t.Fatalf("invalid scope: %s %v", apperror.CodeOf(err), err)
				}
				if _, err := p.invoke(t, p.restricted, entry, "cancel", id, "no-access", cancel); apperror.CodeOf(err) != "backend.record.not_found" {
					t.Fatalf("revoked cancel: %s %v", apperror.CodeOf(err), err)
				}
			}
			runWorker(1)
			runWorker(0)
			if row := p.read(t, id); row.Data["status"] != "expired" || row.Data["timer_ref"] != ref {
				t.Fatalf("original deadline did not fire exactly once: %+v", row.Data)
			}
		})
	}
}
