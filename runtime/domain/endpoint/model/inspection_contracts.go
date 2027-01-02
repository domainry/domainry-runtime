package endpointmodel

import "maps"

// CompiledEndpointContracts is the inventory shared by the HTTP router and
// Identity. Keep the generated inventory immutable when composing read models.
var CompiledEndpointContracts = compiledEndpointContracts()

func compiledEndpointContracts() map[string]RuntimeEndpointContractV1 {
	result := maps.Clone(EndpointContracts)
	for _, item := range []struct{ route, owner, operation, useCase string }{
		{"GET /authoring/snapshot", "businesssystem", "business_system_snapshot", "businessSystemSnapshot"},
		{"GET /references", "businessreferences", "business_reference_graph", "businessReferenceGraph"},
		{"GET /references/{resourceType}/{resourceKey}/impact", "businessreferences", "business_reference_impact", "businessReferenceImpact"},
		{"POST /workflow/definitions/{workflowKey}/validate", "workflows", "validate_workflow_definition", "validateWorkflowDefinition"},
		{"POST /workflow/definitions/{workflowKey}/simulate", "workflows", "simulate_workflow", "simulateWorkflow"},
		{"POST /automation/validate", "automation", "validate_automation_rule", "validateAutomationRule"},
		{"POST /automation/simulate", "automation", "simulate_rule_candidate", "simulateRuleCandidate"},
	} {
		if _, exists := result[item.route]; exists {
			panic("duplicate Runtime inspection route " + item.route)
		}
		action := "runtime." + item.owner + "." + item.operation
		result[item.route] = RuntimeEndpointContractV1{
			ContractVersion: ContractVersion, EndpointIdentity: item.route, ActionKey: action,
			SourceOwner: item.owner, ApplicationUseCase: item.useCase,
			ListenerExposures:   []ListenerExposure{ListenerExposureManagement, ListenerExposureOps},
			RequiredPermissions: []string{action}, PermissionPolicyRef: "static_permission:" + action,
			EffectClass: EndpointEffectRead, HighRiskPolicy: HighRiskActionNone,
			IdempotencyDecision: "not_applicable", AuditClass: "owner_read_audit_policy",
		}
	}
	return result
}
