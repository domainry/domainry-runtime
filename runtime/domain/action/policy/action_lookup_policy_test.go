package policy

import (
	"reflect"
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestActionNamesAndLookup(t *testing.T) {
	if got := ActionName(definitionmodel.ActionSchema{Key: "order.submit"}); got != "submit" {
		t.Fatalf("name from key = %q", got)
	}
	if got := ActionName(definitionmodel.ActionSchema{Key: "sales.order.approve"}); got != "approve" {
		t.Fatalf("name from multi-segment action key = %q", got)
	}
	for _, test := range []struct {
		input      string
		wantObject string
		wantAction string
	}{{" sales.order.approve ", "order", "approve"}, {"submit", "", "submit"}, {"", "", ""}, {"object. action ", "object", "action"}} {
		object, action := ActionSplitPermission(test.input)
		if object != test.wantObject || action != test.wantAction {
			t.Fatalf("split %q = %q/%q, want %q/%q", test.input, object, action, test.wantObject, test.wantAction)
		}
	}

	data := map[string]any{"empty": "  ", "count": 2, "nil": nil}
	if value, ok := ActionFirstPresent(data, "missing", "count"); !ok || value != 2 {
		t.Fatalf("first present = %#v, %v", value, ok)
	}
	if value, ok := ActionFirstPresent(nil, "count"); ok || value != nil {
		t.Fatalf("nil lookup = %#v, %v", value, ok)
	}
	if value, ok := ActionFirstPresent(data, "missing"); ok || value != nil {
		t.Fatalf("missing lookup = %#v, %v", value, ok)
	}
	if got := ActionFirstString(data, "empty", "count"); got != "" {
		t.Fatalf("first empty string = %q", got)
	}
	if got := ActionFirstString(data, "missing", "count"); got != "2" {
		t.Fatalf("first string = %q", got)
	}
	if got := ActionFirstString(data, "missing"); got != "" {
		t.Fatalf("missing first string = %q", got)
	}
}

func TestActionSplitCSV(t *testing.T) {
	if got := ActionSplitCSV(" a, ,b,a "); !reflect.DeepEqual(got, []string{"a", "b", "a"}) {
		t.Fatalf("CSV = %#v", got)
	}
	for _, value := range []string{"", "  ", "<nil>"} {
		if got := ActionSplitCSV(value); got != nil {
			t.Fatalf("empty CSV %q = %#v", value, got)
		}
	}
}
