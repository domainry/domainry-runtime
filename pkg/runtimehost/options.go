// Package runtimehost owns the public process startup boundary for a
// statically composed Domainry project Runtime.
package runtimehost

import (
	"context"
	agentsdk "github.com/domainry/domainry-agent-sdk"
	auditsdk "github.com/domainry/domainry-audit-sdk"
	"github.com/domainry/domainry-connector-sdk"
	dataexchangesdk "github.com/domainry/domainry-data-exchange-sdk"
	deliverysdk "github.com/domainry/domainry-delivery-sdk"
	"github.com/domainry/domainry-foundation/modulehttp"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityhttpapi "github.com/domainry/domainry-identity-sdk/httpapi"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	knowledgecontract "github.com/domainry/domainry-knowledge-sdk/contract"
	knowledgefiles "github.com/domainry/domainry-knowledge-sdk/files"
	knowledgemodulehost "github.com/domainry/domainry-knowledge-sdk/modulehost"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	notificationsdk "github.com/domainry/domainry-notification-sdk"
	reportsdk "github.com/domainry/domainry-report-sdk"
	reportmodulehost "github.com/domainry/domainry-report-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/codingruntime"
	"github.com/domainry/domainry-runtime/pkg/databasecredential"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	bootstrap "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
	toolsdk "github.com/domainry/domainry-tools-sdk"
)

// KnowledgeAuthorizationBinder is implemented by remote LibraryKnowledge
// adapters that need Runtime's live library and source-record authorization.
type KnowledgeAuthorizationBinder = bootstrap.KnowledgeAuthorizationBinder

