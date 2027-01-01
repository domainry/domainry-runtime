package transport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	"github.com/domainry/domainry-runtime/runtime/application/dispatch"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/transport"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordhttp "github.com/domainry/domainry-runtime/runtime/transport/http/records"
)

// Authenticate at the handler boundary, leaving the route, request envelope,
// idempotency header, authorization and record transaction in the call path.
func postAction(ctx context.Context, app composition.RuntimeApplications, actor principalmodel.Principal, path, key string, in any) ([]byte, error) {
	var failure error
	mux := http.NewServeMux()
	recordhttp.NewRecordsHandler(recordhttp.RecordsDependencies{
		Actions: app.Actions, Queries: app.Records,
		Principal: func(*http.Request) principalmodel.Principal { return actor },
		DecodeJSON: func(_ http.ResponseWriter, r *http.Request, body any) bool {
			failure = json.NewDecoder(r.Body).Decode(body)
			return failure == nil
		},
		WriteJSON: func(w http.ResponseWriter, status int, value any) {
			w.WriteHeader(status)
			failure = json.NewEncoder(w).Encode(value)
		},
		WriteServiceError: func(_ http.ResponseWriter, _ *http.Request, err error) { failure = err },
	}).RegisterRoutes(mux)
	raw, err := json.Marshal(map[string]any{"data": in})
	if err != nil {
		return nil, err
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/records/"+path, bytes.NewReader(raw))
	req.Header.Set("Idempotency-Key", key)
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	if failure == nil && (resp.Code != http.StatusOK || !json.Valid(resp.Body.Bytes())) {
		return nil, fmt.Errorf("unexpected HTTP response %d: %s", resp.Code, resp.Body)
	}
	return resp.Body.Bytes(), failure
}

func (p *expenseProject) invoke(ctx context.Context, entry, key string, in expenseRequest) error {
	switch entry {
	case "http":
		_, err := postAction(ctx, p.app, p.clerk, "expense/actions/expense.request", key, in)
		return err
	case "action":
		_, err := p.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
			ActionKey: "expense.request", ObjectKey: "expense", Principal: p.clerk, Actor: p.clerk, Input: in.fields(), IdempotencyKey: key,
		})
		return err
	case "agent":
		agent := transport.NewAgentActionAdapterForTest(p.app.Actions)
		_, err := agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{
			ActionKey: "expense.request", ObjectKey: "expense", Principal: p.clerk, Input: in.fields(), IdempotencyKey: key,
		})
		return err
	case "scheduler":
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		_, err = p.app.TargetExecutions.Execute(ctx, dispatch.ExecutionRequest{
			ExecutionID: key, DefinitionKey: "batch", IdempotencyKey: key,
			Target: dispatch.Target{Owner: "business_action", ObjectKey: "expense", Operation: "expense.request", RunAsRole: "expense_job", Payload: raw},
		})
		return err
	default:
		return fmt.Errorf("unknown expense entry %q", entry)
	}
}

func (p *expenseProject) check(t *testing.T, entry, key string, in expenseRequest, want string, replay bool) {
	t.Helper()
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	before := p.staged.Load()
	switch entry {
	case "workflow":
		run, err := p.app.Workflows.RunWorkflowWithKey(ctx, "file_expense", in.fields(), key, p.clerk)
		if err != nil {
			t.Fatalf("workflow start: %s %v", apperror.CodeOf(err), err)
		}
		e := run.Execution
		if e.ProcessID == "" || e.LastError != want || (want == "" && e.Status != "completed") || (want != "" && (e.Status != "dead_letter" || e.NodeID != "file")) {
			t.Fatalf("workflow expected %q, got status=%s node=%s error=%q process=%q", want, e.Status, e.NodeID, e.LastError, e.ProcessID)
		}
	case "import":
		csv := []byte(fmt.Sprintf("claim,amount,ceiling,urgent,reason,accepted\n%s,%s,%s,%t,%s,%t\n", in.Claim, in.Amount, in.Ceiling, in.Urgent, in.Reason, in.Accepted))
		if !replay {
			preview, err := p.app.Records.PreviewImport(ctx, "expense", csv, p.clerk)
			if err != nil || len(preview.Rows) != 1 || preview.CanApply != (want == "") {
				t.Fatalf("preview expected %q: %v %+v", want, err, preview.Rows)
			}
			if issues := preview.Rows[0].Issues; want != "" && (len(issues) != 1 || issues[0].Code != want) {
				t.Fatalf("preview expected %q, got %+v", want, issues)
			}
		}
		_, replayed, err := p.app.Records.ApplyImportIdempotent(ctx, "expense", csv, key, p.clerk)
		if replayed != replay || (want == "" && err != nil) || (want != "" && apperror.CodeOf(err) != "backend.import.invalid_rows") {
			t.Fatalf("apply expected %q replay=%t, got %s %v replay=%t", want, replay, apperror.CodeOf(err), err, replayed)
		}
	default:
		err := p.invoke(ctx, entry, key, in)
		if (err == nil && want != "") || (err != nil && apperror.CodeOf(err) != want) {
			t.Fatalf("expected %q, got %q %v %v", want, apperror.CodeOf(err), err, apperror.ParamsOf(err))
		}
	}
	var writes int64
	if !replay && entry != "import" {
		writes = 1
	}
	if count := p.staged.Load() - before; count != writes {
		t.Fatalf("expected %d staged log writes, got %d", writes, count)
	}
}

