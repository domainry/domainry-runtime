package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// SQLSecurityAdmission stores temporary IP blocks in the Runtime database.
// The table is deliberately small and keyed by canonical IP so every Runtime
// replica observes the same emergency decision after a restart.
type SQLSecurityAdmission struct {
	db      *sql.DB
	dialect string
}

func NewSQLSecurityAdmission(db *sql.DB, dialect string) (*SQLSecurityAdmission, error) {
	if db == nil {
		return nil, errors.New("security admission database is required")
	}
	dialect = strings.ToLower(strings.TrimSpace(dialect))
	if dialect != "sqlite" && dialect != "postgres" && dialect != "mysql" {
		return nil, fmt.Errorf("unsupported security admission database dialect %q", dialect)
	}
	admission := &SQLSecurityAdmission{db: db, dialect: dialect}
	if err := admission.ensureSchema(context.Background()); err != nil {
		return nil, err
	}
	return admission, nil
}

func (s *SQLSecurityAdmission) ensureSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS domainry_security_ip_blocks (
        ip TEXT PRIMARY KEY,
        expires_at BIGINT NOT NULL
    )`)
	return err
}

func (s *SQLSecurityAdmission) AllowIP(ctx context.Context, value string) (bool, time.Duration, error) {
	if s == nil || s.db == nil {
		return false, 0, errors.New("security admission database is unavailable")
	}
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return false, 0, err
	}
	now := time.Now().UnixNano()
	var expires int64
	query := s.bind(`SELECT expires_at FROM domainry_security_ip_blocks WHERE ip = ?`)
	err = s.db.QueryRowContext(ctx, query, ip).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return true, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if expires <= now {
		_, err = s.db.ExecContext(ctx, s.bind(`DELETE FROM domainry_security_ip_blocks WHERE ip = ?`), ip)
		return err == nil, 0, err
	}
	return false, time.Duration(expires - now), nil
}

func (s *SQLSecurityAdmission) BlockIP(value string, duration time.Duration) error {
	if s == nil || s.db == nil {
		return errors.New("security admission database is unavailable")
	}
	if duration <= 0 {
		return errors.New("IP block duration must be positive")
	}
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return err
	}
	expires := time.Now().Add(duration).UnixNano()
	// Delete then insert works on all supported engines and keeps the control
	// path independent from vendor-specific upsert syntax.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(s.bind(`DELETE FROM domainry_security_ip_blocks WHERE ip = ?`), ip); err != nil {
		return err
	}
	if _, err := tx.Exec(s.bind(`INSERT INTO domainry_security_ip_blocks (ip, expires_at) VALUES (?, ?)`), ip, expires); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLSecurityAdmission) UnblockIP(value string) error {
	if s == nil || s.db == nil {
		return errors.New("security admission database is unavailable")
	}
	ip, err := normalizeBlockedIP(value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(s.bind(`DELETE FROM domainry_security_ip_blocks WHERE ip = ?`), ip)
	return err
}

func (s *SQLSecurityAdmission) bind(query string) string {
	if s.dialect != "postgres" {
		return query
	}
	index := 0
	var out strings.Builder
	for _, ch := range query {
		if ch == '?' {
			index++
			fmt.Fprintf(&out, "$%d", index)
		} else {
			out.WriteRune(ch)
		}
	}
	return out.String()
}

func normalizeBlockedIP(value string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || !ip.IsValid() {
		return "", errors.New("invalid IP address")
	}
	return ip.Unmap().String(), nil
}
