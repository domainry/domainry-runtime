package runtime

import (
	"testing"

	sdk "github.com/domainry/domainry-integration-sdk"
)

func TestIntegrationBoundaryDigest(t *testing.T) {
	d := sdk.Descriptor{Mode: sdk.DeploymentModeSaaS, Audience: "runtime", Capabilities: []string{"delivery.development_capture"}}
	a, err := integrationBoundaryDigest(d, "runtime", "tenant", "project", "development")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := integrationBoundaryDigest(d, "other", "tenant", "project", "development"); err == nil {
		t.Fatal("foreign runtime")
	}
	for _, env := range []string{"production", "", "unknown"} {
		if _, err := integrationBoundaryDigest(d, "runtime", "tenant", "project", env); err == nil {
			t.Fatal("accepted remote capture outside development", env)
		}
	}
	host := runtimeIntegrationModuleHost{environment: "development", tenantID: "tenant-a"}
	if env, tenant := host.DevelopmentCaptureScope(); env != "development" || tenant != "tenant-a" {
		t.Fatal("missing host scope")
	}
	d.Capabilities = nil
	b, err := integrationBoundaryDigest(d, "runtime", "tenant", "project", "development")
	if err != nil || a == b {
		t.Fatal("capture and standard shared an identity")
	}
	prod, err := integrationBoundaryDigest(d, "runtime", "tenant", "project", "production")
	if err != nil || prod == b {
		t.Fatal("production can share a non-capture development outbox")
	}
}
