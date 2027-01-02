package record

import (
	"testing"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestReferenceLabelSelection(t *testing.T) {
	tests := []struct {
		name        string
		fields      []string
		record      recordmodel.Record
		wantLabel   string
		wantDisplay string
	}{
		{
			name:      "ordered fields",
			fields:    []string{"legal_name", "name"},
			record:    recordmodel.Record{RecordID: "record-2", Data: map[string]any{"legal_name": " ", "name": "Fallback"}},
			wantLabel: "Fallback", wantDisplay: "Fallback",
		},
		{
			name:        "missing display data falls back to id",
			fields:      []string{"name"},
			record:      recordmodel.Record{RecordID: "record-3", Data: map[string]any{"name": nil}},
			wantDisplay: "record-3",
		},
		{
			name:        "blank configured title key",
			fields:      []string{"name"},
			record:      recordmodel.Record{RecordID: "record-4", Data: map[string]any{"name": " "}},
			wantDisplay: "record-4",
		},
		{
			name:        "unspecified display does not infer a name",
			record:      recordmodel.Record{RecordID: "record-5", Data: map[string]any{"name": "Private"}},
			wantDisplay: "record-5",
		},
		{
			name:        "id stops field fallback",
			fields:      []string{"id", "name"},
			record:      recordmodel.Record{RecordID: "record-6", Data: map[string]any{"name": "Private"}},
			wantDisplay: "record-6",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			label := recordReferenceLabel(test.record, test.fields)
			display := recordReferenceDisplayName(test.record, test.fields)
			if label != test.wantLabel || display != test.wantDisplay {
				t.Fatalf("export and picker=(%q,%q), want=(%q,%q)", label, display, test.wantLabel, test.wantDisplay)
			}
		})
	}
}
