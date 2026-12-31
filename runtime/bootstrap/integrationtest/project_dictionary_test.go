package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const leadChannels = `{"schema_version":"1","project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"lead":{"name":"Lead","fields":{"title":"text!","channel":"select!@lead_channels","tags":"multi_select@lead_tags;max_items=2"},
 "import_columns":{"客户":"title","来源":"channel","Lead tags":"tags"}}},
 "roles":{"admin":{"name":"Admin","permissions":["lead.read;all","lead.create;all","lead.update;all","lead.import;all","lead.reclassify;all"]}}}`

type channelAction struct{}

func (channelAction) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{ObjectKey: "lead", ActionKey: "lead.reclassify", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1", InputType: "example.com/leads.Request", OutputType: "example.com/leads.Response", ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "lead", Operations: []string{runtimeext.ObjectCapabilityUpdate}}}}
}
func (channelAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: "lead", RecordID: exec.Identity().RecordID, Fields: map[string]any{"channel": "web", "title": "Reclassified"}})
	return json.RawMessage(`{"ok":true}`), err
}

type dictionaryFixture struct {
	projectWriteFixture
	store    *persistence.RuntimeStore
	versions map[string]string
	revision int
}

func dictionaryActor(granted, read, write, masked bool) principalmodel.Principal {
	perms := []string{"lead.read", "lead.update", "lead.create", "lead.import", "lead.reclassify"}
	if !granted {
		perms = []string{"unrelated.read"}
	}
	b := accessfixture.Bundle{Key: "seller", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	for _, field := range []string{"channel", "tags", "title"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "lead", FieldKey: field, Read: field != "channel" || read, Write: field != "channel" || write, Masked: field == "channel" && masked})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "author", TenantID: "tenant-primary", RoleKey: b.Key, OrgID: "sales"}}, b)
}

func newDictionaryFixture(t *testing.T) dictionaryFixture {
	t.Helper()
	app, _, store := projectApplicationWithStore(t, leadChannels, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{channelAction{}}})
	return dictionaryFixture{projectWriteFixture{t, app, dictionaryActor(true, true, true, false)}, store, map[string]string{}, 0}
}

func (f *dictionaryFixture) publish(key, object string, items ...metadatasdk.DictionaryItem) {
	f.t.Helper()
	version := f.versions[key]
	if version == "" {
		version = metadatasdk.DefinitionNoCurrentVersion
	}
	raw, err := json.Marshal(metadatasdk.Dictionary{Key: key, Items: items})
	if err != nil {
		f.t.Fatal(err)
	}
	f.revision++
	result, err := f.store.Metadata().DefinitionStore().Publish(f.t.Context(), metadatasdk.DefinitionPublishCommand{Owner: metadatasdk.DefinitionOwnerMetadata, ResourceType: "dictionary", ResourceKey: key, ExpectedCurrentVersionID: version, SchemaVersion: fmt.Sprint(f.revision), SourceKind: "catalog", SourceID: "sales", ObjectKey: object, Payload: raw, PublishedBy: "operator"})
	if err != nil {
		f.t.Fatalf("publish %s %v", key, err)
	}
	f.versions[key] = result.CurrentVersionID
}

func (f *dictionaryFixture) channels(webStatus string) {
	f.t.Helper()
	f.publish("lead_channels", "lead", metadatasdk.DictionaryItem{Key: "web", Value: "unstable", Label: "Website", Status: webStatus, SortOrder: 1}, metadatasdk.DictionaryItem{Key: "phone", Label: "Telephone", SortOrder: 2}, metadatasdk.DictionaryItem{Key: "web", Label: "官网", Locale: "zh-CN", Status: "active"}, metadatasdk.DictionaryItem{Key: "old", Status: "disabled", Label: "Hidden"})
}