func (p *expenseProject) rows(t *testing.T, object, claim string, want int) []recordmodel.Record {
	t.Helper()
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	page, err := p.app.Records.ListRecords(ctx, object, recordmodel.RecordListQuery{Filters: map[string]any{"claim": claim}}, p.clerk)
	if err != nil || len(page.Items) != want {
		t.Fatalf("%s claim=%s expected %d rows, got %d: %v", object, claim, want, len(page.Items), err)
	}
	return page.Items
}

func validExpense(claim string) expenseRequest {
	return expenseRequest{Claim: claim, Amount: "5000.00", Ceiling: "6000.00", Urgent: true, Reason: "travel", Accepted: true}
}

func (p *expenseProject) duplicate(t *testing.T, entry string) {
	t.Helper()
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	in := validExpense(entry + "-duplicate")
	first, err := p.app.Records.CreateRecord(ctx, "expense", in.fields(), p.clerk)
	if err != nil {
		t.Fatal(err)
	}
	const conflict = "backend.unique.conditional"
	if entry == "import" {
		// Only commit can check a live key against concurrent writes. The
		// second row must also roll back the independent first row.
		csv := []byte("claim,amount,ceiling,urgent,reason,accepted\nfree,5,6,true,travel,true\n" + in.Claim + ",5,6,true,travel,true\n")
		if _, _, err := p.app.Records.ApplyImportIdempotent(ctx, "expense", csv, in.Claim, p.clerk); apperror.CodeOf(err) != conflict {
			t.Fatalf("expected import conflict, got %s %v", apperror.CodeOf(err), err)
		}
		p.rows(t, "expense", "free", 0)
	} else {
		p.check(t, entry, in.Claim, in, conflict, false)
	}
	after := p.rows(t, "expense", in.Claim, 1)[0]
	if after.RecordID != first.RecordID || after.Data["reference"] != first.Data["reference"] {
		t.Fatalf("original expense changed: %v", after.Data)
	}
	p.rows(t, "expense_log", in.Claim, 0)
}