// Options is the complete project-owned input to Runtime process composition.
// Project code supplies build identities and extensions, never Runtime
// internal services or infrastructure objects.
type Options struct {
	Identity BuildIdentity
	// DatabasePasswordProvider is deployment-owned and is evaluated before
	// every new physical PostgreSQL connection. Nil keeps the password from
	// DATABASE_DSN. Runtime does not select or import a hosting provider.
	DatabasePasswordProvider databasecredential.PasswordProvider
	// ModelFile is the only handwritten Domainry model input. Runtime decodes
	// it strictly and fails startup when it is absent or invalid.
	ModelFile string
	// IdentityFactory is selected by the project composition root.
	// A module build injects domainry-identity/module.Factory; a SaaS build
	// injects domainry-identity-sdk/remote.Factory. Runtime never selects or
	// switches the deployment topology.
	IdentityFactory identitysdk.Factory
	// IdentityBrowserGatewayFactory creates the same-origin browser session
	// adapter for a SaaS Identity Binding. The SDK owns the protocol and cookie
	// handling; Runtime only mounts the project-selected adapter. Module Identity
	// already owns its browser routes and therefore rejects this option.
	IdentityBrowserGatewayFactory func(identitysdk.Binding) (identityhttpapi.Adapter, error)
	// AuditFactory is selected by the project composition root. Runtime never
	// imports or constructs the source Audit implementation.
	AuditFactory auditsdk.Factory
	// MetadataFactory is selected by the project composition root. The embedded
	// implementation receives Runtime's host database and migration registrar;
	// Runtime never selects the implementation itself.
	MetadataFactory metadatasdk.Factory
	// LifecycleFactory is selected by the project composition root. It is opened
	// only when the project model enables Lifecycle capabilities.
	LifecycleFactory lifecyclesdk.Factory
	// IntegrationFactory optionally selects the source-owned in-process Module
	// or SaaS Binding. Runtime owns only the durable outbound handoff. Nil leaves
	// Integration storage, HTTP and workers uninstalled and is rejected when
	// project definitions declare connector/integration behavior.
	IntegrationFactory integrationsdk.Factory
	// ReportFactory optionally selects the Report Module or SaaS Binding.
	// Report-owned definitions and snapshot state are never assembled inside
	// Runtime. Nil leaves Report module storage, HTTP and application ports
	// uninstalled and is rejected when the project declares Report references.
	ReportFactory reportsdk.Factory
	// KnowledgeFactory selects the source-owned Knowledge Module. Knowledge is
	// a Runtime sibling of Agent; Agent never owns or opens this module.
	KnowledgeFactory knowledgemodulehost.Factory
	// Knowledge is a project-owned, already-scoped retrieval port. It is used
	// only when KnowledgeFactory is nil, which lets a project consume a remote
	// Knowledge service without installing the embedded Knowledge module.
	// Runtime still applies the active Runtime and tenant authority before this
	// port is exposed to Agent tools.
	Knowledge knowledgecontract.Knowledge
	// KnowledgeOptionsFactory assembles deployment-selected storage and provider
	// ports after Runtime has resolved its durable Runtime and Tenant IDs.
	// Runtime supplies Identity and record authorization ports itself.
	// With no KnowledgeFactory, only Options.Knowledge is accepted and it must
	// implement contract.LibraryKnowledge. This installs scoped retrieval for
	// Agent tools without Knowledge storage, management HTTP or document workers.
	// Runtime calls KnowledgeAuthorizationBinder before exposing such an adapter.
	KnowledgeOptionsFactory func(string, string) (knowledgecontract.Options, error)
	// KnowledgeFiles is the independent generic file service used by governed
	// project handlers. Runtime always derives its authority from the active
	// Action and never exposes this raw service to handler code.
	KnowledgeFiles knowledgefiles.Service
	// AnalysisTableSourceFactory is assembled by project code from a Knowledge
	// or data-service public adapter. Runtime supplies the resolved instance ID
	// and consumes only the Report SDK owner port.
	AnalysisTableSourceFactory func(string) (reportmodulehost.AnalysisTableSource, error)
	// NotificationFactory is optionally selected by project composition. Module
	// builds inject domainry-notification/module; SaaS builds inject the SDK
	// Remote Factory. Nil leaves Notification storage, HTTP and workers
	// uninstalled and is rejected when the project declares Notification data.
	NotificationFactory notificationsdk.Factory
	// MonitoringFactory optionally selects the Monitoring Module or SaaS
	// Binding. Nil leaves the module uninstalled.
	MonitoringFactory monitoringsdk.Factory
	// MonitoringTraceDetailResolvers delegates only sensitive detail resolution
	// to standalone source Owners. Runtime still owns user authorization, exact
	// Owner routing, response validation and fail-closed Audit before disclosure.
	// These resolvers are intentionally absent from the local snapshot registry.
	MonitoringTraceDetailResolvers map[string]monitoringmodulehost.TraceDetailResolver
	// SchedulerFactory optionally selects the in-process clock Module or SaaS
	// Binding. Nil leaves Scheduler storage, HTTP and workers uninstalled.
	SchedulerFactory schedulersdk.Factory
	// DataExchangeFactory optionally selects the in-process large-file engine or
	// its SaaS Remote binding. Nil leaves import/export jobs, their routes,
	// workers, lifecycle owner, and storage uninstalled.
	DataExchangeFactory dataexchangesdk.Factory
	// DeliveryFactory selects the source-owned in-process Delivery Module.
	// Runtime supplies only its shared database and module lifecycle host; all
	// release state, deployment receipts, commands and HTTP routes remain owned
	// by Delivery. Nil leaves Delivery uninstalled.
	DeliveryFactory deliverysdk.Factory
	// AgentFactory optionally selects the in-process domainry-agent Module or
	// its SaaS Remote Binding. Nil is valid when the project declares no Agent
	// definitions or conversation capability.
	AgentFactory agentsdk.Factory
	// ConversationToolsFactory is selected by the project composition root.
	// Runtime supplies only SDK ports and never imports Tools adapters.
	ConversationToolsFactory toolsdk.ConversationToolFactory
	ProjectExtensions        ProjectExtensionFactory
	// ProjectHTTP mounts a project-owned router below /api/. Runtime injects a
	// governed in-process Engine and keeps authentication and tenant policy
	// outside the project transport implementation.
	ProjectHTTP runtimeengine.HTTPFactory
	// ProjectHTTPAdapters contributes project-owned non-browser routes to the
	// same Runtime listener. Runtime validates every Adapter and applies the
	// Action-declared host guard, including signed application-service requests.
	// The factory is evaluated after Runtime startup so ProjectHTTP may bind any
	// in-process handler dependencies before these routes become reachable.
	ProjectHTTPAdapters func() []modulehttp.Adapter
	// DevelopmentData enables one-shot generated sample records after the
	// project model has materialized. Runtime accepts it only in the development
	// environment and only while every eligible business object is empty.
	// No sample row is described in model.json or SQL.
	DevelopmentData *DevelopmentDataOptions
	// DevelopmentIdentity enables explicitly authored evaluation users while
	// creating the first embedded Tenant. Runtime accepts it only in the
	// development environment and provisions the users in the same transaction
	// as the Tenant. Production startup rejects it.
	DevelopmentIdentity *DevelopmentIdentityOptions
	Connectors          connector.ProviderSetFactory
	// ConnectorProcesses is an explicit host policy for optional Provider
	// subprocesses. The zero value denies every executable.
	ConnectorProcesses ConnectorProcessPolicy
	// AgentCodingTenant explicitly enables the local coding execution world.
	// Nil leaves filesystem, terminal, process and LSP tools unpublished. A
	// non-Darwin deployment must explicitly select codingruntime.outer_sandbox
	// only when its whole process is already inside a task container or VM.
	AgentCodingTenant *codingruntime.Options
	// BlobStore and FileScanner are deployment-owned infrastructure adapters.
	// They do not participate in project extension identity or receive business
	// repositories. Nil selects Runtime's local filesystem and built-in scanner.
	BlobStore   runtimefile.BlobStore
	FileScanner runtimefile.FileScanner
	// InitialTenantCredentialDelivery is the process-local, one-shot sink
	// used only while creating the first Tenant. It never becomes a Runtime
	// HTTP, project model, audit, receipt, or logging surface.
	InitialTenantCredentialDelivery InitialTenantCredentialDelivery
	// InstallationAdministratorCredentialDelivery is a startup-only seam for
	// private acceptance environments. Production normally selects the
	// create-only file sink through explicit process configuration.
	InstallationAdministratorCredentialDelivery InstallationAdministratorCredentialDelivery
	// ProjectConfigFile and ProjectI18nDir point to Git-owned extensions.
	ProjectConfigFile string
	ProjectI18nDir    string
}

