// Package servicedesk is a standalone after-sales work order project.
package servicedesk

import (
	_ "embed"

	"github.com/domainry/domainry-runtime/examples/servicedesk/internal/runtimebindings/workorder"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

//go:embed model.json
var model string

func Model() string { return model }

func Extensions(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
	handlers, err := workorder.Handlers()
	if err != nil {
		return runtimeext.ProjectExtensions{}, err
	}
	return runtimeext.ProjectExtensions{
		BusinessHandlers: handlers,
		Definitions:      runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{workorder.Policy()}},
	}, nil
}
