package runtime

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/retentionfixture"
)

type withoutRetention struct{ lifecyclesdk.Binding }
type withRetention struct {
	lifecyclesdk.Binding
	persistence.RecordRetention
}

func TestProjectRetentionSelection(t *testing.T) {
	plain := definitionmodel.ObjectSchema{Key: "invoice", LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{Mode: definitionmodel.ObjectLifecycleMutable}}
	protected := definitionmodel.ObjectSchema{Key: "contract", LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{
		Mode: definitionmodel.ObjectLifecycleMutable, Retention: &definitionmodel.RecordRetentionBinding{PolicyKey: "record.contract.v1"},
	}}
	for _, registry := range []*runtimeext.ProjectExtensionRegistry{nil, runtimeext.NewProjectExtensionRegistry()} {
		m := projectmodel.RuntimeModel{Objects: []definitionmodel.ObjectSchema{plain}}
		if ProjectSchemaCapabilities(m, registry).Lifecycle {
			t.Fatal("ordinary records should not activate Lifecycle")
		}
		m.Objects = append(m.Objects, protected)
		if got := ProjectSchemaCapabilities(m, registry); !got.Lifecycle || got.Uploads {
			t.Errorf("retention alone must select Lifecycle without uploads: %+v", got)
		}
	}
}

func TestProjectRetentionStartup(t *testing.T) {
	// A minimal protected model must trigger the owner binding even with no
	// file fields, governance permissions or Go handlers in the registry.
	const retentionOnly = `{
	  "schema_version":"1",
	  "project":{"key":"agreements","name":"Agreements","time_zone":"UTC","initial_tenant_administrator_role":"custodian"},
	  "objects":{"contract":{"name":"Contract","fields":{"title":"text!"},
	    "lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.contract.v1"}}}},
	  "roles":{"custodian":{"name":"Custodian","permissions":["contract.read;all","contract.create;all","contract.delete;all"]}}
	}`
	cfg := bootstrapTestConfig(t)
	permissions := []string{"contract.read", "contract.create", "contract.delete"}
	clerk := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{
		Known: true, TenantID: cfg.IdentityTenantID, UserID: "clerk", RoleKey: "custodian",
	}}, accessfixture.Bundle{
		Key: "custodian", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all"),
		FieldPolicies: []accessfixture.FieldPolicyFixture{{ObjectKey: "contract", FieldKey: "title", Read: true, Write: true}},
	})
	var id, hold string
	if !t.Run("open", func(t *testing.T) {
		var host *Runtime
		var missingPort bool
		func() {
			defer func() {
				if failure := recover(); failure != nil {
					err, ok := failure.(error)
					if !ok || !errors.Is(err, errMissingRecordRetentionPort) {
						panic(failure)
					}
					missingPort = true
				}
			}()
			host = openProjectCompositionHost(t, cfg, retentionOnly)
		}()
		if missingPort {
			t.Run("missing_port", func(t *testing.T) {
				if os.Getenv("RUNTIME_REQUIRE_RECORD_RETENTION") == "1" {
					t.Fatal("selected Lifecycle module has no retention port")
				}
			})
			return
		}
		want := persistence.RuntimeSchemaCapabilities{Lifecycle: true}
		if host.effectiveSchemaCapabilities() != want || host.store.RuntimeSchemaCapabilities() != want || host.Routes() == nil {
			t.Fatalf("host and store must enable only Lifecycle: %+v %+v", host.effectiveSchemaCapabilities(), host.store.RuntimeSchemaCapabilities())
		}
		ctx := requestcontext.WithTenantID(t.Context(), cfg.IdentityTenantID)
		module := retentionfixture.ForHost(host.store, host.lifecycleBinding, cfg.IdentityTenantID)
		module.Publish(t, ctx, "record.contract.v1", time.Nanosecond, 1)
		row, err := host.records.Applications().Records.CreateRecord(ctx, "contract", map[string]any{"title": "held"}, clerk)
		if err != nil {
			t.Fatal(err)
		}
		id = row.RecordID
		hold = module.Hold(t, ctx, "contract", id)
	}) || hold == "" {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		host := openProjectCompositionHost(t, cfg, retentionOnly)
		ctx := requestcontext.WithTenantID(t.Context(), cfg.IdentityTenantID)
		module := retentionfixture.ForHost(host.store, host.lifecycleBinding, cfg.IdentityTenantID)
		records := host.records.Applications().Records
		if _, err := records.DeleteRecordExpectedIdempotent(ctx, "contract", id, "", "held", clerk); apperror.CodeOf(err) != "backend.policy.retention_guard" {
			t.Fatalf("lost hold across restart: %s %v", apperror.CodeOf(err), err)
		}
		module.Release(t, ctx, hold)
		if replay, err := records.DeleteRecordExpectedIdempotent(ctx, "contract", id, "", "released", clerk); err != nil || replay {
			t.Fatalf("failed to retire after release: %v replay=%t", err, replay)
		}
		if seen := module.Decisions(t, ctx); len(seen) != 1 || seen[id+"/"+clerk.UserID] != 1 {
			t.Fatalf("unexpected authorizations: %v", seen)
		}
	})
}

func TestProjectRecordRetentionAdmission(t *testing.T) {
	store := &persistence.RuntimeStore{}
	plain := definitionmodel.ObjectSchema{Key: "note"}
	protected := definitionmodel.ObjectSchema{Key: "contract", LifecyclePolicy: &definitionmodel.ObjectLifecyclePolicy{
		Mode: definitionmodel.ObjectLifecycleMutable, Retention: &definitionmodel.RecordRetentionBinding{PolicyKey: "record.contract.v1"},
	}}
	objects := []definitionmodel.ObjectSchema{plain, protected, protected}
	if err := bindProjectRecordRetention(store, nil, objects[:1]); err != nil {
		t.Fatal(err)
	}
	for _, disabled := range []lifecyclesdk.Binding{nil, withoutRetention{}} {
		if err := bindProjectRecordRetention(store, disabled, objects); err == nil {
			t.Fatal("unguarded retention project admitted")
		}
	}
	if err := bindProjectRecordRetention(store, withRetention{}, objects); err != nil {
		t.Fatal(err)
	}
	if err := bindProjectRecordRetention(store, withRetention{}, objects); err == nil {
		t.Fatal("rebound owner port")
	}
}
