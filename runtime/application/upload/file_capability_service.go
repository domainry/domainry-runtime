package upload

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

var derivedContentTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)

// FileCapabilityService is the Runtime-owned byte boundary used by generated
// project Actions. It never accepts a tenant path or a host filesystem path.
type FileCapabilityService struct {
	store    lifecyclecontract.UploadFileArtifactStore
	verifier *FileScanReceiptVerifier
	fileContentScanner
	tickets  *FileDownloadTicketService
	subjects *UploadSubjectRegistry
}

func NewFileCapabilityService(store lifecyclecontract.UploadFileArtifactStore, verifier *FileScanReceiptVerifier, blobs runtimefile.BlobStore, scanner runtimefile.FileScanner, clock func() time.Time, tickets ...*FileDownloadTicketService) (*FileCapabilityService, error) {
	if store == nil || verifier == nil || blobs == nil {
		return nil, fmt.Errorf("file capability artifact store, verifier and blob store are required")
	}
	if scanner == nil || !validFileAdapterDescriptor(scanner.Descriptor()) {
		return nil, fmt.Errorf("file capability scanner is required")
	}
	if !validFileAdapterDescriptor(blobs.Descriptor()) {
		return nil, fmt.Errorf("file capability blob store descriptor is required")
	}
	if clock == nil {
		clock = time.Now
	}
	var downloadTickets *FileDownloadTicketService
	if len(tickets) > 0 {
		downloadTickets = tickets[0]
	}
	return &FileCapabilityService{store: store, verifier: verifier, fileContentScanner: fileContentScanner{blobs: blobs, scanner: scanner, clock: clock}, tickets: downloadTickets}, nil
}

func (s *FileCapabilityService) VerifyClean(ctx context.Context, tenantID string, request runtimeext.FileVerificationRequest) (runtimeext.FileVerificationEvidence, error) {
	if principal, claiming := ctx.Value(uploadClaimPrincipalKey{}).(principalmodel.Principal); claiming && !principal.SystemScope.Valid() {
		if s == nil || s.subjects == nil {
			return runtimeext.FileVerificationEvidence{}, uploadAccessError(apperror.KindForbidden, "backend.upload.subject_binding_denied")
		}
		if err := s.subjects.Authorize(ctx, tenantID, principal.UserID, request.FileID); err != nil {
			return runtimeext.FileVerificationEvidence{}, err
		}
	}
	evidence, err := s.verifier.VerifyClean(ctx, tenantID, request.FileID, request.ContentSHA256, request.ScanReceipt)
	if err != nil {
		return runtimeext.FileVerificationEvidence{}, err
	}
	return runtimeext.FileVerificationEvidence{
		FileID: evidence.ArtifactID, ObjectKey: evidence.ObjectKey, FieldKey: evidence.FieldKey, ContentSHA256: evidence.SHA256, Filename: evidence.Filename, ContentType: evidence.ContentType,
		Size: evidence.Size, Status: evidence.Status, Provider: evidence.Provider, EvidenceRef: evidence.EvidenceRef, ScanReceipt: evidence.Receipt,
	}, nil
}

// VerifyRecordReference validates a structured Record file reference against
// Runtime-owned upload, subject and scanner evidence. Direct Record writes may
// only claim the exact Object/Field that authorized the upload.
func (s *FileCapabilityService) VerifyRecordReference(ctx context.Context, tenantID string, principal principalmodel.Principal, objectKey, fieldKey string, reference recordmodel.RecordFileReference, scanRequired bool) error {
	if s == nil || s.verifier == nil || s.subjects == nil {
		return errors.New("backend.upload.file_reference_verifier_unavailable")
	}
	if err := s.subjects.Authorize(ctx, tenantID, principal.UserID, reference.FileID); err != nil {
		return err
	}
	evidence, err := s.verifier.Status(ctx, tenantID, reference.FileID)
	if err != nil {
		return err
	}
	if evidence.TenantID != tenantID || principal.TenantID != tenantID || evidence.ObjectKey != strings.TrimSpace(objectKey) || evidence.FieldKey != strings.TrimSpace(fieldKey) || evidence.ArtifactID != reference.FileID || evidence.Filename != reference.Filename || !strings.EqualFold(evidence.ContentType, reference.ContentType) || evidence.Size != reference.Size || !strings.EqualFold(evidence.SHA256, reference.ContentSHA256) {
		return errors.New("backend.upload.file_identity_mismatch")
	}
	if scanRequired {
		if _, err := s.verifier.VerifyClean(ctx, tenantID, reference.FileID, reference.ContentSHA256, reference.ScanReceipt); err != nil {
			return err
		}
	}
	info, err := s.blobs.Stat(ctx, tenantID, evidence.Filename)
	if err != nil || info.Size != evidence.Size || !strings.EqualFold(info.ContentSHA256, evidence.SHA256) {
		return errors.New("backend.upload.file_identity_mismatch")
	}
	return nil
}