func (p *expenseProject) race(t *testing.T) {
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	in := validExpense("same-claim")
	start, results := make(chan struct{}), make(chan error, 2)
	before := p.staged.Load()
	for _, entry := range []string{"agent", "scheduler"} {
		go func() {
			<-start
			results <- p.invoke(ctx, entry, "race-"+entry, in)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	// The loser can observe the committed row during planning, or hit
	// the transactional uniqueness check after both plans have passed.
	code := apperror.CodeOf(b)
	if a != nil || (code != "backend.unique.conditional" && code != "backend.mutation.unique_conflict") || p.staged.Load()-before != 2 {
		t.Fatalf("expected two attempts with one commit, got %v and %v, staged %d", a, b, p.staged.Load()-before)
	}
	p.rows(t, "expense", in.Claim, 1)
	p.rows(t, "expense_log", in.Claim, 1)
}

func (p *expenseProject) restore(t *testing.T) {
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	in := validExpense("reused")
	in.Amount = "5000.01"
	original, err := p.app.Records.CreateRecord(ctx, "expense", in.fields(), p.manager)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.app.Records.DeleteRecord(ctx, "expense", original.RecordID, p.clerk); apperror.CodeOf(err) != "backend.policy.threshold_permission_required" {
		t.Fatalf("expected amount guard on delete: %v", err)
	}
	if err := p.app.Records.DeleteRecord(ctx, "expense", original.RecordID, p.manager); err != nil {
		t.Fatal(err)
	}
	p.check(t, "agent", "replacement", validExpense(in.Claim), "", false)
	if _, err := p.app.Records.RestoreRecord(ctx, "expense", original.RecordID, p.manager); apperror.CodeOf(err) != "backend.unique.conditional" {
		t.Fatalf("expected conflict on restore: %v", err)
	}
	var replacement recordmodel.Record
	for _, row := range p.rows(t, "expense", in.Claim, 2) {
		if row.RecordID == original.RecordID {
			if !row.Deleted || row.Data["status"] != "deleted" {
				t.Fatal("failed restore changed the original")
			}
		} else {
			replacement = row
		}
	}
	if replacement.RecordID == "" || replacement.Deleted || replacement.Data["reference"] == original.Data["reference"] {
		t.Fatal("missing or invalid replacement")
	}
	if err := p.app.Records.DeleteRecord(ctx, "expense", replacement.RecordID, p.manager); err != nil {
		t.Fatal(err)
	}
	restored, err := p.app.Records.RestoreRecord(ctx, "expense", original.RecordID, p.manager)
	if err != nil || restored.Data["status"] != "active" || restored.Data["reference"] != original.Data["reference"] || restored.Data["amount"] != in.Amount {
		t.Fatalf("invalid restored expense: %v %v", restored.Data, err)
	}
}

func TestExpensePolicyEntryPoints(t *testing.T) {
	p := newExpenseProject(t)
	t.Run("competition", p.race)
	t.Run("restore", p.restore)
	for _, entry := range []string{"http", "action", "agent", "scheduler", "workflow", "import"} {
		t.Run(entry, func(t *testing.T) {
			t.Run("unique", func(t *testing.T) { p.duplicate(t, entry) })
			t.Run("replay", func(t *testing.T) {
				in := validExpense(entry)
				p.check(t, entry, entry, in, "", false)
				first := p.rows(t, "expense", entry, 1)[0]
				p.check(t, entry, entry, in, "", true)
				again := p.rows(t, "expense", entry, 1)[0]
				ref, _ := first.Data["reference"].(string)
				if !strings.HasPrefix(ref, "EX") || first.RecordID != again.RecordID || again.Data["reference"] != ref || again.Data["amount"] != "5000.00" {
					t.Fatalf("invalid replay: first=%v again=%v", first.Data, again.Data)
				}
				if entry == "import" {
					p.rows(t, "expense_log", entry, 0)
					return
				}
				actor := p.clerk.UserID
				if entry == "scheduler" {
					actor = string(identitysdk.WorkflowWorkloadSubjectID("scheduler:batch"))
				}
				if got := p.rows(t, "expense_log", entry, 1)[0].Data["actor"]; got != actor {
					t.Fatalf("expected actor %q, got %v", actor, got)
				}
			})
			for _, tc := range []struct {
				name, code string
				change     func(*expenseRequest)
			}{
				{"precision", "backend.decimal.precision_overflow", func(r *expenseRequest) { r.Amount = "10000000000000000.00" }},
				{"required", "backend.policy.required_when", func(r *expenseRequest) { r.Reason = "" }},
				{"budget", "backend.policy.compare_fields", func(r *expenseRequest) { r.Ceiling = "4999.99" }},
				{"positive", "backend.validation.exclusive_min", func(r *expenseRequest) { r.Amount = "0.00" }},
				{"confirmed", "backend.policy.require_true", func(r *expenseRequest) { r.Accepted = false }},
				{"threshold", "backend.policy.threshold_permission_required", func(r *expenseRequest) { r.Amount = "5000.01" }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					in := validExpense(entry + "-" + tc.name)
					tc.change(&in)
					p.check(t, entry, in.Claim, in, tc.code, false)
					p.rows(t, "expense", in.Claim, 0)
					p.rows(t, "expense_log", in.Claim, 0)
				})
			}
		})
	}
}
