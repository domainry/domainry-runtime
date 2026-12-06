package http

import (
	"context"
	"net/http"
)

func (s *HTTPRouter) withProjectHTTPSecurityAudit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		recorder := &statusRecorder{ResponseWriter: response, status: http.StatusOK}
		next.ServeHTTP(recorder, request)
		if recorder.status != http.StatusUnauthorized && recorder.status != http.StatusForbidden {
			return
		}
		metadata := map[string]any{
			"decision": "denied",
			"source":   "project_http",
			"status":   recorder.status,
		}
		if recorder.errorCode != "" {
			metadata["error_code"] = recorder.errorCode
		}
		auditRequest := request.Clone(context.WithoutCancel(request.Context()))
		s.appendSecurityAudit(auditRequest, "project_http_access_denied", "Project HTTP access was denied", metadata)
	})
}
