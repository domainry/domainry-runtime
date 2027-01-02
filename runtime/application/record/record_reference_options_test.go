package record

import (
	"context"
	"reflect"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
)

type referenceOptionRepository struct {
	recordrepository.RecordRepository
	query recordmodel.RecordListQuery
}

func (r *referenceOptionRepository) ListRecords(_ context.Context, tenantID string, object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error) {
	r.query = query
	if tenantID != "tenant-a" || object.Key != "customer" {
		return recordmodel.RecordPageResult{}, nil
	}
	return recordmodel.RecordPageResult{
		Items:    []recordmodel.Record{{RecordID: "customer-1", Data: map[string]any{"name": "Acme"}}},
		Page:     query.Pagination.Number(),
		PageSize: query.Pagination.PageSize(),
		Total:    2,
		HasNext:  true,
	}, nil
}

func referenceOptionService(repository recordrepository.RecordRepository) *RecordApplicationService {
	objects := referenceOptionObjects()
	queryPolicy := recordservice.NewRecordQueryPolicyDomainService(recordservice.RecordQueryPolicyDependencies{
		Objects: func() []definitionmodel.ObjectSchema {
			return []definitionmodel.ObjectSchema{objects["order"], objects["customer"]}
		},
	})
	return NewRecordApplicationService(RecordApplicationDependencies{
		Repository:  repository,
		QueryPolicy: queryPolicy,
		SchemaMap:   func() map[string]definitionmodel.ObjectSchema { return objects },
	})
}

func referenceOptionObjects() map[string]definitionmodel.ObjectSchema {
	return map[string]definitionmodel.ObjectSchema{
		"order": {
			Key: "order",
			Fields: []definitionmodel.FieldSchema{
				{Key: "customer_id", Type: "relation", Validation: definitionmodel.FieldValidation{Target: "customer"}},
				{Key: "status", Type: "select"},
			},
		},
		"customer": {
			Key: "customer",
			Fields: []definitionmodel.FieldSchema{
				{Key: "name", Type: "text"},
				{Key: "code", Type: "text"},
			},
		},
	}
}

func referenceOptionPrincipal(withPolicy bool) principalmodel.Principal {
	permissions := []string{"order.read", "customer.read"}
	bundle := accessfixture.Bundle{Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")}
	if withPolicy {
		bundle.ReferencePolicies = []accessfixture.ReferencePolicyFixture{{
			SourceObjectKey: "order", RelationFieldKey: "customer_id", TargetObjectKey: "customer", DisplayFields: []string{"name"},
		}}
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "operator"}}, bundle)
}

type referenceUserDirectory struct {
	identitysdk.Projection
	tenant string
}

func (p *referenceUserDirectory) ListUsers(ctx context.Context, _ identitysdk.ProjectionQuery) ([]identitysdk.User, error) {
	p.tenant = requestcontext.TenantID(ctx)
	return []identitysdk.User{{UserID: "u1", Name: "Alina"}}, nil
}

func TestIdentityReferenceOptionsHonorDisplayFields(t *testing.T) {
	projection := &referenceUserDirectory{}
	objects := map[string]definitionmodel.ObjectSchema{"task": {
		Key: "task", Fields: []definitionmodel.FieldSchema{{Key: "worker", Type: "relation", Validation: definitionmodel.FieldValidation{Target: "identity_user"}}},
	}}
	service := NewRecordApplicationService(RecordApplicationDependencies{
		IdentityProjection: projection, SchemaMap: func() map[string]definitionmodel.ObjectSchema { return objects },
	})
	for _, tc := range []struct{ display, query, want string }{
		{"id", "", "u1"}, {"id", "ali", ""}, {"id", "u1", "u1"}, {"name", "ali", "Alina"},
		{"email", "", ""},
	} {
		principal := accessfixture.Attach(principalmodel.NewPrincipalFromIdentity(identitysdk.Principal{
			Known: true, TenantID: "tenant-a", UserID: "reader",
		}, ""), accessfixture.Bundle{Permissions: []string{"task.read", "identity.users.list"}, ReferencePolicies: []accessfixture.ReferencePolicyFixture{{
			SourceObjectKey: "task", RelationFieldKey: "worker", TargetObjectKey: "identity_user", DisplayFields: []string{tc.display},
		}}})
		projection.tenant = ""
		page, err := service.ReferenceOptions(requestcontext.WithTenantID(t.Context(), "other"), "task", "worker", RecordReferenceOptionRequest{Query: tc.query}, principal)
		if tc.display == "email" {
			if apperror.CodeOf(err) != "backend.reference.permission_denied" || projection.tenant != "" {
				t.Errorf("unsupported display queried %q, err=%v", projection.tenant, err)
			}
			continue
		}
		if err != nil || projection.tenant != "tenant-a" || (tc.want == "" && len(page.Items) != 0) ||
			(tc.want != "" && (len(page.Items) != 1 || page.Items[0].Name != tc.want)) {
			t.Errorf("display=%s query=%q, tenant=%q page=%+v err=%v", tc.display, tc.query, projection.tenant, page, err)
		}
	}
}

