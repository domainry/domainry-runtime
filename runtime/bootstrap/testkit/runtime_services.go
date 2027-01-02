package testkit

import (
	"context"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	profilebindingmodel "github.com/domainry/domainry-runtime/runtime/domain/profilebinding/model"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	appschemarepository "github.com/domainry/domainry-runtime/runtime/domain/appschema/repository"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

// RuntimeServicesConfig is the typed fixture contract for cross-package Runtime
// tests. Store is only a test convenience: NewRuntimeServices expands it into
// focused owner stores before entering the production composition root.
type RuntimeServicesConfig struct {
	RecordNotificationCompiler func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	ValidateFileReferences     func(context.Context, definitionmodel.ObjectSchema, map[string]any, principalmodel.Principal) error
	ProjectExtensions          *runtimeext.ProjectExtensionRegistry
	InstallationTenantID       string
	ProjectKey                 string
	// RuntimeInstanceID is the deployment-owned scope used by optional
	// BusinessResource references. The fixture supplies a stable local value
	// when callers do not override it so project tests exercise the same
	// non-empty contract as a real Runtime deployment.
	RuntimeInstanceID           string
	IdentityAudience            string
	KnowledgeFiles              composition.KnowledgeFileStore
	SchemaVersion               string
	Name                        string
	Objects                     []definitionmodel.ObjectSchema
	Actions                     []definitionmodel.ActionSchema
	Workflows                   []definitionmodel.WorkflowSchema
	AutomationRules             []automationmodel.AutomationRuleSchema
	Dictionaries                []appschemamodel.DictionarySchema
	Integrations                connectormodel.IntegrationSchema
	Reports                     []reportmodel.ReportSchema
	ReadQueries                 []runtimeext.ReadQueryDefinition
	Skills                      []agentsdk.SkillSchema
	Agents                      []agentsdk.AgentSchema
	IdentityProfileExtensions   []profilebindingmodel.Binding
	Store                       *database.RuntimeStore
	ApplicationSchemaRepository appschemarepository.ApplicationSchemaRepository
	WorkflowWorker              workflowcontract.WorkflowWorkerStore
	WorkflowProcesses           workflowcontract.WorkflowProcessStore
	WorkflowDefinitions         workflowcontract.WorkflowDefinitionStore
	WorkflowDecisions           workflowcontract.WorkflowDecisionStore
	IdentityProjection          identitysdk.Projection
	IdentityPrincipals          identitysdk.PrincipalResolver
	DataExchange                dataexchange.Binding
	DataExchangeProviders       *recordapplication.DataExchangeProviders
}
