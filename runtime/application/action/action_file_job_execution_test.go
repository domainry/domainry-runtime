package action

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func TestOpenVerifiedFileRequiresExactReadableRecordBinding(t *testing.T) {
	openCalls := 0
	object := definitionmodel.ObjectSchema{Key: "document_source", Fields: []definitionmodel.FieldSchema{{Key: "file_id", Type: recordmodel.RecordFileFieldType}}}
	execution := &businessActionExecution{
		objectGrants: []runtimeext.ActionObjectCapability{{ObjectKey: object.Key, Operations: []string{"get"}}},
		dependencies: BusinessHandlerExecutionDependencies{
			GetRecord: func(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error) {
				return recordmodel.Record{RecordID: "source-1", Data: map[string]any{"file_id": verifiedFileReference("file-other")}}, nil
			},
			OpenVerifiedFile: func(context.Context, string, runtimeext.VerifiedFileRequest) (runtimeext.VerifiedFile, error) {
				openCalls++
				return runtimeext.VerifiedFile{}, nil
			},
			ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) { return object, key == object.Key },
		},
		invocation: actionmodel.ActionInvocation{Principal: principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a"}}},
		action:     definitionmodel.ActionSchema{Key: "document.process", EffectSet: &definitionmodel.ActionEffectSet{Read: []definitionmodel.ActionObjectEffect{{ObjectKey: "document_source"}}}},
		tenant:     runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(), fileGrants: []string{runtimeext.FileOperationOpenVerified},
	}
	_, err := execution.OpenVerifiedFile(t.Context(), runtimeext.VerifiedFileRequest{
		FileVerificationRequest: runtimeext.FileVerificationRequest{FileID: "file-1", ContentSHA256: "sha", ScanReceipt: "receipt"},
		Binding:                 runtimeext.FileRecordBinding{ObjectKey: "document_source", RecordID: "source-1", FileIDField: "file_id"},
	})
	if apperror.CodeOf(err) != "backend.upload.file_record_binding_denied" || openCalls != 0 {
		t.Fatalf("code=%q open calls=%d err=%v", apperror.CodeOf(err), openCalls, err)
	}
}

func TestIssueFileDownloadRequiresGrantAndExactReadableRecordBinding(t *testing.T) {
	issueCalls, openCalls := 0, 0
	source := recordmodel.Record{RecordID: "source-1", Data: map[string]any{"file_id": verifiedFileReference("file-1")}}
	object := definitionmodel.ObjectSchema{Key: "document_source", Fields: []definitionmodel.FieldSchema{{Key: "file_id", Type: recordmodel.RecordFileFieldType}}}
	execution := &businessActionExecution{
		objectGrants: []runtimeext.ActionObjectCapability{{ObjectKey: object.Key, Operations: []string{"get"}}},
		dependencies: BusinessHandlerExecutionDependencies{
			GetRecord: func(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error) {
				return source, nil
			},
			OpenVerifiedFile: func(context.Context, string, runtimeext.VerifiedFileRequest) (runtimeext.VerifiedFile, error) {
				openCalls++
				return runtimeext.VerifiedFile{}, nil
			},
			IssueFileDownload: func(_ context.Context, tenantID string, principal runtimeext.Principal, request runtimeext.FileDownloadRequest) (runtimeext.FileDownloadTicket, error) {
				issueCalls++
				if tenantID != "tenant-a" || principal.UserID != "user-a" || request.Binding.RecordID != "source-1" {
					t.Fatalf("unexpected issue request: tenant=%q principal=%+v request=%+v", tenantID, principal, request)
				}
				return runtimeext.FileDownloadTicket{ProtectedDownload: "/uploads/file-1?download_ticket=token"}, nil
			},
			ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) { return object, key == object.Key },
		},
		principal:  runtimeext.Principal{Known: true, UserID: "user-a", AuthorizationRevision: "auth-1"},
		invocation: actionmodel.ActionInvocation{Principal: principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "user-a", TenantID: "tenant-a"}}},
		action:     definitionmodel.ActionSchema{Key: "document.query", EffectSet: &definitionmodel.ActionEffectSet{Read: []definitionmodel.ActionObjectEffect{{ObjectKey: "document_source"}}}},
		tenant:     runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(),
	}
	request := runtimeext.FileDownloadRequest{
		FileVerificationRequest: runtimeext.FileVerificationRequest{FileID: "file-1", ContentSHA256: "sha", ScanReceipt: "receipt"},
		Binding:                 runtimeext.FileRecordBinding{ObjectKey: "document_source", RecordID: "source-1", FileIDField: "file_id"},
	}
	if _, err := execution.IssueFileDownload(t.Context(), request); apperror.CodeOf(err) != runtimeext.FileActionGrantDeniedErrorCode || issueCalls != 0 {
		t.Fatalf("missing grant code=%q issue calls=%d err=%v", apperror.CodeOf(err), issueCalls, err)
	}
	execution.fileGrants = []string{runtimeext.FileOperationIssueDownload, runtimeext.FileOperationOpenVerified}
	open := runtimeext.VerifiedFileRequest{FileVerificationRequest: request.FileVerificationRequest, Binding: request.Binding}
	for _, state := range []string{"deleted", "staged_delete", "staged_unlink", "wrong_record"} {
		t.Run(state, func(t *testing.T) {
			original := source
			defer func() { source, execution.plans = original, nil }()
			switch state {
			case "deleted":
				source.Deleted = true
			case "staged_delete":
				execution.plans = []transactionmodel.MutationPlan{actionMutationEdgePlan(t, "delete", object.Key, source.RecordID)}
			case "staged_unlink":
				execution.plans = []transactionmodel.MutationPlan{actionMutationEdgePlan(t, "update", object.Key, source.RecordID)}
			case "wrong_record":
				source.RecordID = "source-2"
			}
			if _, err := execution.IssueFileDownload(t.Context(), request); apperror.CodeOf(err) != "backend.upload.file_record_binding_denied" || issueCalls != 0 {
				t.Errorf("issue calls=%d err=%v", issueCalls, err)
			}
			if _, err := execution.OpenVerifiedFile(t.Context(), open); apperror.CodeOf(err) != "backend.upload.file_record_binding_denied" || openCalls != 0 {
				t.Errorf("open calls=%d err=%v", openCalls, err)
			}
		})
	}
	if _, err := execution.OpenVerifiedFile(t.Context(), open); err != nil || openCalls != 1 {
		t.Fatalf("open calls=%d err=%v", openCalls, err)
	}
	ticket, err := execution.IssueFileDownload(t.Context(), request)
	if err != nil || ticket.ProtectedDownload == "" || issueCalls != 1 {
		t.Fatalf("ticket=%+v issue calls=%d err=%v", ticket, issueCalls, err)
	}
	request.FileID = "other-file"
	if _, err := execution.IssueFileDownload(t.Context(), request); apperror.CodeOf(err) != "backend.upload.file_record_binding_denied" || issueCalls != 1 {
		t.Fatalf("mismatch code=%q issue calls=%d err=%v", apperror.CodeOf(err), issueCalls, err)
	}
}

