package publicationhandoff

import (
	"context"
	"database/sql"
	"strings"

	"github.com/domainry/domainry-orm/query"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
)

// GetInvocationHandoff reads only the committed Runtime receipt. A duplicate
// response reference is ambiguous even when one row belongs to the caller.
func (s PublicationStore) GetInvocationHandoff(ctx context.Context, tenant, id string) (publicationmodel.Message, bool, error) {
	tenant, err := publicationTenantID(tenant)
	if err != nil || strings.TrimSpace(id) == "" {
		return publicationmodel.Message{}, false, err
	}
	stmt, args, err := query.NewTenantSelectBuilder(s.store.SQLRenderer, "_publication_outbox", tenant).
		Columns("message_id", "created_by", "connector_key", "connection_key", "operation", "request_ref", "response_ref", "status").
		Where(publicationPredicate(query.And(query.Equal("response_ref", id), query.Equal("status", "accepted")))).Limit(2).Build()
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	rows, err := s.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	defer rows.Close()
	var m publicationmodel.Message
	if !rows.Next() {
		return m, false, rows.Err()
	}
	var connection, ref sql.NullString
	if err = rows.Scan(&m.MessageID, &m.CreatedBy, &m.ConnectorKey, &connection, &m.Operation, &ref, &m.ResponseRef, &m.Status); err != nil {
		return publicationmodel.Message{}, false, err
	}
	if rows.Next() || rows.Err() != nil {
		return publicationmodel.Message{}, false, rows.Err()
	}
	m.ConnectionKey, m.RequestRef, m.TenantID = connection.String, ref.String, tenant
	return m, true, nil
}
