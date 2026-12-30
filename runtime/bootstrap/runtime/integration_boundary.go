package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/domainry/domainry-integration-sdk"
)

// A remote Integration replacement has its own database. Pin the delivery
// profile beside Runtime's durable queue before any worker can recover it.
func integrationBoundaryDigest(d sdk.Descriptor, runtimeID, tenant, project, environment string) (string, error) {
	environment = strings.ToLower(strings.TrimSpace(environment))
	capture := slices.Contains(d.Capabilities, "delivery.development_capture")
	if strings.TrimSpace(runtimeID) == "" || strings.TrimSpace(tenant) == "" || strings.TrimSpace(project) == "" || (capture && (d.Audience != runtimeID || environment != "development")) {
		return "", fmt.Errorf("invalid Integration installation identity")
	}
	data, err := json.Marshal(struct {
		Runtime, Tenant, Project, Environment string
		Mode                                  sdk.DeploymentMode
		Capture                               bool
	}{runtimeID, tenant, project, environment, d.Mode, capture})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
