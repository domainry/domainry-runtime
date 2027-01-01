package sqlite

import (
	"errors"

	modernsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// IsBusy recognizes SQLITE_BUSY and its extended codes through SDK wrappers.
// A business or remote error message alone cannot trigger a write retry.
func IsBusy(err error) bool {
	var driverError *modernsqlite.Error
	return errors.As(err, &driverError) && driverError.Code()&0xff == sqlite3.SQLITE_BUSY
}