func (s *FileCapabilityService) ValidateRecordReferences(ctx context.Context, object definitionmodel.ObjectSchema, values map[string]any, principal principalmodel.Principal) error {
	for _, field := range object.Fields {
		if _, changed := values[field.Key]; !changed || field.Type != recordmodel.RecordFileFieldType && field.Type != recordmodel.RecordFileListFieldType {
			continue
		}
		policy, err := recordmodel.RecordFileFieldPolicyFor(field)
		if err != nil {
			return apperror.New(apperror.KindBadRequest, "backend.upload.field_policy_invalid", err, map[string]string{"field": field.Key})
		}
		references, err := recordmodel.RecordFileReferences(field, values[field.Key])
		if err != nil {
			code := "backend.validation.file_reference"
			if contract, ok := err.(*recordmodel.RecordFileContractError); ok {
				code = contract.Code
			}
			return apperror.New(apperror.KindBadRequest, code, err, map[string]string{"field": field.Key})
		}
		for _, reference := range references {
			if err := s.VerifyRecordReference(ctx, principal.TenantID, principal, object.Key, field.Key, reference, policy.ScanRequired); err != nil {
				kind := apperror.KindBadRequest
				code := "backend.upload.file_identity_mismatch"
				if apperror.CodeOf(err) == "backend.upload.subject_binding_denied" {
					kind, code = apperror.KindForbidden, "backend.upload.subject_binding_denied"
				} else if errors.Is(err, ErrFileNotClean) || errors.Is(err, ErrFileScanReceiptInvalid) {
					code = "backend.upload.scan_not_clean"
				}
				return apperror.New(kind, code, err, map[string]string{"field": field.Key, "file_id": reference.FileID})
			}
		}
	}
	return nil
}

func (s *FileCapabilityService) BindUploadSubjects(subjects *UploadSubjectRegistry) {
	s.subjects = subjects
}

func (s *FileCapabilityService) OpenVerified(ctx context.Context, tenantID string, request runtimeext.VerifiedFileRequest) (runtimeext.VerifiedFile, error) {
	evidence, err := s.VerifyClean(ctx, tenantID, request.FileVerificationRequest)
	if err != nil {
		return runtimeext.VerifiedFile{}, err
	}
	// The scan evidence keeps the field that authorized the original upload.
	// The Action executor separately authorizes Binding against the exact
	// caller-readable record that currently references this immutable file ID.
	// Those bindings legitimately differ after a trusted Action promotes an
	// upload into a source, version, or other business record.
	reader, err := s.blobs.Open(ctx, tenantID, evidence.Filename)
	if err != nil {
		return runtimeext.VerifiedFile{}, fmt.Errorf("backend.upload.file_unavailable: %w", err)
	}
	defer reader.Close()
	content, err := io.ReadAll(io.LimitReader(reader, evidence.Size+1))
	if err != nil {
		return runtimeext.VerifiedFile{}, fmt.Errorf("backend.upload.file_unavailable: %w", err)
	}
	digest := sha256.Sum256(content)
	if int64(len(content)) != evidence.Size || !strings.EqualFold(hex.EncodeToString(digest[:]), evidence.ContentSHA256) {
		return runtimeext.VerifiedFile{}, errors.New("backend.upload.file_identity_mismatch")
	}
	return runtimeext.VerifiedFile{FileVerificationEvidence: evidence, Filename: evidence.Filename, ContentType: evidence.ContentType, Content: io.NopCloser(bytes.NewReader(content))}, nil
}

func (s *FileCapabilityService) IssueDownload(ctx context.Context, tenantID string, principal runtimeext.Principal, request runtimeext.FileDownloadRequest) (runtimeext.FileDownloadTicket, error) {
	if s.tickets == nil {
		return runtimeext.FileDownloadTicket{}, errors.New("backend.upload.download_ticket_unavailable")
	}
	if _, err := s.VerifyClean(ctx, tenantID, request.FileVerificationRequest); err != nil {
		return runtimeext.FileDownloadTicket{}, err
	}
	return s.tickets.Issue(ctx, tenantID, principal.UserID, principal.AuthorizationRevision, request)
}

