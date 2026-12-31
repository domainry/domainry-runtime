package action

import (
	"context"
	"fmt"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func (e *businessActionExecution) AllocateBusinessNumber(ctx context.Context, _ runtimeext.BusinessNumberRequest) (runtimeext.BusinessNumberResult, error) {
	if e == nil || e.businessNumber.grant == nil || e.businessNumber.called {
		return runtimeext.BusinessNumberResult{}, apperror.New(apperror.KindForbidden, "backend.business_number.denied", nil, nil)
	}
	e.businessNumber.called = true
	if e.dependencies.AllocateBusinessNumber == nil {
		return runtimeext.BusinessNumberResult{}, missingExecutorPort("business_number")
	}
	ctx, err := e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return runtimeext.BusinessNumberResult{}, err
	}
	periodKey, err := businessNumberPeriodKey(time.Now(), e.applicationTimeZone, e.businessNumber.grant.Period)
	if err != nil {
		return runtimeext.BusinessNumberResult{}, err
	}
	return e.dependencies.AllocateBusinessNumber(ctx, runtimeext.BusinessNumberAllocation{
		TenantID: e.tenant.ID, ApplicationKey: e.dependencies.ApplicationKey, ObjectKey: e.action.ObjectKey,
		Prefix: e.businessNumber.grant.Prefix, Period: periodKey, Width: e.businessNumber.grant.Width,
	})
}

func businessNumberPeriodKey(now time.Time, location, period string) (string, error) {
	zone, err := time.LoadLocation(location)
	if err != nil {
		return "", apperror.New(apperror.KindInternal, "backend.business_number.timezone_invalid", err, nil)
	}
	value := now.In(zone)
	switch period {
	case runtimeext.BusinessNumberPeriodDay:
		return value.Format("20060102"), nil
	case runtimeext.BusinessNumberPeriodMonth:
		return value.Format("200601"), nil
	case runtimeext.BusinessNumberPeriodYear:
		return value.Format("2006"), nil
	case runtimeext.BusinessNumberPeriodAll:
		return "all", nil
	default:
		return "", apperror.New(apperror.KindInternal, "backend.business_number.period_invalid", fmt.Errorf("period=%q", period), nil)
	}
}
