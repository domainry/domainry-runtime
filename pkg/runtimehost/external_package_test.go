package runtimehost_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"
)

const runtimeModulePath = "github.com/domainry/domainry-runtime"

type packagedRuntime struct{ Path, Version, Sum, GoModSum string }

type moduleSource struct {
	root fs.FS
	name string
}

func (s moduleSource) Path() string                 { return s.name }
func (s moduleSource) Lstat() (os.FileInfo, error)  { return fs.Stat(s.root, s.name) }
func (s moduleSource) Open() (io.ReadCloser, error) { return s.root.Open(s.name) }

// GOPROXY accepts only a path in file URLs. Keep the Windows drive letter
// in the path so net/url cannot interpret it as the proxy host.
func localProxyURL(dir string) string {
	path := filepath.ToSlash(dir)
	if len(path) >= 3 && path[1:3] == ":/" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestLocalProxyURL(t *testing.T) {
	for dir, want := range map[string]string{
		"D:/runner temp/qa": "/D:/runner temp/qa",
		"/tmp/采购 #1":        "/tmp/采购 #1",
	} {
		proxy, err := url.Parse(localProxyURL(dir))
		if err != nil || *proxy != (url.URL{Scheme: "file", Path: want, RawPath: proxy.RawPath}) {
			t.Fatalf("proxy for %q: %v, %v", dir, proxy, err)
		}
	}
}

// Package the candidate's Go sources and embedded assets. Never put local
// databases, environment files, CI evidence or other workspaces in a module.
func packageRuntime(t *testing.T, repositoryRoot string, goMod []byte) packagedRuntime {
	t.Helper()
	root := os.DirFS(repositoryRoot)
	names := []string{"go.mod", "go.sum"}
	for _, dir := range []string{"cmd", "examples", "pkg", "runtime", "testsupport"} {
		err := fs.WalkDir(root, dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" {
					return fs.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() && (strings.HasSuffix(name, ".go") || d.Name() == "model.json" ||
				strings.HasPrefix(name, "runtime/platform/localization/locales/") && strings.HasSuffix(name, ".toml")) {
				names = append(names, name)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := dirhash.Hash1(names, func(name string) (io.ReadCloser, error) { return root.Open(name) })
	if err != nil {
		t.Fatal(err)
	}
	candidate := module.Version{Path: runtimeModulePath, Version: fmt.Sprintf("v0.0.0-preflight.d%.12x", sha256.Sum256([]byte(hash)))}
	files := make([]modzip.File, 0, len(names))
	for _, name := range names {
		files = append(files, moduleSource{root, name})
	}

	proxy := t.TempDir()
	dir := filepath.Join(proxy, candidate.Path, "@v")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, candidate.Version)
	info := fmt.Sprintf(`{"Version":%q,"Time":"2000-01-01T00:00:00Z"}`, candidate.Version)
	for suffix, data := range map[string][]byte{".mod": goMod, ".info": []byte(info)} {
		if err := os.WriteFile(base+suffix, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := os.Create(base + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	err = modzip.Create(archive, candidate, files)
	if closeErr := archive.Close(); err != nil || closeErr != nil {
		t.Fatalf("package candidate: create %v, close %v", err, closeErr)
	}
	want, err := dirhash.HashZip(base+".zip", dirhash.Hash1)
	if err != nil {
		t.Fatal(err)
	}

	// Only this exact version uses the private file proxy. Dependency
	// resolution for the consumer retains the runner's normal configuration.
	cmd := exec.Command("go", "mod", "download", "-json", candidate.String())
	cmd.Dir = proxy
	cmd.Env = append(os.Environ(), "GOWORK=off", "GONOPROXY=none", "GONOSUMDB="+candidate.Path,
		"GOPROXY="+localProxyURL(proxy))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("download candidate: %v\n%s", err, output)
	}
	var downloaded packagedRuntime
	if err := json.Unmarshal(output, &downloaded); err != nil || downloaded.Path != candidate.Path ||
		downloaded.Version != candidate.Version || downloaded.Sum != want || downloaded.GoModSum == "" {
		t.Fatalf("downloaded candidate does not match %s %s: %+v (%v)", candidate, want, downloaded, err)
	}
	t.Logf("local module %s %s", candidate, want)
	return downloaded
}
