package definitionmodel

import (
	"encoding/json"
	"strings"

	localizationmodel "github.com/domainry/domainry-runtime/runtime/domain/localization/model"
)

type FieldValidation struct {
	MinLength    int         `json:"min_length,omitempty"`
	MaxLength    int         `json:"max_length,omitempty"`
	Min          json.Number `json:"min,omitempty"`
	Max          json.Number `json:"max,omitempty"`
	MinExclusive bool        `json:"min_exclusive,omitempty"`
	MaxExclusive bool        `json:"max_exclusive,omitempty"`
	Pattern      string      `json:"pattern,omitempty"`
	Options      []string    `json:"options,omitempty"`
	Target       string      `json:"target,omitempty"`
}

type FieldSchema struct {
	GeneratedCode GeneratedCode                      `json:"generated_code,omitzero"`
	Key           string                             `json:"key"`
	Name          string                             `json:"name"`
	Description   string                             `json:"description,omitempty"`
	Type          string                             `json:"type"`
	I18n          localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Config        map[string]any                     `json:"config,omitempty"`
	Validation    FieldValidation                    `json:"validation,omitempty"`
	Options       any                                `json:"options,omitempty"`
	Required      bool                               `json:"required"`
	Unique        bool                               `json:"unique,omitempty"`
	Default       any                                `json:"default,omitempty"`
	DefaultValue  any                                `json:"default_value,omitempty"`
	// DisabledAt is set when the field has been soft-disabled.
	// ensureObjectStorage skips disabled fields (no physical DROP).
	DisabledAt string `json:"disabled_at,omitempty"`
	// Sensitive closes the field for every principal whose access bundle
	// carries no explicit field policy for it: read, write and export are all
	// refused instead of inheriting the object-level grant. A credential or a
	// derivative of one (a PIN fingerprint, a token hash) is declared this way
	// so that a Role added later, or one the author forgot to restrict, cannot
	// publish it through the record and list routes.
	Sensitive bool `json:"sensitive,omitempty"`
	// Upgrade declares how rows that predate this field are treated when a
	// later definition version adds the field to a populated object.
	Upgrade *FieldUpgradeRule `json:"upgrade,omitempty"`
}

const (
	// FieldUpgradeBackfill writes BackfillValue into every existing row whose
	// column is still NULL when the field is added.
	FieldUpgradeBackfill = "backfill"
	// FieldUpgradeExempt keeps existing rows valid without the field: the
	// required check is skipped while the stored value stays empty.
	FieldUpgradeExempt = "exempt"
)

// FieldUpgradeRule is the definition-time contract for existing rows when a
// field is introduced by a definition version upgrade.
type FieldUpgradeRule struct {
	ExistingRows  string `json:"existing_rows"`
	BackfillValue any    `json:"backfill_value,omitempty"`
}

// FieldExemptsExistingRows reports whether the field declares the exempt rule.
func (f FieldSchema) FieldExemptsExistingRows() bool {
	return f.Upgrade != nil && strings.TrimSpace(f.Upgrade.ExistingRows) == FieldUpgradeExempt
}

// FieldBackfillValue returns the value written into rows that predate the
// field: an explicit backfill rule wins, otherwise the declared default.
func (f FieldSchema) FieldBackfillValue() any {
	if f.Upgrade != nil && strings.TrimSpace(f.Upgrade.ExistingRows) == FieldUpgradeBackfill && f.Upgrade.BackfillValue != nil {
		return f.Upgrade.BackfillValue
	}
	if f.DefaultValue != nil {
		return f.DefaultValue
	}
	return f.Default
}

type ValidationSchema struct {
	RelationGuard  *RelationGuard                     `json:"relation_guard,omitempty"`
	AggregateLimit *AggregateLimit                    `json:"aggregate_limit,omitempty"`
	Key            string                             `json:"key"`
	ObjectKey      string                             `json:"object_key"`
	Type           string                             `json:"type"`
	FieldKey       string                             `json:"field_key,omitempty"`
	Fields         []string                           `json:"fields,omitempty"`
	Severity       string                             `json:"severity,omitempty"`
	Message        string                             `json:"message,omitempty"`
	I18n           localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Config         map[string]any                     `json:"config,omitempty"`
}

