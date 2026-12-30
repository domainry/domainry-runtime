package workcalendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

type key struct {
	Country string
	Year    int
}

func (k key) url() string {
	if k.Country == "CN" {
		return fmt.Sprintf("https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json", k.Year)
	}
	return fmt.Sprintf("https://nagerholidays.com/api/v4/Holidays/%s/%d", k.Country, k.Year)
}

const maxFeed = 4 << 20

func (s *Service) fetch(ctx context.Context, k key) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("holiday feed HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeed+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFeed {
		return nil, errors.New("oversized holiday feed")
	}
	return raw, nil
}

// Empty region denotes national scope. Dates map to open (true) or closed.
type rules map[string]map[string]bool

func (k key) parse(raw []byte) (rules, error) {
	bad := errors.New("invalid or incomplete holiday feed")
	result := rules{"": {}}
	valid := func(date string) bool { d, e := time.Parse(time.DateOnly, date); return e == nil && d.Year() == k.Year }
	if k.Country == "CN" {
		var f struct {
			Year   int
			Papers []string
			Days   []struct {
				Date     string
				IsOffDay *bool
			}
		}
		if json.Unmarshal(raw, &f) != nil || f.Year != k.Year || len(f.Papers) == 0 || len(f.Days) == 0 {
			return nil, bad
		}
		closed := false
		for _, r := range f.Days {
			if _, dup := result[""][r.Date]; dup || !valid(r.Date) || r.IsOffDay == nil {
				return nil, bad
			}
			result[""][r.Date] = !*r.IsOffDay
			closed = closed || *r.IsOffDay
		}
		if !closed {
			return nil, bad
		}
		return result, nil
	}
	var rows []struct {
		Date, CountryCode              string
		NationalHoliday                *bool
		SubdivisionCodes, HolidayTypes []string
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return nil, bad
	}
	for _, r := range rows {
		if r.CountryCode != k.Country || !valid(r.Date) || r.NationalHoliday == nil || len(r.HolidayTypes) == 0 {
			return nil, bad
		}
		if !slices.Contains(r.HolidayTypes, "Public") {
			continue
		}
		if *r.NationalHoliday {
			result[""][r.Date] = false
			continue
		}
		if len(r.SubdivisionCodes) == 0 {
			return nil, bad
		}
		for _, code := range r.SubdivisionCodes {
			if !strings.HasPrefix(code, k.Country+"-") || !subdivision.MatchString(code) {
				return nil, bad
			}
			if result[code] == nil {
				result[code] = map[string]bool{}
			}
			result[code][r.Date] = false
		}
	}
	if len(result[""]) == 0 && len(result) == 1 {
		return nil, bad
	}
	return result, nil
}
