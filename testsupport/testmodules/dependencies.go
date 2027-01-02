// Package testmodules checks the module versions used by a Go test package.
package testmodules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"testing"
)

// Dependencies pairs the selected modules with the test binary's build info.
type Dependencies struct {
	selected map[string]*debug.Module
	linked   map[string]*debug.Module
}

// New collects the modules named by the build. A nonempty list must agree
// with every requested module, even if some entries are missing.
func New(selected map[string]*debug.Module, linked []*debug.Module) Dependencies {
	deps := Dependencies{selected: selected, linked: make(map[string]*debug.Module, len(linked))}
	for _, dep := range linked {
		deps.linked[dep.Path] = dep
	}
	return deps
}

// Read inspects the packages actually used by this test, including test
// imports and MVS upgrades. Go 1.26 can omit the entire binary dependency
// list. A requirement in go.mod alone cannot prove a package was used.
func Read(t testing.TB) Dependencies {
	t.Helper()
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("missing Go build information")
	}
	selected := make(map[string]*debug.Module)
	cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps", "-test", "-json=Module", ".")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("list test dependencies: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkg struct{ Module *debug.Module }
		if err := dec.Decode(&pkg); err == io.EOF {
			return New(selected, info.Deps)
		} else if err != nil {
			t.Fatalf("decode test dependencies: %v", err)
		}
		if m := pkg.Module; m != nil {
			selected[m.Path] = m
		}
	}
}

// Pin requires a version and a checksum and rejects replacement modules.
func (deps Dependencies) Pin(path string) (*debug.Module, error) {
	m := deps.selected[path]
	if m == nil || m.Replace != nil || m.Version == "" || m.Sum == "" {
		return nil, fmt.Errorf("missing or unpinned package %q: %+v", path, m)
	}
	if len(deps.linked) > 0 {
		linked := deps.linked[path]
		if linked == nil || linked.Replace != nil || linked.Version != m.Version || linked.Sum != m.Sum {
			return nil, fmt.Errorf("test binary disagrees with selected package %q: linked=%+v selected=%+v", path, linked, m)
		}
	}
	return m, nil
}
