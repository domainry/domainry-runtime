package projectmodel

import (
	"fmt"
	"regexp"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// GeneratedCode has no user-selectable clock, counter, expression or ID source.
type GeneratedCode struct {
	Prefix string `json:"prefix"`
}

var codePrefix = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,11}$`)

func (g GeneratedCode) compile(f Field) (definitionmodel.GeneratedCode, error) {
	var code definitionmodel.GeneratedCode
	if f.Type != "text" || !f.Required || !f.Unique || len(f.Default) != 0 {
		return code, fmt.Errorf("generated_code requires required unique text without a default")
	}
	if !codePrefix.MatchString(g.Prefix) {
		return code, fmt.Errorf("generated_code prefix must be 1 to 12 uppercase ASCII letters or digits starting with a letter")
	}
	if f.Validation.Pattern != "" || f.LifecycleSubjectIdentity || f.LifecycleSubjectRelation || f.LifecycleSubjectFile {
		return code, fmt.Errorf("generated_code cannot use a pattern or subject binding")
	}
	code.Prefix = g.Prefix
	if f.Validation.MinLength > code.Length() || f.Validation.MaxLength != 0 && f.Validation.MaxLength < code.Length() {
		return definitionmodel.GeneratedCode{}, fmt.Errorf("generated_code requires space for exactly %d characters", code.Length())
	}
	return code, nil
}
