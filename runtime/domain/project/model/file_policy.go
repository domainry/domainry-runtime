package projectmodel

import (
	"fmt"
	"slices"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// FilePolicy exposes field-specific limits. Scanner selection and clean
// evidence remain the responsibility of the Runtime host.
type FilePolicy struct {
	MaxSizeBytes     *int64   `json:"max_size_bytes,omitempty"`
	MaxFiles         *int     `json:"max_files,omitempty"`
	AllowedMIMETypes []string `json:"allowed_mime_types,omitempty"`
}

func (p *FilePolicy) normalize() {
	for i, value := range p.AllowedMIMETypes {
		p.AllowedMIMETypes[i] = strings.ToLower(strings.TrimSpace(value))
	}
	slices.Sort(p.AllowedMIMETypes)
}

func (p FilePolicy) compile(field Field) (map[string]any, error) {
	config := make(map[string]any)
	if p.MaxSizeBytes != nil {
		config["max_size_bytes"] = *p.MaxSizeBytes
	}
	if p.MaxFiles != nil {
		if field.Type != recordmodel.RecordFileListFieldType {
			return nil, fmt.Errorf("max_files requires file_list")
		}
		config["max_files"] = *p.MaxFiles
	}
	if p.AllowedMIMETypes != nil {
		for _, kind := range p.AllowedMIMETypes {
			if _, ok := recordmodel.RecordFileMediaExtension(kind); !ok {
				return nil, fmt.Errorf("unsupported file media type %q", kind)
			}
		}
		config["allowed_mime_types"] = slices.Clone(p.AllowedMIMETypes)
	}
	if len(config) == 0 {
		return nil, fmt.Errorf("file requires a size, media type or file count limit")
	}
	policy, err := recordmodel.RecordFileFieldPolicyFor(definitionmodel.FieldSchema{Key: field.Key, Type: field.Type, Config: config})
	if err != nil {
		return nil, err
	}
	if p.AllowedMIMETypes != nil {
		config["allowed_mime_types"] = policy.AllowedMIMETypes
	}
	return config, nil
}
