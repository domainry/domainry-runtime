package consumer_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

// Only public project APIs, with Identity-issued session tokens and scopes.
func TestProjectAssigneeDirectory(t *testing.T) {
	options := projectWithModel(t, `{
 "schema_version":"1",
 "project":{"key":"tasks","name":"Tasks","time_zone":"UTC","initial_tenant_administrator_role":"task_setup"},
 "objects":{"task":{"name":"Task","fields":{"name":"text!"}}},
 "roles":{"task_setup":{"name":"Setup","permissions":[]},
 "coordinator":{"name":"Coordinator","permissions":["identity.users.list;all"]},
 "member":{"name":"Member","permissions":["task.read;owner"]}}
}`)
	options.DevelopmentIdentity.Actors = []runtimehost.DevelopmentIdentityActor{
		{ID: "lead", LoginID: "lead@example.com", Name: "Lead", RoleKey: "coordinator", InitialPassword: password},
		{ID: "member", LoginID: "member@example.com", Name: "Member", RoleKey: "member", InitialPassword: password},
	}
	options.ProjectHTTP = func(engine runtimeengine.Engine) http.Handler {
		directory := engine.(runtimeengine.TaskAssigneeDirectory)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target := r.URL.Query().Get("target")
			page, err := directory.ListTaskAssignees(r.Context(), runtimeengine.TaskAssigneeQuery{Search: target})
			if err != nil {
				t.Errorf("list: %v", err)
			}
			names, err := directory.ResolveTaskAssigneeNames(r.Context(), []string{"member", "lead"})
			if err != nil {
				t.Errorf("names: %v", err)
			}
			user, err := directory.ValidateTaskAssignee(r.Context(), target)
			var code string
			if err != nil {
				code = runtimeengine.ErrorCode(err)
			}
			_ = json.NewEncoder(w).Encode(response{Code: code, ID: user.ID, Output: map[string]any{
				"count": page.Total, "lead": names["lead"], "member": names["member"],
			}})
		})
	}
	err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
		for _, actor := range []string{"member", "lead", "member"} {
			auth := (response{}).request(t, h, "auth/login", "", `{"login":"`+actor+`@example.com","password":"`+password+`"}`, http.StatusOK)
			target := "lead"
			if actor == "lead" {
				target = "member"
			}
			got := auth.request(t, h, "candidates?target="+target, "", "", http.StatusOK)
			if got.Output["member"] != "Member" {
				t.Fatalf("%s cannot resolve member: %+v", actor, got)
			}
			if actor == "lead" {
				if got.Output["count"] != json.Number("1") || got.Output["lead"] != "Lead" || got.ID != "member" || got.Code != "" {
					t.Fatalf("directory reader: %+v", got)
				}
			} else if got.Output["count"] != json.Number("0") || got.Output["lead"] != "" || got.ID != "" || got.Code != "backend.task.assignee_out_of_scope" {
				t.Fatalf("member saw a different user: %+v", got)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
