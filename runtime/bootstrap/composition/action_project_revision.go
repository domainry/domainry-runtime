package composition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

// ActionProjectRevision identifies the model and the frozen code definitions
// used to evaluate an Action. Physical schema remains keyed by modelHash.
func ActionProjectRevision(modelHash string, registry *runtimeext.ProjectExtensionRegistry) string {
	h := sha256.New()
	fmt.Fprintf(h, "action-project-v1\x00%s\x00", modelHash)
	for _, identity := range registry.ProjectDefinitionIdentities() {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", identity.Kind, identity.Key, identity.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}
