package runtime

import (
	"context"
	"fmt"
	"strings"

	deliverysdk "github.com/domainry/domainry-delivery-sdk"
	deliverymodulehost "github.com/domainry/domainry-delivery-sdk/modulehost"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

type runtimeDeliveryModuleHost struct {
	runtimeID string
	store     *persistence.RuntimeStore
}

func (host runtimeDeliveryModuleHost) RuntimeID() string { return host.runtimeID }
func (host runtimeDeliveryModuleHost) Database() deliverymodulehost.Database {
	return host.store.DB()
}
func (host runtimeDeliveryModuleHost) Dialect() deliverymodulehost.Dialect {
	return host.store.SQLRenderer
}
func (host runtimeDeliveryModuleHost) Migrations() deliverymodulehost.MigrationRegistrar {
	return host.store
}

func openRuntimeDelivery(ctx context.Context, runtimeID string, store *persistence.RuntimeStore, factory deliverysdk.Factory) (deliverysdk.Binding, error) {
	if factory == nil {
		return nil, nil
	}
	runtimeID = strings.TrimSpace(runtimeID)
	if runtimeID == "" || store == nil {
		return nil, fmt.Errorf("Delivery Module requires Runtime identity and storage")
	}
	binding, err := factory.OpenModule(ctx, deliverysdk.ApplicationRef{RuntimeID: runtimeID}, runtimeDeliveryModuleHost{runtimeID: runtimeID, store: store})
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, fmt.Errorf("Delivery Factory returned no Binding")
	}
	descriptor := binding.Descriptor()
	if err := descriptor.Validate(); err != nil {
		_ = binding.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	if descriptor.Mode != deliverysdk.DeploymentModeModule || strings.TrimSpace(descriptor.RuntimeID) != runtimeID {
		_ = binding.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("Delivery Binding does not match the Runtime module topology")
	}
	return binding, nil
}

var _ deliverymodulehost.Host = runtimeDeliveryModuleHost{}