func TestProjectDictionaryGrantsAndStableCodes(t *testing.T) {
	f := newDictionaryFixture(t)
	ctx := t.Context()
	options := func(actor principalmodel.Principal) (recordapplication.RecordReferenceOptionPage, error) {
		return f.app.Records.ReferenceOptions(ctx, "lead", "channel", recordapplication.RecordReferenceOptionRequest{Locale: "zh_CN", Limit: 1}, actor)
	}
	create := func(channel string, actor principalmodel.Principal) error {
		_, err := f.app.Records.CreateRecord(ctx, "lead", map[string]any{"title": "Lead", "channel": channel}, actor)
		return err
	}
	if err := create("web", f.user); err == nil {
		t.Fatal("missing catalog allowed")
	}
	f.publish("lead_channels", "employee", metadatasdk.DictionaryItem{Key: "web", Label: "Private"})
	if _, err := options(f.user); err == nil || create("web", f.user) == nil {
		t.Fatal("foreign dictionary grant accepted")
	}
	f.channels("active")
	page, err := options(f.user)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "web" || page.Items[0].Name != "官网" || !page.HasMore {
		t.Fatalf("options %+v %v", page, err)
	}
	for i, actor := range []principalmodel.Principal{dictionaryActor(false, true, true, false), dictionaryActor(true, false, false, false), dictionaryActor(true, true, false, true)} {
		if _, err := options(actor); err == nil {
			t.Fatal("exposed dictionary")
		}
		if err := create("web", actor); err == nil {
			t.Fatalf("unauthorized write for actor %d", i)
		}
	}
	for _, v := range []string{"unknown", "old", "unstable", "Website", "官网"} {
		if err := create(v, f.user); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	if err := create("web", f.user); err != nil {
		t.Fatal(err)
	}
	rows := f.rows("lead")
	if len(rows) != 1 || rows[0].Data["channel"] != "web" {
		t.Fatalf("got %+v", rows)
	}
}

func TestProjectDictionaryRetirementAndAction(t *testing.T) {
	f := newDictionaryFixture(t)
	ctx := t.Context()
	f.channels("active")
	id := f.create("lead", map[string]any{"title": "A", "channel": "web"})
	other := f.create("lead", map[string]any{"title": "B", "channel": "phone"})
	invoke := func(key string) error {
		_, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "lead", ActionKey: "lead.reclassify", RecordID: other, IdempotencyKey: key, Principal: f.user})
		return err
	}
	f.channels("disabled")
	for _, recordID := range []string{"", id, other} {
		page, err := f.app.Records.ReferenceOptions(ctx, "lead", "channel", recordapplication.RecordReferenceOptionRequest{Locale: "zh-CN", RecordID: recordID}, f.user)
		if err != nil {
			t.Fatal(err)
		}
		want := "[{false phone Telephone}]"
		if recordID == id {
			want = "[{true web 官网} {false phone Telephone}]"
		}
		if fmt.Sprint(page.Items) != want {
			t.Fatalf("record=%s %+v", recordID, page.Items)
		}
	}
	if err := f.update("lead", id, map[string]any{"title": "A1"}); err != nil {
		t.Fatal(err)
	}
	f.expect("lead", id, "channel", "web")
	if err := invoke("declined"); err == nil {
		t.Fatal("action reintroduced retired value")
	}
	f.expect("lead", other, "title", "B")
	if err := f.update("lead", id, map[string]any{"channel": "phone"}); err != nil {
		t.Fatal(err)
	}
	if err := f.update("lead", id, map[string]any{"channel": "web"}); err == nil {
		t.Fatal("reintroduced retired value")
	}
	f.channels("active")
	if err := invoke("accepted"); err != nil {
		t.Fatalf("action %s %v", apperror.CodeOf(err), err)
	}
	f.expect("lead", other, "channel", "web")
}

func TestProjectDictionaryImportAndCommit(t *testing.T) {
	f := newDictionaryFixture(t)
	f.channels("active")
	ctx := t.Context()
	raw := []byte("客户,来源\nA,phone\nB,web")
	preview, err := f.app.Records.PreviewImport(ctx, "lead", raw, f.user)
	if err != nil || !preview.CanApply {
		t.Fatalf("preview %+v %v", preview, err)
	}
	var commits []transactionmodel.RecordMutationCommit
	for _, row := range preview.Rows {
		plan, _, err := f.app.Records.PlanCreateMutation(ctx, "lead", row.Data, "", f.user)
		if err != nil {
			t.Fatal(err)
		}
		commits = append(commits, plan.CanonicalCommit())
	}
	f.channels("disabled")
	invalid, err := f.app.Records.PreviewImport(ctx, "lead", raw, f.user)
	if err != nil || invalid.CanApply || invalid.InvalidRows != 1 || len(invalid.Rows[1].Issues) != 1 || invalid.Rows[1].Issues[0].Params["options"] != "phone" {
		t.Fatalf("option hint %+v %v", invalid, err)
	}
	if _, err := f.app.Records.PreviewImport(ctx, "lead", raw, dictionaryActor(false, true, true, false)); apperror.KindOf(err) != apperror.KindForbidden {
		t.Fatalf("import permission: %v", err)
	}
	for _, actor := range []principalmodel.Principal{dictionaryActor(true, true, false, false), dictionaryActor(true, true, true, true)} {
		failed, err := f.app.Records.PreviewImport(ctx, "lead", []byte("客户,来源\nX,invalid"), actor)
		content, _ := json.Marshal(failed)
		if err != nil || failed.CanApply || strings.Contains(string(content), "phone") {
			t.Fatalf("unauthorized hint %s %v", content, err)
		}
	}
	if _, err := f.app.Records.ApplyImport(ctx, "lead", raw, f.user); err == nil {
		t.Fatal("pre-disable import applied")
	}
	writer := recordstore.NewRecordStore(f.store)
	if err := writer.CommitRecordMutationBatch(ctx, f.user.TenantID, commits); err == nil || !strings.Contains(err.Error(), "invalid_option") {
		t.Fatalf("stale commit %v", err)
	}
	if err := writer.InsertRecord(ctx, f.user.TenantID, commits[1].Object, commits[1].Record); err == nil {
		t.Fatal("raw insert allowed")
	}
	if len(f.rows("lead")) != 0 {
		t.Fatal("batch partially committed")
	}
	f.channels("active")
	for _, replay := range []bool{false, true} {
		got, replayed, err := f.app.Records.ApplyImportIdempotent(ctx, "lead", raw, "import", f.user)
		if err != nil || replayed != replay || got.Created != 2 {
			t.Fatalf("replayed %v %s %v %+v", replayed, apperror.CodeOf(err), err, got)
		}
	}
	if len(f.rows("lead")) != 2 {
		t.Fatal("missing or duplicate rows")
	}
}

