package transport_test

import (
	"context"
	"testing"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestChoiceImportBatches(t *testing.T) {
	ctx := transactionContext(t)
	providers := recordapplication.NewDataExchangeProviders(nil)
	host := adapterHostWithProviders(t, supportTickets, ticketExtensions(t), testkit.IdentityFixtureConfig{
		Roles: []testkit.IdentityFixtureRole{{
			Key: "clerk", Permissions: []string{"ticket.read", "ticket.import", "ticket.create"},
			FieldPolicies: []identitysdk.FieldPolicy{{Resource: "ticket", Field: "*", Read: true, Write: true}},
		}},
		UserRoleAssignments: map[string][]string{"clerk-user": {"clerk"}},
	}, nil, providers)
	actor := transactionActor(t, host.identity, "clerk")
	provider, ok := providers.ImportProvider("records")
	if !ok || !providers.Frozen() {
		t.Fatal("record provider missing")
	}
	publish := channelPublisher(t, host.store.Metadata().DefinitionStore())
	publish("1", "active")
	batch := dataexchange.ImportBatch{
		Scope:     dataexchange.Scope{TenantID: actor.TenantID, ActorID: actor.UserID, RoleKey: actor.RoleKey},
		ObjectKey: "ticket", JobID: "intake", ChunkID: "intake:1", Attempt: 1, Final: true,
		Headers: []string{"source", "labels", "notify"},
		Rows: []dataexchange.ImportRow{
			{Number: 2, Values: []string{"phone", `["urgent"]`, `["mail"]`}},
			{Number: 3, Values: []string{"phone", `["repair","urgent","repair"]`, `["web","phone"]`}},
		},
	}
	count := func(t *testing.T) int {
		t.Helper()
		page, err := host.app.Records.ListRecords(ctx, "ticket", recordmodel.RecordListQuery{}, actor)
		if err != nil {
			t.Fatal(err)
		}
		return len(page.Items)
	}
	t.Run("malformed", func(t *testing.T) {
		bad := batch
		bad.Rows = []dataexchange.ImportRow{{Number: 2, Values: []string{"phone", `["urgent"]`, "null"}}}
		if r, err := provider.ValidateImportBatch(ctx, bad); err != nil || r.Accepted != 0 || r.Rejected != 1 {
			t.Fatalf("malformed validation %+v %v", r, err)
		}
		if _, err := provider.ApplyImportBatch(ctx, bad); apperror.CodeOf(err) != "backend.import.invalid_rows" {
			t.Fatalf("malformed submission %v", err)
		}
		if count(t) != 0 {
			t.Fatal("malformed batch wrote tickets")
		}
	})
	t.Run("retire_after_preview", func(t *testing.T) {
		if r, err := provider.ValidateImportBatch(ctx, batch); err != nil || r.Accepted != 2 || r.Rejected != 0 {
			t.Fatalf("validate %+v %s %v", r, apperror.CodeOf(err), err)
		}
		publish("2", "disabled")
		if _, err := provider.ApplyImportBatch(ctx, batch); apperror.CodeOf(err) != "backend.import.invalid_rows" {
			t.Fatalf("retired value accepted: %v", err)
		}
		if count(t) != 0 {
			t.Fatal("retired choice left a partial import")
		}
		publish("3", "active")
		for i := range 2 {
			if i == 1 {
				publish("4", "disabled")
			}
			if r, err := provider.ApplyImportBatch(ctx, batch); err != nil || r.Accepted != 2 || r.Rejected != 0 {
				t.Fatalf("submit %d %+v %s %v", i, r, apperror.CodeOf(err), err)
			}
			if got := count(t); got != 2 {
				t.Fatalf("submit %d created %d tickets", i, got)
			}
		}
	})
	t.Run("revoke_between_chunks", func(t *testing.T) {
		before := count(t)
		chunk := batch
		chunk.JobID, chunk.ChunkID, chunk.Final, chunk.Rows = "next", "next:1", false, batch.Rows[:1]
		if r, err := provider.ValidateImportBatch(ctx, chunk); err != nil || r.Accepted != 1 {
			t.Fatalf("first chunk %+v %v", r, err)
		}
		providers.ConfigureResolver(func(context.Context, string, string) principalmodel.Principal {
			return principalmodel.Principal{}
		})
		chunk.ChunkID, chunk.Final = "next:2", true
		if r, err := provider.ValidateImportBatch(ctx, chunk); apperror.KindOf(err) != apperror.KindForbidden || r.Accepted != 0 {
			t.Fatalf("validation after revocation %+v %v", r, err)
		}
		if r, err := provider.ApplyImportBatch(ctx, chunk); apperror.KindOf(err) != apperror.KindForbidden || r.Accepted != 0 {
			t.Fatalf("write after revocation %+v %v", r, err)
		}
		if count(t) != before {
			t.Fatal("revoked importer wrote tickets")
		}
	})
}
