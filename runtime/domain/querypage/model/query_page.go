package model

import (
	"fmt"
	"strings"
)

type Mode string

const (
	ModeOffset Mode = "offset"
	ModeCursor Mode = "cursor"
)

// Request makes numbered and cursor traversal mutually exclusive. Callers
// choose one mode; storage must never infer cursor semantics from a page
// number or silently reinterpret a cursor request as OFFSET pagination.
type Request struct {
	Offset *OffsetRequest `json:"offset,omitempty"`
	Cursor *CursorRequest `json:"cursor,omitempty"`
}

type OffsetRequest struct {
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

type CursorRequest struct {
	Value        string `json:"value,omitempty"`
	PageSize     int    `json:"page_size"`
	IncludeTotal bool   `json:"include_total,omitempty"`
}

func Offset(page, pageSize int) Request {
	return Request{Offset: &OffsetRequest{Page: page, PageSize: pageSize}}
}

func Cursor(value string, pageSize int, includeTotal bool) Request {
	return Request{Cursor: &CursorRequest{Value: strings.TrimSpace(value), PageSize: pageSize, IncludeTotal: includeTotal}}
}

func (r Request) Validate() error {
	if (r.Offset == nil) == (r.Cursor == nil) {
		return fmt.Errorf("exactly one pagination mode is required")
	}
	if r.Offset != nil {
		if r.Offset.Page < 1 || r.Offset.PageSize < 1 {
			return fmt.Errorf("offset pagination requires positive page and page_size")
		}
		return nil
	}
	if r.Cursor.PageSize < 1 {
		return fmt.Errorf("cursor pagination requires positive page_size")
	}
	return nil
}

func (r Request) Mode() Mode {
	if r.Cursor != nil {
		return ModeCursor
	}
	if r.Offset != nil {
		return ModeOffset
	}
	return ""
}

func (r Request) PageSize() int {
	if r.Offset != nil {
		return r.Offset.PageSize
	}
	if r.Cursor != nil {
		return r.Cursor.PageSize
	}
	return 0
}

func (r Request) Number() int {
	if r.Offset != nil {
		return r.Offset.Page
	}
	return 1
}

func (r Request) CursorValue() string {
	if r.Cursor == nil {
		return ""
	}
	return strings.TrimSpace(r.Cursor.Value)
}

func (r Request) WantsTotal() bool {
	return r.Offset != nil || r.Cursor != nil && r.Cursor.IncludeTotal
}

type PageInfo struct {
	Offset *OffsetPageInfo `json:"offset,omitempty"`
	Cursor *CursorPageInfo `json:"cursor,omitempty"`
}

type OffsetPageInfo struct {
	Page     int  `json:"page"`
	PageSize int  `json:"page_size"`
	Total    int  `json:"total"`
	HasNext  bool `json:"has_next"`
}

type CursorPageInfo struct {
	PageSize   int    `json:"page_size"`
	HasNext    bool   `json:"has_next"`
	NextCursor string `json:"next_cursor,omitempty"`
	Total      *int   `json:"total,omitempty"`
}

func (p PageInfo) Mode() Mode {
	if p.Cursor != nil {
		return ModeCursor
	}
	if p.Offset != nil {
		return ModeOffset
	}
	return ""
}

func (p PageInfo) HasNext() bool {
	if p.Offset != nil {
		return p.Offset.HasNext
	}
	return p.Cursor != nil && p.Cursor.HasNext
}

// Sort is the storage-neutral ordering contract used by cursor pagination.
// Every cursor owner must append a stable unique tie-breaker before encoding.
type Sort struct {
	Field     string `json:"field"`
	Direction string `json:"direction"`
}

// Predicate is the storage-neutral lexicographic boundary generated from a
// cursor. Record and ObjectQuery adapters translate it into their own ASTs.
type Predicate struct {
	Operator string      `json:"operator"`
	Field    string      `json:"field,omitempty"`
	Value    any         `json:"value,omitempty"`
	Children []Predicate `json:"children,omitempty"`
}
