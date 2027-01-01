package record

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-data-exchange-sdk/modulehost"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

// DataExchangeProviders is the Runtime-owned anti-corruption boundary exposed
// to either the in-process Module or the SaaS Binding. It contains no file/job
// persistence: Runtime remains responsible only for authorized Record domain
// validation, mutation and projection.
type DataExchangeProviders struct {
	mu              sync.Mutex
	frozen          bool
	importer        *RecordImportApplicationService
	exporter        *RecordExportApplicationService
	resolve         func(context.Context, string, string) principalmodel.Principal
	imports         map[recordImportJob]*recordDataExchangeImportAttempt
	importProviders map[string]modulehost.ImportProvider
	exportProviders map[string]modulehost.ExportProvider
	notify          func(context.Context, notificationmodel.NotificationIntent) error
	now             func() time.Time
}

var (
	ErrDataExchangeProviderRegistryRequired = errors.New("Data Exchange provider registry is required")
	ErrDataExchangeProviderRegistryFrozen   = errors.New("Data Exchange provider registry is frozen")
	ErrDataExchangeProviderKeyInvalid       = errors.New("Data Exchange provider key is invalid")
	ErrDataExchangeProviderRequired         = errors.New("Data Exchange provider is required")
	ErrDataExchangeProviderDuplicate        = errors.New("Data Exchange provider is already registered")
	ErrDataExchangeProviderKeyReserved      = errors.New("Data Exchange provider key is reserved")
)

var dataExchangeProviderKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)

type recordImportJob struct {
	tenantID, jobID string
}

// Keep duplicate detection local to one worker attempt. Identity and field
// permissions must be resolved again for every chunk.
type recordDataExchangeImportAttempt struct {
	mu                          sync.Mutex
	attempt                     int
	actorID, roleKey, objectKey string
	seen                        map[string]int
}

func NewDataExchangeProviders(resolve func(context.Context, string, string) principalmodel.Principal) *DataExchangeProviders {
	return &DataExchangeProviders{resolve: resolve, imports: map[recordImportJob]*recordDataExchangeImportAttempt{}, importProviders: map[string]modulehost.ImportProvider{}, exportProviders: map[string]modulehost.ExportProvider{}}
}

// RegisterImportProvider attaches an application-owned atomic or row-batch
// provider to the shared Module/SaaS host bridge.
func (p *DataExchangeProviders) RegisterImportProvider(key string, provider modulehost.ImportProvider) error {
	if p == nil {
		return ErrDataExchangeProviderRegistryRequired
	}
	key = strings.TrimSpace(key)
	if !dataExchangeProviderKeyPattern.MatchString(key) {
		return fmt.Errorf("%w: %q", ErrDataExchangeProviderKeyInvalid, key)
	}
	if key == "records" {
		return fmt.Errorf("%w: %s", ErrDataExchangeProviderKeyReserved, key)
	}
	if provider == nil {
		return fmt.Errorf("%w: import %s", ErrDataExchangeProviderRequired, key)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen {
		return ErrDataExchangeProviderRegistryFrozen
	}
	if _, exists := p.importProviders[key]; exists {
		return fmt.Errorf("%w: import %s", ErrDataExchangeProviderDuplicate, key)
	}
	p.importProviders[key] = provider
	return nil
}

func (p *DataExchangeProviders) Bind(importer *RecordImportApplicationService, exporter *RecordExportApplicationService) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.importer, p.exporter = importer, exporter
}

func (p *DataExchangeProviders) ConfigureResolver(resolve func(context.Context, string, string) principalmodel.Principal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resolve = resolve
}

func (p *DataExchangeProviders) ConfigureExportNotifications(notify func(context.Context, notificationmodel.NotificationIntent) error, now func() time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notify, p.now = notify, now
}

// RegisterExportProvider attaches an application-owned provider to the shared
// Module/SaaS host bridge. The registry owns no job or artifact state.
func (p *DataExchangeProviders) RegisterExportProvider(key string, provider modulehost.ExportProvider) error {
	if p == nil {
		return ErrDataExchangeProviderRegistryRequired
	}
	key = strings.TrimSpace(key)
	if !dataExchangeProviderKeyPattern.MatchString(key) {
		return fmt.Errorf("%w: %q", ErrDataExchangeProviderKeyInvalid, key)
	}
	if key == "records" {
		return fmt.Errorf("%w: %s", ErrDataExchangeProviderKeyReserved, key)
	}
	if provider == nil {
		return fmt.Errorf("%w: export %s", ErrDataExchangeProviderRequired, key)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen {
		return ErrDataExchangeProviderRegistryFrozen
	}
	if _, exists := p.exportProviders[key]; exists {
		return fmt.Errorf("%w: export %s", ErrDataExchangeProviderDuplicate, key)
	}
	p.exportProviders[key] = provider
	return nil
}

// Freeze closes provider composition. Provider lookup remains available, but
// no startup or request path can replace an owner implementation afterwards.
func (p *DataExchangeProviders) Freeze() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frozen = true
}

