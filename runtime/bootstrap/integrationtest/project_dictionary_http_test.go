package integrationtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordhttp "github.com/domainry/domainry-runtime/runtime/transport/http/records"
)

// The principal is injected at the transport boundary. All project, Metadata,
// authorization and record operations below that boundary are real.
func (f projectWriteFixture) recordRoutes(actor *principalmodel.Principal) http.Handler {
	t := f.t
	mux := http.NewServeMux()
	handler := recordhttp.NewRecordsHandler(recordhttp.RecordsDependencies{
		Queries: f.app.Records, Principal: func(*http.Request) principalmodel.Principal { return *actor },
		WriteJSON: func(w http.ResponseWriter, status int, value any) {
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(value); err != nil {
				t.Fatal(err)
			}
		},
		DecodeJSON: func(w http.ResponseWriter, r *http.Request, body any) bool {
			if err := json.NewDecoder(r.Body).Decode(body); err != nil {
				t.Fatal(err)
			}
			return true
		},
		WriteServiceError: func(w http.ResponseWriter, r *http.Request, err error) {
			status := map[apperror.ErrorKind]int{apperror.KindForbidden: 403, apperror.KindBadRequest: 400, apperror.KindNotFound: 404, apperror.KindConflict: 409}[apperror.KindOf(err)]
			if status == 0 {
				t.Fatalf("%s %v", apperror.CodeOf(err), err)
			}
			http.Error(w, apperror.CodeOf(err), status)
		},
	})
	handler.RegisterRoutes(mux)
	return mux
}

func TestProjectDictionaryHTTP(t *testing.T) {
	f := newDictionaryFixture(t)
	f.channels("active")
	f.publish("lead_tags", "lead", metadatasdk.DictionaryItem{Key: "a"}, metadatasdk.DictionaryItem{Key: "b"}, metadatasdk.DictionaryItem{Key: "c"})
	actor := f.user
	mux := f.recordRoutes(&actor)
	send := func(method, path, key, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const route = "/records/lead/fields/channel/options?locale=zh_CN&query=web"
	if got := send("GET", route+"&dictionary_key=private", "", "", 200); !strings.Contains(got, "官网") || strings.Contains(got, "unstable") {
		t.Fatal(got)
	}
	const body = `{"data":{"title":"Acme","channel":"web","tags":["b"," a ","b"]}}`
	send("POST", "/records/lead", "create", body, 201)
	id := f.rows("lead")[0].RecordID
	t.Run("multi_select", func(t *testing.T) {
		path := "/records/lead/items/" + id
		if got := send("PATCH", path, "over", `{"data":{"title":"Invalid","tags":["a","b","c"]}}`, 400); !strings.Contains(got, "backend.validation.multi_select_max_items") {
			t.Fatal(got)
		}
		if got := send("GET", path, "", "", 200); !strings.Contains(got, `"tags":["a","b"]`) || strings.Contains(got, "Invalid") {
			t.Fatalf("invalid update changed fields: %s", got)
		}
		f.publish("lead_tags", "lead", metadatasdk.DictionaryItem{Key: "a", Status: "disabled"}, metadatasdk.DictionaryItem{Key: "b"}, metadatasdk.DictionaryItem{Key: "c"})
		send("PATCH", path, "retain", `{"data":{"tags":["a","c"]}}`, 200)
		send("PATCH", path, "remove", `{"data":{"tags":["c"]}}`, 200)
		send("PATCH", path, "reintroduce", `{"data":{"tags":["a","c"]}}`, 400)
		if got := send("GET", path, "", "", 200); !strings.Contains(got, `"tags":["c"]`) {
			t.Fatal(got)
		}
	})
	f.channels("disabled")
	if got := send("GET", route, "", "", 200); strings.Contains(got, "官网") {
		t.Fatal(got)
	}
	if got := send("GET", route+"&record_id="+id, "", "", 200); !strings.Contains(got, `"disabled":true`) || !strings.Contains(got, "官网") {
		t.Fatal(got)
	}
	send("POST", "/records/lead", "second", body, 400)
	send("PATCH", "/records/lead/items/"+id, "edit", `{"data":{"title":"Updated"}}`, 200)
	f.expect("lead", id, "channel", "web")
	actor = dictionaryActor(false, true, true, false)
	send("GET", route, "", "", 403)
	actor = f.user
	actor.TenantID = "other-tenant"
	send("GET", route+"&record_id="+id, "", "", 404)
}
