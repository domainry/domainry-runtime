package definitionmodel

// RecordPolicySet is a code-owned set of declarative rules on one object.
// It contains neither callbacks nor storage configuration.
type RecordPolicySet struct {
	ObjectKey            string                `json:"object_key"`
	AtLeastOneOf         []AtLeastOneOf        `json:"at_least_one_of,omitempty"`
	RequireWhen          []RequireWhen         `json:"require_when,omitempty"`
	CompareFields        []CompareFields       `json:"compare_fields,omitempty"`
	RequireTrue          []RequireTrue         `json:"require_true,omitempty"`
	ThresholdPermissions []ThresholdPermission `json:"threshold_permissions,omitempty"`
	StateMachine         *StateMachine         `json:"state_machine,omitempty"`
	FieldLocks           []FieldLock           `json:"field_locks,omitempty"`
}

// RequireWhen uses exactly one predicate. A pointer distinguishes a comparison
// with false from the absence of a boolean predicate.
type RequireWhen struct {
	Key            string   `json:"key"`
	Field          string   `json:"field"`
	OneOf          []string `json:"one_of,omitempty"`
	EqualsBool     *bool    `json:"equals_bool,omitempty"`
	Missing        bool     `json:"missing,omitempty"`
	RequiredFields []string `json:"required_fields"`
}

// StateMachine restricts a required select field to an initial value and an
// explicit graph. Each edge names the registered Action allowed to take it.
type StateMachine struct {
	Key         string       `json:"key"`
	Field       string       `json:"field"`
	Initial     string       `json:"initial"`
	Transitions []Transition `json:"transitions"`
}

type Transition struct {
	From            string   `json:"from"`
	To              string   `json:"to"`
	ActionKey       string   `json:"action_key"`
	RequiredFields  []string `json:"required_fields,omitempty"`
	UnchangedFields []string `json:"unchanged_fields,omitempty"`
}

// FieldLock protects the listed fields when the previous record was in one
// of States. Transition.UnchangedFields protects the write entering a state.
type FieldLock struct {
	Key        string   `json:"key"`
	StateField string   `json:"state_field"`
	States     []string `json:"states"`
	Fields     []string `json:"fields"`
}

// CompareFields reads both operands from the same normalized record.
type CompareFields struct {
	Key      string             `json:"key"`
	Left     string             `json:"left"`
	Operator ComparisonOperator `json:"operator"`
	Right    string             `json:"right"`
	Missing  ComparisonMissing  `json:"missing,omitempty"`
}

type ComparisonOperator string

const (
	CompareLT  ComparisonOperator = "lt"
	CompareLTE ComparisonOperator = "lte"
	CompareGT  ComparisonOperator = "gt"
	CompareGTE ComparisonOperator = "gte"
	CompareEQ  ComparisonOperator = "eq"
	CompareNE  ComparisonOperator = "ne"
)

type ComparisonMissing string

const (
	CompareRequireBoth ComparisonMissing = "require_both"
	CompareSkipMissing ComparisonMissing = "skip_missing"
)

// RequireTrue checks an actual boolean on the final candidate.
type RequireTrue struct {
	Key   string `json:"key"`
	Field string `json:"field"`
}

// AtLeastOneOf requires one or more authorized static project relations.
type AtLeastOneOf struct {
	Key    string   `json:"key"`
	Fields []string `json:"fields"`
}

// ThresholdPermission applies when the old or the new value meets the limit.
type ThresholdPermission struct {
	Key        string             `json:"key"`
	Field      string             `json:"field"`
	Operator   ComparisonOperator `json:"operator"`
	Threshold  string             `json:"threshold"`
	Permission string             `json:"permission"`
	Operations []string           `json:"operations,omitempty"`
}
