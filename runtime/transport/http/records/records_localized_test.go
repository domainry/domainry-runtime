package records

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestLocalizedContentHTTPQuery(t *testing.T) {
	for _, detail := range []bool{false, true} {
		for _, invalid := range []bool{false, true} {
			repository := &recordsHTTPRepository{record: recordmodel.Record{RecordID: "one", Data: map[string]any{"name": "Base"}}, found: true}
			handler, serviceErr := recordsHandlerForTest(recordsHTTPPrincipal())
			handler.UseQueries(recordsHTTPApplicationWithExecutionStore(repository, recordsHTTPMutationExecutionStore{}, true))
			url := "/records?locale=pt_BR&fallback_locale=en-gb"
			if invalid {
				url = "/records?locale=not+a+locale"
			}
			req := recordsRequest(http.MethodGet, url, "", map[string]string{"objectKey": "customer", "recordID": "one"})
			req.Header.Set("X-Locale", "zh-CN")
			w := httptest.NewRecorder()
			if detail {
				handler.getRecord(w, req)
			} else {
				handler.listRecords(w, req)
			}
			if invalid {
				if apperror.CodeOf(*serviceErr) != "backend.record.locale_invalid" || repository.listCalls != 0 {
					t.Fatalf("detail=%t invalid locale %v %d", detail, *serviceErr, repository.listCalls)
				}
				continue
			}
			if w.Code != http.StatusOK || *serviceErr != nil || repository.lastQuery.Locale != "pt-BR" || repository.lastQuery.FallbackLocale != "en-GB" {
				t.Fatalf("detail=%t status=%d %v %+v", detail, w.Code, *serviceErr, repository.lastQuery)
			}
		}
	}
}
