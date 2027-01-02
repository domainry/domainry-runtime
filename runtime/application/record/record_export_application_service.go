package record

import (
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"

	definitioncontract "github.com/domainry/domainry-runtime/runtime/domain/definition/contract"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	principalpolicy "github.com/domainry/domainry-runtime/runtime/domain/principal/policy"
)

const recordExportBatchSize = 200
const recordExportMaxBytes = 32 << 20
const recordExportDirectMaxRows = 1_000

type RecordExportOptions struct {
	Fields         []string
	Reason         string
	MaskingPolicy  string
	FilterSummary  string
	Query          recordmodel.RecordListQuery
	AssuranceToken string `json:"-"`
}

type RecordExportDependencies struct {
	Repository           recordrepository.RecordRepository
	Objects              func() map[string]definitionmodel.ObjectSchema
	EnsureSnapshotAccess func(definitionmodel.ObjectSchema, string, principalmodel.Principal) error
	NormalizeQuery       func(definitionmodel.ObjectSchema, recordmodel.RecordListQuery, principalmodel.Principal) recordmodel.RecordListQuery
	ListExportReferences func(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error)
	ListIdentityUsers    func(context.Context) ([]identitysdk.User, error)
	ProjectRecords       func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, []recordmodel.Record, string) ([]recordmodel.Record, error)
	ValidateAssurance    func(context.Context, definitionmodel.ObjectSchema, principalmodel.Principal, map[string]any, string) (map[string]string, error)
	Audit                func(context.Context, string, string, string, principalmodel.Principal, string, map[string]any, map[string]any, map[string]any)
}

// RecordExportApplicationService coordinates authorization, CSV generation, and audit for Record exports.
type RecordExportApplicationService struct {
	dependencies RecordExportDependencies
}

type recordExportPrepared struct {
	object    definitionmodel.ObjectSchema
	fields    []definitionmodel.FieldSchema
	evidence  map[string]string
	options   RecordExportOptions
	principal principalmodel.Principal
}

type recordExportEncodedPage struct {
	content []byte
	rows    int
	hasNext bool
	next    string
}

func NewRecordExportApplicationService(dependencies RecordExportDependencies) *RecordExportApplicationService {
	return &RecordExportApplicationService{dependencies: dependencies}
}

func (s *RecordExportApplicationService) prepareDispatch(ctx context.Context, objectKey string, principal principalmodel.Principal, options RecordExportOptions) (recordExportPrepared, int, error) {
	object, fields, evidence, err := s.prepareExport(ctx, objectKey, principal, options, nil, false)
	if err != nil {
		return recordExportPrepared{}, 0, err
	}
	prepared := recordExportPrepared{object: object, fields: fields, evidence: evidence, options: options, principal: principal}
	total, err := s.countPrepared(ctx, prepared)
	if err != nil {
		return recordExportPrepared{}, 0, err
	}
	return prepared, total, nil
}

func (s *RecordExportApplicationService) countPrepared(ctx context.Context, prepared recordExportPrepared) (int, error) {
	query := prepared.options.Query
	query.Pagination = recordmodel.OffsetPage(1, 1)
	if s.dependencies.NormalizeQuery != nil {
		query = s.dependencies.NormalizeQuery(prepared.object, query, prepared.principal)
	}
	page, err := s.dependencies.Repository.ListRecords(ctx, prepared.principal.TenantID, prepared.object, query)
	if err != nil {
		return 0, recordExportInternalError("count export records", err)
	}
	return page.Total, nil
}

