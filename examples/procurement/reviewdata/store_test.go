//go:build darwin || linux

package reviewdata

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Prepare(); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func writePrivate(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestEverySidecarMovesWithPrivateData(t *testing.T) {
	s, dir := newStore(t)
	if _, err := Open(dir); err == nil {
		t.Fatal("concurrent host or maintenance operation admitted")
	}
	if _, err := s.Reset(); err == nil {
		t.Fatal("archived a missing database")
	}
	files := map[string]string{"runtime.db": "base", "runtime.db-wal": "receipt", "runtime.db-shm": "index",
		"initial-admin.json": "private", "runtime.db.migration.lock": "lock"}
	const quote = "uploads/tenant-a/quote.pdf"
	if err := os.MkdirAll(filepath.Join(dir, active, filepath.Dir(quote)), 0700); err != nil {
		t.Fatal(err)
	}
	files[quote] = "supplier document"
	for name, contents := range files {
		writePrivate(t, filepath.Join(dir, active, name), contents)
	}
	id, err := s.Reset()
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.Snapshots()
	if err != nil || !slices.Equal(ids, []string{id}) {
		t.Fatalf("snapshot not listed: %v %v", ids, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, active)); !os.IsNotExist(err) {
		t.Fatal("active slot is not empty")
	}
	for _, invalid := range []string{"", ".", "../" + id, strings.ToUpper(id), strings.Repeat("f", 64)} {
		if err := s.Restore(invalid); err == nil {
			t.Fatal("restored an unknown or unsafe name")
		}
	}
	wal := filepath.Join(dir, prefix+id, "runtime.db-wal")
	writePrivate(t, wal, "changed")
	if err := s.Restore(id); err == nil {
		t.Fatal("accepted modified WAL")
	}
	writePrivate(t, wal, files["runtime.db-wal"])
	attachment := filepath.Join(dir, prefix+id, quote)
	writePrivate(t, attachment, "tampered document")
	if err := s.Restore(id); err == nil {
		t.Fatal("accepted modified attachment")
	}
	writePrivate(t, attachment, files[quote])
	if err := s.Restore(id); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, active, name))
		if err != nil || string(got) != want {
			t.Errorf("changed data in %s", name)
		}
	}
	if ids, err := s.Snapshots(); err != nil || len(ids) != 0 {
		t.Fatal("restored snapshot still listed")
	}
}

func TestOrphanedSidecarCannotInitializeAnotherDatabase(t *testing.T) {
	s, dir := newStore(t)
	writePrivate(t, filepath.Join(dir, active, "runtime.db-wal"), "private")
	if err := s.Prepare(); err == nil {
		t.Fatal("host allowed to start with orphaned WAL")
	}
}

func TestUploadTreeCannotImpersonateDatabaseOrKey(t *testing.T) {
	s, dir := newStore(t)
	tenant := filepath.Join(dir, active, "uploads", "tenant-a")
	if err := os.MkdirAll(tenant, 0700); err != nil {
		t.Fatal(err)
	}
	writePrivate(t, filepath.Join(tenant, "trade-ledger.key"), strings.Repeat("a", 64))
	if _, err := s.PrepareReview(true); err == nil {
		t.Fatal("nested key initialized trade")
	}
	writePrivate(t, filepath.Join(tenant, "runtime.db"), "attachment")
	if _, err := s.Reset(); err == nil {
		t.Fatal("nested file replaced database")
	}
	db := filepath.Join(dir, active, "runtime.db")
	writePrivate(t, db, "db")
	if err := os.Symlink(db, filepath.Join(tenant, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reset(); err == nil {
		t.Fatal("archived a linked attachment")
	}
}

func TestUnsafeDataNeverMoves(t *testing.T) {
	for _, fault := range []string{"file-link", "hardlink", "directory-link", "readable", "attachment", "existing"} {
		t.Run(fault, func(t *testing.T) {
			s, dir := newStore(t)
			db := filepath.Join(dir, active, "runtime.db")
			writePrivate(t, db, "original")
			var err error
			switch fault {
			case "file-link":
				err = os.Symlink(db, filepath.Join(dir, active, "link"))
			case "hardlink":
				err = os.Link(db, filepath.Join(dir, "alias"))
			case "directory-link":
				moved := filepath.Join(dir, "moved")
				if err = os.Rename(filepath.Join(dir, active), moved); err == nil {
					err = os.Symlink(moved, filepath.Join(dir, active))
				}
			case "readable":
				err = os.Chmod(db, 0644)
			case "attachment":
				err = os.Mkdir(filepath.Join(dir, "uploads"), 0700)
				writePrivate(t, filepath.Join(dir, "uploads", "file"), "attachment")
			case "existing":
				id, e := s.fingerprint(active)
				if e != nil {
					t.Fatal(e)
				}
				err = os.Mkdir(filepath.Join(dir, prefix+id), 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Reset(); err == nil {
				t.Fatalf("unsafe reset: %s", fault)
			}
			if data, err := os.ReadFile(db); err != nil || string(data) != "original" {
				t.Fatal("failed reset changed original data")
			}
		})
	}
}
