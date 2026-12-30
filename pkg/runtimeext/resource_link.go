package runtimeext

import sdk "github.com/domainry/domainry-integration-sdk"

// ResourceLinkExecution commits an association only alongside a mutation
// of the authorized record. The Runtime owns actor, object and execution.
type ResourceLinkExecution interface {
	StageResourceLink(ActionConnectorCapability, ResourceLink) error
}
type ResourceLink = sdk.ResourceLink

const ResourceLinkOperation = sdk.ResourceLinkOperation
