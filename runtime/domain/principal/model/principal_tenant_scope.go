package principalmodel

import (
	"errors"
	"strings"
)

var ErrTenantIDRequired = errors.New("tenant id is required")
var ErrTenantIDReserved = errors.New("default tenant id is reserved")
var ErrSystemScopeRequired = errors.New("valid system scope is required")
var ErrPrincipalScopeRequired = errors.New("authenticated principal scope is required")

// InstallationTenantID is populated from the durable Tenant installation
// marker before Runtime assembles any tenant-bound service or worker.
var InstallationTenantID string

func ConfigureInstallationTenantID(value string) error {
	id, err := NewTenantID(value)
	if err != nil {
		return err
	}
	InstallationTenantID = id.String()
	return nil
}

// TenantID is a non-empty tenant boundary. Its value is intentionally
// private so Command/Query scope construction cannot bypass validation.
type TenantID struct{ value string }

func NewTenantID(value string) (TenantID, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return TenantID{}, ErrTenantIDRequired
	}
	if strings.EqualFold(value, "default") {
		return TenantID{}, ErrTenantIDReserved
	}
	return TenantID{value: value}, nil
}

func (id TenantID) String() string { return id.value }
func (id TenantID) Valid() bool    { return id.value != "" }

type CommandScope struct {
	tenant TenantID
	system SystemScope
}

func NewTenantCommandScope(tenantID string) (CommandScope, error) {
	id, err := NewTenantID(tenantID)
	if err != nil {
		return CommandScope{}, err
	}
	return CommandScope{tenant: id}, nil
}

func NewSystemCommandScope(system SystemScope) (CommandScope, error) {
	if !system.Valid() {
		return CommandScope{}, ErrSystemScopeRequired
	}
	return CommandScope{system: system}, nil
}

func (scope CommandScope) TenantID() TenantID       { return scope.tenant }
func (scope CommandScope) SystemScope() SystemScope { return scope.system }
func (scope CommandScope) Valid() bool              { return scope.tenant.Valid() != scope.system.Valid() }

type QueryScope struct {
	tenant TenantID
	system SystemScope
}

func NewTenantQueryScope(tenantID string) (QueryScope, error) {
	id, err := NewTenantID(tenantID)
	if err != nil {
		return QueryScope{}, err
	}
	return QueryScope{tenant: id}, nil
}

func NewSystemQueryScope(system SystemScope) (QueryScope, error) {
	if !system.Valid() {
		return QueryScope{}, ErrSystemScopeRequired
	}
	return QueryScope{system: system}, nil
}

func (scope QueryScope) TenantID() TenantID       { return scope.tenant }
func (scope QueryScope) SystemScope() SystemScope { return scope.system }
func (scope QueryScope) Valid() bool              { return scope.tenant.Valid() != scope.system.Valid() }

func CommandScopeForPrincipal(principal Principal) (CommandScope, error) {
	if !principal.Known {
		return CommandScope{}, ErrPrincipalScopeRequired
	}
	if principal.SystemScope.Valid() {
		return NewSystemCommandScope(principal.SystemScope)
	}
	return NewTenantCommandScope(principal.TenantID)
}

func QueryScopeForPrincipal(principal Principal) (QueryScope, error) {
	if !principal.Known {
		return QueryScope{}, ErrPrincipalScopeRequired
	}
	if principal.SystemScope.Valid() {
		return NewSystemQueryScope(principal.SystemScope)
	}
	return NewTenantQueryScope(principal.TenantID)
}
