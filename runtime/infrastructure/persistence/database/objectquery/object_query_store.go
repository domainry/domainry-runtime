package objectquery

import (
	"context"
	"database/sql"

	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

var _ objectquerycontract.Executor = (*SQLStore)(nil)

type SQLStore struct {
	store   *database.RuntimeStore
	beginTx func(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func NewSQLStore(store *database.RuntimeStore) *SQLStore {
	result := &SQLStore{store: store}
	if store != nil && store.DB() != nil {
		result.beginTx = store.DB().BeginTx
	}
	return result
}
