package runtimeext

import (
	"encoding/json"
	"errors"
	"testing"

	actioncontract "github.com/domainry/domainry-foundation/action"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	querymodel "github.com/domainry/domainry-query-sdk/model"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func testExternalAuthorizationAction(key, method, route string) actioncontract.ActionDefinition {
	return actioncontract.ActionDefinition{
		Key: key, Owner: "module:example", SourceKind: "module_http",
		CapabilityKey: "example", CapabilityLabel: "Example", OperationKey: "read", OperationLabel: "Read example", Label: "Read example",
		Exposures: []actioncontract.Exposure{actioncontract.ExposurePublic}, Authorization: actioncontract.Authorization{Strategy: actioncontract.AuthorizationAuthenticated},
		HTTP: &actioncontract.HTTPBinding{Method: method, RouteTemplate: route}, Permission: &actioncontract.PermissionDefinition{
			Key: key, Owner: "module:example", ResourceKey: "example", OperationKey: "read", Label: "Read example", Category: "Example",
			GrantMode: actioncontract.PermissionGrantDirect, LifecycleStatus: actioncontract.LifecycleActive,
		},
		EffectClass: actioncontract.EffectRead, RiskLevel: actioncontract.RiskLow, IdempotencyDecision: "not_applicable", AuditClass: "external_http", LifecycleStatus: actioncontract.LifecycleActive,
	}
}

func TestProjectDefinitionRegistryFreezesExternalAuthorizationActions(t *testing.T) {
	registry := NewProjectExtensionRegistry()
	definition := testExternalAuthorizationAction("example.read", "GET", "/example")
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ExternalAuthorizationActions: []actioncontract.ActionDefinition{definition}}}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	definition.Permission.Label = "mutated input"
	snapshot := registry.ProjectDefinitions()
	if len(snapshot.ExternalAuthorizationActions) != 1 || snapshot.ExternalAuthorizationActions[0].Permission == nil || snapshot.ExternalAuthorizationActions[0].Permission.Label != "Read example" {
		t.Fatalf("external actions=%#v", snapshot.ExternalAuthorizationActions)
	}
	snapshot.ExternalAuthorizationActions[0].Permission.Label = "mutated snapshot"
	if registry.ProjectDefinitions().ExternalAuthorizationActions[0].Permission.Label != "Read example" {
		t.Fatal("registry returned a mutable external authorization action snapshot")
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionExternalAuthorization || identities[0].Key != "example.read" || len(identities[0].SHA256) != 64 {
		t.Fatalf("identities=%#v", identities)
	}
}

func TestProjectDefinitionRegistryRejectsInvalidExternalAuthorizationActions(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*actioncontract.ActionDefinition)
	}{
		{name: "permission missing", mutate: func(value *actioncontract.ActionDefinition) { value.Permission = nil }},
		{name: "http missing", mutate: func(value *actioncontract.ActionDefinition) {
			value.HTTP = nil
			value.NonHTTP = []actioncontract.NonHTTPBinding{{Kind: "external", InvocationKey: "example.read"}}
		}},
		{name: "owner is not module", mutate: func(value *actioncontract.ActionDefinition) {
			value.Owner = "application:example"
			value.Permission.Owner = value.Owner
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			definition := testExternalAuthorizationAction("example.read", "GET", "/example")
			test.mutate(&definition)
			err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ExternalAuthorizationActions: []actioncontract.ActionDefinition{definition}}})
			if !errors.Is(err, ErrProjectDefinitionInvalid) {
				t.Fatalf("error=%v", err)
			}
		})
	}
	t.Run("duplicate route", func(t *testing.T) {
		first := testExternalAuthorizationAction("example.read", "GET", "/example")
		second := testExternalAuthorizationAction("example.list", "GET", "/example")
		second.OperationKey = "list"
		second.Permission.Key, second.Permission.OperationKey = second.Key, "list"
		err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ExternalAuthorizationActions: []actioncontract.ActionDefinition{first, second}}})
		if !errors.Is(err, ErrProjectDefinitionInvalid) {
			t.Fatalf("error=%v", err)
		}
	})
}

