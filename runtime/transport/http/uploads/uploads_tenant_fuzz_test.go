package uploads

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/blobstore"
)

func FuzzLocalBlobStoreTenantIdentityCannotCrossScope(f *testing.F) {
	for _, seed := range []string{"tenant-a", "../tenant-b", "/tmp/escape", "..\\escape", "tenant/child", "\x00"} {
		f.Add(seed)
	}
	store, err := blobstore.NewLocalStore(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, tenantID string) {
		staged, err := store.Stage(t.Context(), runtimefile.BlobStageRequest{TenantID: tenantID, StageID: "fuzz", Content: bytes.NewReader([]byte("x")), MaxBytes: 1})
		if strings.TrimSpace(tenantID) == "" {
			if err == nil {
				t.Fatal("empty tenant accepted")
			}
			return
		}
		if err != nil {
			return
		}
		key := staged.ContentSHA256 + "-fuzz.bin"
		if _, err := store.Commit(t.Context(), runtimefile.BlobCommitRequest{TenantID: tenantID, StageKey: staged.BlobKey, BlobKey: key, ContentSHA256: staged.ContentSHA256, Size: staged.Size}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Stat(t.Context(), tenantID+"-other", key); !errors.Is(err, runtimefile.ErrBlobNotFound) {
			t.Fatalf("tenant=%q crossed scope: %v", tenantID, err)
		}
	})
}
