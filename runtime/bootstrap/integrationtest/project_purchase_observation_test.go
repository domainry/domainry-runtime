package integrationtest

import (
	"encoding/json"
	"os"
	"testing"
)

// Only an explicitly configured test runner receives raw facts. It owns
// the verdict and must discard the run if any test fails. No authorizations,
// credentials, business confirmations or pre-computed pass flags are exported.
func purchaseObservation(t *testing.T, id string, state map[string]any) {
	t.Helper()
	dir := os.Getenv("DOMAINRY_TEST_PURCHASE_OBSERVATIONS")
	if dir == "" {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.OpenFile(id+".json", os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := json.NewEncoder(file).Encode(state)
	closeErr := file.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}
