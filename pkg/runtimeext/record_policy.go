package runtimeext

import definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

// RecordPolicySet registers static write constraints for one project object.
// Register it in ProjectDefinitions.RecordPolicies alongside its handlers.
type RecordPolicySet = definitionmodel.RecordPolicySet

// RequireWhen checks the merged candidate. Set exactly one of OneOf (select),
// EqualsBool (boolean) or Missing. Zero and false are present values.
type RequireWhen = definitionmodel.RequireWhen

// StateMachine binds a required select field to an explicit initial state and transitions.
type StateMachine = definitionmodel.StateMachine

// Transition requires the named, authorized Action on this object. RequiredFields
// are checked after merging the write. UnchangedFields cannot change on this edge.
type Transition = definitionmodel.Transition

// FieldLock uses the original state and compares protected fields to the final candidate.
type FieldLock = definitionmodel.FieldLock

// CompareFields checks Left Operator Right. Numeric fields must use compatible
// units. Date and datetime are separate types. Text supports only CompareNE.
// Set Missing explicitly when either field is optional.
type CompareFields = definitionmodel.CompareFields
type ComparisonOperator = definitionmodel.ComparisonOperator
type ComparisonMissing = definitionmodel.ComparisonMissing

const (
	CompareLT  = definitionmodel.CompareLT
	CompareLTE = definitionmodel.CompareLTE
	CompareGT  = definitionmodel.CompareGT
	CompareGTE = definitionmodel.CompareGTE
	CompareEQ  = definitionmodel.CompareEQ
	CompareNE  = definitionmodel.CompareNE

	// CompareRequireBoth rejects a missing operand, including two missing values.
	CompareRequireBoth = definitionmodel.CompareRequireBoth
	// CompareSkipMissing evaluates only when both values are present.
	CompareSkipMissing = definitionmodel.CompareSkipMissing
)

// RequireTrue requires a boolean true. Strings and numeric truthy values
// cannot satisfy the rule. The target may not have a default value.
type RequireTrue = definitionmodel.RequireTrue

// AtLeastOneOf accepts multiple references. Every populated field must
// resolve to an accessible record in the actor's tenant.
type AtLeastOneOf = definitionmodel.AtLeastOneOf

// ThresholdPermission compares an integer, currency or percent field against
// an exact decimal string with CompareGT or CompareGTE. Permission is a
// registered permission on the same object. Operations defaults to all of
// create, update, delete and restore. Imports use create.
type ThresholdPermission = definitionmodel.ThresholdPermission
