package workcalendar

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const china = `{"year":2026,"papers":["notice"],"days":[
{"date":"2026-01-02","isOffDay":true},
{"date":"2026-01-04","isOffDay":false}]}`
const germany = `[
 {"date":"2026-01-01","countryCode":"DE","nationalHoliday":true,"holidayTypes":["Public"]},
 {"date":"2026-01-06","countryCode":"DE","nationalHoliday":false,"subdivisionCodes":["DE-BY"],"holidayTypes":["Public"]},
 {"date":"2026-01-07","countryCode":"DE","nationalHoliday":true,"holidayTypes":["Bank","Observance"]}
]`

type transport func(string) (int, string)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) {
	code, body := f(req.URL.String())
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}
func testService(t *testing.T, dir string, f transport) *Service {
	t.Helper()
	s, e := New(dir)
	if e != nil {
		t.Fatal(e)
	}
	s.client.Transport = f
	return s
}

func TestExplicitScope(t *testing.T) {
	var calls atomic.Int32
	s := testService(t, "", func(url string) (int, string) {
		calls.Add(1)
		if url != "https://nagerholidays.com/api/v4/Holidays/DE/2026" {
			t.Error(url)
		}
		return 200, germany
	})
	for _, q := range []Request{{Year: 2026}, {Country: "ZZ", Year: 2026}, {Country: "ZZZ", Year: 2026}, {Country: "DE", Region: "US-NY", Year: 2026}, {Country: "CN", Year: 0}, {Country: "../", Year: 2026}} {
		if _, e := s.Lookup(t.Context(), q); e == nil {
			t.Error(q)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid input requested a feed")
	}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reg := []string{"", "de-by", "DE-BE"}[i%3]
			c, e := s.Lookup(t.Context(), Request{Country: " de ", Region: reg, Year: 2026})
			if e != nil {
				t.Error(e)
				return
			}
			_, local := c.Exceptions["2026-01-06"]
			_, bank := c.Exceptions["2026-01-07"]
			_, national := c.Exceptions["2026-01-01"]
			if local != (reg == "de-by") || bank || !national {
				t.Error(reg, c)
			}
			delete(c.Exceptions, "2026-01-01")
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Error(calls.Load())
	}
}

func TestChinaWorkingDays(t *testing.T) {
	s := testService(t, "", func(url string) (int, string) {
		if strings.HasSuffix(url, "/2025.json") {
			return 200, `{"year":2025,"papers":["notice"],"days":[{"date":"2025-01-01","isOffDay":true}]}`
		}
		if url != "https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/2026.json" {
			return 404, ""
		}
		return 200, china
	})
	r := Range{Country: "CN", Region: "CN-SH", Start: "2025-12-31", End: "2026-01-05"}
	check := func(days ...string) {
		t.Helper()
		v, e := s.Count(t.Context(), r)
		if e != nil || !slices.Equal(v.Dates, days) || v.Count != len(days) {
			t.Fatalf("%v %+v", e, v)
		}
	}
	check("2025-12-31", "2026-01-01", "2026-01-04", "2026-01-05")
	r.Start = "2026-01-02"
	r.Company = map[string]bool{"2026-01-02": true, "2026-01-04": false}
	check("2026-01-02", "2026-01-05")
	r.Roster = map[string]bool{"2026-01-02": false, "2026-01-04": true}
	r.Week = []time.Weekday{time.Saturday}
	check("2026-01-03", "2026-01-04")
	r.End = "2027-01-02"
	if v, e := s.Count(t.Context(), r); e == nil || v.Count != 0 || len(v.Calendars) != 0 {
		t.Fatal("partial result", v, e)
	}
	r.End = "2026-02-29"
	if _, e := s.Count(t.Context(), r); e == nil {
		t.Fatal("invalid day")
	}
}

func TestCacheLifecycle(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	body := china
	calls := 0
	newService := func() *Service {
		s := testService(t, dir, func(string) (int, string) { calls++; return 200, body })
		s.now = func() time.Time { return now }
		return s
	}
	s := newService()
	q := Request{Country: "CN", Year: 2026}
	first, e := s.Lookup(t.Context(), q)
	if e != nil || first.Stale || first.Revision == "" {
		t.Fatal(first, e)
	}
	s = newService()
	body = "{}"
	if v, e := s.Lookup(t.Context(), q); e != nil || v.Stale || calls != 1 {
		t.Fatal(v, e, calls)
	}
	now = now.Add(25 * time.Hour)
	if v, e := s.Lookup(t.Context(), q); e != nil || !v.Stale || v.Revision != first.Revision || calls != 2 {
		t.Fatal(v, e, calls)
	}
	if _, e := s.Sync(t.Context(), q); e == nil {
		t.Fatal("expected explicit sync failure")
	}
	now = now.Add(30 * 24 * time.Hour)
	if _, e := s.Lookup(t.Context(), q); e == nil {
		t.Fatal("expired")
	}
	body = strings.Replace(china, "01-04", "01-03", 1)
	if v, e := s.Sync(t.Context(), q); e != nil || v.Stale || !v.Exceptions["2026-01-03"] || v.Revision == first.Revision {
		t.Fatal(v, e)
	}
	if err := os.WriteFile(s.path(key{"CN", 2026}), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	s = newService()
	body = "[]"
	if _, e := s.Lookup(t.Context(), q); e == nil {
		t.Fatal("corrupt cache accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := s.Lookup(ctx, q); e != context.Canceled {
		t.Fatal(e)
	}
}
func TestInvalidFeed(t *testing.T) {
	for _, value := range []string{"{}", strings.Replace(china, "2026", "2027", 1), strings.Replace(china, "01-04", "01-02", 1), strings.Replace(china, "isOffDay", "x", 1), strings.Replace(china, "01-04", "02-29", 1)} {
		if _, err := (key{"CN", 2026}).parse([]byte(value)); err == nil {
			t.Error(value)
		}
	}
	for _, value := range []string{"[]", strings.Replace(germany, "DE-BY", "US-NY", 1), strings.Replace(germany, "2026", "2027", 1), strings.Replace(germany, "DE", "XX", 1)} {
		if _, err := (key{"DE", 2026}).parse([]byte(value)); err == nil {
			t.Error(value)
		}
	}
	s := testService(t, "", func(string) (int, string) { return 200, strings.Repeat(" ", maxFeed+1) })
	if _, err := s.Lookup(t.Context(), Request{Country: "DE", Year: 2026}); err == nil || !strings.Contains(fmt.Sprint(err), "oversized") {
		t.Error(err)
	}
}
