package action

import (
	"fmt"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
)

func (t *actionExecutionTransaction) OpenLedger(stream recordmodel.LedgerStream) (*recordservice.Ledger, error) {
	if t == nil || t.executor == nil || t.done {
		return nil, fmt.Errorf("ledger requires an active Action transaction")
	}
	return t.owner.store.BindLedger(stream, recordpersistence.NewLedgerJournal(t.owner.store, t.executor, stream))
}
