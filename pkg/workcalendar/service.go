// Package workcalendar supplies public holiday and special working dates for an
// explicit country, optional subdivision and year. It has no identity dependency.
// Share one Service across calls. Only country and year leave the process.
package workcalendar

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/language"
)

type Request struct {
	Country string // Required ISO 3166-1 alpha-2
	Region  string // Optional full ISO 3166-2 code, e.g. DE-BY. Empty means national only.
	Year    int
}

type Calendar struct {
	Request
	// Exceptions maps civil dates to open (true) or closed (false).
	Exceptions       map[string]bool
	Source, Revision string
	SyncedAt         time.Time
	Stale            bool
}

var subdivision = regexp.MustCompile("^[A-Z]{2}-[A-Z0-9]{1,3}$")
var country = regexp.MustCompile("^[A-Z]{2}$")

func (q Request) normalize() (Request, error) {
	q.Country = strings.ToUpper(strings.TrimSpace(q.Country))
	q.Region = strings.ToUpper(strings.TrimSpace(q.Region))
	code, err := language.ParseRegion(q.Country)
	if !country.MatchString(q.Country) || err != nil || !code.IsCountry() || code.IsPrivateUse() || code.Canonicalize().String() != q.Country || q.Year < 1 || q.Year > 9999 {
		return q, errors.New("country and valid year required")
	}
	if q.Region != "" && (!subdivision.MatchString(q.Region) || !strings.HasPrefix(q.Region, q.Country+"-")) {
		return q, errors.New("region must belong to requested country")
	}
	return q, nil
}

type snapshot struct {
	Data     []byte
	SyncedAt time.Time
	Digest   string
}

type entry struct {
	// refs and lastUsed are protected by Service.mu, remaining fields by gate.
	refs     int
	lastUsed time.Time
	SyncedAt time.Time
	Digest   string
	dates    rules
	gate     chan struct{}
	retry    time.Time
	err      error
}

type Service struct {
	dir     string
	client  *http.Client
	now     func() time.Time
	mu      sync.Mutex
	entries map[key]*entry
}

// New enables a persistent cache of public feeds in dir. An empty dir selects
// memory only. Keep the directory outside the public web root.
func New(dir string) (*Service, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	return &Service{dir: dir, entries: map[key]*entry{}, now: time.Now, client: &http.Client{
		Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func (s *Service) path(k key) string {
	return filepath.Join(s.dir, fmt.Sprintf("%s-%04d.json", k.Country, k.Year))
}
func (s *Service) save(k key, v snapshot) error {
	if s.dir == "" {
		return nil
	}
	tmp, err := os.CreateTemp(s.dir, ".holiday-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(v)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), s.path(k))
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (s *Service) restore(k key, e *entry) {
	if s.dir == "" {
		return
	}
	b, err := os.ReadFile(s.path(k))
	var v snapshot
	if err != nil || json.Unmarshal(b, &v) != nil || v.SyncedAt.After(s.now()) || v.Digest != digest(v.Data) {
		return
	}
	if dates, err := k.parse(v.Data); err == nil {
		e.SyncedAt, e.Digest = v.SyncedAt, v.Digest
		e.dates = dates
	}
}

// Lookup revalidates a feed after 24 hours. On temporary failure the last
// valid snapshot is flagged Stale for at most 30 days from successful sync.
func (s *Service) Lookup(ctx context.Context, q Request) (Calendar, error) {
	return s.load(ctx, q, false)
}

// Sync forces an update and returns the refresh error even if a cache exists.
func (s *Service) Sync(ctx context.Context, q Request) (Calendar, error) { return s.load(ctx, q, true) }

func (s *Service) load(ctx context.Context, q Request, force bool) (Calendar, error) {
	q, err := q.normalize()
	if err != nil {
		return Calendar{}, err
	}
	if err = ctx.Err(); err != nil {
		return Calendar{}, err
	}
	k := key{q.Country, q.Year}
	s.mu.Lock()
	e := s.entries[k]
	if e == nil {
		if len(s.entries) >= 512 {
			var oldest key
			for candidate, current := range s.entries {
				if current.refs == 0 && (oldest.Country == "" || current.lastUsed.Before(s.entries[oldest].lastUsed)) {
					oldest = candidate
				}
			}
			if oldest.Country == "" {
				s.mu.Unlock()
				return Calendar{}, errors.New("work calendar cache busy")
			}
			delete(s.entries, oldest)
		}
		e = &entry{gate: make(chan struct{}, 1)}
		s.entries[k] = e
	}
	e.refs++
	e.lastUsed = s.now()
	s.mu.Unlock()
	defer func() { s.mu.Lock(); e.refs--; s.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return Calendar{}, ctx.Err()
	case e.gate <- struct{}{}:
	}
	defer func() { <-e.gate }()
	if err := ctx.Err(); err != nil {
		return Calendar{}, err
	}
	if e.dates == nil && e.err == nil {
		s.restore(k, e)
	}
	now := s.now().UTC()
	if force || (!now.Before(e.retry) && (e.dates == nil || now.Sub(e.SyncedAt) >= 24*time.Hour)) {
		raw, err := s.fetch(ctx, k)
		var dates rules
		if err == nil {
			dates, err = k.parse(raw)
		}
		if ctx.Err() != nil {
			return Calendar{}, ctx.Err()
		}
		if err == nil {
			v := snapshot{Data: raw, SyncedAt: now, Digest: digest(raw)}
			if err = s.save(k, v); err != nil {
				return Calendar{}, err
			}
			e.SyncedAt, e.Digest = v.SyncedAt, v.Digest
			e.dates = dates
			e.retry = time.Time{}
			e.err = nil
		} else {
			e.err = fmt.Errorf("workcalendar %s %d: %w", k.Country, k.Year, err)
			e.retry = now.Add(15 * time.Minute)
		}
	}
	if e.err != nil && (force || e.dates == nil || now.Sub(e.SyncedAt) > 30*24*time.Hour) {
		return Calendar{}, e.err
	}
	dates := maps.Clone(e.dates[""])
	if q.Region != "" {
		maps.Copy(dates, e.dates[q.Region])
	}
	return Calendar{Request: q, Exceptions: dates, Source: k.url(), Revision: e.Digest, SyncedAt: e.SyncedAt, Stale: e.err != nil}, nil
}
