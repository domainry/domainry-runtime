// Command review starts the local procurement sample with embedded owner
// modules. All business requests go through the standard Runtime HTTP routes.
package main

import (
	"fmt"
	"os"

	audit "github.com/domainry/domainry-audit/module"
	connector "github.com/domainry/domainry-connector-sdk"
	identity "github.com/domainry/domainry-identity/module"
	lifecycle "github.com/domainry/domainry-lifecycle/module"
	metadata "github.com/domainry/domainry-metadata/module"
	"github.com/domainry/domainry-runtime/examples/inventory/trade"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func localOptions(password, modelPath string, withStock bool) runtimehost.Options {
	owners := identity.OptionsFromEnvironment()
	owners.AuditFactory = audit.NewFactory(audit.Options{})
	owners.MetadataFactory = metadata.NewFactory()
	users := []runtimehost.DevelopmentIdentityActor{
		{ID: "purchase-buyer", LoginID: "buyer@example.com", Name: "林晓", RoleKey: "buyer"},
		{ID: "purchase-reviewer", LoginID: "reviewer@example.com", Name: "陈默", RoleKey: "reviewer"},
		{ID: "purchase-manager", LoginID: "manager@example.com", Name: "周岚", RoleKey: "manager"},
		{ID: "purchase-viewer", LoginID: "viewer@example.com", Name: "顾远", RoleKey: "viewer"},
		{ID: "purchase-rules", LoginID: "rules@example.com", Name: "宋宁", RoleKey: "rule_admin"},
		{ID: "purchase-lead", LoginID: "lead@example.com", Name: "许川", RoleKey: "buyer_manager"},
	}
	extensions := procurement.Extensions
	if withStock {
		extensions = trade.Extensions
		users = append(users,
			runtimehost.DevelopmentIdentityActor{ID: "trade-keeper", LoginID: "keeper@example.com", Name: "周扬", RoleKey: "keeper"},
			runtimehost.DevelopmentIdentityActor{ID: "trade-clerk", LoginID: "clerk@example.com", Name: "罗青", RoleKey: "clerk"},
			runtimehost.DevelopmentIdentityActor{ID: "trade-auditor", LoginID: "auditor@example.com", Name: "叶宁", RoleKey: "auditor"},
		)
	}
	for i := range users {
		users[i].InitialPassword = password
	}
	return runtimehost.Options{
		Identity: runtimehost.BuildIdentity{
			RuntimeVersion:            "development",
			RuntimeextContractVersion: runtimeext.ContractVersion,
			ConnectorContractVersion:  connector.ContractVersion,
		},
		ModelFile:           modelPath,
		ProjectExtensions:   extensions,
		IdentityFactory:     identity.NewFactory(owners),
		AuditFactory:        owners.AuditFactory,
		MetadataFactory:     owners.MetadataFactory,
		LifecycleFactory:    lifecycle.NewFactory(lifecycle.OptionsFromEnvironment()),
		DevelopmentIdentity: &runtimehost.DevelopmentIdentityOptions{Actors: users},
	}
}

// The example provisions shared development accounts. Fail before any
// initialisation if the launch environment would expose them off loopback.
func localEnvironment(env func(string) string) bool {
	return env("APP_ENV") == "development" && env("DATABASE_DRIVER") == "sqlite" &&
		env("HTTP_PUBLIC_ADDR") == "127.0.0.1:8196" && env("HTTP_MANAGEMENT_ADDR") == "" &&
		env("HTTP_OPS_ADDR") == "" && env("AUTH_DEFAULT_PASSWORD") != ""
}

func main() {
	if !localEnvironment(os.Getenv) {
		fmt.Fprintln(os.Stderr, "Use examples/procurement/scripts/review.sh for the single loopback development instance.")
		os.Exit(2)
	}
	os.Exit(runReview(os.Args[1:], os.Stdout, os.Stderr))
}