// ProjectRelation is derived from a static relation between two project
// objects. Each endpoint carries the edge for transactional integrity checks.
type ProjectRelation struct {
	Source string `json:"source"`
	Field  string `json:"field"`
	Target string `json:"target"`
}

type ObjectSchema struct {
	ProjectRelations  []ProjectRelation                  `json:"project_relations,omitempty"`
	StateMachineField string                             `json:"-"`
	Key               string                             `json:"key"`
	Name              string                             `json:"name"`
	Description       string                             `json:"description"`
	I18n              localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Fields            []FieldSchema                      `json:"fields"`
	Validations       []ValidationSchema                 `json:"validations,omitempty"`
	// AuthorizationParent makes this append-only dependent object inherit its
	// parent's read scope. Internal creates require an authorized parent plan
	// in the same Action and inherit that parent's organization. The creating
	// actor remains the owner user/audit actor; no source ACL predicate is copied.
	AuthorizationParent *ObjectAuthorizationParent `json:"authorization_parent,omitempty"`
	// Capabilities is the source declaration for the generic record API.
	// Nil means the Runtime standard set; a non-nil value can only remove
	// operations the object does not support. The authorization compiler turns
	// the effective set into exact object Action/Permission pairs.
	Capabilities *ObjectCapabilitySet `json:"capabilities,omitempty"`
	// DirectGrantCapabilities is the subset of executable generic record
	// operations that tenant administrators may add to human-authored roles.
	// Other executable operations remain available to code-owned role bundles.
	DirectGrantCapabilities *ObjectCapabilitySet   `json:"direct_grant_capabilities,omitempty"`
	LifecyclePolicy         *ObjectLifecyclePolicy `json:"lifecycle_policy,omitempty"`
	LedgerPolicy            *ObjectLedgerPolicy    `json:"ledger_policy,omitempty"`
	// ExportAssurancePolicy applies the shared assurance grant contract to
	// object exports. Record-bound selector fields are intentionally not used.
	ExportAssurancePolicy *ActionAssurancePolicy `json:"export_assurance_policy,omitempty"`
	PublicResources       []ObjectPublicResource `json:"public_resources,omitempty"`
	Config                map[string]any         `json:"config,omitempty"`
}

type ObjectAuthorizationParent struct {
	ObjectKey     string `json:"object_key"`
	RelationField string `json:"relation_field"`
}

// ObjectPublicResource is a code-governed anonymous projection of one
// business Object. AccessKeyField is an opaque capability key, StateField and
// ActiveState are the revocation gate, and Fields is the complete public JSON
// allowlist. No generic Record identity is part of the response contract.
type ObjectPublicResource struct {
	Key            string                     `json:"key"`
	AccessKeyField string                     `json:"access_key_field"`
	StateField     string                     `json:"state_field"`
	ActiveState    string                     `json:"active_state"`
	Fields         []string                   `json:"fields"`
	Files          []ObjectPublicResourceFile `json:"files,omitempty"`
}

// ObjectPublicResourceFile binds a public relation to immutable upload
// evidence on its target Object. Runtime serves bytes only after the current
// relation, target metadata, clean scan receipt, size and SHA-256 all agree.
type ObjectPublicResourceFile struct {
	FieldKey               string `json:"field_key"`
	FileIDField            string `json:"file_id_field"`
	FilenameField          string `json:"filename_field"`
	MediaTypeField         string `json:"media_type_field"`
	ByteSizeField          string `json:"byte_size_field"`
	ContentSHA256Field     string `json:"content_sha256_field"`
	DisabledBooleanField   string `json:"disabled_boolean_field,omitempty"`
	DisabledTimestampField string `json:"disabled_timestamp_field,omitempty"`
}

// ObjectCapabilitySet declares which generic record operations are real for
// one ObjectSchema. It is deliberately closed and boolean so an authored false
// cannot be confused with a missing or differently named operation.
type ObjectCapabilitySet struct {
	Create bool `json:"create"`
	Read   bool `json:"read"`
	Update bool `json:"update"`
	Delete bool `json:"delete"`
	Import bool `json:"import"`
	Export bool `json:"export"`
}

