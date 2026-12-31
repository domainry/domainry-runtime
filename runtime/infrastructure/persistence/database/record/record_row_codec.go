package record

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	recordschema "github.com/domainry/domainry-orm/recordschema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

type recordRows interface {
	Columns() ([]string, error)
	Next() bool
	Scan(...any) error
	Err() error
}

func recordsFromRows(profile persistencedriver.EngineProfile, object definitionmodel.ObjectSchema, rows recordRows, sortFields ...string) ([]recordmodel.Record, error) {
	cursorColumns := make(map[string]string, len(sortFields))
	for _, field := range sortFields {
		cursorColumns[field] = field
	}
	return recordsFromRowsWithCursorColumns(profile, object, rows, cursorColumns)
}

func recordsFromRowsWithCursorColumns(profile persistencedriver.EngineProfile, object definitionmodel.ObjectSchema, rows recordRows, cursorColumns map[string]string) ([]recordmodel.Record, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("inspect rows: %w", err)
	}
	fields := map[string]definitionmodel.FieldSchema{}
	for _, field := range object.Fields {
		fields[field.Key] = field
	}
	records := []recordmodel.Record{}
	for rows.Next() {
		values := make([]any, len(columns))
		scans := make([]any, len(columns))
		for i := range values {
			scans[i] = &values[i]
		}
		if err := rows.Scan(scans...); err != nil {
			return nil, fmt.Errorf("scan record: %w", err)
		}
		record := recordmodel.Record{Data: map[string]any{}}
		for i, column := range columns {
			cursorField, isCursorColumn := cursorColumns[column]
			field := fields[column]
			if isCursorColumn {
				field = fields[cursorField]
			}
			var value any
			if object.LedgerPolicy != nil && field.Key == "amount" {
				value, err = decodeLedgerAmount(profile, field, values[i])
				if err != nil {
					return nil, err
				}
			} else {
				value = normalizeDBValue(profile, field, values[i])
			}
			if isCursorColumn {
				if record.QuerySortValues == nil {
					record.QuerySortValues = map[string]any{}
				}
				if values[i] == nil {
					record.QuerySortValues[cursorField] = nil
				} else if cursorField == recordmodel.IDField {
					physicalID, parseErr := recordIDValue(value)
					if parseErr != nil {
						return nil, fmt.Errorf("decode %s id cursor: %w", object.Key, parseErr)
					}
					record.QuerySortValues[cursorField] = physicalID
				} else {
					record.QuerySortValues[cursorField] = value
				}
				continue
			}
			switch column {
			case "id":
				physicalID, parseErr := recordIDValue(value)
				if parseErr != nil {
					return nil, fmt.Errorf("decode %s id: %w", object.Key, parseErr)
				}
				record.ID = physicalID
			case recordschema.EntityIDColumn(object.Key):
				record.RecordID = fmt.Sprint(value)
			case "created_at":
				record.CreatedAt = recordTimestampValue(value)
			case "updated_at":
				record.UpdatedAt = recordTimestampValue(value)
			case "tenant_id":
				record.TenantID = recordStringValue(value)
			case "deleted":
				record.Deleted = recordDeletedValue(value)
			case "ext_info":
				record.ExtInfo = recordExtInfoValue(value)
			case "create_by":
				record.CreateBy = recordStringValue(value)
			case "update_by":
				record.UpdateBy = recordStringValue(value)
			case "owner_user_id":
				record.OwnerUserID = recordStringValue(value)
			case "owner_org_id":
				record.OwnerOrgID = recordStringValue(value)
			default:
				// An empty (or whitespace-only) string is stored data. Only SQL
				// NULL follows the existing omitted-null projection convention.
				if value != nil {
					record.Data[column] = value
				}
			}
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read records: %w", err)
	}
	return records, nil
}

func recordIDValue(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case int:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unsupported value %T", value)
	}
}

func recordStringValue(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func recordTimestampValue(value any) string {
	return timevalue.String(value)
}

func recordTimestampDBValue(_ persistencedriver.EngineProfile, value string) any {
	return timevalue.Millis(value)
}

func recordDeletedValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		text := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
		return text == "1" || text == "true" || text == "yes" || text == "on"
	}
}

func recordExtInfoValue(value any) map[string]any {
	if value == nil {
		return nil
	}
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	var result map[string]any
	if json.Unmarshal([]byte(fmt.Sprint(value)), &result) != nil || len(result) == 0 {
		return nil
	}
	return result
}

