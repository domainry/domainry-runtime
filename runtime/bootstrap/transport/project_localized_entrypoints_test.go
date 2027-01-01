package transport_test

import (
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const localizedCatalog = `{
 "schema_version":"1",
 "project":{"key":"catalog","name":"Catalog","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"product":{"name":"Product","fields":{"title":"text!;max_length=8","summary":"text"},
 "field_policies":{"title":{"localized":true},"summary":{"localized":true}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Publisher","audience":"service","assignment_mode":"system_managed",
 "permissions":["product.read;all","product.localize;all"]}}}`

type catalogInput struct {
	Title string `json:"title"`
}

func localizedProject(t *testing.T) transactionProject {
	t.Helper()
	create := transactionMutationAction(t, runtimeext.HandlerDescriptor{
		ObjectKey: "product", ActionKey: "product.localize", Kind: runtimeext.HandlerKindObjectOperation,
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "product", Operations: []string{runtimeext.ObjectCapabilityCreate}}},
	}, func(_ runtimeext.ExecutionIdentity, in catalogInput) runtimeext.RecordMutation {
		return runtimeext.RecordMutation{
			Operation: runtimeext.MutationCreate, ObjectKey: "product", Fields: map[string]any{"title": "Base"},
			Translations: runtimeext.RecordTranslations{"zh_CN": {"title": in.Title}, "en-US": {"summary": "Device"}},
		}
	})
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{create},
		Definitions: runtimeext.ProjectDefinitions{
			Workflows: []schema.WorkflowSchema{transactionWorkflow("localize", "product", "localize", false, "title")},
			Schedules: []schedulersdk.Definition{{
				Key: "localize", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
				Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "product.localize", ObjectKey: "product", RunAsRole: "batch_job"},
			}},
		},
	}
	return newTransactionProject(t, localizedCatalog, "product", ext, "localize")
}

func TestLocalizedEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			p := localizedProject(t)
			publish := func(key, title, want string) string {
				t.Helper()
				in := map[string]any{"title": title}
				return p.objectActionReceipt(t, entry, "localize", key, in, want)
			}
			check := func(count int) []recordmodel.Record {
				t.Helper()
				q := recordmodel.RecordListQuery{Locale: "zh-CN", FallbackLocale: "en-US"}
				page, err := p.app.Records.ListRecords(transactionContext(t), p.object, q, p.operator)
				if err != nil || len(page.Items) != count {
					t.Fatalf("expected %d products, got %+v %v", count, page.Items, err)
				}
				return page.Items
			}
			publish("invalid", "too long!", "backend.record.localized_values_invalid")
			check(0)
			if publish("publish", "手机", "") != publish("publish", "手机", "") {
				t.Fatal("replayed publication returned a different receipt")
			}
			row := check(1)[0]
			if row.Data["title"] != "手机" || row.Data["summary"] != "Device" || row.Localization == nil ||
				row.Localization.FieldSources["title"] != "zh-CN" || row.Localization.FieldSources["summary"] != "en-US" {
				t.Fatalf("wrong projection: %+v %+v", row.Data, row.Localization)
			}
			if base := p.read(t, row.RecordID); base.Data["title"] != "Base" {
				t.Fatalf("translation replaced base: %+v", base)
			}
		})
	}
}
