package integrationtest

import (
	"encoding/json"
	"os"
	"testing"
)

// Check the five single-role accounts against the embedded project. A buyer
// who also holds the manager role is covered by TestPurchaseApprovalHTTP.
func TestPurchaseRolePermissions(t *testing.T) {
	fixture := purchases(t, nil)
	writers := map[string]string{
		"purchase.open_draft": "buyer", "purchase.submit": "buyer", "purchase.review": "reviewer",
		"purchase.approve": "manager", "purchase.publish_rule": "rule_admin",
	}
	for _, role := range []string{"buyer", "viewer", "reviewer", "manager", "rule_admin"} {
		actor := fixture.actor(role, role+"-test")
		for _, action := range []string{"purchase_quote.read", "purchase_quote.create"} {
			if actor.HasExactPermission(action) != (role == "buyer") {
				t.Errorf("unexpected %s permission for %s", action, role)
			}
		}
		for _, action := range []string{"purchase_quote.update", "purchase_quote.delete", "purchase.create", "purchase.update"} {
			if actor.HasExactPermission(action) {
				t.Errorf("unexpected direct write %s for %s", action, role)
			}
		}
		for action, owner := range writers {
			if actor.HasExactPermission(action) != (role == owner) {
				t.Errorf("unexpected %s permission for %s", action, role)
			}
		}
	}
	for _, action := range []string{"purchase.read", "purchase_line.read"} {
		if !fixture.viewer.HasExactPermission(action) {
			t.Errorf("viewer lacks %s", action)
		}
	}

	// A cross-repository test can additionally supply the role/action pairs
	// from the confirmed requirement. These never become actor permissions.
	if raw, ok := os.LookupEnv("DOMAINRY_TEST_PURCHASE_ROLE_ACTIONS"); ok {
		var reviewed map[string][]string
		if err := json.Unmarshal([]byte(raw), &reviewed); err != nil || len(reviewed) == 0 {
			t.Fatalf("invalid reviewed roles: %v", err)
		}
		for role, actions := range reviewed {
			if len(actions) == 0 {
				t.Fatalf("missing actions for %s", role)
			}
			actor := fixture.actor(role, role+"-test")
			for _, action := range actions {
				if !actor.HasExactPermission(action) {
					t.Errorf("reviewed action %s unavailable to %s", action, role)
				}
			}
		}
	}
}
