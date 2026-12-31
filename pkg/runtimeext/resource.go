package runtimeext

import "strings"

// BusinessResource is the trusted identity of the record currently governed
// by an Action. Runtime fills every field from process configuration and the
// authenticated invocation. Project code may add its own stable namespace or
// field key, but it cannot replace these scope components with request data.
type BusinessResource struct {
	RuntimeID     string
	TenantID      string
	ApplicationID string
	ActorID       string
	RoleKey       string
	ObjectKey     string
	RecordID      string
}

func (resource BusinessResource) Valid() bool {
	return strings.TrimSpace(resource.RuntimeID) != "" &&
		strings.TrimSpace(resource.TenantID) != "" &&
		strings.TrimSpace(resource.ApplicationID) != "" &&
		strings.TrimSpace(resource.ActorID) != "" &&
		strings.TrimSpace(resource.RoleKey) != "" &&
		strings.TrimSpace(resource.ObjectKey) != "" &&
		strings.TrimSpace(resource.RecordID) != ""
}

// BusinessResourceExecution is optional so existing Action test doubles keep
// the original narrow ActionExecution contract. Runtime-backed executions
// implement it and return only the current authorized record scope.
type BusinessResourceExecution interface {
	BusinessResource() BusinessResource
}

// CurrentBusinessResource returns the Runtime-owned resource identity for an
// Action. External module adapters must use this value as their only source of
// tenant, application, actor, role, object and record scope.
func CurrentBusinessResource(execution ActionExecution) (BusinessResource, error) {
	provider, ok := execution.(BusinessResourceExecution)
	if !ok {
		return BusinessResource{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.resource.reference_unavailable", Message: "Runtime business resource reference is unavailable"}
	}
	resource := provider.BusinessResource()
	if !resource.Valid() {
		return BusinessResource{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.resource.reference_invalid", Message: "Runtime business resource reference is invalid"}
	}
	return resource, nil
}
