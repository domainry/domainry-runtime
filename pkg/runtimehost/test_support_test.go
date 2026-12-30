package runtimehost

import (
	"context"
	"errors"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	"github.com/domainry/domainry-runtime/runtime/platform/config"

	"github.com/domainry/domainry-runtime/runtime/infrastructure/privatefile"
)

type identityFactoryStub struct {
	binding identitysdk.Binding
	err     error
}

func (factory identityFactoryStub) Open(context.Context, identitysdk.ApplicationRef) (identitysdk.Binding, error) {
	if factory.err != nil {
		return nil, factory.err
	}
	if factory.binding != nil {
		return factory.binding, nil
	}
	return identityBindingStub{}, nil
}

func (factory identityFactoryStub) OpenBootstrapWithDatabase(context.Context, identitysdk.ApplicationKey, identitysdk.DatabaseHandle) (identitysdk.BootstrapBinding, error) {
	if factory.err != nil {
		return nil, factory.err
	}
	return nil, errors.New("identity bootstrap is not configured for this test")
}

type identityBindingStub struct {
	runtimetestkit.IdentityBindingStub
}

func (identityBindingStub) Descriptor() identitysdk.Descriptor {
	return identitysdk.Descriptor{Mode: identitysdk.DeploymentModeSaaS}
}

type acceptingCredentialDelivery struct{}

func (acceptingCredentialDelivery) DeliverInitialTenantCredential(context.Context, InitialTenantCredential) (InitialTenantCredentialDeliveryAcknowledgment, error) {
	return InitialTenantCredentialDeliveryAcknowledgment{Accepted: true}, nil
}

func privateTempDir(t interface {
	Helper()
	TempDir() string
	Fatal(...any)
}) string {
	t.Helper()
	directory := t.TempDir()
	if err := privatefile.RestrictDirectory(directory); err != nil {
		t.Fatal(err)
	}
	return directory
}

func serverTestConfig() config.Config {
	return config.Config{
		Port: ":0", TelemetryExportTimeout: time.Second,
		IdentityAudience: "domainry-runtime", InitialTenantRequestID: "initial-tenant", InitialTenantCode: "primary",
		InitialTenantName:         "Primary",
		InitialTenantAdminLoginID: "admin@example.test", InitialTenantAdminName: "Admin", AuthDefaultPassword: "Domainry!123",
		AuthInitialCredentialRotationRequired: true,
		HTTPReadHeaderTimeout:                 time.Second, HTTPReadTimeout: time.Second, HTTPWriteTimeout: time.Second,
		HTTPIdleTimeout: time.Second, HTTPShutdownTimeout: time.Second, HTTPMaxHeaderBytes: 1024,
	}
}
