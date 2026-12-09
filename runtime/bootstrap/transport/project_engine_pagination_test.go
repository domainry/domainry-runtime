package transport

import (
	"context"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestProjectEngineListRejectsMissingPagination(t *testing.T) {
	engine := &projectEngine{principal: func(context.Context) (principalmodel.Principal, bool) {
		return principalmodel.Principal{Principal: identitysdk.Principal{Known: true}}, true
	}}
	if _, err := engine.List(t.Context(), "customer", runtimeengine.Query{}); runtimeengine.HTTPStatus(err) != 400 {
		t.Fatalf("missing pagination error = %v", err)
	}
}