func (s *RecordExportApplicationService) exportPrepared(ctx context.Context, prepared recordExportPrepared, maxRows int) ([]byte, string, error) {
	objectKey := prepared.object.Key
	var buffer bytes.Buffer
	bounded := dataexchange.BoundedWriter{Writer: &buffer, Limit: recordExportMaxBytes}
	exportedRecords := 0
	cursor := ""
	for {
		page, err := s.encodeExportPage(ctx, prepared, cursor, exportedRecords == 0, recordExportMaxBytes)
		if err != nil {
			return nil, "", err
		}
		if exportedRecords+page.rows > maxRows {
			return nil, "", recordExportError(apperror.KindBadRequest, "backend.export.too_many_records", nil, "limit", fmt.Sprint(maxRows))
		}
		if _, err := bounded.Write(page.content); err != nil {
			return nil, "", recordExportError(apperror.KindBadRequest, "backend.export.output_too_large", err)
		}
		exportedRecords += page.rows
		if !page.hasNext {
			break
		}
		if strings.TrimSpace(page.next) == "" || page.next == cursor {
			return nil, "", recordExportInternalError("advance export cursor", fmt.Errorf("record export cursor did not advance"))
		}
		cursor = page.next
	}
	maskedFields := recordpolicy.RecordExportMaskedFieldKeysForPrincipal(prepared.principal, prepared.object)
	contentDigest := sha256.Sum256(buffer.Bytes())
	s.audit(ctx, "record_exported", objectKey, prepared.principal, fmt.Sprintf("Exported %s records", objectKey), nil, nil, map[string]any{
		"fields": len(prepared.fields), "exported_fields": recordpolicy.RecordExportFieldKeys(prepared.fields), "masked_fields": maskedFields, "masked_field_count": len(maskedFields),
		"record_count":  exportedRecords,
		"export_reason": strings.TrimSpace(prepared.options.Reason), "masking_policy": strings.TrimSpace(prepared.options.MaskingPolicy), "filter_summary": strings.TrimSpace(prepared.options.FilterSummary),
		"download_status": "ready", "download_sha256": hex.EncodeToString(contentDigest[:]), "download_bytes": int(bounded.Bytes),
		"assurance_grant_id": prepared.evidence["grant_id"], "assurance_methods": prepared.evidence["methods"], "assurance_payload_digest": prepared.evidence["payload_digest"],
	})
	return buffer.Bytes(), objectKey + ".csv", nil
}

// encodeExportPage is the direct-delivery encoder. Data Exchange consumes
// projectExportPage directly so Runtime never encodes CSV only to decode it
// back into the SDK page contract.
func (s *RecordExportApplicationService) encodeExportPage(ctx context.Context, prepared recordExportPrepared, cursor string, includeHeader bool, maxBytes int64) (recordExportEncodedPage, error) {
	page, err := s.projectExportPage(ctx, prepared, cursor)
	if err != nil {
		return recordExportEncodedPage{}, err
	}
	var output bytes.Buffer
	encoder := dataexchange.NewCSVEncoder(&output, maxBytes)
	if includeHeader {
		if err := encoder.Write(page.columns); err != nil {
			return recordExportEncodedPage{}, err
		}
	}
	for _, row := range page.rows {
		if err := encoder.Write(row); err != nil {
			return recordExportEncodedPage{}, err
		}
	}
	if err := encoder.Close(); err != nil {
		return recordExportEncodedPage{}, recordExportError(apperror.KindBadRequest, "backend.export.output_too_large", err)
	}
	return recordExportEncodedPage{content: output.Bytes(), rows: len(page.rows), hasNext: page.hasNext, next: page.next}, nil
}

func recordExportHeader(fields []definitionmodel.FieldSchema) []string {
	header := []string{"id", "created_at", "updated_at"}
	for _, field := range fields {
		header = append(header, field.Key)
		if field.Type == "relation" {
			header = append(header, field.Key+"__display")
		}
	}
	return header
}