// StandardObjectCapabilities is the default for an ordinary mutable object.
// Export is included because Runtime publishes a generic export API.
func StandardObjectCapabilities() ObjectCapabilitySet {
	return ObjectCapabilitySet{Create: true, Read: true, Update: true, Delete: true, Import: true, Export: true}
}

// EffectiveObjectCapabilities applies source declarations and lifecycle
// invariants in one place. Append-only objects can be created and read but can
// never expose generic update/delete, even if malformed source data asks for
// them. An explicit capability set may further remove any endpoint.
func EffectiveObjectCapabilities(object ObjectSchema) ObjectCapabilitySet {
	capabilities := StandardObjectCapabilities()
	if object.Capabilities != nil {
		capabilities = *object.Capabilities
	}
	if object.LifecyclePolicy != nil && strings.TrimSpace(object.LifecyclePolicy.Mode) == ObjectLifecycleAppendOnly {
		capabilities.Update = false
		capabilities.Delete = false
	}
	return capabilities
}

// EffectiveObjectDirectGrantCapabilities never makes a non-executable
// operation grantable. Omission is fail-closed: a product must explicitly
// declare which generic operations administrators may add to authored roles.
func EffectiveObjectDirectGrantCapabilities(object ObjectSchema) ObjectCapabilitySet {
	executable := EffectiveObjectCapabilities(object)
	if object.DirectGrantCapabilities == nil {
		return ObjectCapabilitySet{}
	}
	direct := *object.DirectGrantCapabilities
	direct.Create = direct.Create && executable.Create
	direct.Read = direct.Read && executable.Read
	direct.Update = direct.Update && executable.Update
	direct.Delete = direct.Delete && executable.Delete
	direct.Import = direct.Import && executable.Import
	direct.Export = direct.Export && executable.Export
	return direct
}

const (
	ObjectLifecycleMutable             = "mutable"
	ObjectLifecycleSoftDeleteOnly      = "soft_delete_only"
	ObjectLifecycleAppendOnly          = "append_only"
	ObjectLifecycleImmutableAfterState = "immutable_after_state"
)

// RecordRetentionBinding only names an existing Lifecycle policy. Hold
// state, deadlines, release authority and the clock belong to the host.
type RecordRetentionBinding struct {
	PolicyKey string `json:"policy_key"`
}

func (o ObjectSchema) HasRecordRetention() bool {
	return o.LifecyclePolicy != nil && o.LifecyclePolicy.Retention != nil
}

// ObjectLifecyclePolicy is a business-neutral record mutation contract.
// StateField and ImmutableStates are only meaningful for immutable_after_state.
type ObjectLifecyclePolicy struct {
	Retention       *RecordRetentionBinding `json:"retention,omitempty"`
	Mode            string                  `json:"mode"`
	StateField      string                  `json:"state_field,omitempty"`
	ImmutableStates []string                `json:"immutable_states,omitempty"`
	// RestoreStatus is a single live status for soft_delete_only objects.
	RestoreStatus string `json:"restore_status,omitempty"`
}

// RestoreTarget is shared by model checks and the restore planner.
func (p ObjectLifecyclePolicy) RestoreTarget() string {
	if p.RestoreStatus != "" {
		return p.RestoreStatus
	}
	return "active"
}

const (
	ObjectLedgerIntegritySHA256Chain = "sha256_chain"
	ObjectLedgerSignatureNone        = "none"
	ObjectLedgerSignatureHMACSHA256  = "hmac_sha256"
)

// ObjectLedgerPolicy opts an append-only object into the canonical Runtime
// ledger field contract and integrity verification behavior.
type ObjectLedgerPolicy struct {
	AccountObject string `json:"account_object"`
	Integrity     string `json:"integrity"`
	Signature     string `json:"signature,omitempty"`
}

