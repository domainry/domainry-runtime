package model

import (
	"time"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
)

type SourceDefinition struct {
	Key   string
	Query querymodel.Schema
}

type Definition struct {
	Key     string
	Query   querymodel.Schema
	Plan    querymodel.Plan
	Objects map[string]definitionmodel.ObjectSchema
	Timeout time.Duration
}

type Request struct {
	Parameters map[string]any
	Pagination querypagemodel.Request
}

type Result struct {
	Rows     []map[string]any
	PageInfo querypagemodel.PageInfo
}
