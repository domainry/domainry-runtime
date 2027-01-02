package appschema

import (
	"context"

	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	"github.com/domainry/domainry-runtime/runtime/domain/appschema/projection"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordprojection "github.com/domainry/domainry-runtime/runtime/domain/record/projection"
)

type AdministrationSnapshot struct {
	SnapshotHash         string                                         `json:"snapshot_hash"`
	SchemaHash           string                                         `json:"schema_hash"`
	Schema               appschemamodel.ApplicationSchemaSnapshot       `json:"schema"`
	EffectivePermissions recordcontract.RecordFeaturePermissionSnapshot `json:"effective_permissions"`
	ResourceSources      []projection.ResourceSource                    `json:"resource_sources"`
}

func (s *ApplicationSchemaQueryApplicationService) inspectionSchema(ctx context.Context, principal principalmodel.Principal, locale, permission string) (appschemamodel.ApplicationSchemaSnapshot, error) {
	if err := metadataAuthorizeQuery(principal); err != nil {
		return appschemamodel.ApplicationSchemaSnapshot{}, err
	}
	if !principal.HasExactPermission(permission) {
		return appschemamodel.ApplicationSchemaSnapshot{}, forbidden("auth.permission_denied")
	}
	return s.ForPrincipalLocale(ctx, principal, locale), nil
}

// AdministrationSnapshot resolves a single visible revision for all three projections.
func (s *ApplicationSchemaQueryApplicationService) AdministrationSnapshot(ctx context.Context, principal principalmodel.Principal, locale string) (AdministrationSnapshot, error) {
	schema, err := s.inspectionSchema(ctx, principal, locale, "runtime.businesssystem.business_system_snapshot")
	if err != nil {
		return AdministrationSnapshot{}, err
	}
	permissions, err := recordprojection.RecordBuildFeaturePermissions(schema.Objects, schema.Actions, schema.Workflows, principal)
	if err != nil {
		return AdministrationSnapshot{}, err
	}
	return AdministrationSnapshot{
		SnapshotHash: schema.SnapshotVersion, SchemaHash: schema.SchemaHash, Schema: schema,
		EffectivePermissions: permissions, ResourceSources: projection.ResourceSources(schema),
	}, nil
}

func (s *ApplicationSchemaQueryApplicationService) ReferenceGraph(ctx context.Context, principal principalmodel.Principal, locale string) (projection.ReferenceGraph, error) {
	schema, err := s.inspectionSchema(ctx, principal, locale, "runtime.businessreferences.business_reference_graph")
	if err != nil {
		return projection.ReferenceGraph{}, err
	}
	return projection.BuildReferenceGraph(schema), nil
}

func (s *ApplicationSchemaQueryApplicationService) ReferenceImpact(ctx context.Context, principal principalmodel.Principal, locale string, target projection.ResourceID) (projection.ReferenceImpact, error) {
	schema, err := s.inspectionSchema(ctx, principal, locale, "runtime.businessreferences.business_reference_impact")
	if err != nil {
		return projection.ReferenceImpact{}, err
	}
	return projection.BuildReferenceGraph(schema).Impact(target), nil
}
