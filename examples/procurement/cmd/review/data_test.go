//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/examples/procurement/reviewdata"
)

func TestOfflineReviewCommands(t *testing.T) {
	// The launcher uses pwd -P before constructing APP_DB_PATH. On macOS
	// the test runner's default TMPDIR starts with the /var symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "examples", "procurement")
	base := filepath.Join(root, ".artifacts", "procurement-review")
	data := filepath.Join(base, "data")
	for _, d := range []string{project, data} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(project)
	db := filepath.Join(data, "runtime.db")
	if err := os.WriteFile(db, []byte("private-content"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	t.Setenv("APP_DB_PATH", filepath.Join(root, "another.db"))
	if runReview([]string{"reset"}, &out, &diagnostics) == 0 {
		t.Fatal("accepted non-sample database")
	}
	t.Setenv("APP_DB_PATH", db)
	t.Setenv("UPLOAD_DIR", filepath.Join(base, "uploads"))
	if runReview([]string{"reset"}, &out, &diagnostics) == 0 {
		t.Fatal("accepted detached upload directory")
	}
	t.Setenv("UPLOAD_DIR", filepath.Join(data, "uploads"))
	lock, err := reviewdata.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"reset"}, {"snapshots"}, {"restore", strings.Repeat("a", 64)}, {"--"}} {
		out.Reset()
		diagnostics.Reset()
		want := 1 // the existing owner holds the directory lock
		if len(args) == 1 && args[0] == "--" {
			want = 2
		}
		if rc := runReview(args, &out, &diagnostics); rc != want || out.Len() > 0 {
			t.Fatalf("review %q: exit %d, want %d: %s", args, rc, want, diagnostics.String())
		}
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		diagnostics.Reset()
		if rc := runReview(args, &out, &diagnostics); rc != 0 {
			t.Fatalf("review %v: %s", args, diagnostics.String())
		}
		if strings.Contains(out.String(), "private-content") {
			t.Fatal("leaked private data")
		}
		return strings.TrimSpace(out.String())
	}
	reset := run("reset")
	id := run("snapshots")
	if len(id) != 64 || !strings.Contains(reset, id) {
		t.Fatal("snapshot cannot be identified from CLI")
	}
	run("restore", id)
	if raw, err := os.ReadFile(db); err != nil || string(raw) != "private-content" {
		t.Fatal("wrong restored content")
	}
}
