package integrationtest

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const compositeImportProject = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"region":"text!","code":"text!"},
   "unique_constraints":{"region_code":{"fields":["region","code"]}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

// Both rows are valid in isolation. A conflict inside one file must roll back
// row one, even when there was no competing record at preview time.
func TestProjectConstrainedImportAtomicity(t *testing.T) {
	const purchases = "region,code\neast,A\n"
	const bookings = "building,room,start_at,end_at\neast,101,2026-10-01T09:00:00Z,2026-10-01T10:00:00Z\n"
	for _, tc := range []struct {
		name, source, first, conflict, valid, code string
	}{
		{"conditional", conditionalUniqueProject, purchases, "east,A\n", "west,A\n", "backend.mutation.unique_conflict"},
		{"composite", compositeImportProject, purchases, "east,A\n", "west,A\n", "backend.mutation.unique_conflict"},
		{"temporal", bookingProject, bookings, "east,101,2026-10-01T09:45:00Z,2026-10-01T11:00:00Z\n",
			"east,101,2026-10-01T10:00:00Z,2026-10-01T11:00:00Z\n", "backend.policy.temporal_exclusion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			records, object, actor := projectFieldFixture(t, tc.source)
			rows := func(want int) {
				t.Helper()
				page, err := records.ListRecords(ctx, object.Key, recordmodel.RecordListQuery{}, actor)
				if err != nil || len(page.Items) != want {
					t.Fatalf("expected %d rows, found %d: %v", want, len(page.Items), err)
				}
			}
			invalid := []byte(tc.first + tc.conflict)
			if _, err := records.ApplyImport(ctx, object.Key, invalid, actor); apperror.CodeOf(err) != tc.code {
				t.Fatalf("plain batch: expected %q, got %q %v", tc.code, apperror.CodeOf(err), err)
			}
			rows(0)
			if _, replay, err := records.ApplyImportIdempotent(ctx, object.Key, invalid, "conflicting", actor); replay || apperror.CodeOf(err) != tc.code {
				t.Fatalf("keyed batch: expected %q, got %q %v replay=%t", tc.code, apperror.CodeOf(err), err, replay)
			}
			rows(0)
			for i := range 2 {
				result, replay, err := records.ApplyImportIdempotent(ctx, object.Key, []byte(tc.first+tc.valid), "valid", actor)
				if err != nil || replay != (i == 1) || result.Created != 2 {
					t.Fatalf("valid batch %d created=%d replay=%t: %v", i, result.Created, replay, err)
				}
				rows(2)
			}
		})
	}
}
