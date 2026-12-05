package runtimehost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInitialTenantCredentialFileDeliveryPreservesDisabledPasswordRotation(t *testing.T) {
	directory := privateTempDir(t)
	path := filepath.Join(directory, "initial-tenant-credential.json")
	delivery, err := NewInitialTenantCredentialFileDelivery(path)
	if err != nil {
		t.Fatal(err)
	}

	want := struct {
		TenantID           string `json:"tenant_id"`
		TenantCode         string `json:"tenant_code"`
		LoginID            string `json:"login_id"`
		InitialPassword    string `json:"initial_password"`
		MustChangePassword bool   `json:"must_change_password"`
	}{
		TenantID:           "tenant-1",
		TenantCode:         "primary",
		LoginID:            "admin@example.test",
		InitialPassword:    "Domainry!123",
		MustChangePassword: false,
	}
	acknowledgment, err := delivery.DeliverInitialTenantCredential(context.Background(), InitialTenantCredential{
		TenantID:           want.TenantID,
		CanonicalCode:      want.TenantCode,
		LoginID:            want.LoginID,
		InitialPassword:    want.InitialPassword,
		MustChangePassword: want.MustChangePassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !acknowledgment.Accepted {
		t.Fatal("initial Tenant credential delivery was not accepted")
	}

	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := struct {
		TenantID           string `json:"tenant_id"`
		TenantCode         string `json:"tenant_code"`
		LoginID            string `json:"login_id"`
		InitialPassword    string `json:"initial_password"`
		MustChangePassword bool   `json:"must_change_password"`
	}{}
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("credential mismatch: got %#v, want %#v", got, want)
	}
}
