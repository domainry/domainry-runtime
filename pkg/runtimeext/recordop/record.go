// Package recordop adapts a project's typed operations to the record subset
// of runtimeext. Use it inside runtimebindings, never as a domain interface.
// Operations keep the caller's context, execution, grants and transaction.
package recordop

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

var (
	ErrInvalidRequest = errors.New("recordop: invalid record operation")
	ErrInvalidResult  = errors.New("recordop: incomplete or mismatched record result")
)

// Reader and Writer are separate so read projections cannot stage mutations.
type Reader interface {
	QueryRecords(context.Context, runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error)
}

type Writer interface {
	ApplyRecordMutation(context.Context, runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error)
}

func validKey(value string) bool {
	return value != "" && value == strings.TrimSpace(value)
}

// GetForUpdate checks the exact target before invoking the project decoder.
// An execution error (including a denial) is returned without translation.
func GetForUpdate[T any](ctx context.Context, reader Reader, object, id string, decode func(runtimeext.Record) (T, error)) (T, error) {
	var zero T
	if reader == nil || decode == nil || !validKey(object) || !validKey(id) {
		return zero, ErrInvalidRequest
	}
	result, err := reader.QueryRecords(ctx, runtimeext.RecordQuery{Operation: runtimeext.QueryGetForUpdate, ObjectKey: object, RecordID: id})
	if err != nil {
		return zero, err
	}
	if len(result.Records) != 1 || result.NextCursor != "" || result.Records[0].ObjectKey != object || result.Records[0].ID != id {
		return zero, ErrInvalidResult
	}
	return decode(result.Records[0])
}

// Create stages one record and returns the ID assigned by Runtime.
func Create(ctx context.Context, writer Writer, object string, fields map[string]any) (string, error) {
	return stage(ctx, writer, runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: object, Fields: fields})
}

// Guard describes the conditions on one target. ExpectedVersion tests
// the model's version field. Use Predicates for a project-specific revision.
type Guard struct {
	ExpectedVersion *int64
	Predicates      []runtimeext.Predicate
}

// UpdateIf never falls back to an unconditional write or retries a conflict.
func UpdateIf(ctx context.Context, writer Writer, object, id string, fields map[string]any, guard Guard) error {
	if !validKey(id) || guard.ExpectedVersion == nil && len(guard.Predicates) == 0 {
		return ErrInvalidRequest
	}
	m := runtimeext.RecordMutation{Operation: runtimeext.MutationConditionalUpdate, ObjectKey: object, RecordID: id, Fields: fields, Predicates: slices.Clone(guard.Predicates)}
	if guard.ExpectedVersion != nil {
		v := *guard.ExpectedVersion
		if v <= 0 {
			return ErrInvalidRequest
		}
		m.ExpectedVersion = &v
	}
	_, err := stage(ctx, writer, m)
	return err
}

func stage(ctx context.Context, writer Writer, m runtimeext.RecordMutation) (string, error) {
	if writer == nil || !validKey(m.ObjectKey) || len(m.Fields) == 0 || !m.Valid() {
		return "", ErrInvalidRequest
	}
	for field := range m.Fields {
		if !validKey(field) {
			return "", ErrInvalidRequest
		}
	}
	m.Fields = maps.Clone(m.Fields)
	out, err := writer.ApplyRecordMutation(ctx, m)
	if err != nil {
		return "", err
	}
	r := out.Record
	if !out.Applied || !validKey(r.ID) || r.ObjectKey != m.ObjectKey || m.RecordID != "" && r.ID != m.RecordID {
		return "", ErrInvalidResult
	}
	return r.ID, nil
}

// Integer only accepts exact JSON-safe integers. The domain owns signs,
// units, minimums, maxima and the meaning of a missing field.
func Integer(value any) (int64, bool) {
	const limit = 1<<53 - 1
	var n int64
	switch v := value.(type) {
	case int:
		n = int64(v)
	case int64:
		n = v
	case float64:
		if !(v >= -limit && v <= limit && v == math.Trunc(v)) {
			return 0, false
		}
		n = int64(v)
	case json.Number:
		var err error
		n, err = v.Int64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if n < -limit || n > limit {
		return 0, false
	}
	return n, true
}