type ActionSchema struct {
	Key                   string                             `json:"key"`
	ObjectKey             string                             `json:"object_key"`
	Label                 string                             `json:"label"`
	PermissionGrantMode   string                             `json:"permission_grant_mode,omitempty"`
	I18n                  localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Kind                  string                             `json:"kind"`
	RiskLevel             string                             `json:"risk_level,omitempty"`
	Preconditions         []string                           `json:"preconditions"`
	AuditEvent            string                             `json:"audit_event"`
	AuditPolicy           string                             `json:"audit_policy,omitempty"`
	InputType             string                             `json:"input_type,omitempty"`
	OutputType            string                             `json:"output_type,omitempty"`
	PayloadFields         []ActionPayloadField               `json:"payload_fields,omitempty"`
	OutputFields          []ActionOutputField                `json:"output_fields,omitempty"`
	Defaults              map[string]any                     `json:"defaults,omitempty"`
	OptimisticConcurrency bool                               `json:"optimistic_concurrency,omitempty"`
	ConcurrencyField      string                             `json:"concurrency_field,omitempty"`
	AssurancePolicy       *ActionAssurancePolicy             `json:"assurance_policy,omitempty"`
	EffectSet             *ActionEffectSet                   `json:"effect_set,omitempty"`
	FileOperations        []string                           `json:"file_operations,omitempty"`
	TargetOrganization    *ActionTargetOrganizationPolicy    `json:"target_organization,omitempty"`
	OrganizationUnit      *ActionOrganizationUnitPolicy      `json:"organization_unit,omitempty"`
}

type ActionOrganizationUnitPolicy struct {
	Operations      []string `json:"operations"`
	NodeTypes       []string `json:"node_types"`
	ParentSource    string   `json:"parent_source,omitempty"`
	RetargetCreated bool     `json:"retarget_created,omitempty"`
}

const DefaultBusinessActionAuditEvent = "business_action_executed"

const (
	ActionAuditPolicyAlways        = "always"
	ActionAuditPolicyMutationsOnly = "mutations_only"
)

// EffectiveActionAuditPolicy preserves the historical always-audit behavior
// unless a code-owned Handler explicitly declares that successful invocations
// without staged record mutations are polling no-ops rather than business
// events. Failures remain audited independently of this success policy.
func EffectiveActionAuditPolicy(action ActionSchema) string {
	if strings.TrimSpace(action.AuditPolicy) == ActionAuditPolicyMutationsOnly {
		return ActionAuditPolicyMutationsOnly
	}
	return ActionAuditPolicyAlways
}

// EffectiveActionAuditEvent returns the stable technical event used when an
// Action does not need a business-specific subscription event. The Action key
// remains part of audit metadata, so the default does not collapse distinct
// business operations into an indistinguishable audit record.
func EffectiveActionAuditEvent(action ActionSchema) string {
	if event := strings.TrimSpace(action.AuditEvent); event != "" {
		return event
	}
	return DefaultBusinessActionAuditEvent
}

// ActionPermissionSubject decomposes the canonical Action key for SDK metadata
// that still represents a permission as resource plus operation. Authorization
// must compare the complete Action key directly; this helper is not a mapping.
func ActionPermissionSubject(action ActionSchema) (string, string) {
	key := strings.TrimSpace(action.Key)
	objectKey := strings.TrimSpace(action.ObjectKey)
	if objectKey != "" && strings.HasPrefix(key, objectKey+".") {
		return objectKey, strings.TrimSpace(strings.TrimPrefix(key, objectKey+"."))
	}
	separator := strings.LastIndex(key, ".")
	if separator <= 0 || separator == len(key)-1 {
		return "", key
	}
	return strings.TrimSpace(key[:separator]), strings.TrimSpace(key[separator+1:])
}

const (
	ActionKindObjectCreate      = "object_create"
	ActionKindObjectOperation   = "object_operation"
	ActionKindBulkOperation     = "bulk_operation"
	ActionKindRecordUpdate      = "record_update"
	ActionKindRecordDelete      = "record_delete"
	ActionKindRecordRestore     = "record_restore"
	ActionKindTransitionState   = "transition_state"
	ActionKindConditionalUpdate = "conditional_update"
	ActionKindRecordOperation   = "record_operation"
)

