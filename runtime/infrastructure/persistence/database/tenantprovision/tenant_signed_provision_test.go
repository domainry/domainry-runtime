package tenantprovision

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	application "github.com/domainry/domainry-runtime/runtime/application/tenantprovision"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	model "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	signature "github.com/domainry/domainry-scheduler-sdk/dispatchgateway"
)

func TestSignedProvisionReusesAtomicStoreReceiptsAndRollback(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	initial := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	if _, err := initial.Initialize(t.Context(), validTenantRequest("bootstrap")); err != nil {
		t.Fatal(err)
	}
	repository := initial
	probe.claimed = false // The fixture models one outstanding credential at a time.
	service := application.NewTenantProvisionApplicationService(repository)
	request := validTenantRequest("signed-create")
	request.TenantCode = "signed-shop"
	invoke := func(input model.Request) (model.Result, error) {
		body, _ := json.Marshal(input)
		now := time.Now()
		stamp := strconv.FormatInt(now.Unix(), 10)
		secret := []byte("tenant-provision-dedicated-secret")
		meta := signature.SignedRequest{Method: "POST", Path: "/tenants", RuntimeID: "runtime-a", IdempotencyKey: input.RequestID}
		sig, err := signature.SignRequest(body, meta, "operations", stamp, secret)
		if err != nil {
			t.Fatal(err)
		}
		ctx, err := application.VerifySignedProvision(t.Context(), body, meta, signature.Signature{Version: signature.CallbackSignatureContractVersion, ClientID: "operations", Timestamp: stamp, Value: sig}, "operations", secret, now)
		if err != nil {
			t.Fatal(err)
		}
		return service.Provision(ctx, principalmodel.Principal{}, input)
	}
	created, err := invoke(request)
	if err != nil || created.InitialPassword == "" || created.Replayed {
		t.Fatalf("creation err=%v replay=%v credential=%v", err, created.Replayed, created.InitialPassword != "")
	}
	replayed, err := invoke(request)
	if err != nil || !replayed.Replayed || replayed.InitialPassword != "" || replayed.TenantID != created.TenantID {
		t.Fatalf("replay err=%v replay=%v credential=%v", err, replayed.Replayed, replayed.InitialPassword != "")
	}
	request.TenantName = "Changed"
	if _, err := invoke(request); apperror.CodeOf(err) != "tenant.provision_idempotency_conflict" {
		t.Fatalf("conflict=%v", err)
	}
	assertRowCount(t, store, "_tenants", 2)
	assertRowCount(t, store, tenantProvisioningReceiptTable, 2)

	repository.failures = NewAcceptanceFailureInjector(FailureAfterTenantConfiguration)
	request.RequestID, request.TenantCode = "signed-rollback", "rolled-back"
	if _, err := invoke(request); !errors.Is(err, model.ErrAcceptanceFailure) {
		t.Fatalf("rollback=%v", err)
	}
	assertRowCount(t, store, "_tenants", 2)
	assertRowCount(t, store, tenantProvisioningReceiptTable, 2)
}
