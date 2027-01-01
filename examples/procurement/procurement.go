// Package procurement is a project example. It registers project Actions
// using the public Runtime APIs, without any framework implementation imports.
package procurement

import (
	_ "embed"

	"github.com/domainry/domainry-runtime/examples/procurement/internal/runtimebindings/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

//go:embed model.json
var model string

func Model() string { return model }

func Extensions(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
	handlers, err := purchase.Handlers()
	return runtimeext.ProjectExtensions{BusinessHandlers: handlers, Definitions: runtimeext.ProjectDefinitions{RecordPolicies: purchase.Policies()}}, err
}