func (p *DataExchangeProviders) Frozen() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.frozen
}

func (p *DataExchangeProviders) ImportProvider(key string) (modulehost.ImportProvider, bool) {
	key = strings.TrimSpace(key)
	if key == "records" {
		return dataExchangeImportProvider{owner: p}, true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	provider, ok := p.importProviders[key]
	return provider, ok
}
func (p *DataExchangeProviders) ExportProvider(key string) (modulehost.ExportProvider, bool) {
	key = strings.TrimSpace(key)
	if key == "records" {
		return dataExchangeExportProvider{owner: p}, true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	provider, ok := p.exportProviders[key]
	return provider, ok
}

func (p *DataExchangeProviders) principal(ctx context.Context, scope dataexchange.Scope) principalmodel.Principal {
	value := principalmodel.Principal{}
	// Scope is authenticated by Data Exchange (or restored from its durable job),
	// while SDK HTTP middleware does not publish Foundation request context.
	// Identity must receive the trusted tenant before resolving the subject.
	ctx = requestcontext.WithTenantID(ctx, strings.TrimSpace(scope.TenantID))
	ctx = requestcontext.WithActorID(ctx, strings.TrimSpace(scope.ActorID))
	p.mu.Lock()
	resolve := p.resolve
	p.mu.Unlock()
	if resolve != nil {
		value = resolve(ctx, scope.ActorID, scope.RoleKey)
	}
	value.TenantID, value.UserID, value.RequestID = scope.TenantID, scope.ActorID, scope.RequestID
	return value
}

// ResolvePrincipal reconstructs the current persisted authorization context
// for an application-owned provider. Scope identity remains supplied by Data
// Exchange and cannot be overridden by provider payloads.
func (p *DataExchangeProviders) ResolvePrincipal(ctx context.Context, scope dataexchange.Scope) principalmodel.Principal {
	return p.principal(ctx, scope)
}

type dataExchangeImportProvider struct{ owner *DataExchangeProviders }

func (p dataExchangeImportProvider) ProjectDataExchangeJob(_ context.Context, job dataexchange.Job, scope dataexchange.Scope) (any, error) {
	return projectRecordDataExchangeJob(job, scope)
}

func (p dataExchangeImportProvider) ValidateImportBatch(ctx context.Context, b dataexchange.ImportBatch) (dataexchange.ImportBatchResult, error) {
	key := recordImportJob{tenantID: b.Scope.TenantID, jobID: b.JobID}
	owner := p.owner
	owner.mu.Lock()
	importer := owner.importer
	entry := owner.imports[key]
	attempt := max(1, b.Attempt)
	if importer != nil && (entry == nil || attempt > entry.attempt) {
		entry = &recordDataExchangeImportAttempt{
			attempt: attempt, actorID: b.Scope.ActorID, roleKey: b.Scope.RoleKey, objectKey: b.ObjectKey,
			seen: map[string]int{},
		}
		owner.imports[key] = entry
	}
	owner.mu.Unlock()
	if importer == nil {
		return dataexchange.ImportBatchResult{}, fmt.Errorf("Record import provider is unavailable")
	}
	if entry.attempt != attempt || entry.actorID != b.Scope.ActorID || entry.roleKey != b.Scope.RoleKey || entry.objectKey != b.ObjectKey {
		return dataexchange.ImportBatchResult{}, apperror.New(apperror.KindForbidden, "backend.data_exchange.import_scope_mismatch", nil, nil)
	}

	// Never hold the provider registry lock during Identity or database I/O.
	entry.mu.Lock()
	defer entry.mu.Unlock()
	provider := recordDataExchangeImportProvider{service: importer, principal: owner.principal(ctx, b.Scope), seen: entry.seen}
	result, err := provider.ValidateImportBatch(ctx, b)
	if b.Final {
		owner.mu.Lock()
		if owner.imports[key] == entry {
			delete(owner.imports, key)
		}
		owner.mu.Unlock()
	}
	return result, err
}
func (p dataExchangeImportProvider) ApplyImportBatch(ctx context.Context, b dataexchange.ImportBatch) (dataexchange.ImportBatchResult, error) {
	p.owner.mu.Lock()
	importer := p.owner.importer
	p.owner.mu.Unlock()
	if importer == nil {
		return dataexchange.ImportBatchResult{}, fmt.Errorf("Record import provider is unavailable")
	}
	provider := newRecordDataExchangeImportProvider(importer, p.owner.principal(ctx, b.Scope))
	return provider.ApplyImportBatch(ctx, b)
}

type dataExchangeExportProvider struct{ owner *DataExchangeProviders }

func (p dataExchangeExportProvider) ProjectDataExchangeJob(_ context.Context, job dataexchange.Job, scope dataexchange.Scope) (any, error) {
	return projectRecordDataExchangeJob(job, scope)
}

func (p dataExchangeExportProvider) ReadExportPage(ctx context.Context, r dataexchange.ExportPageRequest) (dataexchange.ExportPage, error) {
	p.owner.mu.Lock()
	exporter := p.owner.exporter
	p.owner.mu.Unlock()
	if exporter == nil {
		return dataexchange.ExportPage{}, fmt.Errorf("Record export provider is unavailable")
	}
	var payload recordDataExchangeExportPayload
	if len(r.Options) > 0 {
		if err := json.Unmarshal(r.Options, &payload); err != nil {
			return dataexchange.ExportPage{}, fmt.Errorf("decode Record export options: %w", err)
		}
	}
	principal := p.owner.principal(ctx, r.Scope)
	object, fields, evidence, err := exporter.prepareExport(ctx, r.ObjectKey, principal, payload.Options, payload.AssuranceEvidence, true)
	if err != nil {
		return dataexchange.ExportPage{}, err
	}
	prepared := recordExportPrepared{object: object, fields: fields, evidence: evidence, options: payload.Options, principal: principal}
	cursor, err := decodeRecordExportCursor(r.Cursor)
	if err != nil {
		return dataexchange.ExportPage{}, err
	}
	total := cursor.Total
	if strings.TrimSpace(r.Cursor) == "" {
		total, err = exporter.countPrepared(ctx, prepared)
		if err != nil {
			return dataexchange.ExportPage{}, err
		}
	}
	page, err := exporter.projectExportPage(ctx, prepared, cursor.Cursor)
	if err != nil {
		return dataexchange.ExportPage{}, err
	}
	next := ""
	if page.hasNext {
		next = encodeRecordExportCursor(recordExportCursor{Cursor: page.next, Total: total})
	}
	return dataexchange.ExportPage{Columns: page.columns, Rows: page.rows, NextCursor: next, Total: total}, nil
}

func (p dataExchangeExportProvider) CompleteExport(ctx context.Context, completion dataexchange.ExportCompletion) error {
	p.owner.mu.Lock()
	notify, now := p.owner.notify, p.owner.now
	p.owner.mu.Unlock()
	if notify == nil {
		return nil
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	sourceEventID := "record-export:" + completion.JobID + ":completed"
	expiresAt := ""
	if !completion.Artifact.ExpiresAt.IsZero() {
		expiresAt = completion.Artifact.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return notify(ctx, notificationmodel.NotificationIntent{
		TenantID: completion.Scope.TenantID, SourceEventID: sourceEventID, EventType: "record.export.completed",
		RecipientUserIDs: []string{completion.Scope.ActorID}, SubjectType: "record_export", SubjectID: completion.JobID,
		SubjectVersion: completion.Artifact.SHA256, DedupeKey: sourceEventID, ActionState: notificationmodel.NotificationActionOpen,
		ExpiresAt: expiresAt, OccurredAt: now().UTC().Format(time.RFC3339Nano),
		Variables: map[string]any{"object_key": completion.ObjectKey, "filename": completion.Artifact.Filename, "row_count": completion.Rows, "status": "completed"},
	})
}

type recordExportCursor struct {
	Cursor string `json:"cursor"`
	Total  int    `json:"total"`
}

func encodeRecordExportCursor(cursor recordExportCursor) string {
	value, _ := json.Marshal(cursor)
	return "record-id:" + base64.RawURLEncoding.EncodeToString(value)
}

func decodeRecordExportCursor(cursor string) (recordExportCursor, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return recordExportCursor{}, nil
	}
	encoded := strings.TrimPrefix(cursor, "record-id:")
	if encoded == cursor || encoded == "" {
		return recordExportCursor{}, fmt.Errorf("invalid Record export cursor")
	}
	value, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return recordExportCursor{}, fmt.Errorf("invalid Record export cursor")
	}
	var decoded recordExportCursor
	if err := json.Unmarshal(value, &decoded); err != nil || strings.TrimSpace(decoded.Cursor) == "" || decoded.Total < 0 {
		return recordExportCursor{}, fmt.Errorf("invalid Record export cursor")
	}
	return decoded, nil
}

func projectRecordDataExchangeJob(job dataexchange.Job, scope dataexchange.Scope) (any, error) {
	if job.Provider != "records" || job.TenantID != strings.TrimSpace(scope.TenantID) || job.ActorID != strings.TrimSpace(scope.ActorID) {
		return nil, dataexchange.ErrJobNotFound
	}
	return recordBatchJobFromDataExchange(job), nil
}

var _ modulehost.Host = (*DataExchangeProviders)(nil)
var _ modulehost.JobProjector = dataExchangeImportProvider{}
var _ modulehost.JobProjector = dataExchangeExportProvider{}
var _ modulehost.ExportCompletionProvider = dataExchangeExportProvider{}
