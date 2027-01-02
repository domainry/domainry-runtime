package consumer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

const referenceModel = `{
 "schema_version":"1",
 "project":{"key":"requests","name":"Requests","time_zone":"UTC","initial_tenant_administrator_role":"setup"},
 "objects":{"request":{"name":"Request","fields":{"contact":"relation!->identity_user","observer":"relation->identity_user","notes":"text"}}},
 "roles":{
  "setup":{"name":"Setup","permissions":[]},
  "reviewer":{"name":"Reviewer","permissions":["request.read;all","request.create;all","request.update;all","identity.users.list;all"],
   "reference_permissions":[
    {"source_object_key":"request","relation_field_key":"contact","target_object_key":"identity_user","mode":"selected_fields","display_fields":["name"]},
    {"source_object_key":"request","relation_field_key":"observer","target_object_key":"identity_user","mode":"selected_fields","display_fields":["id"]}]},
  "writer":{"name":"Writer","permissions":["request.read;all","request.create;all","request.update;all"],
   "reference_permissions":[{"source_object_key":"request","relation_field_key":"contact","target_object_key":"identity_user","mode":"selected_fields","display_fields":["name"]}]}
 }
}`

func TestProjectIdentityReference(t *testing.T) {
	options := projectWithModel(t, referenceModel)
	options.DevelopmentIdentity.Actors = []runtimehost.DevelopmentIdentityActor{
		{ID: "u1", LoginID: "writer@example.com", Name: "Rina", RoleKey: "writer", InitialPassword: password},
		{ID: "u2", LoginID: "reviewer@example.com", Name: "Alex", RoleKey: "reviewer", InitialPassword: password},
	}
	err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
		writer := (response{}).request(t, h, "auth/login", "", `{"login":"writer@example.com","password":"`+password+`"}`, http.StatusOK)
		reviewer := (response{}).request(t, h, "auth/login", "", `{"login":"reviewer@example.com","password":"`+password+`"}`, http.StatusOK)
		choices := func(actor response, field, query, id, name string) {
			t.Helper()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, origin+"/api/records/request/fields/"+field+"/options?query="+query, nil)
			req.Header.Set("Authorization", "Bearer "+actor.Token)
			req.Header.Set("X-Tenant-ID", actor.Tenant)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var page struct {
				Items []struct{ ID, Name string }
				Code  string
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK ||
				(id == "" && len(page.Items) != 0) || (id != "" && (len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].Name != name)) {
				t.Errorf("%s query %q: HTTP %d, %+v, %v", field, query, rec.Code, page, err)
			}
		}
		choices(reviewer, "contact", "Rina", "u1", "Rina")
		choices(reviewer, "observer", "Rina", "", "")
		choices(reviewer, "observer", "u1", "u1", "u1")
		choices(writer, "contact", "Alex", "", "")
		choices(writer, "contact", "Rina", "u1", "Rina")
		writer.request(t, h, "records/request/fields/observer/options", "", "", http.StatusForbidden)
		reviewer.request(t, h, "records/request", "reviewer-create", `{"data":{"contact":"u1","observer":"u1"}}`, http.StatusCreated)
		own := writer.request(t, h, "records/request", "own-create", `{"data":{"contact":"u1"}}`, http.StatusCreated)
		rejected := writer.request(t, h, "records/request", "outside", `{"data":{"contact":"u2"}}`, http.StatusForbidden)
		if rejected.Code != "backend.record.outside_scope" {
			t.Fatalf("outside create = %q", rejected.Code)
		}
		patch := func(actor response, key string, status int) {
			t.Helper()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, origin+"/api/records/request/items/"+own.ID, strings.NewReader(`{"data":{"contact":"u2"}}`))
			req.Header.Set("Authorization", "Bearer "+actor.Token)
			req.Header.Set("X-Tenant-ID", actor.Tenant)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", key)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var got response
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != status ||
				(status == http.StatusForbidden && got.Code != "backend.record.outside_scope") {
				t.Fatalf("update %s: %d %s %v", key, rec.Code, got.Code, err)
			}
		}
		check := func(want string) {
			t.Helper()
			got := reviewer.request(t, h, "records/request", "", "", http.StatusOK)
			for _, row := range got.Items {
				if len(got.Items) == 2 && row.ID == own.ID && row.Data["contact"] == want {
					return
				}
			}
			t.Fatalf("unexpected committed records: %+v", got.Items)
		}
		patch(writer, "outside-update", http.StatusForbidden)
		check("u1")
		patch(reviewer, "authorized-update", http.StatusOK)
		check("u2")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