func ActionKindValues() []string {
	return []string{
		ActionKindBulkOperation,
		ActionKindConditionalUpdate,
		ActionKindObjectCreate,
		ActionKindObjectOperation,
		ActionKindRecordDelete,
		ActionKindRecordOperation,
		ActionKindRecordRestore,
		ActionKindRecordUpdate,
		ActionKindTransitionState,
	}
}

// ActionEffectSet is the immutable, compiler-owned record access envelope of a
// published Action. Runtime derives it from the fixed System Operation or
// generated Business Handler capability contract.
type ActionEffectSet struct {
	Read  []ActionObjectEffect `json:"read"`
	Write []ActionObjectEffect `json:"write"`
}

type ActionObjectEffect struct {
	ObjectKey  string   `json:"object_key"`
	Fields     []string `json:"fields"`
	Operations []string `json:"operations,omitempty"`
}

type ActionTargetOrganizationPolicy struct {
	Source   string `json:"source"`
	Input    string `json:"input,omitempty"`
	NodeType string `json:"node_type,omitempty"`
}

const (
	ActionTargetOrganizationSourceExplicit                             = "explicit"
	ActionTargetOrganizationSourceExplicitOrSoleAuthorizedOrganization = "explicit_or_sole_authorized_organization"
	ActionTargetOrganizationSourceRecordOwner                          = "record_owner"
	ActionTargetOrganizationSourceDeliveredOrganizationUnit            = "delivered_organization_unit"
	ActionTargetOrganizationInputInvocation                            = "target_organization_id"
)

const (
	ActionAssuranceNormalLogin      = "normal_login"
	ActionAssuranceRecentReauth     = "recent_reauth"
	ActionAssuranceOTP              = "otp"
	ActionAssuranceMakerChecker     = "maker_checker"
	ActionAssuranceWorkflowApproval = "workflow_approval"
)

type ActionAssurancePolicy struct {
	RequiredMethods           []string `json:"required_methods"`
	RecentReauthMaxAgeSeconds int      `json:"recent_reauth_max_age_seconds,omitempty"`
	ApprovalVersionField      string   `json:"approval_version_field,omitempty"`
	ApprovalHashField         string   `json:"approval_hash_field,omitempty"`
	MakerField                string   `json:"maker_field,omitempty"`
}

func (p *ActionAssurancePolicy) Requires(method string) bool {
	if p == nil {
		return false
	}
	for _, required := range p.RequiredMethods {
		if strings.TrimSpace(required) == method {
			return true
		}
	}
	return false
}

const ObjectExportAssuranceActionPrefix = "record.export:"

// ObjectExportAssuranceActionKey is the stable synthetic action binding used
// by trusted assurance issuers and the Runtime export verifier.
func ObjectExportAssuranceActionKey(objectKey string) string {
	return ObjectExportAssuranceActionPrefix + objectKey
}

const (
	// ActionPayloadTypeObject is the only composite payload field type. It is
	// legal only with a non-empty Fields list.
	ActionPayloadTypeObject = "object"
	// ActionPayloadMaxDepth bounds nesting; the top-level payload_fields list is
	// depth 1.
	ActionPayloadMaxDepth = 4
	// ActionPayloadMaxLeafFields bounds the total number of scalar leaves in one
	// Action payload contract, counted across every nesting level.
	ActionPayloadMaxLeafFields = 200
	// ActionPayloadMaxItems is the absolute item ceiling of one repeated field
	// and the default max_items when the definition declares none.
	ActionPayloadMaxItems = 200
)

// ActionPayloadField is one node of the Action payload contract. Scalar leaves
// carry a Runtime field type; Type "object" with Fields declares a nested
// object; Repeated wraps either shape in an array. Action.Defaults only apply
// to top-level keys; nested defaults use DefaultValue on the nested field.
type ActionPayloadField struct {
	Key             string                             `json:"key"`
	Name            string                             `json:"name,omitempty"`
	Description     string                             `json:"description,omitempty"`
	Type            string                             `json:"type,omitempty"`
	Options         []string                           `json:"options,omitempty"`
	I18n            localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Required        bool                               `json:"required,omitempty"`
	Repeated        bool                               `json:"repeated,omitempty"`
	Fields          []ActionPayloadField               `json:"fields,omitempty"`
	MinItems        *int                               `json:"min_items,omitempty"`
	MaxItems        *int                               `json:"max_items,omitempty"`
	SourceObjectKey string                             `json:"source_object_key,omitempty"`
	SourceFieldKey  string                             `json:"source_field_key,omitempty"`
	TargetObjectKey string                             `json:"target_object_key,omitempty"`
	DefaultValue    any                                `json:"default_value,omitempty"`
}

