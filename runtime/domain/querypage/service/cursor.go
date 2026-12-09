package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
)

const cursorMaximumLength = 16384

type cursorEnvelope struct {
	Version   int           `json:"v"`
	Binding   string        `json:"binding"`
	Values    []cursorValue `json:"values"`
	Total     *int          `json:"total,omitempty"`
	Position  int           `json:"position,omitempty"`
	Signature string        `json:"signature"`
}

type cursorValue struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

// EncodeCursor produces an opaque continuation bound to the tenant, subject,
// query, filters and ordering supplied by binding. The HMAC is an integrity
// guard; authorization is still re-evaluated for every page.
func EncodeCursor(binding any, values []any, total *int) (string, error) {
	return EncodeCursorState(binding, CursorState{Values: values, Total: total})
}

type CursorState struct {
	Values   []any
	Total    *int
	Position int
}

func EncodeCursorState(binding any, state CursorState) (string, error) {
	if state.Position < 0 {
		return "", fmt.Errorf("query cursor position cannot be negative")
	}
	fingerprint, key, err := cursorBinding(binding)
	if err != nil {
		return "", err
	}
	envelope := cursorEnvelope{Version: 1, Binding: fingerprint, Values: make([]cursorValue, len(state.Values)), Total: state.Total, Position: state.Position}
	for index, value := range state.Values {
		envelope.Values[index], err = encodeCursorValue(value)
		if err != nil {
			return "", err
		}
	}
	envelope.Signature, err = signCursor(envelope, key)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	if len(encoded) > cursorMaximumLength {
		return "", fmt.Errorf("query cursor exceeds maximum length")
	}
	return encoded, nil
}

func DecodeCursor(raw string, binding any, expectedValues int) ([]any, *int, error) {
	state, err := DecodeCursorState(raw, binding, expectedValues)
	return state.Values, state.Total, err
}

func DecodeCursorState(raw string, binding any, expectedValues int) (CursorState, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return CursorState{}, nil
	}
	if len(raw) > cursorMaximumLength {
		return CursorState{}, fmt.Errorf("invalid query cursor")
	}
	fingerprint, key, err := cursorBinding(binding)
	if err != nil {
		return CursorState{}, err
	}
	content, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return CursorState{}, fmt.Errorf("invalid query cursor: %w", err)
	}
	var envelope cursorEnvelope
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&envelope); err != nil || decoder.Decode(new(any)) != io.EOF || envelope.Version != 1 || envelope.Binding != fingerprint || len(envelope.Values) != expectedValues || envelope.Position < 0 {
		return CursorState{}, fmt.Errorf("invalid query cursor")
	}
	want, err := signCursor(envelope, key)
	if err != nil || !hmac.Equal([]byte(envelope.Signature), []byte(want)) {
		return CursorState{}, fmt.Errorf("invalid query cursor")
	}
	values := make([]any, len(envelope.Values))
	for index, value := range envelope.Values {
		values[index], err = decodeCursorValue(value)
		if err != nil {
			return CursorState{}, fmt.Errorf("invalid query cursor: %w", err)
		}
	}
	return CursorState{Values: values, Total: envelope.Total, Position: envelope.Position}, nil
}

func cursorBinding(binding any) (string, []byte, error) {
	raw, err := json.Marshal(binding)
	if err != nil {
		return "", nil, fmt.Errorf("encode query cursor binding: %w", err)
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), digest[:], nil
}

func signCursor(envelope cursorEnvelope, key []byte) (string, error) {
	envelope.Signature = ""
	raw, err := json.Marshal(envelope)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func encodeCursorValue(value any) (cursorValue, error) {
	switch typed := value.(type) {
	case nil:
		return cursorValue{Kind: "null"}, nil
	case int64:
		return cursorValue{Kind: "integer", Value: strconv.FormatInt(typed, 10)}, nil
	case int:
		return cursorValue{Kind: "integer", Value: strconv.Itoa(typed)}, nil
	case float64:
		return cursorValue{Kind: "float", Value: strconv.FormatFloat(typed, 'g', -1, 64)}, nil
	case float32:
		return cursorValue{Kind: "float", Value: strconv.FormatFloat(float64(typed), 'g', -1, 64)}, nil
	case bool:
		return cursorValue{Kind: "boolean", Value: strconv.FormatBool(typed)}, nil
	case []byte:
		return cursorValue{Kind: "text", Value: string(typed)}, nil
	case sql.RawBytes:
		return cursorValue{Kind: "text", Value: string(typed)}, nil
	case string:
		return cursorValue{Kind: "text", Value: typed}, nil
	case time.Time:
		return cursorValue{Kind: "time", Value: typed.UTC().Format(time.RFC3339Nano)}, nil
	default:
		return cursorValue{}, fmt.Errorf("unsupported query cursor value %T", value)
	}
}

func decodeCursorValue(value cursorValue) (any, error) {
	switch value.Kind {
	case "null":
		return nil, nil
	case "integer":
		return strconv.ParseInt(value.Value, 10, 64)
	case "float":
		return strconv.ParseFloat(value.Value, 64)
	case "boolean":
		return strconv.ParseBool(value.Value)
	case "text":
		return value.Value, nil
	case "time":
		return time.Parse(time.RFC3339Nano, value.Value)
	default:
		return nil, fmt.Errorf("unknown value kind %q", value.Kind)
	}
}

// KeysetPredicate creates a NULLS LAST lexicographic boundary. Equality terms
// from earlier sort columns are repeated in every later branch.
func KeysetPredicate(sorts []querypagemodel.Sort, values []any) (*querypagemodel.Predicate, error) {
	if len(sorts) == 0 || len(sorts) != len(values) {
		return nil, fmt.Errorf("cursor value count does not match ordering")
	}
	prefix := []querypagemodel.Predicate{}
	alternatives := []querypagemodel.Predicate{}
	for index, sortRule := range sorts {
		field := strings.TrimSpace(sortRule.Field)
		if field == "" {
			return nil, fmt.Errorf("cursor ordering field is required")
		}
		value := values[index]
		if value != nil {
			operator := "gt"
			if strings.EqualFold(strings.TrimSpace(sortRule.Direction), "desc") {
				operator = "lt"
			}
			comparison := querypagemodel.Predicate{Operator: operator, Field: field, Value: value}
			comparison = querypagemodel.Predicate{Operator: "or", Children: []querypagemodel.Predicate{comparison, {Operator: "is_null", Field: field}}}
			terms := append(append([]querypagemodel.Predicate(nil), prefix...), comparison)
			alternatives = append(alternatives, logicalPredicate("and", terms))
			prefix = append(prefix, querypagemodel.Predicate{Operator: "eq", Field: field, Value: value})
		} else {
			prefix = append(prefix, querypagemodel.Predicate{Operator: "is_null", Field: field})
		}
	}
	if len(alternatives) == 0 {
		return nil, fmt.Errorf("cursor cannot advance past an all-null ordering")
	}
	result := logicalPredicate("or", alternatives)
	return &result, nil
}

func logicalPredicate(operator string, nodes []querypagemodel.Predicate) querypagemodel.Predicate {
	if len(nodes) == 1 {
		return nodes[0]
	}
	return querypagemodel.Predicate{Operator: operator, Children: nodes}
}