// DevelopmentDataOptions is process policy, not project metadata. Seed makes
// generated values reproducible in tests; zero selects a fresh random
// default. RecordsPerObject defaults to three and is capped by Runtime.
type DevelopmentDataOptions struct {
	Seed             int64
	RecordsPerObject int
}

// DevelopmentIdentityOptions is startup policy for disposable evaluation
// environments. Passwords remain on the in-process bootstrap boundary and
// are never serialized through Runtime HTTP or project metadata.
type DevelopmentIdentityOptions struct {
	Organizations []DevelopmentIdentityOrganization
	Actors        []DevelopmentIdentityActor
}

type DevelopmentIdentityOrganization struct {
	ID       string
	Code     string
	Name     string
	NodeType string
}

type DevelopmentIdentityActor struct {
	ID              string
	LoginID         string
	Name            string
	RoleKey         string
	OrganizationID  string
	ManagerUserID   string
	InitialPassword string
}

type InitialTenantCredential struct {
	TenantID           string `json:"-"`
	CanonicalCode      string `json:"-"`
	LoginID            string `json:"-"`
	InitialPassword    string `json:"-"`
	MustChangePassword bool   `json:"-"`
}

type InitialTenantCredentialDeliveryAcknowledgment struct{ Accepted bool }

type InitialTenantCredentialDelivery interface {
	DeliverInitialTenantCredential(context.Context, InitialTenantCredential) (InitialTenantCredentialDeliveryAcknowledgment, error)
}

// InitialTenantCredentialStager is an optional capability on the startup
// delivery sink. Stage must persist to a private store before returning nil.
// A staged credential is usable only after its Tenant ID is observed in
// the committed database. If initialization rolls back, a retry can replace it.
type InitialTenantCredentialStager interface {
	StageInitialTenantCredential(context.Context, InitialTenantCredential) error
}

type InstallationAdministratorCredential struct {
	CanonicalTenantCode string `json:"-"`
	LoginID             string `json:"-"`
	InitialPassword     string `json:"-"`
	MustChangePassword  bool   `json:"-"`
}

type InstallationAdministratorCredentialDeliveryAcknowledgment struct{ Accepted bool }

type InstallationAdministratorCredentialDelivery interface {
	DeliverInstallationAdministratorCredential(context.Context, InstallationAdministratorCredential) (InstallationAdministratorCredentialDeliveryAcknowledgment, error)
}

type ConnectorProcessPolicy struct {
	AllowedExecutables             []string
	AllowedWorkingDirectoryRoots   []string
	AllowInheritedWorkingDirectory bool
}
