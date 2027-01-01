package integrationtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestProjectLocalizedHTTP(t *testing.T) {
	f := newProjectWriteFixture(t, productLocales)
	actor := f.user
	mux := f.recordRoutes(&actor)
	send := func(method, path, key, version, body string, status int, target any) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if version != "" {
			req.Header.Set("If-Match", strconv.Quote(version))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if target != nil {
			if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	const list = "/records/product"
	const create = `{"data":{"sku":"P1","title":"Original"},"translations":{"zh_CN":{"title":"手机"},"en-US":{"title":"Phone","description":"Device"}}}`
	var created, replayed recordmodel.Record
	send(http.MethodPost, list, "create", "", create, 201, &created)
	w := send(http.MethodPost, list, "create", "", create, 201, &replayed)
	if created.RecordID == "" || created.UpdatedAt == "" || replayed.RecordID != created.RecordID || replayed.CreatedAt != created.CreatedAt || replayed.UpdatedAt != created.UpdatedAt || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("unexpected create/replay: %+v %+v %v", created, replayed, w.Header())
	}
	item := list + "/items/" + created.RecordID
	const locale = "?locale=zh-cn&fallback_locale=en-US"
	read := func(title, source string) {
		t.Helper()
		var detail recordmodel.Record
		var page recordmodel.RecordPageResult
		send(http.MethodGet, item+locale, "", "", "", 200, &detail)
		send(http.MethodGet, list+locale, "", "", "", 200, &page)
		if len(page.Items) != 1 {
			t.Fatalf("unexpected products: %+v", page)
		}
		for _, got := range []recordmodel.Record{detail, page.Items[0]} {
			if got.RecordID != created.RecordID || got.Localization == nil || got.Data["description"] != "Device" || got.Localization.FieldSources["description"] != "en-US" {
				t.Fatalf("wrong fallback: %+v", got)
			}
			if got.Localization.FieldSources["title"] != source || (source != "" && got.Data["title"] != title) || (source == "" && got.Data["title"] == "新手机") {
				t.Fatalf("wrong projection: %+v %+v", got.Data, got.Localization)
			}
		}
	}
	read("手机", "zh-CN")
	const edit = `{"translations":{"zh-CN":{"title":"新手机"}}}`
	const clear = `{"translations":{"zh-CN":{"title":""}}}`
	var edited, second recordmodel.Record
	send(http.MethodPatch, item, "edit", replayed.UpdatedAt, edit, 200, &edited)
	send(http.MethodPatch, item, "edit", created.UpdatedAt, edit, 200, &second)
	if second.UpdatedAt != edited.UpdatedAt || edited.UpdatedAt == created.UpdatedAt {
		t.Fatalf("versions create=%q edit=%q replay=%q", created.UpdatedAt, edited.UpdatedAt, second.UpdatedAt)
	}
	send(http.MethodPatch, item, "edit", created.UpdatedAt, clear, 409, nil)
	w = send(http.MethodPatch, item, "stale", created.UpdatedAt, clear, 409, nil)
	if !strings.Contains(w.Body.String(), "backend.record.version_conflict") {
		t.Fatal(w.Body.String())
	}
	read("新手机", "zh-CN")
	for _, mask := range []bool{true, false} {
		actor = productLocaleActor(f.user.TenantID, mask, false, mask)
		read("", "")
		send(http.MethodPatch, item, "denied", edited.UpdatedAt, clear, 403, nil)
	}
	actor = productLocaleActor("other", true, true, false)
	send(http.MethodGet, item+locale, "", "", "", 404, nil)
	actor = f.user
	read("新手机", "zh-CN")
	send(http.MethodPatch, item, "clear", second.UpdatedAt, clear, 200, nil)
	read("Phone", "en-US")
	f.expect("product", created.RecordID, "title", "Original")
}
