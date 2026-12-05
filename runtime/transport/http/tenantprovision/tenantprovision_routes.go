package tenantprovision

import "net/http"

func (handler *TenantProvisionHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /tenants", handler.list)
	mux.HandleFunc("POST /tenants", handler.provision)
	mux.HandleFunc("POST /tenants/{tenantCode}/suspend", handler.suspend)
	mux.HandleFunc("POST /tenants/{tenantCode}/reactivate", handler.reactivate)
}
