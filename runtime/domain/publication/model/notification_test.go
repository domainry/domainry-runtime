package publicationmodel

import "testing"

func TestNotificationMessageIDBindsProducerScope(t *testing.T) {
	id := func(tenant, app, source string) string {
		t.Helper()
		value, err := NotificationMessageID(tenant, app, source)
		if err != nil || value == "" {
			t.Fatalf("missing receipt: %v", err)
		}
		return value
	}
	first := id("tenant", "app", "purchase:approved")
	if first != id("tenant", "app", "purchase:approved") {
		t.Fatal("receipt changed on retry")
	}
	for _, other := range []string{id("other", "app", "purchase:approved"), id("tenant", "other", "purchase:approved"), id("tenant", "app", "other")} {
		if first == other {
			t.Fatal("receipt crossed producer or event scope")
		}
	}
	if _, err := NotificationMessageID("tenant", "", "purchase:approved"); err == nil {
		t.Fatal("receipt issued without application scope")
	}
}
