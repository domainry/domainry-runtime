package integrationtest

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

// Both sides are ordinary project inputs. Nothing here can construct internal
// schemas, inject a policy below the host, or open a privileged backend.
type authoringInput struct {
	model      string
	extensions runtimeext.ProjectExtensions
}

type authoringPair struct {
	control, rejected authoringInput
	// A Go-only error must survive CheckModel and fail at CheckProject.
	projectOnly bool
}

func modelChange(model, from, to string) authoringPair {
	return authoringPair{
		control:  authoringInput{model: model},
		rejected: authoringInput{model: strings.Replace(model, from, to, 1)},
	}
}

func (p authoringPair) withExtensions(ext runtimeext.ProjectExtensions) authoringPair {
	p.control.extensions = ext
	p.rejected.extensions = ext
	return p
}

func registrationChange(model string, valid, invalid runtimeext.ProjectExtensions) authoringPair {
	return authoringPair{authoringInput{model, valid}, authoringInput{model, invalid}, true}
}

func policies(set runtimeext.RecordPolicySet) runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{set}}}
}

// Use integers in the relation probes to isolate constraint support from
// decimal policies. The linked SQLite cases also exercise currency amounts.
func modelWithObjects(objects string) string {
	return `{"schema_version":"1","project":{"key":"desk","name":"Desk","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{` + objects + `},"roles":{"admin":{"name":"Admin","permissions":[]}}}`
}

func ruleChange(model string, rule func() runtimeext.RecordPolicySet, change func(*runtimeext.RecordPolicySet)) authoringPair {
	bad := rule()
	change(&bad)
	return registrationChange(model, policies(rule()), policies(bad))
}

func requiredQuantity() runtimeext.RecordPolicySet {
	rules := purchaseExtensions(false).Definitions.RecordPolicies[0]
	return runtimeext.RecordPolicySet{ObjectKey: rules.ObjectKey, RequireWhen: rules.RequireWhen}
}

func lockedTerms() runtimeext.RecordPolicySet {
	rules := purchaseExtensions(false).Definitions.RecordPolicies[0]
	return runtimeext.RecordPolicySet{ObjectKey: rules.ObjectKey, FieldLocks: rules.FieldLocks}
}

func allocationLimit() runtimeext.RecordPolicySet {
	return runtimeext.RecordPolicySet{ObjectKey: "allocation", CompareFields: allocationPolicies().CompareFields[:1]}
}

func acceptedTerms() runtimeext.RecordPolicySet {
	return runtimeext.RecordPolicySet{ObjectKey: "allocation", RequireTrue: allocationPolicies().RequireTrue}
}

// A closed input is paired with an ordinary record as a negative control.
// Success of the control never counts as support for the rejected mechanism.
func closedRule(rule string) authoringPair {
	control := modelWithObjects(`"task":{"name":"Task","fields":{"description":"text"}}`)
	return modelChange(control, `"name":"Task"`, `"name":"Task",`+rule)
}

type capabilityCase struct {
	id, name, access, entry string
	inputs                  authoringPair
	// Function references keep the public checks tied to concrete behavior tests.
	behavior func(*testing.T)
}

const (
	declarative      = "declarative"
	actionRequired   = "action_required"
	internalOnly     = "internal_only"
	missingPrimitive = "missing_primitive"
)

