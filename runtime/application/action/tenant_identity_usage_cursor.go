package action

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const (
	tenantIdentityUsageCursorVersion = 1
	tenantIdentityUsageCursorTTL     = 15 * time.Minute
)

type TenantIdentityUsageCursorBinding struct {
	ActionKey             string
	TenantID              string
	SubjectID             string
	AuthorizationRevision string
}

type TenantIdentityUsageCursorCodec interface {
	Seal(string, TenantIdentityUsageCursorBinding) (string, error)
	Open(string, TenantIdentityUsageCursorBinding) (string, error)
}

type tenantIdentityUsageCursorCodec struct {
	aead           cipher.AEAD
	installationID string
	now            func() time.Time
}

type tenantIdentityUsageCursorEnvelope struct {
	Version               int    `json:"v"`
	IdentityCursor        string `json:"cursor"`
	ActionKey             string `json:"action"`
	TenantID              string `json:"tenant"`
	SubjectID             string `json:"subject"`
	AuthorizationRevision string `json:"authorization_revision"`
	InstallationID        string `json:"installation"`
	ExpiresAt             int64  `json:"expires_at"`
}

func NewTenantIdentityUsageCursorCodec(secret []byte, installationID string, now func() time.Time) (TenantIdentityUsageCursorCodec, error) {
	installationID = strings.TrimSpace(installationID)
	if len(secret) < 16 || installationID == "" {
		return nil, errors.New("Tenant identity usage cursor key and installation are required")
	}
	keyMaterial := append([]byte("domainry-runtime/tenant-identity-usage-cursor/v1\x00"), secret...)
	key := sha256.Sum256(keyMaterial)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	return &tenantIdentityUsageCursorCodec{aead: aead, installationID: installationID, now: now}, nil
}

func (codec *tenantIdentityUsageCursorCodec) Seal(identityCursor string, binding TenantIdentityUsageCursorBinding) (string, error) {
	identityCursor = strings.TrimSpace(identityCursor)
	if codec == nil || codec.aead == nil || identityCursor == "" || !binding.valid() {
		return "", errors.New("Tenant identity usage cursor cannot be sealed")
	}
	envelope := tenantIdentityUsageCursorEnvelope{
		Version: tenantIdentityUsageCursorVersion, IdentityCursor: identityCursor,
		ActionKey: strings.TrimSpace(binding.ActionKey), TenantID: strings.TrimSpace(binding.TenantID), SubjectID: strings.TrimSpace(binding.SubjectID),
		AuthorizationRevision: strings.TrimSpace(binding.AuthorizationRevision), InstallationID: codec.installationID,
		ExpiresAt: codec.now().UTC().Add(tenantIdentityUsageCursorTTL).Unix(),
	}
	plaintext, err := json.Marshal(envelope)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, codec.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := codec.aead.Seal(nonce, nonce, plaintext, []byte("tenant-identity-usage-cursor-v1"))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (codec *tenantIdentityUsageCursorCodec) Open(cursor string, binding TenantIdentityUsageCursorBinding) (string, error) {
	cursor = strings.TrimSpace(cursor)
	if codec == nil || codec.aead == nil || cursor == "" || !binding.valid() {
		return "", errors.New("Tenant identity usage cursor is invalid")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || base64.RawURLEncoding.EncodeToString(sealed) != cursor || len(sealed) <= codec.aead.NonceSize() {
		return "", errors.New("Tenant identity usage cursor is invalid")
	}
	nonce, ciphertext := sealed[:codec.aead.NonceSize()], sealed[codec.aead.NonceSize():]
	plaintext, err := codec.aead.Open(nil, nonce, ciphertext, []byte("tenant-identity-usage-cursor-v1"))
	if err != nil {
		return "", errors.New("Tenant identity usage cursor is invalid")
	}
	var envelope tenantIdentityUsageCursorEnvelope
	if err := json.Unmarshal(plaintext, &envelope); err != nil || envelope.Version != tenantIdentityUsageCursorVersion || strings.TrimSpace(envelope.IdentityCursor) == "" ||
		envelope.ActionKey != strings.TrimSpace(binding.ActionKey) || envelope.TenantID != strings.TrimSpace(binding.TenantID) || envelope.SubjectID != strings.TrimSpace(binding.SubjectID) ||
		envelope.AuthorizationRevision != strings.TrimSpace(binding.AuthorizationRevision) || envelope.InstallationID != codec.installationID || envelope.ExpiresAt <= codec.now().UTC().Unix() {
		return "", errors.New("Tenant identity usage cursor is invalid")
	}
	return envelope.IdentityCursor, nil
}

func (binding TenantIdentityUsageCursorBinding) valid() bool {
	return strings.TrimSpace(binding.ActionKey) != "" && strings.TrimSpace(binding.TenantID) != "" && strings.TrimSpace(binding.SubjectID) != "" && strings.TrimSpace(binding.AuthorizationRevision) != ""
}
