package appschemamodel

// Only export binding identities from validated definitions. Neither model
// metadata nor the set of installed provider packages declares business use.
type ProjectConnectorUsage struct {
	Version        string          `json:"version"`
	RegistrySHA256 string          `json:"registry_sha256"`
	Connections    []ConnectionUse `json:"connections"`
	Operations     []OperationUse  `json:"operations"`
	Events         []EventUse      `json:"events"`
}
type ConnectionUse struct {
	Key       string `json:"key"`
	Connector string `json:"connector_key"`
	Provider  string `json:"provider_key"`
}
type OperationUse struct {
	Connection string `json:"connection_key"`
	Connector  string `json:"connector_key"`
	Operation  string `json:"operation"`
	Mode       string `json:"mode,omitempty"`
	Contract   string `json:"contract_sha256,omitempty"`
}
type EventUse struct {
	Key        string `json:"key"`
	Connection string `json:"connection_key"`
	Provider   string `json:"provider"`
	EventType  string `json:"event_type"`
	Contract   string `json:"contract_sha256"`
}

// ConnectorBindingIssue is a deployment fact, not a project declaration or
// proof of account authorization. Only stable resource names are exported.
type ConnectorBindingIssue struct {
	Connection string `json:"connection_key"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Reason     string `json:"reason"`
}
