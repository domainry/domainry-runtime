package runtimehost

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
)

// WithDevelopmentHTTP runs a project's public HTTP handler without binding a
// socket. The caller configures a private development SQLite database and the
// same Options as its executable. Requests still require normal authentication.
// Complete all requests before exercise returns. Never retain the handler.
// The host closes its workers and database before returning to the caller.
func WithDevelopmentHTTP(ctx context.Context, options Options, exercise func(http.Handler) error) error {
	if exercise == nil {
		return errors.New("development HTTP exercise is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deps := defaultServerRunDependencies()
	deps.developmentHTTP = exercise
	deps.notifyContext = func(context.Context, ...os.Signal) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx)
	}
	return runWithDependencies(options, deps)
}

func validateDevelopmentHTTP(cfg config.Config) error {
	if cfg.Environment != "development" || cfg.DatabaseDriver != "sqlite" ||
		cfg.DatabaseURL != "" || cfg.DatabaseDSN != "" || cfg.DatabaseMigrationDSN != "" {
		return errors.New("in-process HTTP requires development and local SQLite")
	}
	listeners := runtimeHTTPListeners(cfg)
	if cfg.HTTPUnifiedListener || len(listeners) != 1 || listeners[0].group != runtimehttp.ListenerRouteGroupPublic {
		return errors.New("in-process HTTP requires only the public listener")
	}
	return nil
}
