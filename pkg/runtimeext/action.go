package runtimeext

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

var (
	ErrHandlerKeyRequired       = errors.New("business handler key is required")
	ErrHandlerContractRequired  = errors.New("business handler input/output type identities are required")
	ErrHandlerContractInvalid   = errors.New("business handler contract identity is invalid")
	ErrHandlerRevisionRequired  = errors.New("business handler revision is required")
	ErrHandlerOperationRequired = errors.New("business handler operation metadata is required")
	ErrHandlerCapabilityInvalid = errors.New("business handler capability is invalid")
)

const (
	PermissionGrantDirect   = "direct"
	PermissionGrantBundled  = "bundled"
	PermissionGrantInternal = "internal"

	ActionAuditPolicyAlways        = definitionmodel.ActionAuditPolicyAlways
	ActionAuditPolicyMutationsOnly = definitionmodel.ActionAuditPolicyMutationsOnly
)

var (
	handlerContractHashPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	handlerTypeIdentityPattern  = regexp.MustCompile(`^[A-Za-z0-9._~\-/]+\.[A-Za-z_][A-Za-z0-9_]*$`)
	handlerFieldIdentityPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ActionObjectCapability is the generated, Action-scoped object authority
// published with a typed Business Handler wrapper.
type ActionObjectCapability struct {
	ObjectKey  string
	Operations []string
}

const (
	FileOperationVerifyClean   = "verify_clean"
	FileOperationOpenVerified  = "open_verified"
	FileOperationIssueDownload = "issue_download"
	FileOperationCreateDerived = "create_derived"
	FileOperationIngestUpload  = "ingest_upload"
	FileOperationInspectUpload = "inspect_upload"
	FileOperationRunJob        = "run_business_job"
	FileOperationReadKnowledge = "read_knowledge_file"
	FileOperationBindKnowledge = "bind_knowledge_file"
)

// ConnectorOperationMode is the Action-visible delivery boundary of one
// generated Connector operation.
type ConnectorOperationMode string

const (
	ConnectorModeCall           ConnectorOperationMode = "call"
	ConnectorModeEnqueue        ConnectorOperationMode = "enqueue"
	ConnectorModeStartOperation ConnectorOperationMode = "start_operation"
)

// ConnectorOperationEffect classifies whether an operation only observes an
// external system or can change/reserve external state. Synchronous reserve or
// write calls are valid grants, but Runtime only leases them to a
// non-reclaimable durable Action invocation.
type ConnectorOperationEffect string

const (
	ConnectorEffectRead    ConnectorOperationEffect = "read"
	ConnectorEffectReserve ConnectorOperationEffect = "reserve"
	ConnectorEffectWrite   ConnectorOperationEffect = "write"
)

// ActionConnectorCapability is one generated Connector grant fixed to a
// published Connection and operation for an Action Handler.
type ActionConnectorCapability struct {
	ConnectorKey   string
	ConnectionKey  string
	OperationKey   string
	ContractSHA256 string
	Mode           ConnectorOperationMode
	Effect         ConnectorOperationEffect
}

func (c ActionConnectorCapability) Valid() bool {
	if strings.TrimSpace(c.ConnectorKey) == "" || strings.TrimSpace(c.ConnectionKey) == "" || strings.TrimSpace(c.OperationKey) == "" || !handlerContractHashPattern.MatchString(c.ContractSHA256) {
		return false
	}
	switch c.Mode {
	case ConnectorModeCall:
		return c.Effect == ConnectorEffectRead || c.Effect == ConnectorEffectReserve || c.Effect == ConnectorEffectWrite
	case ConnectorModeEnqueue, ConnectorModeStartOperation:
		return c.Effect == ConnectorEffectReserve || c.Effect == ConnectorEffectWrite
	default:
		return false
	}
}

// Handler is the fixed source-owned function shape used by project code.
// Capabilities is bound per Action and must not be a project-wide
// service container.
type Handler[Capabilities, Input, Output any] func(context.Context, Capabilities, Input) (Output, error)

// GeneratedActionOutputField declares one Handler result field with no Object
// field lineage. It is intentionally narrower than Runtime's internal output
// model so project bindings can describe Runtime-generated values without
// importing Runtime implementation packages.
type GeneratedActionOutputField struct {
	Key      string
	Type     string
	Required bool
	Repeated bool
}

// GeneratedActionOutputFields converts source-owned generated output
// declarations into the closed Runtime Action contract. Object-backed output
// must continue to use the generated binding APIs that preserve field lineage.
func GeneratedActionOutputFields(fields ...GeneratedActionOutputField) []definitionmodel.ActionOutputField {
	result := make([]definitionmodel.ActionOutputField, 0, len(fields))
	for _, field := range fields {
		result = append(result, definitionmodel.ActionOutputField{
			Key: strings.TrimSpace(field.Key), Type: strings.TrimSpace(field.Type),
			Required: field.Required, Repeated: field.Repeated,
		})
	}
	return result
}

// HandlerDescriptor is the Runtime-readable identity of a typed Handler
// wrapper. Preconditions are checked against the locked invocation record,
// before calling the Handler. They require read and Action scope. Commands with
// these checks must use deferred effects instead of synchronous Connector calls.
// PayloadFields declares every business input. An omitted list accepts no
// business fields. Optimistic concurrency adds its own required token to the
// caller contract, passed to the Handler only if explicitly declared.
type HandlerDescriptor struct {
	ActionKey                string
	ObjectKey                string
	Label                    string
	PermissionGrantMode      string
	Kind                     string
	RiskLevel                string
	Preconditions            []string
	AuditEvent               string
	AuditPolicy              string
	InputType                string
	OutputType               string
	PayloadFields            []definitionmodel.ActionPayloadField
	OutputFields             []definitionmodel.ActionOutputField
	Defaults                 map[string]any
	OptimisticConcurrency    bool
	ConcurrencyField         string
	AssurancePolicy          *definitionmodel.ActionAssurancePolicy
	HandlerRevision          string
	OrderedClaim             *OrderedClaimCapability   `json:"OrderedClaim,omitempty"`
	RecordTimer              *RecordTimerCapability    `json:"RecordTimer,omitempty"`
	BusinessNumber           *BusinessNumberCapability `json:"BusinessNumber,omitempty"`
	ObjectCapabilities       []ActionObjectCapability
	ConnectorCapabilities    []ActionConnectorCapability
	FileCapabilities         []string
	NotificationEventTypes   []string
	CrossTenantAggregates    []CrossTenantAggregateCapability
	TargetOrganization       *ActionTargetOrganizationCapability
	OrganizationUnitDelivery *OrganizationUnitDeliveryCapability
	IdentityHandlerDelivery  *IdentityHandlerDeliveryCapability
	AccountErasure           *AccountErasureCapability
	OrganizationUnitCatalog  *OrganizationUnitCatalogCapability
	TenantIdentityUsage      *TenantIdentityUsageCapability
	Workflows                []WorkflowGrant
	// RecordTimerReplaySafe opts an internal record operation into reclaiming its
	// Action receipt on a timer retry. All effects must tolerate repetition, even
	// after a process stops partway through the Handler.
	RecordTimerReplaySafe bool `json:"RecordTimerReplaySafe,omitempty"`
}

func (d HandlerDescriptor) Validate() error {
	if strings.TrimSpace(d.ActionKey) == "" {
		return ErrHandlerKeyRequired
	}
	inputType, outputType := strings.TrimSpace(d.InputType), strings.TrimSpace(d.OutputType)
	if inputType == "" || outputType == "" {
		return ErrHandlerContractRequired
	}
	if !handlerTypeIdentityPattern.MatchString(inputType) || !handlerTypeIdentityPattern.MatchString(outputType) {
		return ErrHandlerContractInvalid
	}
	if strings.TrimSpace(d.HandlerRevision) == "" {
		return ErrHandlerRevisionRequired
	}
	switch strings.TrimSpace(d.AuditPolicy) {
	case "", ActionAuditPolicyAlways, ActionAuditPolicyMutationsOnly:
	default:
		return ErrHandlerContractInvalid
	}
	switch strings.TrimSpace(d.PermissionGrantMode) {
	case "", PermissionGrantDirect, PermissionGrantBundled, PermissionGrantInternal:
	default:
		return ErrHandlerCapabilityInvalid
	}
	if !d.validOrderedClaim() || !d.validRecordTimer() || !d.validBusinessNumber() {
		return ErrHandlerCapabilityInvalid
	}
	if d.RecordTimerReplaySafe && (strings.TrimSpace(d.Kind) != HandlerKindRecordOperation || strings.TrimSpace(d.PermissionGrantMode) != PermissionGrantInternal) {
		return ErrHandlerCapabilityInvalid
	}
	objects := map[string]bool{}
	allowed := map[string]bool{
		ObjectCapabilityGet: true, ObjectCapabilityGetForUpdate: true, ObjectCapabilityOptional: true,
		ObjectCapabilityList: true, ObjectCapabilityExists: true, ObjectCapabilityCount: true,
		ObjectCapabilityCreate: true, ObjectCapabilityUpdate: true, ObjectCapabilityConditionalUpdate: true,
		ObjectCapabilityDelete: true, ObjectCapabilityRestore: true, ObjectCapabilityConditionalUpdateMany: true,
		ObjectCapabilityLedgerPost: true, ObjectCapabilityLedgerReverse: true, ObjectCapabilityLedgerReplay: true, ObjectCapabilityLedgerBalance: true,
		RecordNotificationRecipientOperation: true,
		RecordManagerRecipientOperation:      true,
	}
	for _, capability := range d.ObjectCapabilities {
		objectKey := strings.TrimSpace(capability.ObjectKey)
		if objectKey == "" || objects[objectKey] || len(capability.Operations) == 0 {
			return ErrHandlerCapabilityInvalid
		}
		objects[objectKey] = true
		operations := map[string]bool{}
		for _, raw := range capability.Operations {
			operation := strings.TrimSpace(raw)
			if !allowed[operation] || operations[operation] {
				return ErrHandlerCapabilityInvalid
			}
			operations[operation] = true
		}
	}
	connectors := map[string]bool{}
	connections := map[string]string{}
	for _, capability := range d.ConnectorCapabilities {
		if d.RecordTimerReplaySafe && capability.Mode == ConnectorModeCall && capability.Effect != ConnectorEffectRead {
			return ErrHandlerCapabilityInvalid
		}
		connectorKey := strings.TrimSpace(capability.ConnectorKey)
		connectionKey := strings.TrimSpace(capability.ConnectionKey)
		operationKey := strings.TrimSpace(capability.OperationKey)
		identity := connectorKey + "\x00" + connectionKey + "\x00" + operationKey
		registeredConnector, connectionSeen := connections[connectionKey]
		if !capability.Valid() || connectors[identity] || (connectionSeen && registeredConnector != connectorKey) {
			return ErrHandlerCapabilityInvalid
		}
		connectors[identity] = true
		connections[connectionKey] = connectorKey
	}
	files := map[string]bool{}
	for _, raw := range d.FileCapabilities {
		operation := strings.TrimSpace(raw)
		if !supportedFileOperation(operation) || files[operation] {
			return ErrHandlerCapabilityInvalid
		}
		files[operation] = true
	}
	notifications := map[string]bool{}
	for _, raw := range d.NotificationEventTypes {
		key := strings.TrimSpace(raw)
		if key == "" || notifications[key] {
			return ErrHandlerCapabilityInvalid
		}
		notifications[key] = true
	}
	workflows := map[string]bool{}
	for _, grant := range d.Workflows {
		key := strings.TrimSpace(grant.Key)
		if workflows[key] || !grant.Valid() {
			return ErrHandlerCapabilityInvalid
		}
		workflows[key] = true
	}
	aggregates := map[string]bool{}
	for _, capability := range d.CrossTenantAggregates {
		key := strings.TrimSpace(capability.Key)
		if key == "" || aggregates[key] || !capability.Valid() {
			return ErrHandlerCapabilityInvalid
		}
		aggregates[key] = true
	}
	if d.TargetOrganization != nil && !d.TargetOrganization.Valid() {
		return ErrHandlerCapabilityInvalid
	}
	if d.OrganizationUnitDelivery != nil && (!d.OrganizationUnitDelivery.Valid() || !organizationUnitDeliveryTargetMatches(d.TargetOrganization, *d.OrganizationUnitDelivery)) {
		return ErrHandlerCapabilityInvalid
	}
	if d.TargetOrganization != nil && d.TargetOrganization.Source == TargetOrganizationSourceDeliveredOrganizationUnit && d.OrganizationUnitDelivery == nil {
		return ErrHandlerCapabilityInvalid
	}
	if d.IdentityHandlerDelivery != nil && !d.IdentityHandlerDelivery.Valid() {
		return ErrHandlerCapabilityInvalid
	}
	if d.AccountErasure != nil && (!d.AccountErasure.Valid() || d.TargetOrganization == nil) {
		return ErrHandlerCapabilityInvalid
	}
	if d.AccountErasure != nil {
		required := []string{d.AccountErasure.ProfileBinding.ObjectKey}
		for _, operation := range d.AccountErasure.Operations {
			if operation == AccountErasureStage {
				required = append(required, d.AccountErasure.RequestObjectKey)
			}
		}
		for _, objectKey := range required {
			allowed := false
			for _, capability := range d.ObjectCapabilities {
				if capability.ObjectKey != objectKey {
					continue
				}
				for _, operation := range capability.Operations {
					if operation == ObjectCapabilityGetForUpdate {
						allowed = true
					}
				}
			}
			if !allowed {
				return ErrHandlerCapabilityInvalid
			}
		}
	}
	if d.IdentityHandlerDelivery != nil && d.TargetOrganization != nil {
		for _, operation := range d.IdentityHandlerDelivery.Operations {
			if operation == IdentityHandlerCreateTenant {
				return ErrHandlerCapabilityInvalid
			}
		}
	}
	if d.IdentityHandlerDelivery != nil && handlerDeliveryMutatesIdentity(d.IdentityHandlerDelivery.Operations) && d.TargetOrganization == nil {
		return ErrHandlerCapabilityInvalid
	}
	if d.OrganizationUnitCatalog != nil && !d.OrganizationUnitCatalog.Valid() {
		return ErrHandlerCapabilityInvalid
	}
	if d.TenantIdentityUsage != nil && !d.TenantIdentityUsage.Valid() {
		return ErrHandlerCapabilityInvalid
	}
	return nil
}

func supportedFileOperation(operation string) bool {
	switch operation {
	case FileOperationVerifyClean, FileOperationOpenVerified, FileOperationIssueDownload, FileOperationCreateDerived, FileOperationIngestUpload, FileOperationInspectUpload, FileOperationRunJob, FileOperationReadKnowledge, FileOperationBindKnowledge:
		return true
	default:
		return false
	}
}

func organizationUnitDeliveryTargetMatches(target *ActionTargetOrganizationCapability, capability OrganizationUnitDeliveryCapability) bool {
	if target == nil || !capability.Valid() {
		return false
	}
	for _, operation := range capability.Operations {
		switch operation {
		case OrganizationUnitDeliveryCreate:
			switch capability.ParentSource {
			case OrganizationUnitParentSourceTenantCompany:
				if target.Source != TargetOrganizationSourceDeliveredOrganizationUnit {
					return false
				}
			case OrganizationUnitParentSourceTargetOrganization:
				if target.Source != TargetOrganizationSourceExplicit && target.Source != TargetOrganizationSourceRecordOwner {
					return false
				}
			default:
				return false
			}
		case OrganizationUnitDeliveryResolve:
			if target.Source != TargetOrganizationSourceExplicit && target.Source != TargetOrganizationSourceRecordOwner {
				return false
			}
		case OrganizationUnitDeliveryRename, OrganizationUnitDeliveryDisable:
			if target.Source != TargetOrganizationSourceRecordOwner {
				return false
			}
		}
	}
	return true
}

func handlerDeliveryMutatesIdentity(operations []IdentityHandlerOperation) bool {
	for _, operation := range operations {
		if operation == IdentityHandlerCreate || operation == IdentityHandlerUpdate || operation == IdentityHandlerDisable {
			return true
		}
	}
	return false
}

// BusinessHandler is implemented by generated wrappers. It is the erased
// Runtime registry boundary; user handlers keep the strongly typed Handler
// shape above.
type BusinessHandler interface {
	Descriptor() HandlerDescriptor
	Invoke(context.Context, ActionExecution, json.RawMessage) (json.RawMessage, error)
}

// NativeBusinessHandler is the in-process fast path implemented by typed
// project handlers. accepted is false when input is not the handler's exact Go
// input type, allowing Runtime callers without a native value to use Invoke.
// Runtime still validates and governs the metadata projection before calling
// this method.
type NativeBusinessHandler interface {
	BusinessHandler
	InvokeNative(context.Context, ActionExecution, any) (output json.RawMessage, accepted bool, err error)
}
