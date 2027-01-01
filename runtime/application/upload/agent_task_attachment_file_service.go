package upload

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
)

type AgentAttachmentRecords interface {
	RecordQueryPort
	ObjectForAction(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error)
}

// The Agent supplies a record location and filename only. File identity and
// ownership are derived from the caller's authorized record projection.
type AgentTaskAttachmentFileRequest struct {
	ObjectKey string
	RecordID  string
	FieldKey  string
	Filename  string
	MaxBytes  int64
}

type AgentTaskAttachmentFile struct {
	Filename    string
	ContentType string
	Bytes       int64
	SHA256      string
	Data        []byte
}

type AgentTaskAttachmentFileService struct {
	subjects *UploadSubjectRegistry
	scans    *FileScanReceiptVerifier
	files    *FileCapabilityService
}

func NewAgentTaskAttachmentFileService(subjects *UploadSubjectRegistry, scans *FileScanReceiptVerifier, files *FileCapabilityService) *AgentTaskAttachmentFileService {
	return &AgentTaskAttachmentFileService{subjects: subjects, scans: scans, files: files}
}

func (s *AgentTaskAttachmentFileService) Open(ctx context.Context, records AgentAttachmentRecords, principal principalmodel.Principal, request AgentTaskAttachmentFileRequest) (AgentTaskAttachmentFile, error) {
	if s == nil || s.subjects == nil || s.scans == nil || s.files == nil || records == nil {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindUnavailable, "agent.task.attachment_source_unavailable", nil, nil)
	}
	request.ObjectKey = strings.TrimSpace(request.ObjectKey)
	request.RecordID = strings.TrimSpace(request.RecordID)
	request.FieldKey = strings.TrimSpace(request.FieldKey)
	request.Filename = strings.TrimSpace(request.Filename)
	if !principal.Known || principal.TenantID == "" || request.ObjectKey == "" || request.RecordID == "" || request.FieldKey == "" ||
		request.Filename == "" || filepath.Base(request.Filename) != request.Filename || request.MaxBytes < 1 {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindBadRequest, "agent.task.attachment_source_invalid", nil, nil)
	}
	object, err := records.ObjectForAction(principal, request.ObjectKey, "read")
	if err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	field, found := uploadField(object, request.FieldKey)
	if !found || !recordpolicy.RecordCanReadObjectFieldForPrincipal(principal, object, field) {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindForbidden, "agent.task.attachment_source_denied", nil, nil)
	}
	record, err := records.GetRecord(ctx, request.ObjectKey, request.RecordID, principal)
	if err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	ref, bound := record.BoundFileNamed(field, request.Filename)
	if !bound || record.RecordID != request.RecordID || record.TenantID != principal.TenantID || record.OwnerUserID == "" ||
		sensitiveDownloadDenied(request.ObjectKey, record, principal) {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindForbidden, "agent.task.attachment_source_denied", nil, nil)
	}
	if err := s.subjects.Authorize(ctx, principal.TenantID, record.OwnerUserID, ref.FileID); err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	evidence, err := s.scans.Status(ctx, principal.TenantID, ref.FileID)
	if err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	if evidence.Status != lifecyclecontract.FileScanClean {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindForbidden, "backend.upload.scan_not_clean", nil, nil)
	}
	if evidence.TenantID != principal.TenantID || evidence.ObjectKey != request.ObjectKey || evidence.FieldKey != request.FieldKey ||
		evidence.ArtifactID != ref.FileID || evidence.Filename != ref.Filename || evidence.Size != ref.Size || evidence.Size > request.MaxBytes ||
		!strings.EqualFold(evidence.ContentType, ref.ContentType) || !strings.EqualFold(evidence.SHA256, ref.ContentSHA256) {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindForbidden, "agent.task.attachment_source_mismatch", nil, nil)
	}
	verified, err := s.files.OpenVerified(ctx, principal.TenantID, runtimeext.VerifiedFileRequest{
		FileVerificationRequest: runtimeext.FileVerificationRequest{
			FileID: ref.FileID, ContentSHA256: ref.ContentSHA256, ScanReceipt: ref.ScanReceipt,
		},
		Binding: runtimeext.FileRecordBinding{ObjectKey: request.ObjectKey, RecordID: request.RecordID, FileIDField: request.FieldKey},
	})
	if err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	defer verified.Content.Close()
	raw, err := io.ReadAll(io.LimitReader(verified.Content, request.MaxBytes+1))
	if err != nil {
		return AgentTaskAttachmentFile{}, err
	}
	if int64(len(raw)) != evidence.Size || int64(len(raw)) > request.MaxBytes || !strings.EqualFold(verified.ContentType, evidence.ContentType) || !strings.EqualFold(verified.ContentSHA256, evidence.SHA256) {
		return AgentTaskAttachmentFile{}, apperror.New(apperror.KindUnavailable, "agent.task.attachment_source_mismatch", errors.New("verified file identity changed while reading"), nil)
	}
	return AgentTaskAttachmentFile{
		Filename: request.Filename, ContentType: strings.ToLower(strings.TrimSpace(evidence.ContentType)),
		Bytes: evidence.Size, SHA256: strings.ToLower(strings.TrimSpace(evidence.SHA256)), Data: raw,
	}, nil
}
