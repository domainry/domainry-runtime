package runtimehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/domainry/domainry-runtime/runtime/infrastructure/privatefile"
)

type initialTenantCredentialFileDelivery struct{ path string }

// ValidateInitialTenantCredentialStaging checks the startup-only credential
// sink for hosts that require durable staging before the database commit.
func (options *Options) ValidateInitialTenantCredentialStaging() error {
	if _, ok := options.InitialTenantCredentialDelivery.(InitialTenantCredentialStager); !ok {
		return errors.New("initial Tenant credential sink does not provide durable staging")
	}
	return nil
}

func NewInitialTenantCredentialFileDelivery(path string) (InitialTenantCredentialDelivery, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("initial Tenant credential file path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve initial Tenant credential file: %w", err)
	}
	directory := filepath.Dir(absolute)
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect initial Tenant credential directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !privatefile.PrivateDirectory(directory, info) {
		return nil, fmt.Errorf("initial Tenant credential directory must be a private, non-symlink directory")
	}
	if _, err := os.Lstat(absolute); err == nil {
		return nil, fmt.Errorf("initial Tenant credential file already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect initial Tenant credential file: %w", err)
	}
	return &initialTenantCredentialFileDelivery{path: absolute}, nil
}

func (delivery *initialTenantCredentialFileDelivery) DeliverInitialTenantCredential(ctx context.Context, credential InitialTenantCredential) (InitialTenantCredentialDeliveryAcknowledgment, error) {
	tenantID := strings.TrimSpace(credential.TenantID)
	if delivery == nil || strings.TrimSpace(delivery.path) == "" || ctx == nil || tenantID == "" || strings.EqualFold(tenantID, "default") ||
		strings.TrimSpace(credential.CanonicalCode) == "" || strings.TrimSpace(credential.LoginID) == "" || strings.TrimSpace(credential.InitialPassword) == "" {
		return InitialTenantCredentialDeliveryAcknowledgment{}, fmt.Errorf("initial Tenant credential delivery is invalid")
	}
	select {
	case <-ctx.Done():
		return InitialTenantCredentialDeliveryAcknowledgment{}, ctx.Err()
	default:
	}
	payload, err := json.Marshal(map[string]any{
		"tenant_id": tenantID, "tenant_code": credential.CanonicalCode, "login_id": credential.LoginID,
		"initial_password": credential.InitialPassword, "must_change_password": credential.MustChangePassword,
	})
	if err != nil {
		return InitialTenantCredentialDeliveryAcknowledgment{}, err
	}
	directory := filepath.Dir(delivery.path)
	temporary, err := privatefile.CreateTemp(directory, ".initial-tenant-credential-*")
	if err != nil {
		return InitialTenantCredentialDeliveryAcknowledgment{}, fmt.Errorf("create initial Tenant credential temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return InitialTenantCredentialDeliveryAcknowledgment{}, err
	}
	if _, err := temporary.Write(append(payload, '\n')); err != nil {
		_ = temporary.Close()
		return InitialTenantCredentialDeliveryAcknowledgment{}, err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return InitialTenantCredentialDeliveryAcknowledgment{}, err
	}
	if err := temporary.Close(); err != nil {
		return InitialTenantCredentialDeliveryAcknowledgment{}, err
	}
	// Hard-link publication is atomic and create-only: an existing destination
	// is never replaced, even under concurrent startup attempts.
	if err := os.Link(temporaryPath, delivery.path); err != nil {
		return InitialTenantCredentialDeliveryAcknowledgment{}, fmt.Errorf("publish initial Tenant credential file: %w", err)
	}
	if directoryHandle, err := os.Open(directory); err == nil {
		_ = directoryHandle.Sync()
		_ = directoryHandle.Close()
	}
	return InitialTenantCredentialDeliveryAcknowledgment{Accepted: true}, nil
}

type InitialTenantCredentialDeliveryError struct {
	CanonicalCode string
	Cause         error
}

func (err *InitialTenantCredentialDeliveryError) Error() string {
	return "initial Tenant is committed but its credential is unavailable; administrator password reset is required"
}

func (err *InitialTenantCredentialDeliveryError) Unwrap() error { return err.Cause }
