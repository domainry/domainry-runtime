package runtimeext

import "testing"

func TestLocalizedRecordContractOperations(t *testing.T) {
	for _, op := range []QueryOperation{QueryGet, QueryGetForUpdate, QueryList, QueryCount, QueryExists} {
		q := RecordQuery{Operation: op, ObjectKey: "product", Display: &RecordLocale{Locale: "de-DE"}}
		if op == QueryGet || op == QueryGetForUpdate {
			q.RecordID = "P1"
		}
		if q.Valid() != (op == QueryGet || op == QueryList) {
			t.Fatalf("display %s", op)
		}
		q.Display.Locale = " "
		if q.Valid() {
			t.Fatalf("empty locale %s", op)
		}
	}
	for _, op := range []MutationOperation{MutationCreate, MutationUpdate, MutationDelete, MutationRestore, MutationConditionalUpdate} {
		m := RecordMutation{Operation: op, ObjectKey: "product", Translations: RecordTranslations{"en-US": {"title": "Phone"}}}
		if op != MutationCreate {
			m.RecordID = "P1"
		}
		if op == MutationConditionalUpdate {
			m.ExpectedUpdatedAt = "2026-01-01T00:00:00Z"
		}
		if m.Valid() != (op == MutationCreate || op == MutationUpdate) {
			t.Fatalf("mutation %s", op)
		}
	}
}
