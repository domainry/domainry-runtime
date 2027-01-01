package transport_test

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const reservationProject = `{
 "schema_version":"1",
 "project":{"key":"reservations","name":"Reservations","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "customer":{"name":"Customer","fields":{"name":"text!"}},
  "supplier":{"name":"Supplier","fields":{"name":"text!"}},
  "booking":{"name":"Booking","fields":{
   "building":"text!","room":"text!","start_at":"datetime!","end_at":"datetime!",
   "customer":"relation->customer","supplier":"relation->supplier",
   "status":"select![confirmed|cancelled|deleted]=confirmed","deleted_at":"datetime","deleted_by":"text"},
   "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"confirmed"},
   "constraints":{"room_slot":{"temporal_exclusion":{"scope_fields":["building","room"],"start_field":"start_at","end_field":"end_at","status_field":"status","excluded_statuses":["cancelled","deleted"]}}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Recurring bookings","audience":"service","assignment_mode":"system_managed",
   "permissions":["booking.read;all","booking.reserve;all","customer.read;all","supplier.read;all"]}}}`

type reservationInput struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Customer string `json:"customer,omitempty"`
	Supplier string `json:"supplier,omitempty"`
}

func bookingFixture(t *testing.T) (transactionProject, string, string) {
	t.Helper()
	reserve := transactionMutationAction(t, runtimeext.HandlerDescriptor{
		ObjectKey: "booking", ActionKey: "booking.reserve", Kind: runtimeext.HandlerKindObjectOperation,
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "booking", Operations: []string{runtimeext.ObjectCapabilityCreate}}},
	}, func(_ runtimeext.ExecutionIdentity, in reservationInput) runtimeext.RecordMutation {
		fields := map[string]any{"building": "east", "room": "101", "start_at": in.Start, "end_at": in.End}
		if in.Customer != "" {
			fields["customer"] = in.Customer
		}
		if in.Supplier != "" {
			fields["supplier"] = in.Supplier
		}
		return runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: "booking", Fields: fields}
	})
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{reserve},
		Definitions: runtimeext.ProjectDefinitions{
			RecordPolicies: []runtimeext.RecordPolicySet{{
				ObjectKey: "booking", AtLeastOneOf: []runtimeext.AtLeastOneOf{{Key: "context", Fields: []string{"customer", "supplier"}}},
			}},
			Workflows: []schema.WorkflowSchema{transactionWorkflow("reserve", "booking", "reserve", false, "start", "end", "customer", "supplier")},
			Schedules: []schedulersdk.Definition{{
				Key: "reserve", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
				Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "booking.reserve", ObjectKey: "booking", RunAsRole: "batch_job"},
			}},
		},
	}
	fields := []identitysdk.FieldPolicy{
		{Resource: "booking", Field: "*", Read: true, Write: true},
		{Resource: "customer", Field: "*", Read: true, Write: true},
		{Resource: "supplier", Field: "*", Read: true, Write: true},
	}
	grants := []string{"booking.read", "booking.reserve", "customer.read", "supplier.read"}
	app, identity := adapterApplications(t, reservationProject, ext, []testkit.IdentityFixtureRole{
		{Key: "organizer", FieldPolicies: fields, Permissions: append(grants, "booking.create", "booking.update", "booking.delete", "booking.import", "workflow.reserve.run", "customer.create", "supplier.create")},
		{Key: "limited", FieldPolicies: fields[:2], Permissions: []string{"booking.read", "booking.update", "booking.delete", "booking.reserve", "customer.read"}},
		{Key: "batch_job", Audience: "service", AssignmentMode: "system_managed", FieldPolicies: fields, Permissions: grants},
	}, ext.Definitions.Schedules)
	actor := transactionActor(t, identity, "organizer")
	p := transactionProject{app: app, object: "booking", creator: actor, operator: actor, restricted: transactionActor(t, identity, "limited")}
	target := func(key string) string {
		t.Helper()
		row, err := app.Records.CreateRecord(transactionContext(t), key, map[string]any{"name": "Primary"}, actor)
		if err != nil {
			t.Fatal(err)
		}
		return row.RecordID
	}
	return p, target("customer"), target("supplier")
}

