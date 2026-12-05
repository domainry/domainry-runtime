package integrationtest

import (
	"os"
	"testing"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestMain(m *testing.M) {
	if err := principalmodel.ConfigureInstallationTenantID("tenant-primary"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