func (s *RecordExportApplicationService) prepareExport(ctx context.Context, objectKey string, principal principalmodel.Principal, options RecordExportOptions, evidence map[string]string, preverified bool) (definitionmodel.ObjectSchema, []definitionmodel.FieldSchema, map[string]string, error) {
	if err := recordAuthorizeQuery(principal); err != nil {
		return definitionmodel.ObjectSchema{}, nil, nil, err
	}
	objectKey = strings.TrimSpace(objectKey)
	object, found := s.objects()[objectKey]
	if !found {
		return definitionmodel.ObjectSchema{}, nil, nil, recordExportError(apperror.KindNotFound, "backend.object.not_found", nil)
	}
	// recordAuthorizeQuery already rejects principals without a resolved tenant identity.
	if !recordpolicy.RecordAllowsObjectAction(principal, objectKey, "export") {
		s.audit(ctx, "record_export_denied", objectKey, principal, "Export permission denied", nil, nil, nil)
		return definitionmodel.ObjectSchema{}, nil, nil, recordExportError(apperror.KindForbidden, "backend.permission.denied", nil)
	}
	if s.dependencies.EnsureSnapshotAccess != nil {
		if err := s.dependencies.EnsureSnapshotAccess(object, "export", principal); err != nil {
			s.audit(ctx, "record_export_denied", objectKey, principal, "Report export permission denied", nil, map[string]any{"reason": err.Error()}, nil)
			return definitionmodel.ObjectSchema{}, nil, nil, err
		}
	}
	fields := recordpolicy.RecordExportableFieldsForPrincipal(principal, object)
	if len(fields) == 0 {
		s.audit(ctx, "record_export_denied", objectKey, principal, "No exportable fields", nil, nil, nil)
		return definitionmodel.ObjectSchema{}, nil, nil, recordExportError(apperror.KindForbidden, "backend.export.no_fields", nil)
	}
	fields = restrictExportFields(fields, options.Fields)
	if len(fields) == 0 {
		s.audit(ctx, "record_export_denied", objectKey, principal, "No requested export fields are allowed", nil, nil, map[string]any{"requested_fields": options.Fields})
		return definitionmodel.ObjectSchema{}, nil, nil, recordExportError(apperror.KindForbidden, "backend.export.no_fields", nil)
	}
	intent := RecordExportAssuranceIntent(options)
	if object.ExportAssurancePolicy != nil {
		if preverified {
			if len(evidence) == 0 {
				return definitionmodel.ObjectSchema{}, nil, nil, recordExportError(apperror.KindForbidden, "backend.export.assurance_required", nil)
			}
		} else {
			if s.dependencies.ValidateAssurance == nil {
				err := recordExportError(apperror.KindForbidden, "backend.export.assurance_unavailable", nil)
				s.audit(ctx, "record_export_assurance_denied", objectKey, principal, "Export assurance unavailable", nil, nil, map[string]any{"error_code": apperror.CodeOf(err), "intent": intent})
				return definitionmodel.ObjectSchema{}, nil, nil, err
			}
			var err error
			evidence, err = s.dependencies.ValidateAssurance(ctx, object, principal, intent, strings.TrimSpace(options.AssuranceToken))
			if err != nil {
				s.audit(ctx, "record_export_assurance_denied", objectKey, principal, "Export assurance denied", nil, nil, map[string]any{"error_code": apperror.CodeOf(err), "intent": intent})
				return definitionmodel.ObjectSchema{}, nil, nil, err
			}
		}
		if !preverified {
			s.audit(ctx, "record_export_assurance_succeeded", objectKey, principal, "Export assurance verified", nil, nil, map[string]any{"grant_id": evidence["grant_id"], "methods": evidence["methods"], "payload_digest": evidence["payload_digest"], "intent": intent})
		}
	}
	return object, fields, evidence, nil
}

// RecordExportAssuranceIntent binds user input into a grant; Runtime RLS/CLS is re-evaluated at execution.
func RecordExportAssuranceIntent(options RecordExportOptions) map[string]any {
	fields := make([]string, 0, len(options.Fields))
	for _, field := range options.Fields {
		fields = append(fields, strings.TrimSpace(field))
	}
	return map[string]any{
		"fields": fields, "reason": strings.TrimSpace(options.Reason), "masking_policy": strings.TrimSpace(options.MaskingPolicy),
		"filter_summary": strings.TrimSpace(options.FilterSummary), "query": options.Query,
	}
}