func verifiedFileReference(fileID string) map[string]any {
	return map[string]any{
		"file_id": fileID, "filename": "source.txt", "content_type": "text/plain", "size": int64(3),
		"content_sha256": strings.Repeat("a", 64), "scan_receipt": "receipt",
	}
}

func TestCreateDerivedFilePassesTheInvocationPrincipal(t *testing.T) {
	expected := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "user-a", TenantID: "tenant-a"}}
	var received principalmodel.Principal
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) {
			return definitionmodel.ObjectSchema{Key: key, Fields: []definitionmodel.FieldSchema{{Key: "file_id", Type: "file", Config: map[string]any{"max_size_bytes": 7}}}}, key == "attachment"
		}, CreateDerivedFile: func(_ context.Context, tenantID string, principal principalmodel.Principal, request runtimeext.DerivedFileRequest, policy recordmodel.RecordFileFieldPolicy) (runtimeext.DerivedFileEvidence, error) {
			if tenantID != expected.TenantID || request.IdempotencyKey != "attachment-1" || policy.MaxSizeBytes != 7 || !policy.ScanRequired {
				t.Fatalf("unexpected derived file request: tenant=%q request=%+v", tenantID, request)
			}
			received = principal
			return runtimeext.DerivedFileEvidence{FileVerificationEvidence: runtimeext.FileVerificationEvidence{FileID: "derived-1"}}, nil
		}},
		invocation: actionmodel.ActionInvocation{Principal: expected},
		tenant:     runtimeext.Tenant{ID: expected.TenantID}, unitOfWork: newActionTestUnitOfWork(), fileGrants: []string{runtimeext.FileOperationCreateDerived},
	}
	request := runtimeext.DerivedFileRequest{IdempotencyKey: "attachment-1", ObjectKey: "attachment", FieldKey: "file_id", Filename: "source.txt", ContentType: "text/plain", Content: strings.NewReader("source")}
	if _, err := execution.CreateDerivedFile(t.Context(), request); apperror.CodeOf(err) != runtimeext.FileActionGrantDeniedErrorCode || received.UserID != "" {
		t.Fatalf("missing object authority: %v", err)
	}
	execution.objectGrants = []runtimeext.ActionObjectCapability{{ObjectKey: "attachment", Operations: []string{runtimeext.ObjectCapabilityCreate}}}
	created, err := execution.CreateDerivedFile(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if created.FileID != "derived-1" || !reflect.DeepEqual(received, expected) {
		t.Fatalf("created=%+v principal=%+v", created, received)
	}
}