func TestProjectDefinitionRegistryBindsIntegrationTenantAtRuntime(t *testing.T) {
	mapping := integrationsdk.EventMappingRequirement{
		Key: "calendar-event", Provider: "calendar", EventType: "calendar.changed", TargetType: "action",
		ObjectKey: "meeting", ActionKey: "meeting.ingest", RecordID: "meeting-a", Enabled: true,
	}
	registry := NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{IntegrationMappings: []integrationsdk.EventMappingRequirement{mapping}}}); err != nil {
		t.Fatalf("deployment-neutral mapping rejected: %v", err)
	}
	stored := registry.ProjectDefinitions().IntegrationMappings
	if len(stored) != 1 || stored[0].TenantID != "" {
		t.Fatalf("stored mappings=%#v", stored)
	}
	mapping.TenantID = "tenant-baked-into-source"
	if err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{IntegrationMappings: []integrationsdk.EventMappingRequirement{mapping}}}); !errors.Is(err, ErrProjectDefinitionInvalid) {
		t.Fatalf("source-owned tenant error=%v", err)
	}
}

func TestProjectDefinitionRegistryFreezesDeploymentNeutralIntegrationConnections(t *testing.T) {
	connection := integrationsdk.ConnectionRequirement{
		Key: "facility_fcm", ConnectorKey: "notification", ProviderKey: "fcm", Name: "Facility FCM", Config: json.RawMessage(`{}`),
	}
	registry := NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{IntegrationConnections: []integrationsdk.ConnectionRequirement{connection}}}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	connection.Config[0] = '['
	snapshot := registry.ProjectDefinitions()
	if len(snapshot.IntegrationConnections) != 1 || snapshot.IntegrationConnections[0].TenantID != "" || string(snapshot.IntegrationConnections[0].Config) != `{}` {
		t.Fatalf("connections=%#v", snapshot.IntegrationConnections)
	}
	snapshot.IntegrationConnections[0].Config[0] = '['
	if string(registry.ProjectDefinitions().IntegrationConnections[0].Config) != `{}` {
		t.Fatal("registry returned a mutable Integration connection snapshot")
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionIntegrationConnection || identities[0].Key != "facility_fcm" {
		t.Fatalf("identities=%#v", identities)
	}

	connection.TenantID = "source-owned-tenant"
	err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{IntegrationConnections: []integrationsdk.ConnectionRequirement{connection}}})
	if !errors.Is(err, ErrProjectDefinitionInvalid) {
		t.Fatalf("source-owned tenant error=%v", err)
	}
}

func TestProjectDefinitionRegistryFreezesNativePushTargets(t *testing.T) {
	definition := NotificationNativePushTargetDefinition{
		Key: "mobile_device", ObjectKey: "device_registration", RecipientUserField: "recipient_user",
		PlatformField: "platform", TokenField: "push_token", StatusField: "status", ActiveStatus: "active", UpdatedAtField: "updated_at",
	}
	registry := NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{NotificationNativePushTargets: []NotificationNativePushTargetDefinition{definition}}}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	definition.TokenField = "mutated_input"
	snapshot := registry.ProjectDefinitions()
	if len(snapshot.NotificationNativePushTargets) != 1 || snapshot.NotificationNativePushTargets[0].TokenField != "push_token" {
		t.Fatalf("native push targets=%#v", snapshot.NotificationNativePushTargets)
	}
	snapshot.NotificationNativePushTargets[0].TokenField = "mutated_snapshot"
	if registry.ProjectDefinitions().NotificationNativePushTargets[0].TokenField != "push_token" {
		t.Fatal("registry returned a mutable native push target snapshot")
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionNotificationPushTarget || identities[0].Key != "mobile_device" || len(identities[0].SHA256) != 64 {
		t.Fatalf("identities=%#v", identities)
	}
}

func TestProjectDefinitionRegistryRejectsInvalidNativePushTarget(t *testing.T) {
	definition := NotificationNativePushTargetDefinition{
		Key: "mobile_device", ObjectKey: "device_registration", RecipientUserField: "recipient_user",
		PlatformField: "platform", TokenField: "push_token", StatusField: "status", ActiveStatus: "active", UpdatedAtField: "updated_at",
	}
	definition.TokenField = ""
	err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{NotificationNativePushTargets: []NotificationNativePushTargetDefinition{definition}}})
	if !errors.Is(err, ErrProjectDefinitionInvalid) {
		t.Fatalf("error=%v", err)
	}
}

func testReportDefinition(key string) ReportDefinition {
	return ReportDefinition{Report: reportmodel.ReportSchema{
		Key: key,
		ObjectSQLV1: &querymodel.Schema{
			SQL: "SELECT customer.name AS name FROM customer AS customer ORDER BY customer.name LIMIT 100",
		},
		RequiredPermissions: []string{"report." + key + ".read"},
	}}
}

