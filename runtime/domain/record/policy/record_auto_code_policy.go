package policy

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"strings"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// GeneratedCodeValue derives a display identifier from the entire record ID.
// Uniqueness is enforced by the tenant-scoped index. No clock, random source
// or sequence is consulted when a prepared mutation is retried.
func GeneratedCodeValue(rule definitionmodel.GeneratedCode, recordID string, created time.Time) (string, error) {
	if !rule.Enabled() || strings.TrimSpace(recordID) == "" || created.IsZero() || rule.TimeZone == "" || rule.TimeZone == "Local" {
		return "", fmt.Errorf("generated code requires a prefix, record ID, creation instant and project time zone")
	}
	location, err := time.LoadLocation(rule.TimeZone)
	if err != nil {
		return "", fmt.Errorf("generated code time zone: %w", err)
	}
	sum := sha256.Sum256([]byte(recordID))
	suffix := base32.StdEncoding.EncodeToString(sum[:10])
	return rule.Prefix + "-" + created.In(location).Format("20060102") + "-" + suffix, nil
}

// RecordGenerateCodes writes only the candidate. Keep a separate snapshot
// so pipeline defaults and before-automation cannot override these values.
func RecordGenerateCodes(object definitionmodel.ObjectSchema, data map[string]any, id string, created time.Time) (map[string]string, error) {
	var expected map[string]string
	for _, field := range object.Fields {
		if !field.GeneratedCode.Enabled() {
			continue
		}
		if data == nil {
			return nil, fmt.Errorf("generated code requires a writable candidate")
		}
		value, err := GeneratedCodeValue(field.GeneratedCode, id, created)
		if err != nil {
			return nil, err
		}
		if expected == nil {
			expected = make(map[string]string)
		}
		expected[field.Key] = value
		data[field.Key] = value
	}
	return expected, nil
}
