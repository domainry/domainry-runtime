package principalmodel

import (
	"errors"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
)

func TestCommandAndQueryScopeRejectMissingTenant(t *testing.T) {
	for _, construct := range []func(string) error{
		func(value string) error { _, err := NewTenantCommandScope(value); return err },
		func(value string) error { _, err := NewTenantQueryScope(value); return err },
	} {
		if err := construct(" \t "); !errors.Is(err, ErrTenantIDRequired) {
			t.Fatalf("missing tenant error=%v", err)
		}
		if err := construct(" tenant-a "); err != nil {
			t.Fatalf("valid tenant rejected: %v", err)
		}
	}

	command, err := NewTenantCommandScope(" tenant-a ")
	if err != nil || !command.Valid() || command.TenantID().String() != "tenant-a" || command.SystemScope().Valid() {
		t.Fatalf("unexpected command scope: %#v err=%v", command, err)
	}
	query, err := NewTenantQueryScope("tenant-b")
	if err != nil || !query.Valid() || query.TenantID().String() != "tenant-b" || query.SystemScope().Valid() {
		t.Fatalf("unexpected query scope: %#v err=%v", query, err)
	}
}

func TestCommandAndQueryScopeRequireValidExplicitSystemScope(t *testing.T) {
	if _, err := NewSystemCommandScope(SystemScope{}); !errors.Is(err, ErrSystemScopeRequired) {
		t.Fatalf("invalid command system scope error=%v", err)
	}
	if _, err := NewSystemQueryScope(NewSystemScope(SystemScopeBootstrap, "")); !errors.Is(err, ErrSystemScopeRequired) {
		t.Fatalf("invalid query system scope error=%v", err)
	}
	system := NewSystemScope(SystemScopeBootstrap, "manifest_activation")
	command, commandErr := NewSystemCommandScope(system)
	query, queryErr := NewSystemQueryScope(system)
	if commandErr != nil || queryErr != nil || !command.Valid() || !query.Valid() || command.TenantID().Valid() || query.TenantID().Valid() {
		t.Fatalf("explicit system scopes invalid: command=%#v query=%#v errors=%v/%v", command, query, commandErr, queryErr)
	}
}

func TestPrincipalScopeConstructionRejectsUnknownAndEmptyTenantPrincipal(t *testing.T) {
	for _, principal := range []Principal{{}, {Principal: identitysdk.Principal{Known: true}}} {
		if _, err := CommandScopeForPrincipal(principal); err == nil {
			t.Fatalf("invalid command principal accepted: %#v", principal)
		}
		if _, err := QueryScopeForPrincipal(principal); err == nil {
			t.Fatalf("invalid query principal accepted: %#v", principal)
		}
	}
	system := NewSystemPrincipal("bootstrap", NewSystemScope(SystemScopeBootstrap, "manifest"))
	if scope, err := CommandScopeForPrincipal(system); err != nil || !scope.SystemScope().Valid() {
		t.Fatalf("explicit system principal rejected: scope=%#v err=%v", scope, err)
	}
}
