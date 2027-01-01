package transport_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	"github.com/domainry/domainry-runtime/runtime/application/dispatch"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/transport"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordhttp "github.com/domainry/domainry-runtime/runtime/transport/http/records"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

type mutationReceipt struct {
	ID string `json:"id"`
}

func transactionMutationAction[T any](t *testing.T, d runtimeext.HandlerDescriptor, plan func(runtimeext.ExecutionIdentity, T) runtimeext.RecordMutation) runtimeext.BusinessHandler {
	t.Helper()
	d.HandlerRevision = "1"
	d.InputType = runtimeext.TypeIdentity[T]()
	d.OutputType = runtimeext.TypeIdentity[mutationReceipt]()
	d.PayloadFields = runtimeext.TypedPayloadFields[T]()
	h, err := runtimeext.NewTypedBusinessHandler(d, func(exec runtimeext.ActionExecution) (runtimeext.ActionExecution, error) {
		return exec, nil
	}, func(ctx context.Context, exec runtimeext.ActionExecution, in T) (mutationReceipt, error) {
		r, err := exec.ApplyRecordMutation(ctx, plan(exec.Identity(), in))
		if err != nil {
			return mutationReceipt{}, err
		}
		return mutationReceipt{ID: r.Record.ID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

type transactionProject struct {
	app        composition.RuntimeApplications
	metadata   metadatasdk.DefinitionStore
	object     string
	creator    principalmodel.Principal
	operator   principalmodel.Principal
	restricted principalmodel.Principal
	incomplete principalmodel.Principal
}

func transactionContext(t *testing.T) context.Context {
	return requestcontext.WithTenantID(t.Context(), "tenant-primary")
}

func newTransactionProject(t *testing.T, model, object string, ext runtimeext.ProjectExtensions, operations ...string) transactionProject {
	t.Helper()
	definitions := slices.Clone(ext.Definitions.Schedules)
	permissions := []string{object + ".read"}
	for _, op := range operations {
		action := object + "." + op
		permissions = append(permissions, action)
		// Use the authored bindings for all valid jobs. Inject record-only
		// targets below the publication boundary to exercise dispatch denial.
		for _, handler := range ext.BusinessHandlers {
			d := handler.Descriptor()
			if d.ActionKey == action && d.Kind == runtimeext.HandlerKindRecordOperation {
				definitions = append(definitions, schedulersdk.Definition{Key: op, Target: schedulersdk.TargetRef{
					Owner: "business_action", Operation: action, ObjectKey: object, RunAsRole: "batch_job",
				}})
			}
		}
	}
	userPermissions := slices.Clone(permissions)
	for _, flow := range ext.Definitions.Workflows {
		userPermissions = append(userPermissions, "workflow."+flow.Key+".run")
	}
	fields := []identitysdk.FieldPolicy{{Resource: identitysdk.ResourceType(object), Field: "*", Read: true, Write: true}}
	host := newAdapterHost(t, model, ext, []testkit.IdentityFixtureRole{
		{Key: "creator", Permissions: []string{object + ".create", object + ".read"}, FieldPolicies: fields},
		{Key: "operator", Permissions: userPermissions, FieldPolicies: fields},
		{Key: "batch_job", Audience: "service", AssignmentMode: "system_managed", Permissions: permissions, FieldPolicies: fields},
	}, definitions)
	operator := transactionActor(t, host.identity, "operator")
	// Keep the same subject, role and operation grants. Only the data scope
	// changes. The original records belong to a different user.
	restricted := operator
	bundle := *operator.AccessBundle
	bundle.DataPolicies = slices.Clone(bundle.DataPolicies)
	for i := range bundle.DataPolicies {
		if bundle.DataPolicies[i].Resource == identitysdk.ResourceType(object) {
			bundle.DataPolicies[i].DataScopes = []identitysdk.DataScope{identitysdk.DataScopeOwner}
		}
	}
	bundle.AuthorizationRevision = "owner-only"
	restricted.AuthorizationRevision = string(bundle.AuthorizationRevision)
	restricted.AccessBundle = &bundle
	// A scope label without its SDK predicate must fail validation. Keep
	// that case separate from a valid actor who cannot see a given row.
	incomplete := restricted
	owner := bundle
	owner.DataPolicies = slices.Clone(bundle.DataPolicies)
	for i := range owner.DataPolicies {
		if owner.DataPolicies[i].Resource == identitysdk.ResourceType(object) {
			owner.DataPolicies[i].Predicate = identitysdk.Predicate{
				Fact: "owner_user_id", Operator: identitysdk.OperatorEqual, Value: "$subject.id",
			}
		}
	}
	owner.AuthorizationRevision = "owner-filtered"
	restricted.AuthorizationRevision = string(owner.AuthorizationRevision)
	restricted.AccessBundle = &owner
	return transactionProject{
		app: host.app, object: object, metadata: host.store.Metadata().DefinitionStore(),
		creator: transactionActor(t, host.identity, "creator"), operator: operator, restricted: restricted, incomplete: incomplete,
	}
}

func transactionActor(t *testing.T, identity identitysdk.Binding, role string) principalmodel.Principal {
	t.Helper()
	r, err := identity.Principals().Resolve(transactionContext(t), identitysdk.PrincipalResolutionRequest{SubjectID: identitysdk.SubjectID(role + "-user"), RoleKey: role})
	if err != nil {
		t.Fatal(err)
	}
	return principalmodel.NewPrincipalFromIdentity(r.Principal, "request-"+role)
}

func (p transactionProject) create(t *testing.T, fields map[string]any) string {
	t.Helper()
	row, err := p.app.Records.CreateRecord(transactionContext(t), p.object, fields, p.creator)
	if err != nil {
		t.Fatal(err)
	}
	return row.RecordID
}

func (p transactionProject) read(t *testing.T, id string) recordmodel.Record {
	t.Helper()
	row, err := p.app.Records.GetRecord(transactionContext(t), p.object, id, p.creator)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (p transactionProject) deleteHTTP(t *testing.T, actor principalmodel.Principal, id, version, key string, replay bool) error {
	t.Helper()
	var failure error
	mux := http.NewServeMux()
	recordhttp.NewRecordsHandler(recordhttp.RecordsDependencies{
		Queries:           p.app.Records,
		Principal:         func(*http.Request) principalmodel.Principal { return actor },
		WriteServiceError: func(_ http.ResponseWriter, _ *http.Request, err error) { failure = err },
	}).RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(transactionContext(t), http.MethodDelete, "/records/"+p.object+"/items/"+id, nil)
	req.Header.Set("If-Match", fmt.Sprintf("%q", version))
	req.Header.Set("Idempotency-Key", key)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Body.Len() != 0 || (failure == nil && res.Code != http.StatusNoContent) || (res.Header().Get("Idempotency-Replayed") == "true") != replay {
		t.Fatalf("unexpected DELETE response: %d %+v %v", res.Code, res.Header(), failure)
	}
	return failure
}

func (p transactionProject) schedule(t *testing.T, op, key string, input map[string]any) (dispatch.ExecutionReceipt, error) {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return p.app.TargetExecutions.Execute(transactionContext(t), dispatch.ExecutionRequest{
		ExecutionID: key, IdempotencyKey: key, DefinitionKey: op,
		Target: dispatch.Target{Owner: "business_action", ObjectKey: p.object, Operation: p.object + "." + op, RunAsRole: "batch_job", Payload: payload},
	})
}

func (p transactionProject) revokeSchedules(t *testing.T) {
	t.Helper()
	if _, err := p.app.Workflows.ReplaceManagedWorkloadBindings(nil); err != nil {
		t.Fatal(err)
	}
	if err := p.app.Workflows.SynchronizeManagedWorkloadBindings(transactionContext(t)); err != nil {
		t.Fatal(err)
	}
}

func (p transactionProject) workflow(t *testing.T, actor principalmodel.Principal, flow, key string, payload map[string]any, denial string) string {
	t.Helper()
	actor.RequestID = "flow-" + key
	result, err := p.app.Workflows.RunWorkflowWithKey(transactionContext(t), flow, payload, key, actor)
	if err != nil {
		t.Fatalf("run %s: %s %v", flow, apperror.CodeOf(err), err)
	}
	e := result.Execution
	if e.ExecutionID == "" || e.ActorID != actor.UserID || e.LastError != denial ||
		(denial == "" && e.Status != "completed") || (denial != "" && (e.Status != "dead_letter" || e.NodeID != "file")) {
		t.Fatalf("workflow %s expected %q, got status=%q actor=%q node=%q error=%q", flow, denial, e.Status, e.ActorID, e.NodeID, e.LastError)
	}
	return e.ExecutionID
}

func (p transactionProject) invoke(t *testing.T, actor principalmodel.Principal, entry, op, id, key string, input map[string]any) (map[string]any, error) {
	t.Helper()
	ctx := transactionContext(t)
	action := p.object + "." + op
	actor.RequestID = entry + "-" + key
	switch entry {
	case "agent":
		agent := transport.NewAgentActionAdapterForTest(p.app.Actions)
		got, err := agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{
			Principal: actor, ObjectKey: p.object, ActionKey: action, RecordID: id, Input: input, IdempotencyKey: key, RequestID: actor.RequestID,
		})
		record, _ := got.Record.(*actionmodel.ActionResult)
		object, _ := got.Object.(*actionmodel.ActionObjectResult)
		if err != nil {
			if record != nil || object != nil {
				t.Fatal("agent returned a result with a rejected request")
			}
			return nil, err
		}
		if id == "" && object != nil {
			return object.Output, nil
		}
		if id != "" && record != nil && record.RecordID == id {
			return record.Output, nil
		}
		t.Fatalf("agent returned an unexpected target for %s", action)
	case "http":
		path := p.object
		if id != "" {
			path += "/items/" + id
		}
		raw, err := postAction(ctx, p.app, actor, path+"/actions/"+action, key, input)
		if err != nil {
			if len(raw) != 0 {
				t.Fatal("HTTP leaked a receipt for a denied request")
			}
			return nil, err
		}
		var result struct {
			Output map[string]any `json:"output"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result.Output, nil
	default:
		t.Fatalf("unknown entry %s", entry)
	}
	return nil, nil
}

func (p transactionProject) objectActionReceipt(t *testing.T, entry, operation, key string, in map[string]any, want string) string {
	t.Helper()
	if entry == "workflow" {
		return p.workflow(t, p.operator, operation, key, in, want)
	}
	var id string
	var err error
	if entry == "scheduler" {
		receipt, failure := p.schedule(t, operation, key, in)
		id, err = receipt.ID, failure
	} else {
		out, failure := p.invoke(t, p.operator, entry, operation, "", key, in)
		id, _ = out["id"].(string)
		err = failure
	}
	if (err != nil && apperror.CodeOf(err) != want) || (err == nil) != (want == "") || (id != "") != (want == "") {
		t.Fatalf("%s expected %q, got %s %v receipt %q", key, want, apperror.CodeOf(err), err, id)
	}
	return id
}

func transactionWorkflow(key, object, action string, record bool, fields ...string) schema.WorkflowSchema {
	node := schema.WorkflowBusinessActionNodeContract{ObjectKey: object, ActionKey: object + "." + action, OnError: "fail", Input: map[string]any{}}
	if record {
		node.RecordID = "$payload.target"
	}
	for _, key := range fields {
		node.Input[key] = "$payload." + key
	}
	return manualActionWorkflow(key, node)
}
