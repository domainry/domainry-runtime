package runtimehost

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/domainry/domainry-integration-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
)

func TestCheckConnectorUsageFromFrozenDeclarations(t *testing.T) {
	options := minimalHostOptions()
	options.ModelFile = filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(options.ModelFile, []byte(`{"schema_version":"1","project":{"key":"crm","name":"CRM","time_zone":"UTC","initial_tenant_administrator_role":"administrator"},"objects":{"customer":{"name":"Customer","description":"","fields":{"name":"text!"}}},"roles":{"administrator":{"name":"Administrator","permissions":["customer.approve;all"]}},"identity_profiles":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	options.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		return runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{IntegrationConnections: []sdk.ConnectionRequirement{
			{Key: "checkout", ConnectorKey: "payment", ProviderKey: "stripe", Config: []byte(`{"private":"NEVER_EXPORT"}`)},
			{Key: "unused", ConnectorKey: "email", ProviderKey: "smtp", Config: []byte("{}")},
		}}, BusinessHandlers: []runtimeext.BusinessHandler{projectCheckBusinessHandler{descriptor: runtimeext.HandlerDescriptor{
			ActionKey: "customer.approve", ObjectKey: "customer", Kind: "record", InputType: "example.com/project.ApproveInput", OutputType: "example.com/project.ApproveOutput", HandlerRevision: "v1",
			ConnectorCapabilities: []runtimeext.ActionConnectorCapability{
				{ConnectionKey: "checkout", ConnectorKey: "payment", OperationKey: "create_payment_intent", Mode: runtimeext.ConnectorModeCall, Effect: runtimeext.ConnectorEffectWrite, ContractSHA256: strings.Repeat("a", 64)},
				{ConnectionKey: "unused", ConnectorKey: "email", OperationKey: "test_connection", Mode: runtimeext.ConnectorModeCall, Effect: runtimeext.ConnectorEffectRead, ContractSHA256: strings.Repeat("b", 64)},
			},
		}}}}, nil
	}
	var out, diag bytes.Buffer
	if code := RunCommand([]string{"check", "--connector-usage"}, &out, &diag, options); code != 0 {
		t.Fatalf("exit=%d %s", code, diag.String())
	}
	var usage schema.ProjectConnectorUsage
	if json.Unmarshal(out.Bytes(), &usage) != nil || len(usage.Connections) != 1 || len(usage.Operations) != 1 || usage.Operations[0].Connection != "checkout" || usage.Events == nil || len(usage.RegistrySHA256) != 64 || strings.Contains(out.String(), "NEVER_EXPORT") || strings.Contains(out.String(), "unused") {
		t.Fatal(out.String())
	}
	out.Reset()
	options.ModelFile = ""
	if RunCommand([]string{"check", "--connector-usage"}, &out, &diag, options) == 0 || out.Len() != 0 {
		t.Fatal("invalid model exported")
	}
}
