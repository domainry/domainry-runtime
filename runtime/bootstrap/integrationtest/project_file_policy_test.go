package integrationtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	upload "github.com/domainry/domainry-runtime/runtime/application/upload"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/blobstore"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/lifecyclemodule"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/runtime/transport/http/uploads"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/lifecyclesdkfixture"
)

const filePolicySource = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"note":"text","contract":"file","proof":"file_list","status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"},
 "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"active"},
 "field_policies":{"contract":{"file":{"max_size_bytes":16,"allowed_mime_types":["text/plain"]}},
 "proof":{"file":{"max_size_bytes":16,"allowed_mime_types":["text/plain"],"max_files":1}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestProjectFileClaimsRequireHostEvidence(t *testing.T) {
	records, obj, user := projectFieldFixture(t, filePolicySource)
	reference := recordmodel.RecordFileReference{FileID: "absent", Filename: "file.txt", Size: 3, ContentType: "text/plain", ContentSHA256: strings.Repeat("a", 64), ScanReceipt: "forged"}
	if _, err := records.CreateRecord(t.Context(), obj.Key, map[string]any{"contract": reference}, user); apperror.CodeOf(err) != "backend.upload.file_reference_verifier_unavailable" {
		t.Fatalf("verifier missing on create: %v", err)
	}
	saved, err := records.CreateRecord(t.Context(), obj.Key, map[string]any{"note": "empty"}, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.UpdateRecord(t.Context(), obj.Key, saved.RecordID, map[string]any{"contract": reference}, user); apperror.CodeOf(err) != "backend.upload.file_reference_verifier_unavailable" {
		t.Fatalf("verifier missing on update: %v", err)
	}
}

func TestProjectFilePolicyWithLifecycleAndHTTP(t *testing.T) {
	ctx := t.Context()
	model, err := projectmodel.Decode([]byte(filePolicySource))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	store, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "files.db"), IntegrationSecretKey: "files-integration"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	binding, err := lifecyclesdkfixture.Open(ctx, store, "files-integration")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(t.Context()) })
	root := t.TempDir()
	blobs, err := blobstore.NewLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := binding.UploadArtifacts(lifecyclesdk.UploadArtifactOptions{Root: root, Fields: lifecyclemodule.NewUploadFieldCatalog(compiled.Objects), Content: blobstore.LifecycleContentStore{Blobs: blobs}})
	if err != nil {
		t.Fatal(err)
	}
	scanner := upload.NewBuiltinFileScanner()
	verifier := upload.NewFileScanReceiptVerifier(artifacts, bytes.Repeat([]byte("k"), 32))
	processor, err := upload.NewFileScanProcessor(artifacts.(upload.DurableFileScanStore), blobs, scanner, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	files, err := upload.NewFileCapabilityService(artifacts, verifier, blobs, scanner, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	subjects := upload.NewUploadSubjectRegistry(store)
	files.BindUploadSubjects(subjects)
	services := runtimetestkit.NewRuntimeServices(ctx, runtimetestkit.RuntimeServicesConfig{ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: compiled.Objects, Store: store, ValidateFileReferences: files.ValidateRecordReferences})
	app := services.Applications()
	obj := compiled.Objects[0]
	actor := projectFieldActor(obj, "tenant-primary")
	owner := actor
	access := upload.NewUploadAccessApplicationService(app.Schema, app.Audit, app.Records, subjects)
	handler := uploads.NewUploadsHandler(uploads.UploadsDependencies{Access: access, Blobs: blobs, Subjects: subjects, Scans: verifier, Artifacts: artifacts,
		Principal: func(*http.Request) principalmodel.Principal { return actor },
		WriteError: func(w http.ResponseWriter, _ *http.Request, status int, code string, _ ...string) {
			http.Error(w, code, status)
		},
		WriteServiceError: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, apperror.CodeOf(err), http.StatusForbidden)
		},
		WriteJSON: func(w http.ResponseWriter, status int, value any) {
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(value); err != nil {
				t.Error(err)
			}
		},
	})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	dispatch := func(req *http.Request) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, req)
		return recorder
	}
	send := func(data string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", "purchase.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/uploads?object_key=purchase&field_key=contract", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		return dispatch(req)
	}
	for _, bad := range []string{"%PDF-1.4\n", strings.Repeat("x", 17)} {
		if r := send(bad); r.Code < 400 || r.Code >= 500 {
			t.Fatalf("bad upload: %d %s", r.Code, r.Body)
		}
	}
	const content = "order evidence"
	response := send(content)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", response.Code, response.Body)
	}
	var ref recordmodel.RecordFileReference
	if err := json.Unmarshal(response.Body.Bytes(), &ref); err != nil || ref.FileID == "" {
		t.Fatalf("reference %v: %v", ref, err)
	}
	ref.ScanReceipt = "unverified"
	create := func(field string, value any) error {
		_, err := app.Records.CreateRecord(ctx, obj.Key, map[string]any{field: value}, actor)
		return err
	}
	want := func(err error, code string) {
		t.Helper()
		if err == nil || apperror.CodeOf(err) != code {
			t.Fatalf("expected %s, got %v (%s)", code, err, apperror.CodeOf(err))
		}
	}
	want(create("contract", ref), "backend.upload.scan_not_clean")
	if count, err := processor.ProcessPending(ctx, 10); err != nil || count != 1 {
		t.Fatalf("pending=%d err=%v", count, err)
	}
	status := dispatch(httptest.NewRequest(http.MethodGet, "/uploads/"+ref.FileID+"/scan", nil))
	var evidence lifecyclecontract.FileScanEvidence
	if err = json.Unmarshal(status.Body.Bytes(), &evidence); err != nil || evidence.Receipt == "" || evidence.Status != lifecyclecontract.FileScanClean {
		t.Fatalf("scan: %s (%v)", status.Body, err)
	}
	ref.ScanReceipt = evidence.Receipt
	forged := ref
	forged.ScanReceipt = "forged"
	want(create("contract", forged), "backend.upload.scan_not_clean")
	want(create("proof", []any{ref}), "backend.upload.file_identity_mismatch")
	want(create("proof", []any{ref, ref}), "backend.validation.file_count")
	actor = projectFieldActor(obj, "tenant-other")
	want(create("contract", ref), "backend.upload.subject_binding_denied")
	actor = owner
	order, err := app.Records.CreateRecord(ctx, obj.Key, map[string]any{"contract": ref}, actor)
	if err != nil {
		t.Fatal(err)
	}
	url := "/uploads/" + ref.FileID + "?object_key=purchase&field_key=contract&record_id=" + order.RecordID
	get := func() *httptest.ResponseRecorder { return dispatch(httptest.NewRequest(http.MethodGet, url, nil)) }
	if r := get(); r.Code != 200 || r.Body.String() != content {
		t.Fatalf("download: %d %s", r.Code, r.Body)
	}
	attachments := upload.NewAgentTaskAttachmentFileService(subjects, verifier, files)
	attach := func(field, filename string, limit int64) (upload.AgentTaskAttachmentFile, error) {
		return attachments.Open(ctx, app.Records, actor, upload.AgentTaskAttachmentFileRequest{
			ObjectKey: obj.Key, RecordID: order.RecordID, FieldKey: field, Filename: filename, MaxBytes: limit,
		})
	}
	t.Run("agent_attachment", func(t *testing.T) {
		file, err := attach("contract", ref.Filename, 16)
		if err != nil || string(file.Data) != content || file.SHA256 != ref.ContentSHA256 || file.Bytes != ref.Size {
			t.Fatalf("agent attachment: %+v %v", file, err)
		}
		for _, test := range []struct {
			field, name string
			limit       int64
		}{{"contract", "other.txt", 16}, {"proof", ref.Filename, 16}, {"note", ref.Filename, 16}, {"contract", ref.Filename, ref.Size - 1}} {
			if got, err := attach(test.field, test.name, test.limit); err == nil || len(got.Data) != 0 {
				t.Fatalf("agent accepted %+v: %v", test, err)
			}
		}
	})
	t.Run("record_lifecycle", func(t *testing.T) {
		if err := app.Records.DeleteRecord(ctx, obj.Key, order.RecordID, actor); err != nil {
			t.Fatal(err)
		}
		if r := get(); r.Code != http.StatusForbidden || strings.Contains(r.Body.String(), content) {
			t.Errorf("download after deletion: %d %s", r.Code, r.Body)
		}
		if got, err := attach("contract", ref.Filename, 16); apperror.CodeOf(err) != "agent.task.attachment_source_denied" || len(got.Data) != 0 {
			t.Errorf("agent attachment after deletion: %v", err)
		}
		if _, err := app.Records.RestoreRecord(ctx, obj.Key, order.RecordID, actor); err != nil {
			t.Fatal(err)
		}
		if r := get(); r.Code != http.StatusOK || r.Body.String() != content {
			t.Fatalf("download after restore: %d %s", r.Code, r.Body)
		}
		if got, err := attach("contract", ref.Filename, 16); err != nil || string(got.Data) != content {
			t.Fatalf("agent attachment after restore: %v", err)
		}
	})
	actor = projectFieldActor(obj, "tenant-other")
	if r := get(); r.Code == 200 {
		t.Fatal("download remained accessible after tenant switch")
	}
	if got, err := attach("contract", ref.Filename, 16); err == nil || len(got.Data) != 0 {
		t.Fatal("agent attachment after tenant switch")
	}
	actor = accessfixture.Attach(owner, accessfixture.Bundle{Key: "revoked"})
	if r := get(); r.Code != http.StatusForbidden {
		t.Fatalf("download after revocation: %d %s", r.Code, r.Body)
	}
	if got, err := attach("contract", ref.Filename, 16); err == nil || len(got.Data) != 0 {
		t.Fatal("agent attachment after revocation")
	}
	actor = owner
	csvData := func(values ...recordmodel.RecordFileReference) []byte {
		t.Helper()
		var data bytes.Buffer
		w := csv.NewWriter(&data)
		if err := w.Write([]string{"contract"}); err != nil {
			t.Fatal(err)
		}
		for _, value := range values {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err = w.Write([]string{string(raw)}); err != nil {
				t.Fatal(err)
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	badBatch := csvData(ref, forged)
	preview, err := app.Records.PreviewImport(ctx, obj.Key, badBatch, actor)
	if err != nil || preview.CanApply || preview.InvalidRows != 1 || len(preview.Rows) != 2 || !preview.Rows[0].Valid || preview.Rows[1].Issues[0].Code != "backend.upload.scan_not_clean" {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	_, err = app.Records.ApplyImport(ctx, obj.Key, badBatch, actor)
	want(err, "backend.import.invalid_rows")
	if _, err := app.Records.ApplyImport(ctx, obj.Key, csvData(ref), actor); err != nil {
		t.Fatalf("import clean reference: %v", err)
	}
	if page, err := app.Records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, actor); err != nil || len(page.Items) != 2 {
		t.Fatalf("import count: %d %v", len(page.Items), err)
	}
	policy, err := access.UploadPolicy(ctx, obj.Key, "proof", actor)
	if err != nil {
		t.Fatal(err)
	}
	derive := func(key, content, mime string) (runtimeext.DerivedFileEvidence, error) {
		return files.CreateDerived(ctx, actor.TenantID, actor, runtimeext.DerivedFileRequest{ObjectKey: obj.Key, FieldKey: "proof", Filename: "summary.txt", IdempotencyKey: key, ContentType: mime, Content: strings.NewReader(content)}, policy)
	}
	_, err = derive("too_big", strings.Repeat("x", 17), "text/plain")
	want(err, "backend.upload.derived_file_too_large")
	_, err = derive("wrong_media", "%PDF-1.4", "application/pdf")
	want(err, "backend.upload.mime_type_denied")
	for range 2 {
		denied, err := derive("wrong_content", "%PDF-1.4", "text/plain")
		want(err, "backend.upload.scan_not_clean")
		if denied.ScanReceipt != "" {
			t.Fatal("quarantine issued a clean receipt")
		}
	}
	derived, err := derive("valid", "summary", "text/plain")
	if err != nil || derived.Provider != scanner.Descriptor().Provider || derived.ScanReceipt == "" || derived.ProtectedDownload != "/uploads/"+derived.FileID {
		t.Fatalf("derived=%+v err=%v", derived, err)
	}
	proof := recordmodel.RecordFileReference{FileID: derived.FileID, Filename: derived.FileVerificationEvidence.Filename, ContentType: derived.ContentType, Size: derived.Size, ContentSHA256: derived.ContentSHA256, ScanReceipt: derived.ScanReceipt}
	if _, err := app.Records.UpdateRecord(ctx, obj.Key, order.RecordID, map[string]any{"proof": []any{proof}}, actor); err != nil {
		t.Fatal(err)
	}
	if got, err := attach("proof", proof.Filename, 16); err != nil || string(got.Data) != "summary" {
		t.Fatalf("agent attachment from file list: %v", err)
	}
	if _, err := app.Records.UpdateRecord(ctx, obj.Key, order.RecordID, map[string]any{"contract": nil}, actor); err != nil {
		t.Fatal(err)
	}
	if r := get(); r.Code != http.StatusForbidden {
		t.Fatalf("download after unlink: %d", r.Code)
	}
	if got, err := attach("contract", ref.Filename, 16); err == nil || len(got.Data) != 0 {
		t.Fatal("agent attachment after unlink")
	}
	tenantDigest := sha256.Sum256([]byte(actor.TenantID))
	path := filepath.Join(root, "tenant-"+hex.EncodeToString(tenantDigest[:16]), ref.Filename)
	if err := os.WriteFile(path, bytes.Repeat([]byte("X"), int(ref.Size)), 0600); err != nil {
		t.Fatal(err)
	}
	want(create("contract", ref), "backend.upload.file_identity_mismatch")
	if err := blobs.Delete(ctx, actor.TenantID, ref.Filename); err != nil {
		t.Fatal(err)
	}
	want(create("contract", ref), "backend.upload.file_identity_mismatch")
}
