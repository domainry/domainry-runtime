package recordmodel

import "strings"

// RecordFileMediaExtension is the host media allowlist shared by multipart
// uploads, project Actions and persisted references. A project can narrow it.
func RecordFileMediaExtension(mediaType string) (string, bool) {
	ext, ok := allowedUploadContentTypes[strings.ToLower(strings.TrimSpace(mediaType))]
	return ext, ok
}

var allowedUploadContentTypes = map[string]string{
	"application/json":         ".json",
	"application/pdf":          ".pdf",
	"application/zip":          ".zip",
	"image/gif":                ".gif",
	"image/jpeg":               ".jpg",
	"image/png":                ".png",
	"image/webp":               ".webp",
	"text/csv":                 ".csv",
	"text/plain":               ".txt",
	"application/octet-stream": ".bin",
	"application/vnd.ms-excel": ".xls",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       ".xlsx",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx",
}