func TestIdentityReferenceOptionsRequireVisibleSourceField(t *testing.T) {
	projection := &referenceUserDirectory{}
	objects := map[string]definitionmodel.ObjectSchema{"task": {
		Key: "task", Fields: []definitionmodel.FieldSchema{{Key: "worker", Type: "relation", Validation: definitionmodel.FieldValidation{Target: "identity_user"}}},
	}}
	service := NewRecordApplicationService(RecordApplicationDependencies{
		IdentityProjection: projection, SchemaMap: func() map[string]definitionmodel.ObjectSchema { return objects },
	})
	for _, tc := range []struct {
		name                          string
		readObject, readField, masked bool
	}{
		{"no object read", false, true, false},
		{"no field read", true, false, false},
		{"masked field", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := accessfixture.Bundle{
				Permissions:   []string{"identity.users.list"},
				FieldPolicies: []accessfixture.FieldPolicyFixture{{ObjectKey: "task", FieldKey: "worker", Read: tc.readField, Masked: tc.masked}},
				ReferencePolicies: []accessfixture.ReferencePolicyFixture{{
					SourceObjectKey: "task", RelationFieldKey: "worker", TargetObjectKey: "identity_user", DisplayFields: []string{"name"},
				}},
			}
			if tc.readObject {
				spec.Permissions = append(spec.Permissions, "task.read")
			}
			reader := accessfixture.Attach(principalmodel.NewPrincipalFromIdentity(identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "reader"}, ""), spec)
			_, err := service.ReferenceOptions(t.Context(), "task", "worker", RecordReferenceOptionRequest{}, reader)
			if apperror.CodeOf(err) != "backend.reference.permission_denied" || projection.tenant != "" {
				t.Fatalf("unauthorized directory lookup tenant=%q err=%v", projection.tenant, err)
			}
		})
	}
}

func TestReferenceOptionsReturnsStableAuthorizedIDNameProjection(t *testing.T) {
	repository := &referenceOptionRepository{}
	page, err := referenceOptionService(repository).ReferenceOptions(t.Context(), "order", "customer_id", RecordReferenceOptionRequest{
		Query: "  Ac%_~  ", Page: 2, Limit: 500, Locale: "zh-CN", FallbackLocale: "en-US",
	}, referenceOptionPrincipal(true))
	if err != nil {
		t.Fatalf("%#v query=%#v", err, repository.query)
	}
	if !reflect.DeepEqual(page.Items, []RecordReferenceOption{{ID: "customer-1", Name: "Acme"}}) || !page.HasMore {
		t.Fatalf("page=%#v", page)
	}
	if repository.query.Pagination.Number() != 2 || repository.query.Pagination.PageSize() != recordReferenceMaximumLimit || repository.query.Search != "Ac%_~" {
		t.Fatalf("pagination/search query=%#v", repository.query)
	}
	if !reflect.DeepEqual(repository.query.SearchFields, []string{"name"}) || !reflect.DeepEqual(repository.query.SelectFields, []string{"name"}) {
		t.Fatalf("fields query=%#v", repository.query)
	}
	if len(repository.query.Sort) != 2 || repository.query.Sort[0].Field != "name" || repository.query.Sort[1].Field != recordmodel.IDField {
		t.Fatalf("sort query=%#v", repository.query.Sort)
	}
}

func TestReferenceOptionsFailsClosedWithoutExactReferencePolicy(t *testing.T) {
	service := referenceOptionService(&referenceOptionRepository{})
	if _, err := service.ReferenceOptions(t.Context(), "order", "customer_id", RecordReferenceOptionRequest{}, referenceOptionPrincipal(false)); apperror.CodeOf(err) != "backend.reference.permission_denied" {
		t.Fatalf("missing policy err=%v", err)
	}
	principal := referenceOptionPrincipal(true)
	accessfixture.Set(&principal, accessfixture.Bundle{
		Permissions: []string{"customer.read"}, DataPolicies: accessfixture.DataPoliciesForPermissions([]string{"customer.read"}, "all"),
		ReferencePolicies: []accessfixture.ReferencePolicyFixture{{SourceObjectKey: "order", RelationFieldKey: "customer_id", TargetObjectKey: "supplier", DisplayFields: []string{"name"}}},
	})
	if _, err := service.ReferenceOptions(t.Context(), "order", "customer_id", RecordReferenceOptionRequest{}, principal); apperror.CodeOf(err) != "backend.reference.permission_denied" {
		t.Fatalf("wrong target policy err=%v", err)
	}
}

