package consumer_test

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func TestProjectReferenceLabels(t *testing.T) {
	options := projectWithModel(t, `{
 "schema_version":"1",
 "project":{"key":"dispatch","name":"Dispatch","time_zone":"UTC","initial_tenant_administrator_role":"setup"},
 "objects":{
  "place":{"name":"Place","fields":{"name":"text!","tag":"text!","zone":"text!"}},
  "route":{"name":"Route","fields":{"start":"relation->place","finish":"relation->place","stop":"relation->place","backup":"relation->place","depot":"relation->place"}}
 },
 "roles":{
  "setup":{"name":"Setup","permissions":[]},
  "dispatcher":{"name":"Dispatcher","permissions":["place.create;all","place.read;all","place.export;all","route.create;all","route.read;all","route.export;all"],
   "reference_permissions":[
    {"source_object_key":"route","relation_field_key":"start","target_object_key":"place","mode":"selected_fields","display_fields":["tag"]},
    {"source_object_key":"route","relation_field_key":"depot","target_object_key":"place","mode":"selected_fields","display_fields":["zone"]},
    {"source_object_key":"route","relation_field_key":"finish","target_object_key":"place","mode":"selected_fields","display_fields":["id"]},
    {"source_object_key":"route","relation_field_key":"stop","target_object_key":"place","mode":"deny"}]},
  "local_export":{"name":"Own exports","permissions":["place.read;all","place.export;owner","route.read;all","route.export;all"],
   "reference_permissions":[{"source_object_key":"route","relation_field_key":"start","target_object_key":"place","mode":"selected_fields","display_fields":["tag"]}]},
  "local_read":{"name":"Own reads","permissions":["place.read;owner","place.export;all","route.read;all","route.export;all"],
   "reference_permissions":[{"source_object_key":"route","relation_field_key":"start","target_object_key":"place","mode":"selected_fields","display_fields":["tag"]}]}
 }
}`)
	options.DevelopmentIdentity.Actors = []runtimehost.DevelopmentIdentityActor{
		{ID: "u1", LoginID: "dispatcher@example.com", Name: "Rina", RoleKey: "dispatcher", InitialPassword: password},
		{ID: "u2", LoginID: "export@example.com", Name: "Alex", RoleKey: "local_export", InitialPassword: password},
		{ID: "u3", LoginID: "read@example.com", Name: "Sam", RoleKey: "local_read", InitialPassword: password},
	}
	err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
		login := func(account string) response {
			t.Helper()
			return (response{}).request(t, h, "auth/login", "", `{"login":"`+account+`@example.com","password":"`+password+`"}`, http.StatusOK)
		}
		actor := login("dispatcher")
		place := actor.request(t, h, "records/place", "place-create", `{"data":{"name":"North","tag":"Gate-27","zone":"Sector-3"}}`, http.StatusCreated)
		actor.request(t, h, "records/route", "route-create", `{"data":{"start":"`+place.ID+`","finish":"`+place.ID+`","stop":"`+place.ID+`","backup":"`+place.ID+`","depot":"`+place.ID+`"}}`, http.StatusCreated)
		call := func(actor response, method, path string) *httptest.ResponseRecorder {
			t.Helper()
			req := httptest.NewRequestWithContext(t.Context(), method, origin+"/api/records/route/"+path, nil)
			req.Header.Set("Authorization", "Bearer "+actor.Token)
			req.Header.Set("X-Tenant-ID", actor.Tenant)
			if method == http.MethodPost {
				req.Header.Set("Idempotency-Key", "route-export")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s returned %d: %s", path, rec.Code, rec.Body.String())
			}
			return rec
		}
		choices := func(user response, field, query, want string) {
			t.Helper()
			rec := call(user, http.MethodGet, "fields/"+field+"/options?query="+query)
			var page struct{ Items []struct{ ID, Name string } }
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil ||
				(want == "" && len(page.Items) != 0) ||
				(want != "" && (len(page.Items) != 1 || page.Items[0].ID != place.ID || page.Items[0].Name != want)) {
				t.Errorf("%s search %q: %+v, %v", field, query, page, err)
			}
		}
		choices(actor, "start", "Gate-27", "Gate-27")
		choices(actor, "start", "North", "")
		choices(actor, "depot", "Sector-3", "Sector-3")
		choices(actor, "finish", place.ID, place.ID)
		choices(actor, "finish", "North", "")
		for _, field := range []string{"stop", "backup"} {
			actor.request(t, h, "records/route/fields/"+field+"/options", "", "", http.StatusForbidden)
		}
		export := func(user response, start, depot string) {
			t.Helper()
			rec := call(user, http.MethodPost, "export")
			rows, err := csv.NewReader(rec.Body).ReadAll()
			if err != nil || len(rows) != 2 {
				t.Fatalf("route export: %+v, %v", rows, err)
			}
			values := map[string]string{}
			for i, header := range rows[0] {
				values[strings.TrimPrefix(header, "\uFEFF")] = rows[1][i]
			}
			for field, want := range map[string]string{"start": start, "depot": depot, "finish": "", "stop": "", "backup": ""} {
				if label, ok := values[field+"__display"]; !ok || label != want || values[field] != place.ID {
					t.Errorf("wrong %s value or display: %v", field, values)
				}
			}
		}
		export(actor, "Gate-27", "Sector-3")
		exporter, reader := login("export"), login("read")
		choices(exporter, "start", "Gate-27", "Gate-27")
		choices(reader, "start", "Gate-27", "")
		export(exporter, "", "")
		export(reader, "", "")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
