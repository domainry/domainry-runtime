package projectmodel

import (
	"fmt"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// A project chooses the account and exact money scale. Only Runtime supplies
// journal columns, sequence numbers and evidence. A journal has no CRUD API.
func validateLedgerPolicy(model Model, object Object, path string, add func(string, string, string)) {
	p := object.LedgerPolicy
	if p == nil {
		return
	}
	reject := func(suffix, reason string) { add("project_model.ledger_invalid", path+suffix, reason) }
	if object.LifecyclePolicy == nil || object.LifecyclePolicy.Mode != definitionmodel.ObjectLifecycleAppendOnly {
		reject("/lifecycle_policy/mode", "a ledger requires append_only")
	}
	if object.Capabilities == nil || *object.Capabilities != (definitionmodel.ObjectCapabilitySet{}) || object.DirectGrantCapabilities != nil || object.AuthorizationParent != nil {
		reject("/capabilities", "a ledger requires explicit empty capabilities and only account Actions")
	}
	account, ok := model.Objects[p.AccountObject]
	if !ok || p.AccountObject == object.Key || account.LedgerPolicy != nil || account.Capabilities != nil && !account.Capabilities.Read {
		reject("/ledger_policy/account_object", "a ledger requires an independent readable account object")
	}
	if p.Integrity != definitionmodel.ObjectLedgerIntegritySHA256Chain || p.Signature != definitionmodel.ObjectLedgerSignatureNone && p.Signature != definitionmodel.ObjectLedgerSignatureHMACSHA256 {
		reject("/ledger_policy", "a ledger requires sha256_chain and an explicit signature policy (none or hmac_sha256)")
	}
	f := object.Fields["amount"]
	if len(object.Fields) != 1 || f.Type != "currency" || !f.Required || f.Unique || len(f.Default) != 0 || f.Unit != "" || f.Sensitive ||
		f.Validation.Min != "" || f.Validation.Max != "" || f.Validation.MinLength != 0 || f.Validation.MaxLength != 0 || f.Validation.Pattern != "" {
		reject("/fields", "declare only amount as currency! without a default or other constraints. Runtime supplies all evidence columns")
	}
	erase := f.LifecycleErase
	if erase == "" {
		erase = strings.TrimSpace(model.Project.SubjectErasureDefault)
	}
	if (erase != "" && erase != "retain") || f.LifecycleSubjectIdentity || f.LifecycleSubjectRelation || f.LifecycleSubjectFile {
		reject("/fields/amount", "ledger amounts cannot identify a subject or be modified by erasure. Override a project erasure default with lifecycle_erase=retain")
	}
	if object.FieldPolicies["amount"].Numeric == nil || len(object.FieldPolicies) != 1 || len(object.Constraints) > 0 || len(object.UniqueConstraints) > 0 || len(object.Indexes) > 0 {
		reject("/field_policies/amount", "a ledger needs explicit numeric precision and scale. Runtime owns uniqueness and integrity checks")
	}
	for _, field := range ledgerColumns() {
		if object.Key+"_id" == field.Key {
			reject("/ledger_policy", fmt.Sprintf("ledger identity conflicts with reserved field %q", field.Key))
		}
	}
}

func ledgerColumns() []definitionmodel.FieldSchema {
	keys := []string{"application_key", "account_id", "business_key", "entry_kind", "direction", "balance_bucket", "balance_after", "currency", "source_reference", "actor_id", "rule_version", "sequence", "occurred_at", "business_at", "reversal_of", "previous_hash", "entry_hash", "signature"}
	fields := make([]definitionmodel.FieldSchema, 0, len(keys))
	for _, key := range keys {
		kind := "text"
		switch key {
		case "sequence":
			kind = "integer"
		case "occurred_at", "business_at":
			kind = "datetime"
		}
		required := key != "reversal_of" && key != "previous_hash" && key != "signature"
		field := definitionmodel.FieldSchema{Key: key, Name: key, Type: kind, Required: required}
		if key == "reversal_of" {
			field.Config = map[string]any{"indexed": true}
		}
		fields = append(fields, field)
	}
	return fields
}
