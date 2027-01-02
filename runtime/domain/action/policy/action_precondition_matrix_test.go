package policy

import (
	"testing"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestActionCheckPreconditionsOperatorMatrix(t *testing.T) {
	today := time.Now().UTC().Format("2006-01-02")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	tests := []struct {
		name      string
		condition string
		data      map[string]any
		wantError bool
	}{
		{"not in allowed", "status not in closed,lost", map[string]any{"status": "open"}, false},
		{"not in rejected", "status not in closed,lost", map[string]any{"status": "lost"}, true},
		{"in rejected", "status in draft,open", map[string]any{"status": "closed"}, true},
		{"present rejected", "customer is present", map[string]any{"customer": " "}, true},
		{"positive rejected type", "amount > 0", map[string]any{"amount": true}, true},
		{"positive rejected zero", "amount > 0", map[string]any{"amount": 0}, true},
		{"through today", "due_at <= today", map[string]any{"due_at": today}, false},
		{"through today future", "due_at <= today", map[string]any{"due_at": tomorrow}, true},
		{"through today invalid", "due_at <= today", map[string]any{"due_at": "bad"}, true},
		{"before today", "due_at < today", map[string]any{"due_at": yesterday}, false},
		{"before today rejected", "due_at < today", map[string]any{"due_at": today}, true},
		{"before today invalid", "due_at < today", map[string]any{"due_at": "bad"}, true},
		{"greater field", "actual > expected", map[string]any{"actual": 2, "expected": 1}, false},
		{"less equal literal", "actual <= 2", map[string]any{"actual": 2}, false},
		{"greater equal literal", "actual >= 2", map[string]any{"actual": 1}, true},
		{"less literal", "actual < bad", map[string]any{"actual": 1}, true},
		{"equals field", "approval_status == APPROVED", map[string]any{"approval_status": "approved"}, false},
		{"no inferred field", "approval status == APPROVED", map[string]any{"approval_status": "approved"}, true},
		{"equals rejected", "approval status == approved", map[string]any{"approval_status": "rejected"}, true},
		{"not equals quoted", "status != 'closed'", map[string]any{"status": "closed"}, true},
		{"not equals empty", "status != closed", map[string]any{"status": ""}, false},
		{"not equals blank right", "status != ''", map[string]any{"status": "open"}, true},
		{"absent inequality", "status != closed", nil, true},
		{"unmatched quotes", "status != 'closed", map[string]any{"status": "closed"}, true},
		{"quoted exclusion", "status not in 'closed', 'lost'", map[string]any{"status": "closed"}, true},
		{"quoted inclusion", "status in 'draft', 'open'", map[string]any{"status": "open"}, false},
		{"absent exclusion", "status not in closed,lost", nil, true},
		{"case insensitive inequality", "status != closed", map[string]any{"status": "CLOSED"}, true},
		{"invalid date suffix", "due_at <= today", map[string]any{"due_at": yesterday + "oops"}, true},
		{"malformed number", "amount > 0", map[string]any{"amount": "5junk"}, true},
		{"positive fraction", "amount > 0.1", map[string]any{"amount": "0.10000000000000001"}, false},
		{"exact integer", "amount > 9007199254740992", map[string]any{"amount": int64(9007199254740993)}, false},
		{"field precision", "amount <= cap", map[string]any{"amount": "12.00000000000000001", "cap": "12.00"}, true},
		{"not equals different", "status != closed", map[string]any{"status": "open"}, false},
		{"unknown rejected", "human readable note", nil, true},
		{"no implicit stage lookup", "current stage is terminal", nil, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ActionCheckPreconditions(definitionmodel.ActionSchema{Preconditions: []string{test.condition}}, test.data, time.Now().UTC())
			if (err != nil) != test.wantError {
				t.Fatalf("error=%v wantError=%v", err, test.wantError)
			}
		})
	}
}

func TestActionPreconditionProjectDate(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 1, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	action := definitionmodel.ActionSchema{Preconditions: []string{"due_at >= today", "due_at <= today"}}
	for date, want := range map[string]bool{
		"2027-01-01T16:00:00Z": true, "2027-01-01T15:59:59Z": false,
		"2027-01-02": true, "2027-01-01": false, "": false,
	} {
		err := ActionCheckPreconditions(action, map[string]any{"due_at": date}, now)
		if (err == nil) != want {
			t.Errorf("date=%q, want today=%v, err=%v", date, want, err)
		}
	}
}