func TestReferenceOptionsRejectsInvalidSourceFieldAndTarget(t *testing.T) {
	service := referenceOptionService(&referenceOptionRepository{})
	principal := referenceOptionPrincipal(true)
	tests := []struct {
		object string
		field  string
		code   string
	}{
		{object: "missing", field: "customer_id", code: "backend.object.not_found"},
		{object: "order", field: "status", code: "backend.reference.relation_field_invalid"},
		{object: "order", field: "missing", code: "backend.reference.relation_field_invalid"},
	}
	for _, test := range tests {
		if _, err := service.ReferenceOptions(t.Context(), test.object, test.field, RecordReferenceOptionRequest{}, principal); apperror.CodeOf(err) != test.code {
			t.Fatalf("%s.%s err=%v code=%s", test.object, test.field, err, apperror.CodeOf(err))
		}
	}
}

func TestReferenceOptionsCanSearchByTechnicalIDWhenItIsTheDisplayFallback(t *testing.T) {
	objects := referenceOptionObjects()
	target := objects["customer"]
	target.Fields = nil
	objects["customer"] = target
	repository := &referenceOptionRepository{}
	queryPolicy := recordservice.NewRecordQueryPolicyDomainService(recordservice.RecordQueryPolicyDependencies{
		Objects: func() []definitionmodel.ObjectSchema {
			return []definitionmodel.ObjectSchema{objects["order"], objects["customer"]}
		},
	})
	service := NewRecordApplicationService(RecordApplicationDependencies{Repository: repository, QueryPolicy: queryPolicy, SchemaMap: func() map[string]definitionmodel.ObjectSchema { return objects }})
	principal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a"}}, accessfixture.Bundle{
		Permissions: []string{"order.read", "customer.read"}, DataPolicies: accessfixture.DataPoliciesForPermissions([]string{"order.read", "customer.read"}, "all"),
		ReferencePolicies: []accessfixture.ReferencePolicyFixture{{SourceObjectKey: "order", RelationFieldKey: "customer_id", TargetObjectKey: "customer", DisplayFields: []string{"id"}}},
	})
	page, err := service.ReferenceOptions(t.Context(), "order", "customer_id", RecordReferenceOptionRequest{Query: "customer-1"}, principal)
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "customer-1" {
		t.Fatalf("page=%#v err=%v", page, err)
	}
	if !reflect.DeepEqual(repository.query.SearchFields, []string{"record_id"}) || !reflect.DeepEqual(repository.query.SelectFields, []string{"id"}) {
		t.Fatalf("id fallback query=%#v", repository.query)
	}
}

func TestReferenceOptionsNeverInferDisplayFields(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fields  []string
		noRead  bool
		masked  bool
		allowed bool
	}{
		{name: "empty grant uses only the public ID", allowed: true},
		{name: "removed display field", fields: []string{"obsolete"}},
		{name: "source not readable", fields: []string{"name"}, noRead: true},
		{name: "source relation masked", fields: []string{"name"}, masked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			permissions := []string{"customer.read"}
			if !tc.noRead {
				permissions = append(permissions, "order.read")
			}
			principal := referenceOptionPrincipal(false)
			accessfixture.Set(&principal, accessfixture.Bundle{
				Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all"),
				FieldPolicies:     []accessfixture.FieldPolicyFixture{{ObjectKey: "order", FieldKey: "customer_id", Read: true, Masked: tc.masked}},
				ReferencePolicies: []accessfixture.ReferencePolicyFixture{{SourceObjectKey: "order", RelationFieldKey: "customer_id", TargetObjectKey: "customer", DisplayFields: tc.fields}},
			})
			repo := &referenceOptionRepository{}
			page, err := referenceOptionService(repo).ReferenceOptions(t.Context(), "order", "customer_id", RecordReferenceOptionRequest{}, principal)
			if !tc.allowed {
				if apperror.CodeOf(err) != "backend.reference.permission_denied" || repo.query.Pagination.PageSize() != 0 {
					t.Fatalf("unexpected lookup: %+v, %v", repo.query, err)
				}
				return
			}
			if err != nil || len(page.Items) != 1 || page.Items[0].Name != "customer-1" || !reflect.DeepEqual(repo.query.SelectFields, []string{"id"}) {
				t.Fatalf("inferred display data: %+v, %v", page, err)
			}
		})
	}
}
