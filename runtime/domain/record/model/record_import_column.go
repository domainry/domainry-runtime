package recordmodel

import (
	"strings"
	"unicode"
)

// NormalizeImportColumn is shared by project checks and import execution.
func NormalizeImportColumn(header string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, header)
}