func recordExportFieldValue(principal principalmodel.Principal, objectKey string, field definitionmodel.FieldSchema, value any) (string, error) {
	if recordpolicy.RecordFieldExportMaskedForPrincipal(principal, objectKey, field.Key) {
		return recordpolicy.RecordMaskFieldValue(field, value), nil
	}
	if field.Type == recordmodel.RecordFileFieldType || field.Type == recordmodel.RecordFileListFieldType {
		normalized, err := recordmodel.RecordNormalizeFileFieldValue(field, value)
		if err != nil {
			return "", recordExportError(apperror.KindInternal, "backend.export.file_reference_invalid", err, "field", field.Key)
		}
		encoded, err := json.Marshal(normalized)
		if err != nil {
			return "", recordExportError(apperror.KindInternal, "backend.export.file_reference_invalid", err, "field", field.Key)
		}
		return string(encoded), nil
	}
	if recordmodel.RecordIsStructuredFieldType(field.Type) {
		encoded, err := recordmodel.RecordEncodeStructuredFieldValue(field, value)
		if err != nil {
			return "", recordExportError(apperror.KindInternal, "backend.export.structured_value_invalid", err, "field", field.Key)
		}
		return encoded, nil
	}
	if strings.TrimSpace(field.Type) != "currency" {
		return fmt.Sprint(value), nil
	}
	config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
	if err != nil {
		return "", recordExportError(apperror.KindInternal, "backend.export.decimal_config_invalid", err, "field", field.Key)
	}
	normalized, err := recordmodel.RecordNormalizeDecimal(value, config)
	if err != nil {
		return "", recordExportError(apperror.KindInternal, "backend.export.decimal_value_invalid", err, "field", field.Key)
	}
	return normalized, nil
}

// A batch shares the target query, never the decision about which fields
// may be copied into a particular source column.
type referenceExportBatch struct {
	target  definitionmodel.ObjectSchema
	columns map[string][]string
	ids     map[string]bool
}

func exportReferenceID(record recordmodel.Record, projected map[string]recordmodel.Record, field string) string {
	id := strings.TrimSpace(fmt.Sprint(record.Data[field]))
	if id == "<nil>" {
		id = ""
	}
	if projected != nil {
		visible := strings.TrimSpace(fmt.Sprint(projected[record.RecordID].Data[field]))
		if visible == "<nil>" {
			visible = ""
		}
		if visible != id {
			return ""
		}
	}
	return id
}

func (s *RecordExportApplicationService) relationLabels(ctx context.Context, prepared recordExportPrepared, records []recordmodel.Record, projected map[string]recordmodel.Record) map[string]map[string]string {
	labels := map[string]map[string]string{}
	requests := map[string]*referenceExportBatch{}
	objects := s.objects()
	source, principal := prepared.object, prepared.principal
	for _, field := range prepared.fields {
		if field.Type != "relation" || recordpolicy.RecordFieldExportMaskedForPrincipal(principal, source.Key, field.Key) {
			continue
		}
		key := recordvalidation.RecordRelationTarget(field)
		target := objects[key]
		if key == definitioncontract.IdentityUserObjectKey {
			target = definitionmodel.ObjectSchema{Key: key}
		} else if key == "" || target.Key != key || target.ExportAssurancePolicy != nil {
			continue
		}
		display, err := recordReferenceDisplayFields(principal, source, field, target)
		if err != nil {
			continue
		}
		if key == definitioncontract.IdentityUserObjectKey {
			if !slices.Contains(display, "name") {
				continue
			}
		} else {
			display = exportReferenceFields(principal, target, display)
			if len(display) == 0 {
				continue
			}
		}
		batch := requests[key]
		if batch == nil {
			batch = &referenceExportBatch{target: target, columns: map[string][]string{}, ids: map[string]bool{}}
			requests[key] = batch
		}
		batch.columns[field.Key] = display
		labels[field.Key] = map[string]string{}
		for _, record := range records {
			if id := exportReferenceID(record, projected, field.Key); id != "" {
				batch.ids[id] = true
			}
		}
	}
	for _, batch := range requests {
		if len(batch.ids) == 0 {
			continue
		}
		if batch.target.Key == definitioncontract.IdentityUserObjectKey {
			names := map[string]string{}
			s.identityLabels(ctx, batch.ids, principal, names)
			for field := range batch.columns {
				labels[field] = names
			}
			continue
		}
		s.resolveReferenceBatch(ctx, prepared, batch, labels)
	}
	return labels
}

