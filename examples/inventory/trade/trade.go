// Package trade composes the procurement and stock examples in one project.
// The host supplies the ledger signing key and the authenticated principal.
package trade

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-runtime/examples/inventory"
	"github.com/domainry/domainry-runtime/examples/inventory/internal/runtimebindings/stock"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

type model struct {
	Schema  string                     `json:"schema_version"`
	Project json.RawMessage            `json:"project"`
	Objects map[string]json.RawMessage `json:"objects"`
	Roles   map[string]json.RawMessage `json:"roles"`
}

func decode(source string) (model, error) {
	var m model
	decoder := json.NewDecoder(strings.NewReader(source))
	// A new top-level section needs an explicit composition decision.
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return model{}, err
	}
	if m.Schema == "" || m.Objects == nil || m.Roles == nil {
		return model{}, fmt.Errorf("incomplete project model")
	}
	return m, nil
}

// Model preserves both projects' field policies, lifecycle constraints and roles.
// A warehouse operator cannot introduce an arbitrary opening balance here.
func Model() (string, error) {
	orders, err := decode(procurement.Model())
	if err != nil {
		return "", err
	}
	stockroom, err := decode(inventory.Model())
	if err != nil {
		return "", err
	}
	if orders.Schema != stockroom.Schema {
		return "", fmt.Errorf("incompatible project schemas %q and %q", orders.Schema, stockroom.Schema)
	}
	orders.Project = json.RawMessage(`{"key":"trade","name":"进销存","time_zone":"Asia/Shanghai","initial_tenant_administrator_role":"buyer"}`)
	stockroom.Roles["keeper"] = json.RawMessage(`{
		"name":"仓管员",
		"permissions":["stock.read;all","stock.register;all","stock.receive;all","stock.return;all","stock_hold.read;all","purchase.read;all","purchase_line.read;all"],
		"field_permissions":[
			{"object_key":"stock_hold","field_key":"hold_entry","read":false,"write":false,"export":false},
			{"object_key":"stock_hold","field_key":"reserved_by","read":false,"write":false,"export":false}
		]
	}`)
	stockroom.Roles["clerk"] = json.RawMessage(`{"name":"销售员","permissions":["stock.read;all","stock.reserve;all","stock.confirm;all","stock.release;all"]}`)
	for key, obj := range stockroom.Objects {
		if _, exists := orders.Objects[key]; exists {
			return "", fmt.Errorf("duplicate object %q", key)
		}
		orders.Objects[key] = obj
	}
	for key, role := range stockroom.Roles {
		if _, exists := orders.Roles[key]; exists {
			return "", fmt.Errorf("duplicate role %q", key)
		}
		orders.Roles[key] = role
	}
	out, err := json.MarshalIndent(orders, "", "  ")
	return string(out), err
}

func Extensions(gateway runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
	ext, err := procurement.Extensions(gateway)
	if err != nil {
		return runtimeext.ProjectExtensions{}, err
	}
	handlers, err := stock.TradeHandlers(time.Now)
	if err != nil {
		return runtimeext.ProjectExtensions{}, err
	}
	ext.BusinessHandlers = append(ext.BusinessHandlers, handlers...)
	return ext, nil
}
