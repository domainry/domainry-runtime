package runtime

import (
	"encoding/json"
	"fmt"

	connector "github.com/domainry/domainry-connector-sdk"
	sdk "github.com/domainry/domainry-integration-sdk"
	schema "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
)

// Only the provider overlay from the current Integration binding describes
// executable operations. Catalog-wide entries can belong to another adapter.
// This checks deployment compatibility, never account or business evidence.
type registeredProvider struct {
	Key        string `json:"key"`
	Registered bool   `json:"registered"`
	Operations map[string]struct {
		Mode     string `json:"mode"`
		Contract string `json:"contract_sha256"`
	} `json:"operation_contracts"`
}

func connectorBindingIssues(usage schema.ProjectConnectorUsage, definitions []sdk.ConnectorDefinition) ([]schema.ConnectorBindingIssue, error) {
	if len(usage.Operations) == 0 && len(usage.Events) == 0 {
		return nil, nil
	}
	bindings := make(map[string]schema.ConnectionUse, len(usage.Connections))
	required := map[string]bool{}
	for _, c := range usage.Connections {
		if c.Key == "" || c.Connector == "" || c.Provider == "" || bindings[c.Key].Key != "" {
			return nil, fmt.Errorf("ambiguous production Integration connection %q", c.Key)
		}
		bindings[c.Key] = c
		required[c.Connector] = true
	}
	type identity struct{ connector, provider string }
	loaded := map[identity]registeredProvider{}
	for _, d := range definitions {
		if !required[d.Key] {
			continue
		}
		var doc struct {
			Providers []registeredProvider `json:"providers"`
		}
		if err := json.Unmarshal(d.Definition, &doc); err != nil {
			return nil, fmt.Errorf("decode Integration binding %q: %w", d.Key, err)
		}
		for _, provider := range doc.Providers {
			if !provider.Registered {
				continue
			}
			id := identity{d.Key, provider.Key}
			if _, ok := loaded[id]; ok {
				return nil, fmt.Errorf("ambiguous registered Integration provider %s/%s", d.Key, provider.Key)
			}
			loaded[id] = provider
		}
	}
	var issues []schema.ConnectorBindingIssue
	for _, op := range usage.Operations {
		c, found := bindings[op.Connection]
		provider := loaded[identity{c.Connector, c.Provider}]
		contract, ok := provider.Operations[op.Operation]
		reason := ""
		switch {
		case !found || c.Connector != op.Connector:
			reason = "connection_mismatch"
		case !provider.Registered:
			reason = "provider_unavailable"
		case !ok:
			reason = "operation_unavailable"
		case contract.Mode == "" || !connector.ValidSHA256(contract.Contract) || (op.Mode != "" && op.Mode != contract.Mode) || (op.Contract != "" && op.Contract != contract.Contract):
			reason = "operation_contract_mismatch"
		}
		if reason != "" {
			issues = append(issues, schema.ConnectorBindingIssue{Connection: op.Connection, Kind: "operation", Name: op.Operation, Reason: reason})
		}
	}
	for _, event := range usage.Events {
		c, ok := bindings[event.Connection]
		if !ok || c.Provider != event.Provider || !loaded[identity{c.Connector, c.Provider}].Registered || event.EventType == "" || !connector.ValidSHA256(event.Contract) {
			issues = append(issues, schema.ConnectorBindingIssue{Connection: event.Connection, Kind: "event", Name: event.Key, Reason: "event_binding_mismatch"})
		}
	}
	return issues, nil
}
