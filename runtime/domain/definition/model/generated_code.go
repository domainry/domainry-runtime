package definitionmodel

// GeneratedCode is a value in the immutable field definition. The time zone
// comes from the project, never from a client creating a record.
type GeneratedCode struct {
	Prefix   string `json:"prefix"`
	TimeZone string `json:"time_zone"`
}

func (c GeneratedCode) Enabled() bool { return c.Prefix != "" }

// Length includes two separators, a calendar date and a 16-symbol ID suffix.
func (c GeneratedCode) Length() int { return len(c.Prefix) + 2 + 8 + 16 }
