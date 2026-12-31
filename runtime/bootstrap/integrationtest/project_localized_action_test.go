package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type productTextHandler struct{ mode string }

func (h productTextHandler) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{ActionKey: "product." + h.mode, ObjectKey: "product", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1", InputType: "example.com/catalog.Input", OutputType: "example.com/catalog.Output"}
	op := runtimeext.ObjectCapabilityGet
	switch h.mode {
	case "catalog":
		d.Kind, op = runtimeext.HandlerKindObjectOperation, runtimeext.ObjectCapabilityList
	case "addproduct":
		d.Kind, op = runtimeext.HandlerKindObjectOperation, runtimeext.ObjectCapabilityCreate
	case "translate":
		op = runtimeext.ObjectCapabilityUpdate
	case "ungranted":
		op = runtimeext.ObjectCapabilityList
	}
	d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "product", Operations: []string{op}}}
	return d
}

func (h productTextHandler) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	id := exec.Identity().RecordID
	if h.mode == "translate" || h.mode == "addproduct" {
		m := runtimeext.RecordMutation{ObjectKey: "product", Operation: runtimeext.MutationUpdate, RecordID: id, Fields: map[string]any{"title": "New base"}, Translations: runtimeext.RecordTranslations{"zh-CN": {"title": "新款手机"}}}
		if h.mode == "addproduct" {
			m.Operation = runtimeext.MutationCreate
			m.Fields["sku"] = "N1"
		}
		if _, err := exec.ApplyRecordMutation(ctx, m); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"ok": true})
	}
	q := runtimeext.RecordQuery{Operation: runtimeext.QueryGet, ObjectKey: "product", RecordID: id, Display: &runtimeext.RecordLocale{Locale: "zh-CN", FallbackLocale: "en-US"}}
	if h.mode == "catalog" {
		q.Operation = runtimeext.QueryList
	}
	res, err := exec.QueryRecords(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(res.Records) != 1 {
		return nil, fmt.Errorf("got %d items", len(res.Records))
	}
	r := res.Records[0]
	return json.Marshal(map[string]any{"title": r.Fields["title"], "source": r.LocaleSources["title"], "description": r.Fields["description"]})
}

func (f projectWriteFixture) productAction(ctx context.Context, mode, id, key string) (actionmodel.ActionInvocationResult, error) {
	return f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "product", RecordID: id, ActionKey: "product." + mode, Principal: f.user, IdempotencyKey: key})
}

func TestProjectLocalizedActionDisplay(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales, productTextHandler{"display"}, productTextHandler{"catalog"}, productTextHandler{"ungranted"})
	id := f.translatedProduct("P1")
	ctx := t.Context()
	if _, err := f.productAction(ctx, "ungranted", id, "bad"); err == nil {
		t.Fatal("display get without grant")
	}
	for _, tc := range []struct{ mode, id string }{{"display", id}, {"catalog", ""}} {
		result, err := f.productAction(ctx, tc.mode, tc.id, tc.mode)
		data, _ := result.Output["data"].(map[string]any)
		if err != nil || !result.NoStore || data["title"] != "保密手机" || data["source"] != "zh-CN" || data["description"] != "Device" {
			t.Fatalf("%s %s %v %+v", tc.mode, apperror.CodeOf(err), err, result)
		}
		replay, err := f.productAction(ctx, tc.mode, tc.id, tc.mode)
		raw, _ := json.Marshal(replay)
		if err != nil || replay.InvocationID == "" || replay.InvocationID != result.InvocationID || strings.Contains(string(raw), "保密手机") || strings.Contains(string(raw), "Device") {
			t.Fatalf("display replay %s %v", raw, err)
		}
	}
	f.user = productLocaleActor(f.user.TenantID, true, false, true)
	result, err := f.productAction(ctx, "display", id, "masked")
	data, _ := result.Output["data"].(map[string]any)
	if err != nil || data["title"] == "保密手机" || data["source"] != "" || data["description"] != "Device" {
		t.Fatalf("masked %+v %v", result, err)
	}
}

func TestProjectLocalizedActionWriteAndRollback(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales, productTextHandler{"translate"}, productTextHandler{"addproduct"})
	id := f.translatedProduct("P1")
	ctx := t.Context()
	expect := func(id, base, translated string) {
		t.Helper()
		f.expect("product", id, "title", base)
		got, err := f.app.Records.GetRecordLocalized(ctx, "product", id, "zh-CN", "", f.user)
		if err != nil || got.Data["title"] != translated {
			t.Fatalf("translation %+v %v", got, err)
		}
	}
	stop := actionmodel.WithAcceptanceFailurePoint(ctx, actionmodel.AcceptanceFailureBeforeCommit)
	if _, err := f.productAction(stop, "translate", id, "translate"); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatalf("injection: %s %v", apperror.CodeOf(err), err)
	}
	expect(id, "Base phone", "保密手机")
	for _, tc := range []struct{ mode, id string }{{"translate", id}, {"addproduct", ""}} {
		var invocationID string
		for i := 0; i < 2; i++ {
			got, err := f.productAction(ctx, tc.mode, tc.id, tc.mode)
			if i == 0 {
				invocationID = got.InvocationID
			}
			if err != nil || got.InvocationID == "" || i > 0 && invocationID != got.InvocationID {
				t.Fatalf("%s %s %v %+v", tc.mode, apperror.CodeOf(err), err, got)
			}
		}
	}
	rows := f.rows("product")
	if len(rows) != 2 {
		t.Fatalf("got %d rows", len(rows))
	}
	for _, r := range rows {
		expect(r.RecordID, "New base", "新款手机")
	}
}

func TestProjectLocalizedAudit(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales)
	id := f.translatedProduct("P1")
	p, _, err := f.app.Records.PlanLocalizedUpdate(t.Context(), "product", id, map[string]any{}, recordmodel.RecordTranslations{"zh_CN": {"title": "不能写进审计"}, "en-US": {"description": ""}}, f.user)
	if err != nil {
		t.Fatal(err)
	}
	audit := p.CanonicalCommit().Audit
	if audit == nil {
		t.Fatal("missing audit")
	}
	raw, err := json.Marshal(audit)
	if err != nil || strings.Contains(string(raw), "不能写进审计") || audit.Metadata["localized_value_count"] != 2 || fmt.Sprint(audit.Metadata["localized_fields"]) != "[description title]" || fmt.Sprint(audit.Metadata["localized_locales"]) != "[en-US zh-CN]" {
		t.Fatalf("audit %s %v", raw, err)
	}
}
