package transactionmodel

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// ParseRecordVersion accepts only exact integer tokens from a record or action.
func ParseRecordVersion(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case float64:
		// A rounded JSON revision must never authorize a different version.
		if math.Trunc(typed) != typed || math.Abs(typed) >= 1<<53 {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}
