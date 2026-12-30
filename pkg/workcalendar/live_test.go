package workcalendar

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveHolidayProviders(t *testing.T) {
	if os.Getenv("DOMAINRY_CALENDAR_LIVE") != "1" {
		t.Skip("opt-in live provider test")
	}
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, v := range []struct {
		cc, region, date string
		want             int
	}{
		{"CN", "", "2026-01-02", 0}, {"CN", "", "2026-01-04", 1}, {"DE", "DE-BY", "2026-01-06", 0}, {"DE", "DE-BE", "2026-01-06", 1}, {"US", "", "2026-01-01", 0},
	} {
		r, err := s.Count(ctx, Range{Country: v.cc, Region: v.region, Start: v.date, End: v.date})
		if err != nil || r.Count != v.want {
			t.Errorf("%+v count=%d err=%v", v, r.Count, err)
			continue
		}
		t.Log(v.cc, v.region, v.date, r.Count, r.Calendars[0].Revision)
	}
}
