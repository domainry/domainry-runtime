package runtimehost

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestDevelopmentHTTPRequiresCallbackAndLiveContext(t *testing.T) {
	if err := WithDevelopmentHTTP(t.Context(), Options{}, nil); err == nil || !strings.Contains(err.Error(), "exercise") {
		t.Fatalf("missing callback: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := WithDevelopmentHTTP(ctx, Options{}, func(http.Handler) error {
		t.Fatal("invoked on a cancelled context")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}

func TestDevelopmentHTTPClosesNonPublicAndExternalTargetsBeforeBootstrap(t *testing.T) {
	valid := config.Config{Environment: "development", DatabaseDriver: "sqlite", HTTPPublicAddr: "127.0.0.1:8196"}
	if err := validateDevelopmentHTTP(valid); err != nil {
		t.Fatal(err)
	}
	for name, configure := range map[string]func(*config.Config){
		"production":     func(c *config.Config) { c.Environment = "production" },
		"postgres":       func(c *config.Config) { c.DatabaseDriver = "postgres" },
		"url":            func(c *config.Config) { c.DatabaseURL = "external" },
		"dsn":            func(c *config.Config) { c.DatabaseDSN = "external" },
		"migration":      func(c *config.Config) { c.DatabaseMigrationDSN = "external" },
		"unified":        func(c *config.Config) { c.HTTPUnifiedListener = true },
		"management":     func(c *config.Config) { c.HTTPManagementAddr = "127.0.0.1:8081" },
		"ops":            func(c *config.Config) { c.HTTPOpsAddr = "127.0.0.1:8082" },
		"missing public": func(c *config.Config) { c.HTTPPublicAddr = "" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			configure(&cfg)
			options := minimalHostOptions()
			options.ModelFile = "model.json"
			deps := modelBoundaryDependencies(func(string) ([]byte, error) { return minimalProjectModelJSON(), nil })
			deps.loadConfig = func() (config.Config, config.Snapshot, error) { return cfg, config.Snapshot{}, nil }
			deps.developmentHTTP = func(http.Handler) error { t.Fatal("unexpected callback"); return nil }
			if err := runWithDependencies(options, deps); err == nil || !strings.Contains(err.Error(), "in-process HTTP requires") {
				t.Fatalf("invalid host config reached project startup: %v", err)
			}
		})
	}
}
