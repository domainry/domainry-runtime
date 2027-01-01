package transport_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const supportTickets = `{
 "schema_version":"1",
 "project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{"labels":"multi_select![repair|delivery|urgent];max_items=2",
    "source":"select!@channels","notify":"multi_select@channels;max_items=2",
    "status":"select![open|deleted]=open","deleted_at":"datetime","deleted_by":"text"},
    "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"open"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Intake","audience":"service","assignment_mode":"system_managed",
 "permissions":["ticket.read;all","ticket.register;all"]}}}`

type ticketInput struct {
	Labels []string `json:"labels"`
	Source string   `json:"source"`
	Notify []string `json:"notify"`
}

func ticketExtensions(t *testing.T) runtimeext.ProjectExtensions {
	t.Helper()
	create := transactionMutationAction(t, runtimeext.HandlerDescriptor{
		ObjectKey: "ticket", ActionKey: "ticket.register", Kind: runtimeext.HandlerKindObjectOperation,
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "ticket", Operations: []string{runtimeext.ObjectCapabilityCreate}}},
	}, func(_ runtimeext.ExecutionIdentity, in ticketInput) runtimeext.RecordMutation {
		return runtimeext.RecordMutation{
			Operation: runtimeext.MutationCreate, ObjectKey: "ticket",
			Fields: map[string]any{"labels": in.Labels, "source": in.Source, "notify": in.Notify},
		}
	})
	return runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{create},
		Definitions: runtimeext.ProjectDefinitions{
			Workflows: []schema.WorkflowSchema{transactionWorkflow("register", "ticket", "register", false, "labels", "source", "notify")},
			Schedules: []schedulersdk.Definition{{
				Key: "register", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
				Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "ticket.register", ObjectKey: "ticket", RunAsRole: "batch_job"},
			}},
		},
	}
}

func channelPublisher(t *testing.T, metadata metadatasdk.DefinitionStore) func(string, string) {
	t.Helper()
	ctx := transactionContext(t)
	version := metadatasdk.DefinitionNoCurrentVersion
	return func(revision, status string) {
		t.Helper()
		raw, err := json.Marshal(metadatasdk.Dictionary{Key: "channels", Items: []metadatasdk.DictionaryItem{
			{Key: "web", Label: "Website", Status: status}, {Key: "web", Locale: "zh-CN", Label: "官网"},
			{Key: "phone", Label: "Phone"}, {Key: "mail", Label: "Mail"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		result, err := metadata.Publish(ctx, metadatasdk.DefinitionPublishCommand{
			Owner: metadatasdk.DefinitionOwnerMetadata, ResourceType: "dictionary", ResourceKey: "channels",
			ExpectedCurrentVersionID: version, SchemaVersion: revision, SourceKind: "catalog",
			SourceID: "support", ObjectKey: "ticket", Payload: raw, PublishedBy: "operator",
		})
		if err != nil {
			t.Fatal(err)
		}
		version = result.CurrentVersionID
	}
}

func TestChoiceRecordLifecycle(t *testing.T) {
	p := newTransactionProject(t, supportTickets, "ticket", ticketExtensions(t), "register", "create", "delete", "update")
	ctx := transactionContext(t)
	publish := channelPublisher(t, p.metadata)
	publish("1", "active")
	record, err := p.app.Records.CreateRecord(ctx, "ticket", map[string]any{
		"source": "web", "labels": []string{"repair", "urgent"}, "notify": []string{"web", "mail"},
	}, p.operator)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.app.Records.DeleteRecord(ctx, "ticket", record.RecordID, p.operator); err != nil {
		t.Fatal(err)
	}
	publish("2", "disabled")
	restored, err := p.app.Records.RestoreRecord(ctx, "ticket", record.RecordID, p.operator)
	if err != nil || restored.Deleted || restored.Data["source"] != "web" {
		t.Fatalf("restore lost original code: %+v %v", restored, err)
	}
	row := p.read(t, record.RecordID)
	labels, _ := row.Data["labels"].([]string)
	notify, _ := row.Data["notify"].([]string)
	if !slices.Equal(labels, []string{"repair", "urgent"}) || !slices.Equal(notify, []string{"mail", "web"}) {
		t.Fatalf("restored choices: %+v", row.Data)
	}
	update := func(fields map[string]any) error {
		_, err := p.app.Records.UpdateRecord(ctx, "ticket", record.RecordID, fields, p.operator)
		return err
	}
	if err := update(map[string]any{"source": "phone", "notify": []string{"mail"}}); err != nil {
		t.Fatal(err)
	}
	for _, fields := range []map[string]any{{"source": "web"}, {"notify": []string{"mail", "web"}}} {
		if err := update(fields); apperror.CodeOf(err) != "backend.validation.invalid_option" {
			t.Fatalf("reselected retired value: %v", err)
		}
	}
}

func TestChoiceEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			p := newTransactionProject(t, supportTickets, "ticket", ticketExtensions(t), "register")
			ctx := transactionContext(t)
			publish := channelPublisher(t, p.metadata)
			register := func(key, source string, labels, notify []any, want string) string {
				t.Helper()
				return p.objectActionReceipt(t, entry, "register", key, map[string]any{
					"source": source, "labels": labels, "notify": notify,
				}, want)
			}
			rows := func(count int) []recordmodel.Record {
				t.Helper()
				page, err := p.app.Records.ListRecords(ctx, "ticket", recordmodel.RecordListQuery{}, p.operator)
				if err != nil || len(page.Items) != count {
					t.Fatalf("expected %d tickets, got %+v %v", count, page.Items, err)
				}
				return page.Items
			}
			const invalid = "backend.validation.invalid_option"
			const over = "backend.validation.multi_select_max_items"
			labels := []any{"urgent", " repair ", "urgent"}
			notify := []any{"web", " mail ", "web"}
			publish("1", "active")
			register("too_many", "web", []any{"urgent", "repair", "delivery"}, notify, over)
			register("too_many_dynamic", "web", labels, []any{"web", "mail", "phone"}, over)
			register("unknown", "web", []any{"bogus"}, notify, invalid)
			register("translated", "官网", labels, notify, invalid)
			rows(0)
			receipt := register("original", "web", labels, notify, "")
			publish("2", "disabled")
			register("retired_single", "web", labels, []any{"phone"}, invalid)
			register("retired_multi", "phone", labels, notify, invalid)
			if replay := register("original", "web", labels, notify, ""); replay != receipt {
				t.Fatalf("replay returned %q, want %q", replay, receipt)
			}
			row := rows(1)[0]
			gotLabels, _ := row.Data["labels"].([]string)
			gotNotify, _ := row.Data["notify"].([]string)
			if row.Data["source"] != "web" || !slices.Equal(gotLabels, []string{"repair", "urgent"}) || !slices.Equal(gotNotify, []string{"mail", "web"}) {
				t.Fatalf("incorrect stored codes %+v", row.Data)
			}
			register("current", "phone", labels, []any{"mail", "phone"}, "")
			rows(2)
		})
	}
}
