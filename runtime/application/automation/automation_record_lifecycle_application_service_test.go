package automation

import (
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	automationdomain "github.com/domainry/domainry-runtime/runtime/domain/automation/service"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func TestAutomationAfterOutboxUsesStableRequiredDedupIdentity(t *testing.T) {
	rules := []automationmodel.AutomationRuleSchema{{
		Key: "proposal_after_create", ObjectKey: "proposal", Enabled: true,
		Trigger:      automationmodel.AutomationTriggerSchema{Phase: "after", Operation: "create"},
		Instructions: []automationmodel.AutomationInstructionSchema{{Key: "audit", Type: "emit_event"}},
	}}
	record := recordmodel.Record{RecordID: "proposal-1", Data: map[string]any{"status": "pending"}, CreatedAt: "2026-07-19T00:00:00Z", UpdatedAt: "2026-07-19T00:00:00Z"}
	principal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{UserID: "operator"}, RequestID: "request-1"}, accessfixture.Bundle{Key: "operator"})
	first := AutomationAfterOutbox(rules, definitionmodel.ObjectSchema{Key: "proposal"}, "create", nil, record, principal, "tenant-primary")
	second := AutomationAfterOutbox(rules, definitionmodel.ObjectSchema{Key: "proposal"}, "create", nil, record, principal, "tenant-primary")
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("outbox counts=%d/%d, want 1/1", len(first), len(second))
	}
	if first[0].DedupKey == "" || first[0].DedupKey != first[0].MessageID || first[0].DedupKey != second[0].DedupKey {
		t.Fatalf("automation outbox identity is not stable: first=%#v second=%#v", first[0], second[0])
	}
}

func TestAutomationAfterOutboxPersistsIdentityAndCausationChain(t *testing.T) {
	rules := []automationmodel.AutomationRuleSchema{{Key: "after", ObjectKey: "order", Enabled: true, Trigger: automationmodel.AutomationTriggerSchema{Phase: "after", Operation: "update"}}}
	principal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant", UserID: "user"}, RequestID: "request", CausationID: "action", AutomationDepth: 2, VisitedRuleKeys: []string{"first"}}, accessfixture.Bundle{Key: "operator"})
	messages := AutomationAfterOutbox(rules, definitionmodel.ObjectSchema{Key: "order"}, "update", nil, recordmodel.Record{RecordID: "record", UpdatedAt: "v2", Data: map[string]any{"status": "ready"}}, principal, "tenant")
	if len(messages) != 1 {
		t.Fatalf("messages=%#v", messages)
	}
	event := automationdomain.LifecycleEventFromPayload(messages[0].Payload)
	if event.Rule.Key != "after" || !event.Rule.Enabled || event.Rule.Trigger.Phase != "after" {
		t.Fatalf("rule snapshot=%#v", event.Rule)
	}
	if event.IdentityPolicy != "revalidate_initiator" || event.CausationID != "action" || event.AutomationDepth != 2 || len(event.VisitedRuleKeys) != 1 || event.VisitedRuleKeys[0] != "first" {
		t.Fatalf("event=%#v", event)
	}
}

func TestAutomationAfterOutboxMatchesBothEndpointsOfDeclaredTransition(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "purchase", StateMachineField: "phase"}
	before := map[string]any{"status": "returned", "phase": "draft", "amount": "42.00"}
	record := recordmodel.Record{RecordID: "p1", Data: map[string]any{"phase": "approved", "status": "closed", "amount": "42.00"}}
	for _, tc := range []struct {
		name, from, to string
		changed        []string
		want           int
	}{
		{"exact", "draft", "approved", nil, 1},
		{"from only", "draft", "", nil, 1},
		{"to only", "", "approved", nil, 1},
		{"any", "", "", nil, 1},
		{"wrong origin", "returned", "approved", nil, 0},
		{"wrong target", "draft", "closed", nil, 0},
		{"wrong field", "returned", "closed", nil, 0},
		{"unchanged amount", "draft", "approved", []string{"amount"}, 0},
		{"changed phase", "draft", "approved", []string{"phase"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := []automationmodel.AutomationRuleSchema{{Key: "notify", Enabled: true, ObjectKey: object.Key, Trigger: automationmodel.AutomationTriggerSchema{
				Phase: "after", Operation: "transition", FromState: tc.from, ToState: tc.to, ChangedFields: tc.changed,
			}}}
			messages := AutomationAfterOutbox(rules, object, "transition", before, record, principalmodel.Principal{}, "tenant")
			if len(messages) != tc.want {
				t.Fatalf("matched %d rules, want %d", len(messages), tc.want)
			}
			if n := len(AutomationAfterOutbox(rules, object, "transition", record.Data, record, principalmodel.Principal{}, "tenant")); n != 0 {
				t.Fatal("unchanged state emitted a transition")
			}
		})
	}
}