func exportReferenceFields(principal principalmodel.Principal, target definitionmodel.ObjectSchema, display []string) []string {
	allowed := make([]string, 0, len(display))
	for _, key := range display {
		if key == "id" {
			break
		}
		for _, field := range target.Fields {
			if field.Key == key && recordpolicy.RecordCanReadObjectFieldForPrincipal(principal, target, field) &&
				recordpolicy.RecordCanExportObjectFieldForPrincipal(principal, target, field) &&
				!recordpolicy.RecordFieldReadMaskedForPrincipal(principal, target.Key, key) &&
				!recordpolicy.RecordFieldExportMaskedForPrincipal(principal, target.Key, key) {
				allowed = append(allowed, key)
				break
			}
		}
	}
	return allowed
}

func (s *RecordExportApplicationService) resolveReferenceBatch(ctx context.Context, prepared recordExportPrepared, batch *referenceExportBatch, labels map[string]map[string]string) {
	if s.dependencies.ListExportReferences == nil {
		return
	}
	ids := make([]string, 0, len(batch.ids))
	for id := range batch.ids {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var selection []string
	for _, fields := range batch.columns {
		for _, field := range fields {
			selection = appendUniqueReferenceField(selection, field)
		}
	}
	sort.Strings(selection)
	for chunk := range slices.Chunk(ids, recordExportBatchSize) {
		query := recordmodel.RecordListQuery{
			Pagination: recordmodel.OffsetPage(1, len(chunk)), Filters: map[string]any{"record_id__in": chunk},
			SelectFields: selection, Locale: prepared.options.Query.Locale, FallbackLocale: prepared.options.Query.FallbackLocale,
		}
		page, err := s.dependencies.ListExportReferences(ctx, batch.target.Key, query, prepared.principal)
		if err != nil {
			continue
		}
		items := page.Items
		if s.dependencies.ProjectRecords != nil {
			items, err = s.dependencies.ProjectRecords(ctx, prepared.principal, batch.target, items, "export")
			if err != nil {
				continue
			}
		}
		for _, record := range items {
			for field, display := range batch.columns {
				labels[field][record.RecordID] = recordReferenceLabel(record, display)
			}
		}
	}
}

func (s *RecordExportApplicationService) identityLabels(ctx context.Context, ids map[string]bool, principal principalmodel.Principal, labels map[string]string) {
	scope, ok := principalpolicy.UserDirectory(principal)
	if !ok || s.dependencies.ListIdentityUsers == nil || (!scope.CanListOthers() && !ids[principal.UserID]) {
		return
	}
	users, err := s.dependencies.ListIdentityUsers(requestcontext.WithTenantID(ctx, principal.TenantID))
	if err != nil {
		return
	}
	for _, user := range users {
		if ids[user.UserID] && scope.AllowsName(user) {
			label := strings.TrimSpace(user.Name)
			if label == "" {
				label = user.UserID
			}
			labels[user.UserID] = label
		}
	}
}

func (s *RecordExportApplicationService) objects() map[string]definitionmodel.ObjectSchema {
	if s.dependencies.Objects != nil {
		return s.dependencies.Objects()
	}
	return nil
}

func (s *RecordExportApplicationService) audit(ctx context.Context, event, objectKey string, principal principalmodel.Principal, summary string, before, after, metadata map[string]any) {
	if s.dependencies.Audit != nil {
		s.dependencies.Audit(ctx, event, objectKey, "", principal, summary, before, after, metadata)
	}
}
