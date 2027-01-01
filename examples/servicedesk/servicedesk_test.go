package servicedesk

import (
	"strings"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

type readOnlyClaim struct{ runtimeext.BusinessHandler }

func (h readOnlyClaim) Descriptor() runtimeext.HandlerDescriptor {
	d := h.BusinessHandler.Descriptor()
	d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "work_order", Operations: []string{runtimeext.ObjectCapabilityGetForUpdate}}}
	return d
}

func TestServiceDeskComposition(t *testing.T) {
	options := runtimehost.Options{
		Identity:  runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
		ModelFile: "model.json", ProjectExtensions: Extensions,
	}
	if valid := runtimehost.CheckProject(options); valid.State != "valid" || valid.ModelContentHash == "" {
		t.Fatalf("unexpected diagnostics: %+v", valid)
	}
	options.ProjectExtensions = func(g runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		ext, err := Extensions(g)
		if err != nil {
			return ext, err
		}
		for i, h := range ext.BusinessHandlers {
			if h.Descriptor().ActionKey == "work_order.claim" {
				ext.BusinessHandlers[i] = readOnlyClaim{h}
			}
		}
		return ext, nil
	}
	got := runtimehost.CheckProject(options)
	if got.State != "invalid" || len(got.Diagnostics) != 1 || !strings.Contains(got.Diagnostics[0].Message, "work_order.claim") {
		t.Fatalf("missing claim grant: %+v", got)
	}
}
