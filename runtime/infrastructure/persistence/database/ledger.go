package database

import (
	"time"

	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
)

// BindLedger keeps the host signing key out of project code, operation payloads
// and persistence journal parameters.
func (s *RuntimeStore) BindLedger(stream recordmodel.LedgerStream, journal recordcontract.LedgerJournal) (*recordservice.Ledger, error) {
	return recordservice.NewLedger(stream, journal, []byte(s.config.LedgerSigningKey), time.Now)
}