func TestProjectDictionaryMultiSelect(t *testing.T) {
	f := newDictionaryFixture(t)
	f.channels("active")
	f.publish("lead_tags", "lead", metadatasdk.DictionaryItem{Key: "a"}, metadatasdk.DictionaryItem{Key: "b"}, metadatasdk.DictionaryItem{Key: "c"})
	id := f.create("lead", map[string]any{"title": "A", "channel": "web", "tags": []string{"a", "b"}})
	if err := f.update("lead", id, map[string]any{"tags": []string{"a", "b", "c"}}); err == nil {
		t.Fatal("ignored limit")
	}
	f.publish("lead_tags", "lead", metadatasdk.DictionaryItem{Key: "a", Status: "disabled"}, metadatasdk.DictionaryItem{Key: "b"}, metadatasdk.DictionaryItem{Key: "c"})
	if err := f.update("lead", id, map[string]any{"tags": []string{"a", "c"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.update("lead", id, map[string]any{"tags": []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.update("lead", id, map[string]any{"tags": []string{"a", "c"}}); err == nil {
		t.Fatal("reintroduced retired tag")
	}
}

func TestProjectDictionaryRevocationAndInvalidMetadata(t *testing.T) {
	f := newDictionaryFixture(t)
	ctx := t.Context()
	f.channels("active")
	id := f.create("lead", map[string]any{"title": "A", "channel": "phone"})
	plan, _, err := f.app.Records.PlanUpdateMutation(ctx, "lead", id, map[string]any{"channel": "web", "title": "Stale edit"}, f.user)
	if err != nil {
		t.Fatal(err)
	}
	f.channels("disabled")
	store := recordstore.NewRecordStore(f.store)
	if err := store.CommitRecordMutation(ctx, f.user.TenantID, plan.CanonicalCommit()); apperror.CodeOf(err) != "backend.validation.invalid_option" {
		t.Fatalf("stale update %s %v", apperror.CodeOf(err), err)
	}
	f.expect("lead", id, "title", "A")
	f.expect("lead", id, "channel", "phone")
	for _, items := range [][]metadatasdk.DictionaryItem{
		{{Key: "web"}, {Key: "web", Status: "disabled"}},
		{{Key: "web", Locale: "zh-CN", Label: "仅有译名"}},
		{{Key: "web"}, {Key: "web", Locale: "en-US", Label: "A"}, {Key: "web", Locale: "en_US", Label: "B"}},
	} {
		f.publish("lead_channels", "lead", items...)
		if err := f.update("lead", id, map[string]any{"channel": "web"}); apperror.CodeOf(err) != "backend.dictionary.invalid_definition" {
			t.Fatalf("bad definition %v", err)
		}
	}
	f.channels("active")
	err = f.store.Metadata().DefinitionStore().Disable(ctx, metadatasdk.DefinitionDisableCommand{Owner: metadatasdk.DefinitionOwnerMetadata, ResourceType: "dictionary", ResourceKey: "lead_channels", ExpectedCurrentVersionID: f.versions["lead_channels"], DisabledBy: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.update("lead", id, map[string]any{"channel": "web"}); apperror.CodeOf(err) != "backend.dictionary.denied" {
		t.Fatalf("disabled dictionary allowed %v", err)
	}
	if err := f.update("lead", id, map[string]any{"title": "Updated"}); err != nil {
		t.Fatal(err)
	}
	f.expect("lead", id, "channel", "phone")
}
