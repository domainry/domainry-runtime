//go:build darwin || linux

package reviewdata

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTradeReviewIdentityAndKey(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.PrepareReview(true)
	if err != nil || len(key) != 64 {
		t.Fatalf("trade setup: %v", err)
	}
	path := filepath.Join(dir, active, tradeKey)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("key is not private")
	}
	if _, err := s.Reset(); err == nil {
		t.Fatal("archived a key without a database")
	}
	if again, err := s.PrepareReview(true); err != nil || again != key {
		t.Fatal("interrupted first launch rotated the key")
	}
	writePrivate(t, filepath.Join(dir, active, "runtime.db"), "trade")
	if _, err := s.PrepareReview(false); err == nil {
		t.Fatal("opened trade data as procurement")
	}
	id, err := s.Reset()
	if err != nil {
		t.Fatal(err)
	}
	if key, err := s.PrepareReview(false); err != nil || key != "" {
		t.Fatal("ordinary procurement needs no signing material")
	}
	writePrivate(t, filepath.Join(dir, active, "runtime.db"), "ordinary")
	if _, err := s.PrepareReview(true); err == nil {
		t.Fatal("replaced existing tenant with a trade tenant")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("generated key over an existing database")
	}
	if _, err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(id); err != nil {
		t.Fatal(err)
	}
	if restored, err := s.PrepareReview(true); err != nil || restored != key {
		t.Fatal("snapshot lost the original signing key")
	}
	writePrivate(t, path, "broken")
	if _, err := s.PrepareReview(true); err == nil {
		t.Fatal("accepted corrupt key")
	}
}
