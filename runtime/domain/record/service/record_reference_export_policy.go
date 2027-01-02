package service

import (
	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// A related record contributes text to another object's export. Require
// both permissions on that record, in the same tenant-scoped query.
type referenceExportPolicy struct {
	*RecordQueryPolicyDomainService
}

func (s *RecordQueryPolicyDomainService) ForReferenceExport() RecordQueryPolicy {
	return referenceExportPolicy{s}
}

func (p referenceExportPolicy) ObjectForAction(actor principalmodel.Principal, key, action string) (definitionmodel.ObjectSchema, error) {
	object, err := p.RecordQueryPolicyDomainService.ObjectForAction(actor, key, action)
	if err != nil {
		return definitionmodel.ObjectSchema{}, err
	}
	// The source's assurance receipt cannot authorize a second export intent.
	if object.ExportAssurancePolicy != nil {
		return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindForbidden, "backend.export.assurance_required")
	}
	return p.RecordQueryPolicyDomainService.ObjectForAction(actor, key, "export")
}

func (p referenceExportPolicy) NormalizeListQuery(object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery, actor principalmodel.Principal) recordmodel.RecordListQuery {
	read := p.NormalizeListQueryForAction(object, query, actor, "read")
	if read.AuthorizationDiagnostic != nil || read.AuthorizationMode == recordmodel.RecordQueryAuthorizationDeny {
		return read
	}
	export := p.NormalizeListQueryForAction(object, query, actor, "export")
	if export.AuthorizationDiagnostic != nil || export.AuthorizationMode == recordmodel.RecordQueryAuthorizationDeny {
		return export
	}
	if read.AuthorizationMode == recordmodel.RecordQueryAuthorizationUnrestricted {
		return export
	}
	if export.AuthorizationMode == recordmodel.RecordQueryAuthorizationUnrestricted {
		return read
	}
	if read.ScopeExpression == nil || export.ScopeExpression == nil {
		read.AuthorizationMode = recordmodel.RecordQueryAuthorizationDeny
		read.ScopeExpression = nil
		return read
	}
	read.ScopeExpression = &recordmodel.RecordScopeExpression{
		Operator: "and", Children: []recordmodel.RecordScopeExpression{*read.ScopeExpression, *export.ScopeExpression},
	}
	return read
}
