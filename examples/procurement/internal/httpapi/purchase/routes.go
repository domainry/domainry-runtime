// Package purchase exposes the procurement desk's operations on ProjectHTTP.
// The route table fixes each permission, object and action before a request arrives.
package purchase

import (
	"net/http"

	"github.com/domainry/domainry-foundation/httpresponse"
	guard "github.com/domainry/domainry-identity-sdk/httpmiddleware"
	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
)

func Mount(mux *http.ServeMux, engine runtimeengine.Engine) {
	const orders = "/api/records/purchase"
	const item = orders + "/items/{id}"
	const quotes = "/api/records/purchase_quote"
	mux.Handle("GET "+orders, guard.RequirePermission(domain.PermissionRead, list[orderView](engine, domain.OrderObject)))
	mux.Handle("GET "+item, guard.RequirePermission(domain.PermissionRead, detail[orderView](engine, domain.OrderObject)))
	mux.Handle("GET /api/records/purchase_rule", guard.RequirePermission(domain.PermissionReadRules, list[ruleView](engine, domain.RuleObject)))
	mux.Handle("GET /api/records/purchase_line", guard.RequirePermission(domain.PermissionReadLines, list[lineView](engine, domain.LineObject)))
	mux.Handle("GET /api/records/purchase_decision", guard.RequirePermission(domain.PermissionReadHistory, list[decisionView](engine, domain.DecisionObject)))
	mux.Handle("GET "+item+"/related/purchase_line", guard.RequirePermission(domain.PermissionReadLines, list[lineView](engine, domain.LineObject)))
	mux.Handle("GET "+item+"/related/purchase_decision", guard.RequirePermission(domain.PermissionReadHistory, list[decisionView](engine, domain.DecisionObject)))
	mux.Handle("GET "+quotes, guard.RequirePermission(domain.PermissionReadQuotes, list[quoteView](engine, domain.QuoteObject)))
	mux.Handle("GET "+quotes+"/items/{id}", guard.RequirePermission(domain.PermissionReadQuotes, detail[quoteView](engine, domain.QuoteObject)))
	mux.Handle("POST "+quotes, guard.RequirePermission(domain.PermissionCreateQuote, createQuote(engine)))
	mux.Handle("POST "+orders+"/actions/"+domain.OpenAction, guard.RequirePermission(domain.PermissionOpen, invoke[openInput](engine, domain.OpenAction)))
	mux.Handle("POST "+item+"/actions/"+domain.AmendAction, guard.RequirePermission(domain.PermissionAmend, invoke[amendInput](engine, domain.AmendAction)))
	mux.Handle("POST "+orders+"/actions/"+domain.PublishAction, guard.RequirePermission(domain.PermissionPublish, invoke[ruleInput](engine, domain.PublishAction)))
	mux.Handle("POST "+item+"/actions/"+domain.SubmitAction, guard.RequirePermission(domain.PermissionSubmit, invoke[revisionInput](engine, domain.SubmitAction)))
	mux.Handle("POST "+item+"/actions/"+domain.ReviewAction, guard.RequirePermission(domain.PermissionReview, invoke[revisionInput](engine, domain.ReviewAction)))
	mux.Handle("POST "+item+"/actions/"+domain.ApproveAction, guard.RequirePermission(domain.PermissionApprove, invoke[revisionInput](engine, domain.ApproveAction)))
}

func failure(w http.ResponseWriter, r *http.Request, status int, code string, err error) {
	httpresponse.WriteError(w, r, httpresponse.Failure{Status: status, Code: code, Message: code, Cause: err})
}

func engineFailure(w http.ResponseWriter, r *http.Request, err error) {
	failure(w, r, runtimeengine.HTTPStatus(err), runtimeengine.ErrorCode(err), err)
}
