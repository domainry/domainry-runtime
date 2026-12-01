package database

import (
	"context"

	"github.com/domainry/domainry-runtime/pkg/databasecredential"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

// EnsureProjectDatabase creates the configured project database before the
// Runtime opens its single process-owned pool.
func EnsureProjectDatabase(ctx context.Context, cfg config.Config) error {
	return EnsureProjectDatabaseWithPasswordProvider(ctx, cfg, nil)
}

// EnsureProjectDatabaseWithPasswordProvider applies a deployment-owned
// credential while inspecting or creating the configured project database.
func EnsureProjectDatabaseWithPasswordProvider(ctx context.Context, cfg config.Config, provider databasecredential.PasswordProvider) error {
	engine, err := engineFor(cfg.DatabaseDriver)
	if err != nil {
		return err
	}
	return engine.EnsureProjectDatabase(ctx, cfg, provider)
}
