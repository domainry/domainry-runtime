package model

import (
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

// Reference names a single revision. The empty reference is create-only.
type Reference struct {
	TimerID  string `json:"timer_id"`
	Revision int    `json:"revision"`
}

type ProjectTimer struct {
	ProjectKey string
	Tenant     principalmodel.TenantID
	ObjectKey  string
	RecordID   string
	Grant      definitionmodel.RecordTimerCapability
}

func (t ProjectTimer) Valid() bool {
	return t.Tenant.Valid() && t.ProjectKey != "" && t.ObjectKey != "" && t.RecordID != "" && t.Grant.Purpose != "" && t.Grant.TargetAction != ""
}

type Change struct {
	OperationID string
	Timer       ProjectTimer
	Expected    Reference
	DueAt       time.Time
}

// Dispatch is trusted worker evidence, never part of an Action payload.
type Dispatch struct {
	TimerID string
	Owner   string
	Token   int
}
