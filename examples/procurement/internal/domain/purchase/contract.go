package purchase

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ContractObject        = "purchase_contract"
	PublishContractAction = "purchase_contract.publish"
	ContractAtAction      = "purchase_contract.as_of"
	ContractDraftAction   = "purchase.open_contract_draft"
)

var (
	ErrInvalidContract  = errors.New("invalid contract identity, terms or validity interval")
	ErrInvalidInstant   = errors.New("expected an RFC 3339 instant with millisecond precision or coarser")
	ErrNoContract       = errors.New("no accessible contract effective at the requested time")
	ErrContractSnapshot = errors.New("inconsistent effective contract selection")
)

// Go's RFC3339 parser accepts a comma, noncanonical offsets and extra
// fractional digits. Require a zone and reject lossy inputs before parsing.
var contractTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func ContractInstant(raw string) (time.Time, error) {
	if !contractTimestamp.MatchString(raw) {
		return time.Time{}, ErrInvalidInstant
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || t.IsZero() || t.Nanosecond()%int(time.Millisecond) != 0 {
		return time.Time{}, ErrInvalidInstant
	}
	utc := t.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return time.Time{}, ErrInvalidInstant
	}
	return utc, nil
}

type ContractKey struct {
	Supplier string
	Number   string
}

func (k ContractKey) valid() bool {
	return validSupplier(k.Supplier) && k.validNumber()
}

func (k ContractKey) validNumber() bool {
	return k.Number != "" && k.Number == strings.TrimSpace(k.Number) && utf8.RuneCountInString(k.Number) <= 64
}

func NewContractKey(supplier, number string) (ContractKey, error) {
	key := ContractKey{Supplier: strings.TrimSpace(supplier), Number: number}
	if !key.valid() {
		return ContractKey{}, ErrInvalidContract
	}
	return key, nil
}

// A published edition is append-only. Edition labels identify versions
// within one supplier and contract number, not their chronological order.
type ContractVersion struct {
	ID      string
	Key     ContractKey
	Edition string
	From    time.Time
	Until   time.Time
}

func NewContractVersion(key ContractKey, edition, from, until string) (ContractVersion, error) {
	if !key.valid() || edition == "" || edition != strings.TrimSpace(edition) || utf8.RuneCountInString(edition) > 40 {
		return ContractVersion{}, ErrInvalidContract
	}
	start, err := ContractInstant(from)
	if err != nil {
		return ContractVersion{}, err
	}
	end, err := ContractInstant(until)
	if err != nil {
		return ContractVersion{}, err
	}
	if !start.Before(end) {
		return ContractVersion{}, ErrInvalidContract
	}
	return ContractVersion{Key: key, Edition: edition, From: start, Until: end}, nil
}

type ContractSelection struct {
	Key ContractKey
	At  time.Time
}

func SelectContract(supplier, number, at string) (ContractSelection, error) {
	key, err := NewContractKey(supplier, number)
	if err != nil {
		return ContractSelection{}, err
	}
	instant, err := ContractInstant(at)
	if err != nil {
		return ContractSelection{}, err
	}
	return ContractSelection{Key: key, At: instant}, nil
}

// Select on [from, until). Only the version starting at a shared
// boundary is applicable.
func (s ContractSelection) Matches(v ContractVersion) bool {
	return v.ID != "" && v.Key == s.Key && v.effectiveAt(s.At)
}

func (v ContractVersion) effectiveAt(instant time.Time) bool {
	return !instant.Before(v.From) && instant.Before(v.Until)
}

type ContractReference struct {
	ID         string
	DeliveryAt time.Time
}

func (p Plan) WithContract(s ContractSelection, v ContractVersion) (Plan, error) {
	if p.Header.ID != "" || p.Header.Supplier != s.Key.Supplier || !s.Matches(v) {
		return Plan{}, ErrContractSnapshot
	}
	p.Header.Contract = ContractReference{ID: v.ID, DeliveryAt: s.At}
	return p, nil
}
