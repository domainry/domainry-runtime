package projectdatabase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/databasecredential"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestEnsureProjectDatabaseResolvesPasswordBeforeInspecting(t *testing.T) {
	want := errors.New("credential unavailable")
	calls := 0
	err := NewProfile().EnsureProjectDatabase(
		t.Context(),
		config.Config{DatabaseDSN: "postgres://runtime@127.0.0.1:1/runtime?sslmode=disable"},
		databasecredential.PasswordProviderFunc(func(context.Context) (string, error) {
			calls++
			return "", want
		}),
	)
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("ensure project database err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("provider calls=%d", calls)
	}
}