func (s *FileCapabilityService) CreateDerived(ctx context.Context, tenantID string, principal principalmodel.Principal, request runtimeext.DerivedFileRequest, policy recordmodel.RecordFileFieldPolicy) (runtimeext.DerivedFileEvidence, error) {
	if err := ctx.Err(); err != nil {
		return runtimeext.DerivedFileEvidence{}, err
	}
	tenantID, idempotencyKey := strings.TrimSpace(tenantID), strings.TrimSpace(request.IdempotencyKey)
	filename, contentType := strings.TrimSpace(request.Filename), strings.ToLower(strings.TrimSpace(request.ContentType))
	if tenantID == "" || idempotencyKey == "" || strings.TrimSpace(request.ObjectKey) == "" || strings.TrimSpace(request.FieldKey) == "" || filename == "" || filepath.Base(filename) != filename || !derivedContentTypePattern.MatchString(contentType) || request.Content == nil {
		return runtimeext.DerivedFileEvidence{}, errors.New("backend.upload.derived_file_request_invalid")
	}
	if !policy.ScanRequired || policy.MaxSizeBytes < 1 || policy.MaxSizeBytes > recordmodel.RecordFileMaximumSizeBytes {
		return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.field_policy_invalid")
	}
	if !policy.AllowsContentType(contentType) {
		return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.mime_type_denied")
	}
	bindSubject := !principal.SystemScope.Valid()
	if bindSubject {
		if err := uploadAuthorizePrincipal(principal); err != nil {
			return runtimeext.DerivedFileEvidence{}, err
		}
		if s.subjects == nil || principal.TenantID != tenantID {
			return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindForbidden, "backend.upload.subject_binding_denied")
		}
	}
	identity := sha256.Sum256([]byte(strings.Join([]string{tenantID, idempotencyKey, strings.TrimSpace(request.ObjectKey), strings.TrimSpace(request.FieldKey)}, "\x00")))
	fileID, err := entityid.Derive("art", "runtime.derived-file", tenantID, idempotencyKey, request.ObjectKey, request.FieldKey)
	if err != nil {
		return runtimeext.DerivedFileEvidence{}, fmt.Errorf("backend.upload.derived_file_identity_failed: %w", err)
	}
	stageNonce := [16]byte{}
	if _, err := rand.Read(stageNonce[:]); err != nil {
		return runtimeext.DerivedFileEvidence{}, fmt.Errorf("backend.upload.derived_file_storage_unavailable: %w", err)
	}
	staged, err := s.blobs.Stage(ctx, runtimefile.BlobStageRequest{TenantID: tenantID, StageID: fileID + ":" + hex.EncodeToString(stageNonce[:]), Content: request.Content, MaxBytes: policy.MaxSizeBytes})
	if err != nil {
		if errors.Is(err, runtimefile.ErrBlobTooLarge) {
			return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.derived_file_too_large")
		}
		return runtimeext.DerivedFileEvidence{}, fmt.Errorf("backend.upload.derived_file_read_failed: %w", err)
	}
	defer func() { _ = s.blobs.Delete(context.WithoutCancel(ctx), tenantID, staged.BlobKey) }()
	digest, size := staged.ContentSHA256, staged.Size
	if size < 1 {
		return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.empty_file")
	}
	extension := filepath.Ext(filename)
	filenameDigest := sha256.Sum256([]byte(filename))
	storageName := digest + "-" + hex.EncodeToString(identity[16:24]) + "-" + hex.EncodeToString(filenameDigest[:4]) + extension
	artifact := lifecyclecontract.UploadArtifact{
		ArtifactID: fileID, TenantID: tenantID, ObjectKey: strings.TrimSpace(request.ObjectKey), FieldKey: strings.TrimSpace(request.FieldKey),
		Filename: storageName, ContentType: contentType, SHA256: digest, Size: size, CreatedAt: s.clock().UTC(),
	}
	scan, err := s.prepareDerivedUpload(ctx, artifact, staged.BlobKey, principal)
	if err != nil {
		return runtimeext.DerivedFileEvidence{}, err
	}
	if scan.Status == lifecyclecontract.FileScanPending {
		scan, err = s.scan(ctx, scan)
		if err != nil {
			return runtimeext.DerivedFileEvidence{}, fmt.Errorf("scan derived file: %w", err)
		}
		if err := s.store.RecordFileScan(ctx, scan); err != nil {
			return runtimeext.DerivedFileEvidence{}, err
		}
	}
	if scan.Status != lifecyclecontract.FileScanClean {
		return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.scan_not_clean")
	}
	return s.derivedFileResult(ctx, tenantID, filename, contentType, scan)
}