// IsObject reports whether the field declares a nested object shape.
func (f ActionPayloadField) IsObject() bool {
	return strings.TrimSpace(f.Type) == ActionPayloadTypeObject
}

// ActionPayloadFieldIsStructured reports whether any payload field, at any
// nesting level, uses the structured (repeated or nested object) contract.
// Legacy scalar-only Actions keep the flat Record normalization path.
func ActionPayloadFieldIsStructured(action ActionSchema) bool {
	return actionPayloadFieldsStructured(action.PayloadFields)
}

func actionPayloadFieldsStructured(fields []ActionPayloadField) bool {
	for _, field := range fields {
		if field.Repeated || len(field.Fields) > 0 || field.IsObject() {
			return true
		}
	}
	return false
}

// ActionOutputField preserves the source-field lineage of a generated Handler
// result. Runtime uses this closed contract to re-apply caller field security
// after trusted business code has completed its internal reads.
type ActionOutputField struct {
	Key                                string   `json:"key"`
	Type                               string   `json:"type"`
	SourceObjectKey                    string   `json:"source_object_key,omitempty"`
	SourceFieldKey                     string   `json:"source_field_key,omitempty"`
	Required                           bool     `json:"required,omitempty"`
	Repeated                           bool     `json:"repeated,omitempty"`
	OrganizationUnitSnapshotObjectKeys []string `json:"organization_unit_snapshot_object_keys,omitempty"`
}

type WorkflowSchema struct {
	DefinitionVersionID string                             `json:"-"`
	PublishedVersion    int                                `json:"-"`
	Key                 string                             `json:"key"`
	Name                string                             `json:"name"`
	I18n                localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Trigger             map[string]any                     `json:"trigger"`
	Condition           map[string]any                     `json:"condition"`
	Action              map[string]any                     `json:"action"`
	TriggerContract     *WorkflowTriggerContract           `json:"trigger_contract,omitempty"`
	ConditionContract   *WorkflowConditionContract         `json:"condition_contract,omitempty"`
	ActionContract      *WorkflowActionContract            `json:"action_contract,omitempty"`
	InputFields         []WorkflowInputField               `json:"input_fields,omitempty"`
	Enabled             bool                               `json:"enabled"`
	RunAs               string                             `json:"run_as,omitempty"`
	IdempotencyKeys     []string                           `json:"idempotency_keys,omitempty"`
	Retry               *WorkflowRetryPolicy               `json:"retry,omitempty"`
	DeadLetterPolicy    map[string]any                     `json:"dead_letter_policy,omitempty"`
	TimeoutSeconds      int                                `json:"timeout_seconds,omitempty"`
	AuditEvent          string                             `json:"audit_event,omitempty"`
	Graph               *WorkflowGraphSchema               `json:"graph,omitempty"`
}

type WorkflowInputField struct {
	Key          string                             `json:"key"`
	Name         string                             `json:"name,omitempty"`
	Description  string                             `json:"description,omitempty"`
	Type         string                             `json:"type"`
	Options      []string                           `json:"options,omitempty"`
	Required     bool                               `json:"required,omitempty"`
	DefaultValue any                                `json:"default_value,omitempty"`
	I18n         localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
}

// WorkflowGraphSchema is the persisted Graph V2 visual and execution contract.
// Runtime behavior is derived from typed trigger, condition, node and action
// contracts; the untyped summary maps are descriptive metadata only.
type WorkflowGraphSchema struct {
	Version  int                 `json:"version"`
	Nodes    []WorkflowGraphNode `json:"nodes"`
	Edges    []WorkflowGraphEdge `json:"edges"`
	Viewport map[string]float64  `json:"viewport,omitempty"`
}

