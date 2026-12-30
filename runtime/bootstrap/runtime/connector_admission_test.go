package runtime

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/domainry/domainry-integration-sdk"
	schema "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
)

type admissionCatalog []sdk.ConnectorDefinition

func (a admissionCatalog) ListConnectorDefinitions(context.Context) ([]sdk.ConnectorDefinition, error) {
	return a, nil
}

func TestProductionConnectorAdmission(t *testing.T) {
	digest := strings.Repeat("a", 64)
	raw := `{"key":"payment","providers":[
 {"key":"stripe","registered":true,"operation_contracts":{"create":{"mode":"call","contract_sha256":"` + digest + `"}}},
 {"key":"other","registered":true,"operation_contracts":{"refund":{"mode":"call","contract_sha256":"` + digest + `"}}}
 ]}`
	catalog := func(payload string) admissionCatalog {
		return admissionCatalog{{Key: "payment", Definition: []byte(payload)}}
	}
	usage := func() schema.ProjectConnectorUsage {
		return schema.ProjectConnectorUsage{
			Connections: []schema.ConnectionUse{{Key: "checkout", Connector: "payment", Provider: "stripe"}},
			Operations:  []schema.OperationUse{{Connection: "checkout", Connector: "payment", Operation: "create", Mode: "call", Contract: digest}},
			Events:      []schema.EventUse{{Key: "paid", Connection: "checkout", Provider: "stripe", EventType: "invoice.paid", Contract: digest}},
		}
	}
	check := func(c sdk.Catalog, u schema.ProjectConnectorUsage, production bool) error {
		_, err := projectIntegrationSchema(t.Context(), c, nil, u, production)
		return err
	}
	if err := check(catalog(raw), usage(), true); err != nil {
		t.Fatal(err)
	}
	if err := check(nil, schema.ProjectConnectorUsage{}, true); err != nil {
		t.Fatal("unused provider blocked release", err)
	}
	if err := check(nil, usage(), true); err == nil {
		t.Fatal("missing Integration accepted")
	}
	unregistered := catalog(strings.Replace(raw, `"registered":true`, `"registered":false`, 1))
	if err := check(unregistered, usage(), true); err == nil {
		t.Fatal("unloaded adapter accepted")
	}
	if err := check(unregistered, usage(), false); err != nil {
		t.Fatal("development cannot show missing adapter", err)
	}
	drift := usage()
	drift.Operations[0].Mode = "enqueue"
	drift.Events[0].Provider = "other"
	projected, err := projectIntegrationSchema(t.Context(), catalog(raw), nil, drift, false)
	if err != nil || len(projected.BindingIssues) != 2 || projected.BindingIssues[0].Reason != "operation_contract_mismatch" || projected.BindingIssues[1].Reason != "event_binding_mismatch" {
		t.Fatal("development gap projection", projected.BindingIssues, err)
	}
	if err := check(catalog(raw), drift, true); err == nil || !strings.Contains(err.Error(), projected.BindingIssues[0].Reason) {
		t.Fatal("production disagrees with development gaps", err)
	}
	for name, change := range map[string]func(*schema.ProjectConnectorUsage){
		"unresolved":     func(u *schema.ProjectConnectorUsage) { u.Connections = nil },
		"wrong adapter":  func(u *schema.ProjectConnectorUsage) { u.Operations[0].Operation = "refund" },
		"mode drift":     func(u *schema.ProjectConnectorUsage) { u.Operations[0].Mode = "enqueue" },
		"contract drift": func(u *schema.ProjectConnectorUsage) { u.Operations[0].Contract = strings.Repeat("b", 64) },
		"event only":     func(u *schema.ProjectConnectorUsage) { u.Operations = nil; u.Events[0].Provider = "other" },
		"unbound event":  func(u *schema.ProjectConnectorUsage) { u.Operations = nil; u.Events[0].Connection = "" },
	} {
		t.Run(name, func(t *testing.T) {
			u := usage()
			change(&u)
			if err := check(catalog(raw), u, true); err == nil {
				t.Fatal("invalid release passed")
			}
		})
	}
}