// Bind the uploader before publishing a pending artifact. Neither a failed
// scan nor a replay by a different principal may assign the subject later.
func (s *FileCapabilityService) prepareDerivedUpload(ctx context.Context, artifact lifecyclecontract.UploadArtifact, stageKey string, principal principalmodel.Principal) (lifecyclecontract.FileScanEvidence, error) {
	existing, err := s.store.FindFileScan(ctx, artifact.TenantID, artifact.ArtifactID)
	if err == nil {
		return s.replayDerivedUpload(ctx, artifact, existing, principal)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return lifecyclecontract.FileScanEvidence{}, err
	}
	if !principal.SystemScope.Valid() {
		if err := s.subjects.Ensure(ctx, artifact, principal); err != nil {
			return lifecyclecontract.FileScanEvidence{}, err
		}
	}
	if _, err := s.blobs.Commit(ctx, runtimefile.BlobCommitRequest{TenantID: artifact.TenantID, StageKey: stageKey, BlobKey: artifact.Filename, ContentSHA256: artifact.SHA256, Size: artifact.Size}); err != nil {
		if errors.Is(err, runtimefile.ErrBlobIdentityConflict) {
			return lifecyclecontract.FileScanEvidence{}, errors.New("backend.upload.derived_file_idempotency_conflict")
		}
		return lifecyclecontract.FileScanEvidence{}, fmt.Errorf("backend.upload.derived_file_save_failed: %w", err)
	}
	if err := s.store.RegisterUpload(ctx, artifact); err != nil {
		// A concurrent registration may have won or its acknowledgement may
		// have been lost. Never remove bytes referenced by the winning upload.
		current, lookupErr := s.store.FindFileScan(ctx, artifact.TenantID, artifact.ArtifactID)
		if lookupErr == nil && current.Filename == artifact.Filename {
			return s.replayDerivedUpload(ctx, artifact, current, principal)
		}
		if lookupErr == nil || errors.Is(lookupErr, sql.ErrNoRows) {
			_ = s.blobs.Delete(context.WithoutCancel(ctx), artifact.TenantID, artifact.Filename)
		}
		return lifecyclecontract.FileScanEvidence{}, err
	}
	return lifecyclecontract.FileScanEvidence{
		ArtifactID: artifact.ArtifactID, TenantID: artifact.TenantID, Filename: artifact.Filename, ContentType: artifact.ContentType,
		ObjectKey: artifact.ObjectKey, FieldKey: artifact.FieldKey, SHA256: artifact.SHA256, Size: artifact.Size, Status: lifecyclecontract.FileScanPending,
	}, nil
}

func (s *FileCapabilityService) replayDerivedUpload(ctx context.Context, artifact lifecyclecontract.UploadArtifact, existing lifecyclecontract.FileScanEvidence, principal principalmodel.Principal) (lifecyclecontract.FileScanEvidence, error) {
	if existing.TenantID != artifact.TenantID || existing.ArtifactID != artifact.ArtifactID || existing.Filename != artifact.Filename || existing.ContentType != artifact.ContentType || existing.ObjectKey != artifact.ObjectKey || existing.FieldKey != artifact.FieldKey || existing.Size != artifact.Size || !strings.EqualFold(existing.SHA256, artifact.SHA256) {
		return lifecyclecontract.FileScanEvidence{}, errors.New("backend.upload.derived_file_idempotency_conflict")
	}
	if !principal.SystemScope.Valid() {
		if err := s.subjects.Authorize(ctx, artifact.TenantID, principal.UserID, artifact.ArtifactID); err != nil {
			return lifecyclecontract.FileScanEvidence{}, err
		}
	}
	current, err := s.blobs.Stat(ctx, artifact.TenantID, existing.Filename)
	if err != nil {
		return lifecyclecontract.FileScanEvidence{}, fmt.Errorf("backend.upload.derived_file_unavailable: %w", err)
	}
	if current.Size != artifact.Size || !strings.EqualFold(current.ContentSHA256, artifact.SHA256) {
		return lifecyclecontract.FileScanEvidence{}, errors.New("backend.upload.derived_file_identity_mismatch")
	}
	return existing, nil
}

func (s *FileCapabilityService) derivedFileResult(ctx context.Context, tenantID, filename, contentType string, scan lifecyclecontract.FileScanEvidence) (runtimeext.DerivedFileEvidence, error) {
	verified, err := s.verifier.Status(ctx, tenantID, scan.ArtifactID)
	if err != nil {
		return runtimeext.DerivedFileEvidence{}, err
	}
	if verified.Status != lifecyclecontract.FileScanClean || verified.Receipt == "" {
		return runtimeext.DerivedFileEvidence{}, uploadAccessError(apperror.KindBadRequest, "backend.upload.scan_not_clean")
	}
	return runtimeext.DerivedFileEvidence{
		FileVerificationEvidence: runtimeext.FileVerificationEvidence{FileID: verified.ArtifactID, ObjectKey: verified.ObjectKey, FieldKey: verified.FieldKey, ContentSHA256: verified.SHA256, Filename: verified.Filename, ContentType: verified.ContentType, Size: verified.Size, Status: verified.Status, Provider: verified.Provider, EvidenceRef: verified.EvidenceRef, ScanReceipt: verified.Receipt},
		Filename:                 filename, ContentType: contentType, ProtectedDownload: "/uploads/" + verified.ArtifactID,
	}, nil
}