type WorkflowGraphNode struct {
	ID       string                             `json:"id"`
	Type     string                             `json:"type"`
	Name     string                             `json:"name"`
	I18n     localizationmodel.LocalizedTextMap `json:"i18n,omitempty"`
	Position map[string]any                     `json:"position,omitempty"`
	Config   map[string]any                     `json:"config,omitempty"`
	Contract *WorkflowNodeContract              `json:"contract,omitempty"`
}

// WorkflowEventWaitContract binds one verified Integration mapping to a
// waiting execution. Delivery carries wait_execution_id and the same
// project correlation value that was present at the start of the wait.
type WorkflowEventWaitContract struct {
	MappingKey       string `json:"mapping_key"`
	Provider         string `json:"provider"`
	EventType        string `json:"event_type"`
	CorrelationField string `json:"correlation_field"`
	TimeoutSeconds   int64  `json:"timeout_seconds"`
}

type WorkflowNodeContract struct {
	WaitEvent *WorkflowEventWaitContract          `json:"wait_event,omitempty"`
	Condition *WorkflowConditionContract          `json:"condition,omitempty"`
	Approval  *WorkflowApprovalNodeContract       `json:"approval,omitempty"`
	Action    *WorkflowBusinessActionNodeContract `json:"action,omitempty"`
	CC        *WorkflowCCNodeContract             `json:"cc,omitempty"`
	Timer     *WorkflowTimerNodeContract          `json:"timer,omitempty"`
	AgentTask *WorkflowAgentTaskNodeContract      `json:"agent_task,omitempty"`
}

type WorkflowAgentTaskNodeContract struct {
	TaskKey         string                    `json:"task_key"`
	TaskVersion     string                    `json:"task_version"`
	Identity        WorkflowAgentTaskIdentity `json:"identity"`
	Input           map[string]any            `json:"input"`
	OutputVariable  string                    `json:"output_variable"`
	ExecutionMode   string                    `json:"execution_mode"`
	TimeoutSeconds  int                       `json:"timeout_seconds,omitempty"`
	Retry           *WorkflowRetryPolicy      `json:"retry,omitempty"`
	OnError         string                    `json:"on_error,omitempty"`
	AllowedObjects  []string                  `json:"allowed_objects,omitempty"`
	AllowedActions  []string                  `json:"allowed_actions,omitempty"`
	AllowedOutcomes []string                  `json:"allowed_outcomes,omitempty"`
}

type WorkflowAgentTaskIdentity struct {
	Mode         string `json:"mode"`
	PrincipalKey string `json:"principal_key,omitempty"`
}

type WorkflowTimerNodeContract struct {
	TimerKey            string `json:"timer_key,omitempty"`
	Purpose             string `json:"purpose,omitempty"`
	At                  string `json:"at,omitempty"`
	DurationSeconds     int64  `json:"duration_seconds,omitempty"`
	SourceField         string `json:"source_field,omitempty"`
	OffsetSeconds       int    `json:"offset_seconds,omitempty"`
	Timezone            string `json:"timezone,omitempty"`
	BusinessCalendarKey string `json:"business_calendar_key,omitempty"`
}

type WorkflowApprovalNodeContract struct {
	Mode                string                     `json:"mode"`
	RequiredApprovals   int                        `json:"required_approvals,omitempty"`
	Title               string                     `json:"title,omitempty"`
	Resolvers           []WorkflowAssigneeResolver `json:"resolvers"`
	ResolverMode        string                     `json:"resolver_mode,omitempty"`
	EmptyAssigneePolicy string                     `json:"empty_assignee_policy,omitempty"`
	DueSeconds          int                        `json:"due_seconds,omitempty"`
	ReminderActionKey   string                     `json:"reminder_action_key,omitempty"`
	ReminderInput       map[string]any             `json:"reminder_input,omitempty"`
	EscalationSeconds   int                        `json:"escalation_seconds,omitempty"`
	EscalationResolvers []WorkflowAssigneeResolver `json:"escalation_resolvers,omitempty"`
	// Route makes the node's electorate a per-instance approval route chosen
	// when the process starts instead of a template-fixed resolver list. When
	// it is present the node's Mode and RequiredApprovals are ignored; every
	// step carries its own mode and threshold.
	Route *WorkflowApprovalRouteContract `json:"route,omitempty"`
}

