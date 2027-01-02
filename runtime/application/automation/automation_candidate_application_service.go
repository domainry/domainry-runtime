package automation

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	automationcontract "github.com/domainry/domainry-runtime/runtime/domain/automation/contract"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	automationprojection "github.com/domainry/domainry-runtime/runtime/domain/automation/projection"
	automationvalidation "github.com/domainry/domainry-runtime/runtime/domain/automation/validation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

// Candidates are request-local. Resolve references against this principal's
// visible schema and tenant connections, never the installation catalog.
func (s *AutomationApplicationService) validateCandidate(ctx context.Context, rule automationmodel.AutomationRuleSchema, principal principalmodel.Principal) error {
	schema := s.schema(ctx, principal)
	catalog := automationvalidation.AutomationDefinitionCatalog{
		Objects: schema.Objects, Actions: schema.Actions, Workflows: schema.Workflows, Connectors: schema.Integrations.Connectors,
	}
	connections, err := s.management.dependencies.ListConnections(ctx, automationTenantID(principal))
	if err != nil {
		return managementError(apperror.KindInternal, "backend.internal", err)
	}
	catalog.Connections = connections
	return (automationvalidation.AutomationDefinitionValidator{Catalog: catalog}).Validate(ctx, rule)
}

func (s *AutomationApplicationService) ValidateCandidate(ctx context.Context, rule automationmodel.AutomationRuleSchema, principal principalmodel.Principal) error {
	if err := automationAuthorizeEndpoint(principal, "POST /automation/validate"); err != nil {
		return err
	}
	return s.validateCandidate(ctx, rule, principal)
}

func (s *AutomationApplicationService) SimulateCandidate(ctx context.Context, rule automationmodel.AutomationRuleSchema, request automationcontract.AutomationSimulationRequest, principal principalmodel.Principal) (automationprojection.AutomationSimulationResult, error) {
	if err := automationAuthorizeEndpoint(principal, "POST /automation/simulate"); err != nil {
		return automationprojection.AutomationSimulationResult{}, err
	}
	if err := s.validateCandidate(ctx, rule, principal); err != nil {
		return automationprojection.AutomationSimulationResult{}, err
	}
	return s.management.simulateValidatedRule(ctx, rule, request, principal)
}
