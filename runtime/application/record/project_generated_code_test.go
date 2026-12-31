package record

import (
	"context"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestProjectGeneratedCodeAutomationCannotReplaceNumber(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "purchase", Fields: []definitionmodel.FieldSchema{
		{Key: "reference", Type: "text", Required: true, Unique: true, GeneratedCode: definitionmodel.GeneratedCode{Prefix: "PO", TimeZone: "Asia/Shanghai"}},
	}}
	actor := recordFullAccessPrincipal(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "admin"}})
	for _, operation := range []string{"replace", "remove", "no_change"} {
		t.Run(operation, func(t *testing.T) {
			var commits, times int
			repo := &createRepositoryProbe{onCommit: func() { commits++ }}
			service := NewRecordCreateApplicationService(RecordCreateDependencies{
				Repository:      repo,
				ObjectForAction: func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) { return obj, nil },
				CanWrite:        func(principalmodel.Principal, definitionmodel.ObjectSchema, map[string]any) bool { return true },
				NewRecordID:     func(string) (string, error) { return "rec_1", nil },
				Now:             func() time.Time { times++; return time.Date(2026, 12, 31, 15, 59, 59, 999000000, time.UTC) },
				RunBefore: func(_ context.Context, _, _, _ string, input, _, candidate map[string]any, _ principalmodel.Principal) error {
					if _, ok := input["reference"]; ok || candidate["reference"] == nil {
						t.Fatal("incorrect separation of input and candidate")
					}
					switch operation {
					case "replace":
						candidate["reference"] = "manual"
					case "remove":
						delete(candidate, "reference")
					}
					return nil
				},
			})
			r, err := service.Create(t.Context(), "purchase", nil, actor)
			if times != 1 {
				t.Fatalf("clock reads=%d", times)
			}
			if operation == "no_change" {
				if err != nil || commits != 1 || r.CreatedAt != "2026-12-31T15:59:59.999Z" || r.Data["reference"] != repo.commit.Record.Data["reference"] {
					t.Fatalf("commits=%d created=%+v err=%v", commits, r, err)
				}
			} else if apperror.CodeOf(err) != "backend.validation.generated_code_read_only" || commits != 0 {
				t.Fatalf("commits=%d err=%v", commits, err)
			}
		})
	}
}
