package workcalendar

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	model "github.com/domainry/domainry-runtime/runtime/domain/businesscalendar/model"
	"github.com/domainry/domainry-runtime/runtime/domain/businesscalendar/policy"
)

// Range uses inclusive local dates, never timestamps. A nil Week selects
// Monday-Friday. Pass explicit weekdays for a different working week.
type Range struct {
	Country, Region string
	Start, End      string
	Week            []time.Weekday
	Company, Roster map[string]bool
}
type Result struct {
	Count     int
	Dates     []string
	Calendars []Calendar
}

// Count evaluates roster > company > holiday feed > working week. It returns
// no partial result if a required year has no usable calendar.
func (s *Service) Count(ctx context.Context, r Range) (Result, error) {
	first, err1 := time.Parse(time.DateOnly, r.Start)
	last, err2 := time.Parse(time.DateOnly, r.End)
	if err1 != nil || err2 != nil || first.After(last) || last.Year()-first.Year() >= 10 {
		return Result{}, errors.New("invalid work calendar range (maximum ten calendar years)")
	}
	if r.Week == nil {
		r.Week = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
	}
	// Inputs are civil dates. UTC is only a neutral coordinate for weekday math.
	base := model.BusinessCalendarSchema{Key: "working_days", Name: "Working days", Timezone: "UTC", Revision: "input"}
	full := []model.BusinessCalendarTimeInterval{{Start: "00:00", End: "24:00"}}
	for _, d := range r.Week {
		base.WeeklyWorkingIntervals = append(base.WeeklyWorkingIntervals, model.BusinessCalendarWeeklySchedule{Weekday: d.String(), Intervals: full})
	}
	if err := policy.Validate(base); err != nil {
		return Result{}, err
	}
	for _, days := range []map[string]bool{r.Company, r.Roster} {
		for date := range days {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return Result{}, errors.New("invalid working day override")
			}
		}
	}
	out := Result{Dates: []string{}}
	for year := first.Year(); year <= last.Year(); year++ {
		cal, err := s.Lookup(ctx, Request{Country: r.Country, Region: r.Region, Year: year})
		if err != nil {
			return Result{}, err
		}
		out.Calendars = append(out.Calendars, cal)
		schedule := base
		schedule.Revision = cal.Revision
		days := maps.Clone(cal.Exceptions)
		maps.Copy(days, r.Company)
		maps.Copy(days, r.Roster)
		begin := max(r.Start, time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		end := min(r.End, time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		for _, date := range slices.Sorted(maps.Keys(days)) {
			if date < begin || date > end {
				continue
			}
			ex := model.BusinessCalendarDateException{Date: date}
			if days[date] {
				ex.Intervals = full
			}
			schedule.DateExceptions = append(schedule.DateExceptions, ex)
		}
		dates, err := policy.WorkingDates(ctx, schedule, begin, end)
		if err != nil {
			return Result{}, err
		}
		out.Dates = append(out.Dates, dates...)
	}
	out.Count = len(out.Dates)
	return out, nil
}