func recordExtInfoDBValue(value map[string]any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode record ext_info: %w", err)
	}
	return string(encoded), nil
}

func dbValue(value any) any {
	switch typed := value.(type) {
	case float32:
		return float64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	default:
		return value
	}
}

func dbFieldValue(profile persistencedriver.EngineProfile, field definitionmodel.FieldSchema, value any) any {
	if strings.TrimSpace(field.Type) == "datetime" {
		return timevalue.Millis(value)
	}
	if kind := strings.TrimSpace(field.Type); kind == recordmodel.RecordFileFieldType || kind == recordmodel.RecordFileListFieldType {
		encoded, err := recordmodel.RecordEncodeFileFieldValue(field, value)
		if err == nil {
			return encoded
		}
		return value
	}
	if recordmodel.RecordIsStructuredFieldType(field.Type) {
		encoded, err := recordmodel.RecordEncodeStructuredFieldValue(field, value)
		if err == nil {
			return encoded
		}
		return value
	}
	if strings.TrimSpace(field.Type) != "currency" && strings.TrimSpace(field.Type) != "percent" {
		return dbValue(value)
	}
	config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
	if err != nil {
		return value
	}
	normalized, err := recordmodel.RecordNormalizeDecimal(value, config)
	if err != nil {
		return value
	}
	if !profile.OrderedDecimalTextStorage() {
		return normalized
	}
	encoded, err := recordmodel.RecordEncodeSQLiteDecimal(normalized, config)
	if err != nil {
		return value
	}
	return encoded
}

func normalizeDBValue(profile persistencedriver.EngineProfile, field definitionmodel.FieldSchema, value any) any {
	switch typed := value.(type) {
	case []byte:
		value = string(typed)
	default:
		value = typed
	}
	switch field.Type {
	case recordmodel.RecordFileFieldType, recordmodel.RecordFileListFieldType:
		decoded, err := recordmodel.RecordDecodeFileFieldValue(field, value)
		if err == nil {
			return decoded
		}
		return value
	case recordmodel.RecordMultiSelectFieldType, recordmodel.RecordJSONFieldType:
		decoded, err := recordmodel.RecordDecodeStructuredFieldValue(field, value)
		if err == nil {
			return decoded
		}
		return value
	case "boolean":
		switch typed := value.(type) {
		case bool:
			return typed
		case int64:
			return typed != 0
		case int:
			return typed != 0
		case float64:
			return typed != 0
		case string:
			text := strings.TrimSpace(strings.ToLower(typed))
			return text == "true" || text == "1" || text == "yes" || text == "on"
		default:
			return value
		}
	case "datetime":
		return timevalue.String(value)
	case "currency", "percent":
		config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
		if err != nil {
			return value
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if profile.OrderedDecimalTextStorage() {
			if decoded, err := recordmodel.RecordDecodeSQLiteDecimal(text, config); err == nil {
				return decoded
			}
		}
		if normalized, err := recordmodel.RecordNormalizeDecimal(text, config); err == nil {
			return normalized
		}
		return value
	case "integer":
		switch typed := value.(type) {
		case int64:
			return typed
		case int:
			return int64(typed)
		case float64:
			return int64(typed)
		case string:
			var integer int64
			if _, err := fmt.Sscan(strings.TrimSpace(typed), &integer); err == nil {
				return integer
			}
			return typed
		default:
			return value
		}
	case "number":
		switch typed := value.(type) {
		case int64:
			return float64(typed)
		case int:
			return float64(typed)
		case float32:
			return float64(typed)
		case string:
			var number float64
			if _, err := fmt.Sscan(typed, &number); err == nil {
				return number
			}
			return typed
		default:
			return value
		}
	default:
		return value
	}
}

// NormalizeRecordDatabaseValue is shared by persistence adapters that read
// Runtime object columns without going through RecordStore row scanning.
func NormalizeRecordDatabaseValue(profile persistencedriver.EngineProfile, field definitionmodel.FieldSchema, value any) any {
	return normalizeDBValue(profile, field, value)
}

// RecordDatabaseFieldValue encodes a normalized field value for the active
// database representation, including SQLite exact-decimal text ordering.
func RecordDatabaseFieldValue(profile persistencedriver.EngineProfile, field definitionmodel.FieldSchema, value any) any {
	return dbFieldValue(profile, field, value)
}
