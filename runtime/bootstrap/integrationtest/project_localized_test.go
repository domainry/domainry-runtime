package integrationtest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const productLocales = `{"schema_version":"1","project":{"key":"store","name":"Store","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
"objects":{"product":{"name":"Product","fields":{"title":"text!;max_length=32","sku":"text!;unique","description":"long_text","status":"select![draft|published]=draft"},
"field_policies":{"title":{"localized":true},"description":{"localized":true}}}},
"roles":{"admin":{"name":"Admin","permissions":[]}}}`

func productLocaleActor(tenant string, read, write, mask bool) principalmodel.Principal {
	perms := []string{"product.read", "product.create", "product.update", "product.delete", "product.import", "product.translate", "product.display"}
	b := accessfixture.Bundle{Key: "translator", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	for _, k := range []string{"title", "description", "sku", "status"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "product", FieldKey: k, Read: k != "title" || read, Write: k != "title" || write, Masked: k == "title" && mask})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "editor", RoleKey: b.Key, OrgID: "sales"}}, b)
}

func (f projectWriteFixture) translatedProduct(sku string) string {
	f.t.Helper()
	data := map[string]any{"title": "Base phone", "sku": sku}
	translations := recordmodel.RecordTranslations{"en-US": {"title": "Mobile phone", "description": "Device"}, "zh_CN": {"title": "保密手机"}}
	created, replayed, err := f.app.Records.CreateLocalizedRecordIdempotentResult(f.t.Context(), "product", data, translations, "new-"+sku, f.user)
	if err != nil || replayed {
		f.t.Fatalf("create %s %v replay=%v", apperror.CodeOf(err), err, replayed)
	}
	return created.RecordID
}

func TestProjectLocalizedReadWriteAndReplay(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales)
	id := f.translatedProduct("P1")
	ctx := t.Context()
	expect := func(locale, fallback, want, from string) {
		t.Helper()
		got, err := f.app.Records.GetRecordLocalized(ctx, "product", id, locale, fallback, f.user)
		if err != nil || got.Data["title"] != want || got.Localization == nil || got.Localization.FieldSources["title"] != from {
			t.Fatalf("want %s/%s got %v %+v %v", want, from, got.Data, got.Localization, err)
		}
	}
	expect("zh-cn", "en-US", "保密手机", "zh-CN")
	expect("de-DE", "en-US", "Mobile phone", "en-US")
	expect("ja-JP", "fr-FR", "Base phone", "base")
	patch := func(text, key string) error {
		_, err := f.app.Records.UpdateLocalizedRecordIdempotent(ctx, "product", id, map[string]any{}, recordmodel.RecordTranslations{"zh-CN": {"title": text}}, key, f.user)
		return err
	}
	if err := patch("新手机", "edit"); err != nil {
		t.Fatal(err)
	}
	if err := patch("新手机", "edit"); err != nil {
		t.Fatal(err)
	}
	if err := patch("其他手机", "edit"); err == nil {
		t.Fatal("same request key accepted changed translation")
	}
	expect("zh-CN", "", "新手机", "zh-CN")
	for _, bad := range []recordmodel.RecordTranslations{
		{"en": {"sku": "replaced"}}, {"not a locale": {"title": "bad"}}, {"en-US": {"title": strings.Repeat("a", 33)}}, {"zh-CN": {"title": "first"}, "zh_CN": {"title": "second"}}, {"en-US": {"title": "a", " title": "b"}},
	} {
		if _, err := f.app.Records.UpdateLocalizedRecord(ctx, "product", id, map[string]any{"title": "Modified"}, bad, f.user); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	f.expect("product", id, "title", "Base phone")
	if err := patch("", "clear"); err != nil {
		t.Fatal(err)
	}
	expect("zh-CN", "en-US", "Mobile phone", "en-US")
	expect("zh-CN", "", "Base phone", "base")
}

