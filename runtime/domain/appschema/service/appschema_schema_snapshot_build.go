package service

import (
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"

	"crypto/sha256"
	"encoding/json"
	"fmt"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func SchemaSnapshotHash(snapshot appschemamodel.ApplicationSchemaSnapshot) string {
	snapshot.SchemaHash, snapshot.SnapshotVersion = "", ""
	payload, _ := json.Marshal(snapshot)
	hash := sha256.Sum256(payload)
	return fmt.Sprintf("%x", hash[:])[:16]
}

func CloneIntegrationSchema(value connectormodel.IntegrationSchema) connectormodel.IntegrationSchema {
	var usage *connectormodel.ProjectConnectorUsage
	if value.ProjectUsage != nil {
		copy := *value.ProjectUsage
		copy.Connections = append([]connectormodel.ConnectionUse{}, copy.Connections...)
		copy.Operations = append([]connectormodel.OperationUse{}, copy.Operations...)
		copy.Events = append([]connectormodel.EventUse{}, copy.Events...)
		usage = &copy
	}
	return connectormodel.IntegrationSchema{
		BindingIssues: append([]connectormodel.ConnectorBindingIssue(nil), value.BindingIssues...),
		ProjectUsage:  usage,
		Connectors:    append([]connectormodel.ConnectorSchema(nil), value.Connectors...),
		Connections:   append([]connectormodel.ConnectionSchema(nil), value.Connections...),
		EventMappings: append([]connectormodel.IntegrationEventMappingSchema(nil), value.EventMappings...),
	}
}

func GuardedWriteContracts(actions []definitionmodel.ActionSchema) []appschemamodel.ApplicationSchemaGuardedWriteContract {
	_ = actions
	return []appschemamodel.ApplicationSchemaGuardedWriteContract{}
}
