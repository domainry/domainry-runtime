package transport_test

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
)

func TestSupplierDeleteEntryPoints(t *testing.T) {
	for _, entry := range []string{"delete", "http", "agent", "workflow"} {
		t.Run(entry, func(t *testing.T) {
			ctx := transactionContext(t)
			fields := []identitysdk.FieldPolicy{
				{Resource: "supplier", Field: "*", Read: true, Write: true},
				{Resource: "purchase", Field: "*", Read: true, Write: true},
				{Resource: "contact", Field: "*", Read: true, Write: true},
			}
			app, auth := adapterApplications(t, supplierLifecycleProject, supplierExtensions(), []testkit.IdentityFixtureRole{
				{Key: "buyer", FieldPolicies: fields, Permissions: []string{
					"supplier.read", "supplier.create", "purchase.read", "purchase.create", "purchase.update", "contact.create", "contact.read",
				}},
				{Key: "manager", FieldPolicies: fields, Permissions: []string{
					"supplier.read", "supplier.retire", "contact.read", "contact.update", "workflow.retire.run",
				}},
				{Key: "clerk", FieldPolicies: fields, Permissions: []string{"supplier.read", "supplier.delete", "contact.read", "contact.update"}},
				{Key: "limited", FieldPolicies: fields, Permissions: []string{"supplier.read", "supplier.retire", "supplier.delete", "contact.read", "workflow.retire.run"}},
			}, nil)
			buyer := transactionActor(t, auth, "buyer")
			p := transactionProject{app: app, object: "supplier", creator: buyer, operator: transactionActor(t, auth, "manager")}
			if entry == "delete" {
				p.operator = transactionActor(t, auth, "clerk")
			}
			orders := transactionProject{app: app, object: "purchase", creator: buyer}
			contacts := transactionProject{app: app, object: "contact", creator: buyer}
			id := p.create(t, map[string]any{"code": "first"})
			other := p.create(t, map[string]any{"code": "second"})
			order := orders.create(t, map[string]any{"supplier": id})
			contact := contacts.create(t, map[string]any{"name": "Ada", "supplier": id})
			before := contacts.read(t, contact)
			version := p.read(t, id).UpdatedAt
			call := func(key, want string, replay bool) {
				t.Helper()
				actor := p.operator
				if key == "limited" {
					actor = transactionActor(t, auth, "limited")
				}
				var err error
				switch entry {
				case "delete":
					err = p.deleteHTTP(t, actor, id, version, key, replay)
				case "workflow":
					p.workflow(t, actor, "retire", key, map[string]any{"target": id}, want)
					return
				default:
					_, err = p.invoke(t, actor, entry, "retire", id, key, nil)
				}
				if (err == nil && want != "") || (err != nil && apperror.CodeOf(err) != want) {
					t.Fatalf("%s expected %q, got %q %v", key, want, apperror.CodeOf(err), err)
				}
			}
			const blocked = "backend.relation.delete_restricted"
			call("linked", blocked, false)
			if _, err := app.Records.UpdateRecord(ctx, "purchase", order, map[string]any{"supplier": other}, buyer); err != nil {
				t.Fatal(err)
			}
			call("linked", blocked, false)
			call("limited", "backend.permission.denied", false)
			if row := contacts.read(t, contact); row.UpdatedAt != before.UpdatedAt || row.Data["supplier"] != id || p.read(t, id).UpdatedAt != version {
				t.Fatal("failed retirement changed supplier or contact")
			}
			call("allowed", "", false)
			after := contacts.read(t, contact)
			if !p.read(t, id).Deleted || after.Data["supplier"] != nil || after.Data["name"] != "Ada" ||
				after.UpdatedAt == before.UpdatedAt || after.UpdateBy != p.operator.UserID || orders.read(t, order).Data["supplier"] != other {
				t.Fatalf("unexpected child update: %+v", after)
			}
			call("allowed", "", true)
			if contacts.read(t, contact).UpdatedAt != after.UpdatedAt {
				t.Fatal("replay touched the contact a second time")
			}
		})
	}
}