func TestProjectDefinitionRegistryFreezesCodeOwnedPublicResources(t *testing.T) {
	registry := NewProjectExtensionRegistry()
	definition := PublicResourceDefinition{
		ObjectKey: "card",
		Resource: definitionmodel.ObjectPublicResource{
			Key: "public_card", AccessKeyField: "share_key", StateField: "status", ActiveState: "published", Fields: []string{"name"},
		},
	}
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{PublicResources: []PublicResourceDefinition{definition}}}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	snapshot := registry.ProjectDefinitions()
	if len(snapshot.PublicResources) != 1 || snapshot.PublicResources[0].Resource.Key != "public_card" {
		t.Fatalf("public resources=%#v", snapshot.PublicResources)
	}
	snapshot.PublicResources[0].Resource.Fields[0] = "changed"
	if registry.ProjectDefinitions().PublicResources[0].Resource.Fields[0] != "name" {
		t.Fatal("registry returned a mutable public resource snapshot")
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionPublicResource || len(identities[0].SHA256) != 64 {
		t.Fatalf("identities=%#v", identities)
	}
}

func TestProjectDefinitionRegistryFreezesCodeOwnedReports(t *testing.T) {
	registry := NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{Reports: []ReportDefinition{testReportDefinition("customer_list")}}}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	definition, found := registry.ReportDefinition("customer_list")
	if !found || definition.Report.ObjectSQLV1 == nil || definition.Report.ObjectSQLV1.SQL == "" {
		t.Fatalf("report definition=%#v found=%v", definition, found)
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionReport || len(identities[0].SHA256) != 64 {
		t.Fatalf("identities=%#v", identities)
	}
	if err := registry.RegisterProjectExtensions(ProjectExtensions{}); !errors.Is(err, ErrProjectExtensionRegistryFrozen) {
		t.Fatalf("frozen registration error=%v", err)
	}
}

func TestProjectDefinitionRegistryFreezesReadQueriesAndRejectsDuplicates(t *testing.T) {
	registry := NewProjectExtensionRegistry()
	definition := ReadQueryDefinition{Key: "customers.by_owner", Query: querymodel.Schema{
		SQL:          "SELECT c.id AS id FROM customer c WHERE c.owner_user_id = :__subject_user_id ORDER BY c.id LIMIT 50",
		ResultSchema: []querymodel.ResultColumn{{Key: "id", Type: "text", Kind: "dimension"}},
	}}
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ReadQueries: []ReadQueryDefinition{definition}}}); err != nil {
		t.Fatal(err)
	}
	definition.Query.ResultSchema[0].Key = "mutated"
	registry.Freeze()
	snapshot := registry.ProjectDefinitions()
	if len(snapshot.ReadQueries) != 1 || snapshot.ReadQueries[0].Key != "customers.by_owner" || snapshot.ReadQueries[0].Query.ResultSchema[0].Key != "id" {
		t.Fatalf("read query snapshot=%#v", snapshot.ReadQueries)
	}
	snapshot.ReadQueries[0].Query.ResultSchema[0].Key = "escaped"
	if registry.ProjectDefinitions().ReadQueries[0].Query.ResultSchema[0].Key != "id" {
		t.Fatal("registry returned a mutable read query snapshot")
	}
	identities := registry.ProjectDefinitionIdentities()
	if len(identities) != 1 || identities[0].Kind != ProjectDefinitionReadQuery || len(identities[0].SHA256) != 64 {
		t.Fatalf("identities=%#v", identities)
	}

	duplicate := NewProjectExtensionRegistry()
	if err := duplicate.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ReadQueries: []ReadQueryDefinition{definition, definition}}}); !errors.Is(err, ErrProjectDefinitionDuplicate) {
		t.Fatalf("duplicate error=%v", err)
	}
	missingSQL := definition
	missingSQL.Query.SQL = ""
	if err := NewProjectExtensionRegistry().RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{ReadQueries: []ReadQueryDefinition{missingSQL}}}); !errors.Is(err, ErrProjectDefinitionInvalid) {
		t.Fatalf("missing SQL error=%v", err)
	}
}

func TestProjectDefinitionRegistryRejectsDuplicatesAndJSONBehaviorGaps(t *testing.T) {
	registry := NewProjectExtensionRegistry()
	duplicate := testReportDefinition("customer_list")
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{Reports: []ReportDefinition{duplicate, duplicate}}}); !errors.Is(err, ErrProjectDefinitionDuplicate) {
		t.Fatalf("duplicate error=%v", err)
	}
	missingObjectSQL := testReportDefinition("broken")
	missingObjectSQL.Report.ObjectSQLV1 = nil
	if err := registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{Reports: []ReportDefinition{missingObjectSQL}}}); !errors.Is(err, ErrProjectDefinitionInvalid) {
		t.Fatalf("invalid error=%v", err)
	}
}