func capabilityCases() []capabilityCase {
	indexed := modelWithObjects(`"purchase":{"name":"Purchase","fields":{"batch":"text!","organization":"text!","status":"select![open|closed]","business_day":"date!"},"field_policies":{"batch":{"indexed":true}},"indexes":{"organization_status_day":{"fields":["organization","status","business_day"]}}}`)
	refundLimit := modelWithObjects(`"payment":{"name":"Payment","fields":{"paid":"integer!;unit=cent"}},
 "refund":{"name":"Refund","fields":{"payment":"relation!->payment","amount":"integer!;unit=cent"},
 "constraints":{"paid_limit":{"related_aggregate":{"relation_field":"payment","aggregate":"sum","value_field":"amount","limit_field":"paid"}}}}`)
	supplierState := modelWithObjects(`"supplier":{"name":"Supplier","fields":{"status":"select![approved|trial|disabled]"}},
 "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier","status":"select![open|closed]"},
 "constraints":{"approved_supplier":{"related_state":{"relation_field":"supplier","target_field":"status","allowed_values":["approved","trial"],"status_field":"status","included_statuses":["open"]}}}}`)
	supplierLimit := modelWithObjects(`"supplier":{"name":"Supplier","fields":{"name":"text!","ceiling":"integer!;unit=piece"}},
 "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier","amount":"integer!;unit=piece"},
 "constraints":{"per_purchase":{"related_limit":{"relation_field":"supplier","value_field":"amount","limit_field":"ceiling"}}}}`)
	quantity := modelWithObjects(`"purchase":{"name":"Purchase","fields":{"free":"boolean","units":"integer"}}`)
	terms := modelWithObjects(`"purchase":{"name":"Purchase","fields":{"status":"select![draft|approved]","supplier":"text","amount":"currency!"}}`)
	limit := modelWithObjects(`"allocation":{"name":"Allocation","fields":{"requested":"integer!","ceiling":"integer!","accepted":"boolean"}}`)
	accepted := modelWithObjects(`"allocation":{"name":"Allocation","fields":{"requested":"integer!;exclusive_min=0;exclusive_max=10","accepted":"boolean"}}`)
	threshold, thresholdOK := thresholdProject()
	_, badThreshold := thresholdProject()
	badThreshold.Definitions.RecordPolicies[0].ThresholdPermissions[0].Permission = "purchase.missing"
	invalidContext := contextPolicy()
	invalidContext.AtLeastOneOf[0].Fields = []string{"customer", "note"}
	missingAction := purchaseExtensions(false)
	missingAction.BusinessHandlers = missingAction.BusinessHandlers[:1]
	missingTarget := quoteproject.Extensions()
	missingTarget.BusinessHandlers = missingTarget.BusinessHandlers[:2]
	budget := func(grant string) runtimeext.ProjectExtensions {
		return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{spendBudget{grant}}}
	}
	return []capabilityCase{
		{"R01", "自动编号", declarative, "field_policies.reference.generated_code",
			modelChange(generatedCodeProject, `"prefix":"PO"`, `"prefix":"invalid prefix"`), TestProjectGeneratedCodeReplayAndReadOnly},
		{"R02", "精确数值", declarative, "field_policies.amount.numeric",
			modelChange(precisionProject, `"scale":3`, `"scale":20`), TestProjectExactFieldPoliciesThroughSQLiteAndCSV},
		{"R03", "单列与普通复合索引", declarative, "field_policies.batch.indexed + objects.purchase.indexes.organization_status_day.fields",
			modelChange(indexed, `"fields":["organization","status","business_day"]`, `"fields":["organization"]`), TestProjectExactFieldPoliciesThroughSQLiteAndCSV},
		{"R04", "关联删除", declarative, "field_policies.customer.on_delete",
			modelChange(nullableNoteModel(), "set_null", "cascade"), TestProjectRelationDeleteClearsBothFieldsInOneUpdate},
		{"R05", "恢复目标", declarative, "lifecycle_policy.restore_status",
			modelChange(restorableBookingProject(), `"restore_status":"confirmed"`, `"restore_status":"missing"`), TestProjectRestoreStatusRechecksReservationOnSQLite},
		{"R06", "内容多语言", declarative, "field_policies.title.localized",
			modelChange(productLocales, `"title":{"localized"`, `"sku":{"localized"`), TestProjectLocalizedReadWriteAndReplay},
		{"R07", "文件约束", declarative, "field_policies.contract.file",
			modelChange(filePolicySource, `"max_size_bytes":16`, `"max_size_bytes":0`), TestProjectFilePolicyWithLifecycleAndHTTP},
		{"R08", "多选数量", declarative, "fields.tags → multi_select;max_items",
			modelChange(tagProject, "max_items=2", "max_items=0"), TestProjectMultiSelectBoundsOnSQLiteAndImport},
		{"R09", "动态选项", declarative, "fields.channel → select!@lead_channels",
			modelChange(leadChannels, "select!@lead_channels", "select!@").withExtensions(runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{channelAction{}}}), TestProjectDictionaryRetirementAndAction},
		{"R10", "条件唯一", declarative, "constraints.live_code.conditional_unique",
			modelChange(conditionalUniqueProject, `"condition_field":"status"`, `"condition_field":"unknown"`), TestProjectConditionalUniqueConcurrentActivation},
		{"R11", "时间互斥", declarative, "constraints.room_slot.temporal_exclusion",
			modelChange(bookingProject, `"end_field":"end_at"`, `"end_field":"start_at"`), TestProjectTemporalExclusionConcurrentEmptySlot},
		{"R12", "主从汇总", declarative, "constraints.paid_limit.related_aggregate",
			modelChange(refundLimit, `"limit_field":"paid"`, `"limit_field":"missing"`), TestProjectAggregateConcurrentRefunds},
		{"R13", "条件必填", declarative, "RecordPolicySet.RequireWhen",
			ruleChange(quantity, requiredQuantity, func(s *runtimeext.RecordPolicySet) { s.RequireWhen[0].RequiredFields = []string{"missing"} }), TestProjectRecordPoliciesThroughActionAndSQLite},
		{"R14", "跨字段比较", declarative, "RecordPolicySet.CompareFields",
			ruleChange(limit, allocationLimit, func(s *runtimeext.RecordPolicySet) {
				s.CompareFields[0].Right = "accepted"
				s.CompareFields[0].Missing = runtimeext.CompareRequireBoth
			}), TestProjectComparisonsOnCompleteSQLiteCandidate},
		{"R15", "范围与布尔断言", declarative, "exclusive_min / exclusive_max + RecordPolicySet.RequireTrue",
			ruleChange(accepted, acceptedTerms, func(s *runtimeext.RecordPolicySet) { s.RequireTrue[0].Field = "requested" }), TestProjectComparisonAndStrictAssertionOnImport},
		{"R16", "营业时间专用校验", internalOnly, "business_hours_segments",
			closedRule(`"validations":[{"type":"business_hours_segments"}]`), nil},
		{"R17", "状态转换", actionRequired, "StateMachine.Transitions → purchase.submit / purchase.approve",
			registrationChange(purchasePolicyProject, purchaseExtensions(false), missingAction), TestProjectRecordPoliciesThroughActionAndSQLite},
		{"R18", "阈值权限", declarative, "RecordPolicySet.ThresholdPermissions",
			registrationChange(threshold, thresholdOK, badThreshold), TestProjectThresholdChecksOriginalActorAndScopedWriteOnSQLite},
		{"R19", "字段锁", declarative, "RecordPolicySet.FieldLocks",
			ruleChange(terms, lockedTerms, func(s *runtimeext.RecordPolicySet) { s.FieldLocks[0].States = []string{"missing"} }), TestProjectRecordPoliciesThroughActionAndSQLite},
		{"R20", "关联状态", declarative, "constraints.approved_supplier.related_state",
			modelChange(supplierState, `"allowed_values":["approved","trial"]`, `"allowed_values":["unknown"]`), TestProjectRelationGuardExactLimitAndLifecycle},
		{"R21", "关联数值", declarative, "constraints.per_purchase.related_limit",
			modelChange(supplierLimit, `"limit_field":"ceiling"`, `"limit_field":"name"`), TestProjectRelationGuardIntegerLimit},
		{"R22", "反向阻断", declarative, "related_state / related_limit → included_statuses",
			modelChange(supplierState, `"included_statuses":["open"]`, `"included_statuses":["missing"]`), TestProjectRelationGuardVisibilityAndHiddenBlocker},
		{"R23", "关系上下文", declarative, "RecordPolicySet.AtLeastOneOf",
			registrationChange(associationProject, policies(contextPolicy()), policies(invalidContext)), TestProjectAtLeastOneOfChecksEveryReferenceAndRetainedAccess},
		{"R24", "动态引用", internalOnly, "dynamic_reference_exists",
			closedRule(`"validations":[{"type":"dynamic_reference_exists"}]`), nil},
		{"R25", "保留期与冻结", declarative, "lifecycle_policy.retention.policy_key + Lifecycle",
			modelChange(contractModel, "record.contract.v1", "upload.object.v1").withExtensions(contractExtensions()), TestProjectRetentionModule},
		{"R26", "陈旧记录限制", internalOnly, "stale_record_guard",
			closedRule(`"validations":[{"type":"stale_record_guard"}]`), nil},
		{"R27", "账本", actionRequired, "ledger_policy + StageLedgerEntry / StageLedgerReversal / ReadLedgerBalance / ReplayLedger",
			modelChange(ledgerProjectModel, "sha256_chain", "none").withExtensions(walletExtensions()), TestProjectLedgerPostingThroughAction},
		{"R28", "有序领取", actionRequired, "HandlerDescriptor.OrderedClaim → ClaimNext",
			authoringPair{authoringInput{supportQueue, ticketExtensions()}, authoringInput{strings.Replace(supportQueue, `"priority":"integer!"`, `"priority":"text!"`, 1), ticketExtensions()}, true}, TestProjectOrderedClaimConcurrentLastTicket},
		{"R29", "通用能力判断", missingPrimitive, "capability_available",
			closedRule(`"validations":[{"type":"capability_available"}]`), nil},
		{"R30", "记录计时", actionRequired, "HandlerDescriptor.RecordTimer → StageRecordTimer / CancelRecordTimer",
			registrationChange(quoteproject.Model, quoteproject.Extensions(), missingTarget), TestProjectRecordTimerRescheduleAndRestart},
		{"R31", "字段升级", internalOnly, "field_upgrade_rules",
			closedRule(`"field_upgrade_rules":[{"field":"description"}]`), nil},
		{"conditional_update", "采购预算条件扣减", actionRequired, "ActionExecution.ApplyRecordMutation → MutationConditionalUpdate",
			registrationChange(budgetProject, budget(runtimeext.ObjectCapabilityConditionalUpdate), budget("arbitrary_debit")), TestProjectConditionalUpdateNeedsOperationGrant},
	}
}
