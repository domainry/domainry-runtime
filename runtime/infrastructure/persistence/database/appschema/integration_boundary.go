package appschema

import (
	"context"
	"encoding/hex"
	"fmt"
	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

// PinIntegrationBoundary uses a single conditional write. Concurrent starts may
// agree on an identity, but an existing installation can never change it.
func (r ApplicationSchemaStore) PinIntegrationBoundary(ctx context.Context, scope principalmodel.SystemScope, digest string) error {
	if err := requireMetadataInstallationScope(scope); err != nil {
		return err
	}
	if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != 32 {
		return fmt.Errorf("invalid Integration boundary digest")
	}
	const column = "integration_boundary_hash"
	current := query.Equal("state_key", "current")
	stmt, args, err := query.NewSelectBuilder(r.store.SQLRenderer, "_project_model_state").Columns(column).Where(current).Build()
	if err != nil {
		return err
	}
	var actual string
	read := func() error { return r.database().QueryRowContext(ctx, stmt, args...).Scan(&actual) }
	if err = read(); err != nil {
		return err
	}
	if actual == "" {
		update, values, err := query.NewUpdateBuilder(r.store.SQLRenderer, "_project_model_state").Set(column, digest).Where(query.And(current, query.Equal(column, ""))).Build()
		if err != nil {
			return err
		}
		if _, err = r.database().ExecContext(ctx, update, values...); err != nil {
			return err
		}
		if err = read(); err != nil {
			return err
		}
	}
	if actual != digest {
		return fmt.Errorf("Runtime Integration boundary changed: use a separate installation database")
	}
	return nil
}
