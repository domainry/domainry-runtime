package service

import (
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"

	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestActionPatchUsesOnlyDeclaredInput(t *testing.T) {
	object := definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{
		{Key: "status", Type: "select"},
		{Key: "stage", Type: "select", Config: map[string]any{"options": []string{"new", "qualified", "won"}}},
		{Key: "name", Type: "text"},
	}}
	record := recordmodel.Record{RecordID: "record-1", Data: map[string]any{"stage": "new", "name": "Current"}}
	principal := principalmodel.Principal{Principal: identitysdk.Principal{UserID: "user-1"}}

	patch := ActionPatch(definitionmodel.ActionSchema{}, object, record, map[string]any{
		"name": "Updated", "status": "draft", "unknown": true,
		" ": true, "expected_version": 1, "expectedVersion": 1, "version": 1,
	}, principal)
	if patch["name"] != "Updated" || patch["status"] != "draft" || len(patch) != 2 {
		t.Fatalf("input patch=%v", patch)
	}
	for _, key := range []string{"object.mark_won", "object.complete", "object.approve", "object.advance_stage"} {
		if got := ActionPatch(definitionmodel.ActionSchema{Key: key}, object, record, nil, principal); len(got) != 0 {
			t.Fatalf("undeclared business action %s inferred patch=%v", key, got)
		}
	}
}

func TestActionValueRenderingUsesOnlyExplicitData(t *testing.T) {
	now := time.Now().UTC()
	record := recordmodel.Record{
		RecordID: "record-1", CreatedAt: now.Add(-time.Hour).Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
		Data: map[string]any{"name": "Record", "version_group_id": "group-1", "version": 4, "title": "Policy"},
	}
	principal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{UserID: "user-1"}}, accessfixture.Bundle{Key: "reviewer"})
	input := map[string]any{"name": "Input", "question": "What are the risks?"}
	tests := []struct {
		value any
		want  any
	}{
		{value: 12, want: 12},
		{value: "$input.name", want: "Input"},
		{value: "$input.missing", want: nil},
		{value: "$record.id", want: "record-1"},
		{value: "$record.created_at", want: record.CreatedAt},
		{value: "$record.updated_at", want: record.UpdatedAt},
		{value: "$record.name", want: "Record"},
		{value: "$record.version_group_id_or_id", want: nil},
		{value: "$record.version_plus_one", want: nil},
		{value: "$document.ai_summary", want: "$document.ai_summary"},
		{value: "$document.ai_answer", want: "$document.ai_answer"},
		{value: "$principal.user_id", want: "user-1"},
		{value: "$principal.role_key", want: "reviewer"},
		{value: "literal", want: "literal"},
	}
	for _, test := range tests {
		if got := ActionRenderValueWithInput(test.value, record, input, principal); got != test.want {
			t.Fatalf("render(%v)=%v want %v", test.value, got, test.want)
		}
	}
	if got := ActionRenderValueWithInput("$input.name", record, nil, principal); got != nil {
		t.Fatalf("nil input rendered=%v", got)
	}
	for _, token := range []string{"$now", "$today"} {
		if value, ok := ActionRenderValueWithInput(token, record, input, principal).(string); !ok || value == "" {
			t.Fatalf("time token %s=%v", token, value)
		}
	}
	record.Data["version_plus_one"] = "explicit"
	if got := ActionRenderValue("$record.version_plus_one", record, principal); got != "explicit" {
		t.Fatalf("field was interpreted as a project operation: %v", got)
	}

	source := recordmodel.Record{RecordID: "source-1", CreatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339), UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339), Data: map[string]any{"name": "Source"}}
	for value, want := range map[string]any{"$source.id": source.RecordID, "$source.created_at": source.CreatedAt, "$source.updated_at": source.UpdatedAt, "$source.name": "Source", "$record.id": record.RecordID} {
		if got := ActionRenderRelatedValue(value, record, source, principal); got != want {
			t.Fatalf("related(%s)=%v want %v", value, got, want)
		}
	}
	if ActionRenderRelatedValue(7, record, source, principal) != 7 {
		t.Fatal("non-string related value changed")
	}
	rendered := ActionRenderRecordData(map[string]any{" id ": "$record.id", " ": "ignored"}, record, principal)
	if rendered["id"] != record.RecordID || len(rendered) != 1 {
		t.Fatalf("rendered record data=%v", rendered)
	}
	renderedWithInput := ActionRenderRecordDataWithInput(map[string]any{" name ": "$input.name", " ": "ignored"}, record, input, principal)
	if renderedWithInput["name"] != "Input" || len(renderedWithInput) != 1 {
		t.Fatalf("rendered record data with input=%v", renderedWithInput)
	}
	renderedRelated := ActionRenderRelatedRecordData(map[string]any{" source ": "$source.id", " ": "ignored"}, record, source, principal)
	if renderedRelated["source"] != source.RecordID || len(renderedRelated) != 1 {
		t.Fatalf("rendered related record data=%v", renderedRelated)
	}
	if cleanProjectionValue(nil) != "" || cleanProjectionValue(" value ") != "value" {
		t.Fatal("projection cleanup failed")
	}
}

func TestExplicitEmptyPatchEdges(t *testing.T) {
	object := definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{{Key: "name"}, {Key: "status"}}}
	normalized := map[string]any{"name": "kept", "status": "active"}
	if got := ActionPreserveExplicitEmptyPatch(object, nil, normalized); got["name"] != "kept" {
		t.Fatalf("nil patch=%v", got)
	}
	got := ActionPreserveExplicitEmptyPatch(object, map[string]any{" name ": nil, "status": "active", "unknown": nil}, normalized)
	if got["name"] != "" || got["status"] != "active" || got["unknown"] != nil {
		t.Fatalf("preserved patch=%v", got)
	}
}