func TestKnowledgeFilesRequireExplicitGrantsAndRunBeforeWrites(t *testing.T) {
	readCalls, bindCalls := 0, 0
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			ReadKnowledgeFile: func(_ context.Context, tenantID string, principal runtimeext.Principal, request runtimeext.KnowledgeFileReadRequest) (runtimeext.KnowledgeFileEvidence, error) {
				readCalls++
				if tenantID != "tenant-a" || principal.UserID != "user-a" || request.FileID != "file-a" {
					t.Fatalf("unexpected Knowledge read authority: tenant=%q principal=%+v request=%+v", tenantID, principal, request)
				}
				return runtimeext.KnowledgeFileEvidence{ID: request.FileID, TenantID: tenantID, CreatedBy: principal.UserID}, nil
			},
			BindKnowledgeFile: func(_ context.Context, tenantID string, principal runtimeext.Principal, request runtimeext.KnowledgeFileBindingRequest) error {
				bindCalls++
				if tenantID != "tenant-a" || principal.UserID != "user-a" || request.ResourceID != "report-a" {
					t.Fatalf("unexpected Knowledge binding authority: tenant=%q principal=%+v request=%+v", tenantID, principal, request)
				}
				return nil
			},
		},
		principal: runtimeext.Principal{Known: true, UserID: "user-a"}, tenant: runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(),
	}
	if _, err := execution.ReadKnowledgeFile(t.Context(), runtimeext.KnowledgeFileReadRequest{FileID: "file-a"}); apperror.CodeOf(err) != runtimeext.FileActionGrantDeniedErrorCode {
		t.Fatalf("missing read grant code=%q err=%v", apperror.CodeOf(err), err)
	}
	execution.fileGrants = []string{runtimeext.FileOperationReadKnowledge, runtimeext.FileOperationBindKnowledge}
	evidence, err := execution.ReadKnowledgeFile(t.Context(), runtimeext.KnowledgeFileReadRequest{FileID: "file-a"})
	if err != nil || evidence.ID != "file-a" || readCalls != 1 {
		t.Fatalf("evidence=%+v read calls=%d err=%v", evidence, readCalls, err)
	}
	if err := execution.BindKnowledgeFile(t.Context(), runtimeext.KnowledgeFileBindingRequest{FileID: "file-a", Owner: "facility_ops", ResourceType: "work_report", ResourceID: "report-a"}); err != nil || bindCalls != 1 {
		t.Fatalf("bind calls=%d err=%v", bindCalls, err)
	}
	if _, err := execution.unitOfWork.beginDeferredWriting(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := execution.ReadKnowledgeFile(t.Context(), runtimeext.KnowledgeFileReadRequest{FileID: "file-a"}); apperror.CodeOf(err) != runtimeext.ConnectorCallAfterWriteErrorCode || readCalls != 1 {
		t.Fatalf("after-write code=%q read calls=%d err=%v", apperror.CodeOf(err), readCalls, err)
	}
}

func TestRunBusinessJobRequiresGrantAndBusinessMutation(t *testing.T) {
	stageCalls := 0
	newExecution := func(granted bool) *businessActionExecution {
		grants := []string(nil)
		if granted {
			grants = []string{runtimeext.FileOperationRunJob}
		}
		return &businessActionExecution{
			dependencies: BusinessHandlerExecutionDependencies{StageBusinessJob: func(context.Context, string, principalmodel.Principal, runtimeext.BusinessJobRequest) (transactionmodel.RecordMutationCommit, runtimeext.BusinessJobReceipt, error) {
				stageCalls++
				commit := transactionmodel.RecordMutationCommit{Operation: "create", Object: definitionmodel.ObjectSchema{Key: "record_timer"}, Record: recordmodel.Record{RecordID: "job-1"}, RecordID: "job-1"}
				return commit, runtimeext.BusinessJobReceipt{JobID: "job-1"}, nil
			}},
			tenant: runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(), fileGrants: grants,
		}
	}
	request := runtimeext.BusinessJobRequest{JobKey: "import", ObjectKey: "document_import", RecordID: "import-1", ActionKey: "document.process_import", Payload: json.RawMessage(`{}`)}
	denied := newExecution(false)
	if _, err := denied.RunBusinessJob(t.Context(), request); apperror.CodeOf(err) != runtimeext.FileActionGrantDeniedErrorCode || stageCalls != 0 {
		t.Fatalf("code=%q stage calls=%d err=%v", apperror.CodeOf(err), stageCalls, err)
	}
	granted := newExecution(true)
	receipt, err := granted.RunBusinessJob(t.Context(), request)
	if err != nil || receipt.JobID != "job-1" || stageCalls != 1 {
		t.Fatalf("receipt=%+v stage calls=%d err=%v", receipt, stageCalls, err)
	}
	if _, err := granted.canonicalCommits(); apperror.CodeOf(err) != "backend.business_job.requires_business_mutation" {
		t.Fatalf("expected mutation requirement, code=%q err=%v", apperror.CodeOf(err), err)
	}
	granted.setCommits = []transactionmodel.RecordMutationCommit{{Operation: "update", Object: definitionmodel.ObjectSchema{Key: "document_import"}, Record: recordmodel.Record{RecordID: "import-1"}, RecordID: "import-1"}}
	commits, err := granted.canonicalCommits()
	if err != nil || len(commits) != 2 || commits[1].Record.RecordID != "job-1" {
		t.Fatalf("commits=%+v err=%v", commits, err)
	}
}

