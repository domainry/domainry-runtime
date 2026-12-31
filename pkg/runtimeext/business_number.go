package runtimeext

import (
	"context"
	"regexp"
	"strings"
)

const (
	BusinessNumberPeriodDay   = "day"
	BusinessNumberPeriodMonth = "month"
	BusinessNumberPeriodYear  = "year"
	BusinessNumberPeriodAll   = "all"
)

// BusinessNumberCapability fixes the sequence namespace and formatting at
// Handler registration time. The project cannot choose another tenant,
// application, object or prefix at invocation time.
type BusinessNumberCapability struct {
	Prefix string `json:"prefix"`
	Period string `json:"period"`
	Width  int    `json:"width"`
}

// BusinessNumberRequest is intentionally empty. The scope comes entirely
// from the registered Handler descriptor and the current Runtime execution.
type BusinessNumberRequest struct{}

// BusinessNumberResult is returned after a number has been staged in the
// Action transaction. Value is durable only if the surrounding Action commits.
type BusinessNumberResult struct {
	Value    string `json:"value"`
	Sequence int64  `json:"sequence"`
	Period   string `json:"period"`
}

// BusinessNumberAllocation is the Runtime-to-persistence port. Project code
// never constructs this value directly.
type BusinessNumberAllocation struct {
	TenantID       string
	ApplicationKey string
	ObjectKey      string
	Prefix         string
	Period         string
	Width          int
}

// AllocateBusinessNumber reserves the next number in the Handler's declared
// namespace inside the current Action transaction.
func AllocateBusinessNumber(ctx context.Context, execution ActionExecution, request BusinessNumberRequest) (BusinessNumberResult, error) {
	if owner, ok := execution.(interface {
		AllocateBusinessNumber(context.Context, BusinessNumberRequest) (BusinessNumberResult, error)
	}); ok {
		return owner.AllocateBusinessNumber(ctx, request)
	}
	return BusinessNumberResult{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.business_number.unavailable", Message: "Business number allocation is unavailable"}
}

var businessNumberPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

func (c BusinessNumberCapability) Valid() bool {
	if !businessNumberPrefixPattern.MatchString(strings.TrimSpace(c.Prefix)) || c.Width < 1 || c.Width > 18 {
		return false
	}
	switch strings.TrimSpace(c.Period) {
	case BusinessNumberPeriodDay, BusinessNumberPeriodMonth, BusinessNumberPeriodYear, BusinessNumberPeriodAll:
		return true
	default:
		return false
	}
}

func (c BusinessNumberCapability) normalized() BusinessNumberCapability {
	c.Prefix = strings.TrimSpace(c.Prefix)
	c.Period = strings.TrimSpace(c.Period)
	return c
}

func (d HandlerDescriptor) validBusinessNumber() bool {
	if d.BusinessNumber == nil {
		return true
	}
	g := d.BusinessNumber.normalized()
	if d.ObjectKey == "" || !strings.HasPrefix(strings.TrimSpace(d.ActionKey), strings.TrimSpace(d.ObjectKey)+".") || !g.Valid() {
		return false
	}
	for _, capability := range d.ObjectCapabilities {
		if strings.TrimSpace(capability.ObjectKey) != strings.TrimSpace(d.ObjectKey) {
			continue
		}
		for _, operation := range capability.Operations {
			switch strings.TrimSpace(operation) {
			case ObjectCapabilityCreate, ObjectCapabilityUpdate, ObjectCapabilityConditionalUpdate:
				return true
			}
		}
	}
	return false
}
