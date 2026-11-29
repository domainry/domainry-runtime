package runtime

import (
	"context"
	"errors"

	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-monitoring-sdk/modulehost"
)

const runtimeMonitoringOwner = "runtime"

type monitoringModuleHost struct {
	identity  monitoringcontract.Identity
	providers []modulehost.Provider
}

func newMonitoringModuleHost(sources *runtimeMonitoringSources, projectKey, schemaVersion string, providers ...modulehost.Provider) monitoringModuleHost {
	registered := make([]modulehost.Provider, 0, len(providers)+1)
	registered = append(registered, newRuntimeMonitoringProvider(sources))
	registered = append(registered, providers...)
	return monitoringModuleHost{
		identity:  monitoringcontract.Identity{ServiceName: "domainry-runtime", TemplateID: projectKey, TemplateVersion: schemaVersion},
		providers: registered,
	}
}

func (host monitoringModuleHost) Identity() monitoringcontract.Identity { return host.identity }

func (host monitoringModuleHost) Providers() []modulehost.Provider {
	return append([]modulehost.Provider(nil), host.providers...)
}

var _ modulehost.Host = monitoringModuleHost{}
var _ modulehost.Provider = runtimeMonitoringProvider{}

func openMonitoringBinding(ctx context.Context, factory monitoringsdk.Factory, application monitoringsdk.ApplicationRef, host monitoringModuleHost) (monitoringsdk.Binding, error) {
	var (
		binding monitoringsdk.Binding
		err     error
	)
	if typed, ok := factory.(modulehost.Factory); ok {
		binding, err = typed.OpenModule(ctx, application, host)
	} else {
		binding, err = factory.Open(ctx, application)
	}
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, errors.New("Monitoring SDK Factory returned no Binding")
	}
	if err := binding.Descriptor().Validate(); err != nil {
		return nil, err
	}
	return binding, nil
}
