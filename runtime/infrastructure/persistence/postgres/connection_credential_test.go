package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/databasecredential"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestConnectionProfileResolvesPasswordBeforePhysicalConnect(t *testing.T) {
	want := errors.New("credential unavailable")
	calls := 0
	profile, err := NewConnectionProfile(
		config.Config{DatabaseDSN: "postgres://runtime@127.0.0.1:1/runtime?sslmode=disable"},
		databasecredential.PasswordProviderFunc(func(context.Context) (string, error) {
			calls++
			return "", want
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := profile.connector(*profile.connConfig.Copy()).Connect(t.Context())
	if connection != nil {
		_ = connection.Close()
	}
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("connect err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("provider calls=%d", calls)
	}
}