func TestRunBusinessJobRejectsInvalidOrUnboundedRequestsBeforeStaging(t *testing.T) {
	stageCalls := 0
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{StageBusinessJob: func(context.Context, string, principalmodel.Principal, runtimeext.BusinessJobRequest) (transactionmodel.RecordMutationCommit, runtimeext.BusinessJobReceipt, error) {
			stageCalls++
			return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, nil
		}},
		tenant: runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(), fileGrants: []string{runtimeext.FileOperationRunJob},
	}
	for _, request := range []runtimeext.BusinessJobRequest{
		{JobKey: "job", ObjectKey: "object", RecordID: "record", ActionKey: "action", Payload: json.RawMessage(`[]`)},
		{JobKey: "job", ObjectKey: "object", RecordID: "record", ActionKey: "action", Payload: json.RawMessage(`null`)},
		{JobKey: "job", ObjectKey: "object", RecordID: "record", ActionKey: "action", Payload: json.RawMessage(`{"valid":true}`), MaxAttempts: 101},
		{JobKey: "job", ObjectKey: "object", RecordID: "record", ActionKey: "action", Payload: json.RawMessage(`{"valid":true}`), RetryDelaySeconds: 10, RetryMaxDelaySeconds: 5},
		{JobKey: "job", ObjectKey: "object", RecordID: "record", ActionKey: "action", Payload: json.RawMessage(`{"value":"` + strings.Repeat("x", runtimeext.MaximumBusinessJobPayloadBytes) + `"}`)},
	} {
		if _, err := execution.RunBusinessJob(t.Context(), request); apperror.CodeOf(err) != "backend.business_job.request_invalid" {
			t.Fatalf("request=%+v code=%q err=%v", request, apperror.CodeOf(err), err)
		}
	}
	if stageCalls != 0 {
		t.Fatalf("invalid requests reached staging: calls=%d", stageCalls)
	}
}

func TestRunBusinessJobWorkloadCannotEscalateItsTargetAction(t *testing.T) {
	stageCalls := 0
	bundle := identitysdk.AccessBundle{}
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{StageBusinessJob: func(context.Context, string, principalmodel.Principal, runtimeext.BusinessJobRequest) (transactionmodel.RecordMutationCommit, runtimeext.BusinessJobReceipt, error) {
			stageCalls++
			return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, nil
		}},
		invocation: actionmodel.ActionInvocation{Principal: principalmodel.Principal{Principal: identitysdk.Principal{
			Known: true, TenantID: "tenant-a", UserID: "workflow:directory-sync", RoleKey: "directory_sync_service", AccessBundle: &bundle,
			Workload: &identitysdk.WorkflowWorkloadPrincipalContext{WorkflowKey: "directory-sync", DefinitionVersionID: "definition-1", DefinitionVersion: 1, ReleaseID: "release-1", ReleaseDigest: "digest-1"},
		}}},
		tenant: runtimeext.Tenant{ID: "tenant-a"}, unitOfWork: newActionTestUnitOfWork(), fileGrants: []string{runtimeext.FileOperationRunJob},
	}
	request := runtimeext.BusinessJobRequest{JobKey: "disable", ObjectKey: "identity", RecordID: "identity-1", ActionKey: "identity.disable", Payload: json.RawMessage(`{}`)}
	if _, err := execution.RunBusinessJob(t.Context(), request); apperror.CodeOf(err) != "backend.business_job.target_denied" || stageCalls != 0 {
		t.Fatalf("code=%q stage calls=%d err=%v", apperror.CodeOf(err), stageCalls, err)
	}
}