func TestBookingImportChecksEveryReference(t *testing.T) {
	ctx := transactionContext(t)
	p, customer, supplier := bookingFixture(t)
	const first = "building,room,start_at,end_at,customer,supplier\neast,101,2026-10-01T09:00:00Z,2026-10-01T10:00:00Z,"
	next := "\neast,101,2026-10-01T10:00:00Z,2026-10-01T11:00:00Z," + customer + ","
	csv := first + customer + "," + supplier + next
	if _, err := p.app.Records.ApplyImport(ctx, p.object, []byte(csv+"missing\n"), p.operator); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("second relation not checked: %v", err)
	}
	if page, err := p.app.Records.ListRecords(ctx, p.object, recordmodel.RecordListQuery{}, p.operator); err != nil || len(page.Items) != 0 {
		t.Fatalf("invalid import left bookings: %v %v", page.Items, err)
	}
	for attempt := range 2 {
		got, replay, err := p.app.Records.ApplyImportIdempotent(ctx, p.object, []byte(csv+"\n"), "valid", p.operator)
		if err != nil || got.Created != 2 || replay != (attempt == 1) {
			t.Fatalf("valid import attempt %d: %v replay=%t %v", attempt, got, replay, err)
		}
	}
	page, err := p.app.Records.ListRecords(ctx, p.object, recordmodel.RecordListQuery{}, p.operator)
	if err != nil || len(page.Items) != 2 || page.Items[0].Data["customer"] != customer || page.Items[1].Data["customer"] != customer {
		t.Fatalf("replayed bookings: %v %v", page.Items, err)
	}
}

func TestBookingEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			ctx := transactionContext(t)
			p, customer, supplier := bookingFixture(t)
			const conflict = "backend.policy.temporal_exclusion"
			reserve := func(key, start, end, c, s, want string) string {
				t.Helper()
				input := map[string]any{"start": "2026-10-01T" + start, "end": "2026-10-01T" + end, "customer": c, "supplier": s}
				return p.objectActionReceipt(t, entry, "reserve", key, input, want)
			}
			const start, end = "09:00:00Z", "10:00:00Z"
			reserve("empty", start, end, "", "", "backend.policy.relation_context_required")
			reserve("invalid", start, end, customer, "missing", "backend.relation.record_missing")
			reserve("zero", start, start, customer, supplier, "backend.policy.invalid_time_range")
			receipt := reserve("first", start, end, customer, supplier, "")
			if receipt != reserve("first", start, end, customer, supplier, "") {
				t.Fatal("replay changed the booking receipt")
			}
			rows := func(want int) []recordmodel.Record {
				t.Helper()
				page, err := p.app.Records.ListRecords(ctx, p.object, recordmodel.RecordListQuery{}, p.operator)
				if err != nil || len(page.Items) != want {
					t.Fatalf("expected %d bookings, got %v %v", want, page.Items, err)
				}
				return page.Items
			}
			original := rows(1)[0]
			if original.Data["customer"] != customer || original.Data["supplier"] != supplier {
				t.Fatalf("lost booking references: %v", original)
			}
			const overlap = "17:59:59.999+08:00"
			reserve("overlap", overlap, end, "", supplier, conflict)
			reserve("adjacent", end, "11:00:00Z", customer, "", "")
			rows(2)
			if err := p.app.Records.DeleteRecord(ctx, p.object, original.RecordID, p.operator); err != nil {
				t.Fatal(err)
			}
			// A failed key remains a failure even when the slot is free again.
			reserve("overlap", overlap, end, "", supplier, conflict)
			reserve("replacement", overlap, end, "", supplier, "")
			if _, err := p.app.Records.RestoreRecord(ctx, p.object, original.RecordID, p.operator); apperror.CodeOf(err) != conflict {
				t.Fatalf("occupied slot restored: %v", err)
			}
			for _, row := range rows(3) {
				if row.RecordID != original.RecordID && row.Data["supplier"] == supplier {
					if err := p.app.Records.DeleteRecord(ctx, p.object, row.RecordID, p.operator); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := p.app.Records.RestoreRecord(ctx, p.object, original.RecordID, p.restricted); apperror.CodeOf(err) != "backend.record.outside_scope" {
				t.Fatalf("restore skipped supplier visibility: %v", err)
			}
			restored, err := p.app.Records.RestoreRecord(ctx, p.object, original.RecordID, p.operator)
			if err != nil || restored.Data["status"] != "confirmed" || restored.Data["supplier"] != supplier {
				t.Fatalf("restore did not preserve the booking: %v %v", restored, err)
			}
			rows(3)
		})
	}
}