func TestProjectLocalizedScopeAndMask(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales)
	id := f.translatedProduct("P1")
	ctx := t.Context()
	for _, mask := range []bool{true, false} {
		actor := productLocaleActor(f.user.TenantID, mask, false, mask)
		got, err := f.app.Records.GetRecordLocalized(ctx, "product", id, "zh-CN", "en-US", actor)
		if err != nil {
			t.Fatal(err)
		}
		page, err := f.app.Records.ListRecords(ctx, "product", recordmodel.RecordListQuery{Locale: "zh-CN", FallbackLocale: "en-US"}, actor)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("list %+v %v", page, err)
		}
		for _, r := range []recordmodel.Record{got, page.Items[0]} {
			text, _ := json.Marshal(r)
			_, present := r.Data["title"]
			if present != mask || strings.Contains(string(text), "保密手机") || r.Localization != nil && r.Localization.FieldSources["title"] != "" {
				t.Fatalf("mask=%t leaked %s", mask, text)
			}
		}
		_, err = f.app.Records.UpdateLocalizedRecord(ctx, "product", id, map[string]any{}, recordmodel.RecordTranslations{"zh-CN": {"title": "injected"}}, actor)
		if err == nil {
			t.Fatalf("actor with mask=%t could write", mask)
		}
	}
	foreign := productLocaleActor("other", true, true, false)
	if _, err := f.app.Records.GetRecordLocalized(ctx, "product", id, "zh-CN", "", foreign); err == nil {
		t.Fatal("cross-tenant read")
	}
}

func TestProjectLocalizedFieldLock(t *testing.T) {
	policies := runtimeext.RecordPolicySet{ObjectKey: "product", FieldLocks: []runtimeext.FieldLock{{Key: "fixed", StateField: "status", States: []string{"published"}, Fields: []string{"title"}}}}
	f := projectWithExtensions(t, productLocales, runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{policies}}})
	id := f.translatedProduct("P1")
	if err := f.update("product", id, map[string]any{"status": "published"}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "change"} {
		_, err := f.app.Records.UpdateLocalizedRecord(t.Context(), "product", id, map[string]any{}, recordmodel.RecordTranslations{"zh-CN": {"title": value}}, f.user)
		if apperror.CodeOf(err) != "backend.policy.immutable_after_status" {
			t.Fatalf("changed locked title %s %v", apperror.CodeOf(err), err)
		}
	}
}

func TestProjectLocalizedImport(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales)
	ctx := t.Context()
	raw := []byte("sku,title,title@zh-CN,title@en-US,description@en-US\nP1,Base,手机,Phone,Device\nP2,Base 2,,Tablet,Device\n")
	for _, bad := range []string{"sku,title,sku@en-US\nX,Item,invalid", "sku,title,title@en_US,title@en-US\nX,Item,x,y", "sku,title,title@bad language\nX,Item,x", "sku,title,title@en-US\nX,Item," + strings.Repeat("a", 33)} {
		got, err := f.app.Records.PreviewImport(ctx, "product", []byte(bad), f.user)
		if err != nil || got.CanApply || got.InvalidRows != 1 {
			t.Fatalf("invalid preview %+v %v", got, err)
		}
	}
	preview, err := f.app.Records.PreviewImport(ctx, "product", raw, f.user)
	if err != nil || !preview.CanApply {
		t.Fatalf("valid preview %+v %v", preview, err)
	}
	if serialized, _ := json.Marshal(preview); strings.Contains(string(serialized), "手机") {
		t.Fatalf("preview leaked translation %s", serialized)
	}
	for _, replay := range []bool{false, true} {
		result, replayed, err := f.app.Records.ApplyImportIdempotent(ctx, "product", raw, "products", f.user)
		if err != nil || replayed != replay || result.Created != 2 {
			t.Fatalf("import replay=%v %+v %v", replayed, result, err)
		}
	}
	if len(f.rows("product")) != 2 {
		t.Fatal("duplicate import")
	}
	changed := []byte(strings.Replace(string(raw), "手机", "商品", 1))
	if _, _, err := f.app.Records.ApplyImportIdempotent(ctx, "product", changed, "products", f.user); err == nil {
		t.Fatal("accepted different translations")
	}
	restricted := productLocaleActor(f.user.TenantID, true, false, false)
	if preview, err := f.app.Records.PreviewImport(ctx, "product", []byte("sku,title,title@zh-CN\nP3,Base,手机"), restricted); err != nil || preview.CanApply {
		t.Fatalf("restricted preview %+v %v", preview, err)
	}
	if _, err := f.app.Records.ApplyImport(ctx, "product", []byte("sku,title,title@zh-CN\nP3,Base,手机\nP4,Item,"+strings.Repeat("x", 33)), f.user); err == nil || len(f.rows("product")) != 2 {
		t.Fatalf("accepted invalid batch %v", err)
	}
	page, err := f.app.Records.ListRecords(ctx, "product", recordmodel.RecordListQuery{Locale: "zh-CN", FallbackLocale: "en-US", Search: "Tablet"}, f.user)
	if err != nil || len(page.Items) != 1 || page.Items[0].Data["title"] != "Tablet" {
		t.Fatalf("fallback %+v %v", page, err)
	}
}
