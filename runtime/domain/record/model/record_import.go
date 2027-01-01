package recordmodel

type RecordImportRowIssue struct {
	Field    string            `json:"field,omitempty"`
	Message  string            `json:"message"`
	Code     string            `json:"code,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	Severity string            `json:"severity"`
}

type RecordImportPreviewRow struct {
	// Only the in-memory apply pass consumes these. Do not echo translated
	// content into a preview, error file or idempotency receipt.
	Translations RecordTranslations     `json:"-"`
	Row          int                    `json:"row"`
	Data         map[string]any         `json:"data"`
	RawValues    map[string]string      `json:"raw_values,omitempty"`
	Issues       []RecordImportRowIssue `json:"issues"`
	ErrorSummary string                 `json:"error_summary,omitempty"`
	Valid        bool                   `json:"valid"`
	Duplicate    bool                   `json:"duplicate"`
}

// FailedConversion distinguishes a rejected input from an omitted or empty
// cell. The original field diagnostic should survive required-field checks.
func (row RecordImportPreviewRow) FailedConversion(field string) bool {
	if _, converted := row.Data[field]; converted || row.RawValues[field] == "" {
		return false
	}
	for _, issue := range row.Issues {
		if issue.Field == field && issue.Severity == "error" {
			return true
		}
	}
	return false
}

type RecordImportPreview struct {
	ObjectKey     string                   `json:"object_key"`
	Rows          []RecordImportPreviewRow `json:"rows"`
	ErrorRows     []RecordImportPreviewRow `json:"error_rows,omitempty"`
	ValidRows     int                      `json:"valid_rows"`
	InvalidRows   int                      `json:"invalid_rows"`
	DuplicateRows int                      `json:"duplicate_rows"`
	CanApply      bool                     `json:"can_apply"`
}

type RecordImportApplyResult struct {
	ObjectKey string              `json:"object_key"`
	Created   int                 `json:"created"`
	Skipped   int                 `json:"skipped"`
	Preview   RecordImportPreview `json:"preview"`
}
