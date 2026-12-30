package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	deployment "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
)

func connectorUsageSHA256(usage schema.ProjectConnectorUsage) (string, error) {
	raw, err := json.Marshal(usage)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

// ProjectConnectorUsage reads only the immutable project registry.
func ProjectConnectorUsage(registry *runtimeext.ProjectExtensionRegistry) (schema.ProjectConnectorUsage, error) {
	digest, err := deployment.RuntimeRegistrySHA256("domainry-project-extension-registry-v1", registry.Descriptors())
	if err != nil {
		return schema.ProjectConnectorUsage{}, err
	}
	usage := schema.ProjectConnectorUsage{Version: "domainry-connector-usage-v1", RegistrySHA256: digest, Connections: []schema.ConnectionUse{}, Operations: []schema.OperationUse{}, Events: []schema.EventUse{}}
	used := map[string]bool{}
	seen := map[schema.OperationUse]bool{}
	add := func(op schema.OperationUse) {
		if op.Operation == "test_connection" || seen[op] {
			return
		}
		seen[op] = true
		used[op.Connection] = true
		usage.Operations = append(usage.Operations, op)
	}
	for _, handler := range registry.BusinessHandlerDescriptors() {
		for _, cap := range handler.ConnectorCapabilities {
			add(schema.OperationUse{Connection: cap.ConnectionKey, Connector: cap.ConnectorKey, Operation: cap.OperationKey, Mode: string(cap.Mode), Contract: cap.ContractSHA256})
		}
	}
	defs := registry.ProjectDefinitions()
	for _, rule := range defs.AutomationRules {
		if !rule.Enabled {
			continue
		}
		for _, instruction := range rule.Instructions {
			if instruction.ConnectorKey != "" || instruction.ConnectionKey != "" {
				add(schema.OperationUse{Connection: instruction.ConnectionKey, Connector: instruction.ConnectorKey, Operation: instruction.Operation})
			}
		}
	}
	for _, mapping := range defs.IntegrationMappings {
		if !mapping.Enabled {
			continue
		}
		raw, err := json.Marshal(mapping)
		if err != nil {
			return schema.ProjectConnectorUsage{}, err
		}
		used[mapping.ConnectionKey] = true
		usage.Events = append(usage.Events, schema.EventUse{Key: mapping.Key, Connection: mapping.ConnectionKey, Provider: mapping.Provider, EventType: mapping.EventType, Contract: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	for _, c := range defs.IntegrationConnections {
		if used[c.Key] {
			usage.Connections = append(usage.Connections, schema.ConnectionUse{Key: c.Key, Connector: c.ConnectorKey, Provider: c.ProviderKey})
		}
	}
	return usage, nil
}
