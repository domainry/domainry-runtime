package policy

import (
	"regexp"
	"testing"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestGeneratedCodeUsesFullIDAndLocalCreationDate(t *testing.T) {
	rule := definitionmodel.GeneratedCode{Prefix: "PO", TimeZone: "Asia/Shanghai"}
	at := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	code := func(id string, at time.Time) string {
		t.Helper()
		v, err := GeneratedCodeValue(rule, id, at)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	id := "A-12345678"
	value := code(id, at)
	if !regexp.MustCompile(`^PO-20270101-[A-Z2-7]{16}$`).MatchString(value) || len(value) != rule.Length() {
		t.Fatal(value)
	}
	if value != code(id, at.In(time.FixedZone("other", -5*3600))) || value == code("B-12345678", at) || value == code(id, at.Add(-time.Millisecond)) {
		t.Fatal("unstable or truncated record identity or wrong local date")
	}
}

func TestGeneratedCodeRejectsMissingCoordinates(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		prefix, zone, id string
		created          time.Time
	}{
		{"PO", "Local", "a", at}, {"PO", "Bad/Zone", "a", at}, {"PO", "", "a", at}, {"", "UTC", "a", at}, {"PO", "UTC", " ", at}, {"PO", "UTC", "a", time.Time{}},
	} {
		if _, err := GeneratedCodeValue(definitionmodel.GeneratedCode{Prefix: tc.prefix, TimeZone: tc.zone}, tc.id, tc.created); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