// WorkflowApprovalRouteContract is the definition-time envelope of a
// per-instance approval route. Source is the only supported authority for the
// route steps and is currently always "instance": the initiating Action stages
// the route and the durable route rows are the runtime electorate.
type WorkflowApprovalRouteContract struct {
	Source                 string   `json:"source"`
	MinSteps               int      `json:"min_steps,omitempty"`
	MaxSteps               int      `json:"max_steps,omitempty"`
	MaxAssigneesPerStep    int      `json:"max_assignees_per_step,omitempty"`
	EligibleRoles          []string `json:"eligible_roles,omitempty"`
	DeferredSteps          string   `json:"deferred_steps,omitempty"`
	DeferredConfigurer     string   `json:"deferred_configurer,omitempty"`
	RevalidateOnActivation string   `json:"revalidate_on_activation,omitempty"`
}

type WorkflowAssigneeResolver struct {
	Type         string         `json:"type"`
	Priority     int            `json:"priority,omitempty"`
	UserIDs      []string       `json:"user_ids,omitempty"`
	RoleKey      string         `json:"role_key,omitempty"`
	Field        string         `json:"field,omitempty"`
	UserField    string         `json:"user_field,omitempty"`
	ResolverKey  string         `json:"resolver_key,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
	Source       string         `json:"source,omitempty"`
	RelationPath []string       `json:"relation_path,omitempty"`
	RoleField    string         `json:"role_field,omitempty"`
	MaxDepth     int            `json:"max_depth,omitempty"`
}

type WorkflowBusinessActionNodeContract struct {
	ActionKey      string               `json:"action_key"`
	ObjectKey      string               `json:"object_key,omitempty"`
	RecordID       string               `json:"record_id,omitempty"`
	Input          map[string]any       `json:"input,omitempty"`
	OutputVariable string               `json:"output_variable,omitempty"`
	TimeoutSeconds int                  `json:"timeout_seconds,omitempty"`
	Retry          *WorkflowRetryPolicy `json:"retry,omitempty"`
	OnError        string               `json:"on_error,omitempty"`
}

type WorkflowCCNodeContract struct {
	NotificationActionKey string                     `json:"notification_action_key"`
	Resolvers             []WorkflowAssigneeResolver `json:"resolvers"`
	Input                 map[string]any             `json:"input,omitempty"`
}

type WorkflowGraphEdge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Branch string `json:"branch,omitempty"`
	Label  string `json:"label,omitempty"`
}

type WorkflowTriggerContract struct {
	Type       string   `json:"type,omitempty"`
	ObjectKey  string   `json:"object_key,omitempty"`
	ObjectKeys []string `json:"object_keys,omitempty"`
	FieldKey   string   `json:"field_key,omitempty"`
	Offset     string   `json:"offset,omitempty"`
	Event      string   `json:"event,omitempty"`
}

type WorkflowConditionContract struct {
	Type       string                      `json:"type,omitempty"`
	Field      string                      `json:"field,omitempty"`
	Value      any                         `json:"value,omitempty"`
	Expression string                      `json:"expression,omitempty"`
	Operator   string                      `json:"operator,omitempty"`
	Conditions []WorkflowConditionContract `json:"conditions,omitempty"`
	Condition  *WorkflowConditionContract  `json:"condition,omitempty"`
	Fields     map[string]any              `json:"fields,omitempty"`
}

type WorkflowActionContract struct {
	Type      string         `json:"type,omitempty"`
	ObjectKey string         `json:"object_key,omitempty"`
	ActionKey string         `json:"action_key,omitempty"`
	Patch     map[string]any `json:"patch,omitempty"`
	Binding   string         `json:"binding,omitempty"`
}

type WorkflowRetryPolicy struct {
	MaxAttempts  int `json:"max_attempts,omitempty"`
	DelaySeconds int `json:"delay_seconds,omitempty"`
}
