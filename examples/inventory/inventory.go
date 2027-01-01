// Package inventory registers the stock-reservation project with Runtime.
// It needs a host-configured ledger signing key, never a project-owned key.
package inventory

import (
	_ "embed"
	"time"

	"github.com/domainry/domainry-runtime/examples/inventory/internal/runtimebindings/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

//go:embed model.json
var model string

func Model() string { return model }

func Extensions(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
	return extensions(time.Now)
}

func extensions(clock func() time.Time) (runtimeext.ProjectExtensions, error) {
	handlers, err := stock.Handlers(clock)
	return runtimeext.ProjectExtensions{BusinessHandlers: handlers}, err
}
