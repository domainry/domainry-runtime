package agenthost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-identity-sdk/authorization/evaluator"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	toolsdk "github.com/domainry/domainry-tools-sdk"
)

type ConversationBusinessSchema interface {
	ForPrincipal(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot
}
type ConversationBusinessRecords interface {
	ListRecords(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error)
	GetRecord(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error)
}

const conversationToolAuthorizationBatchLimit = 256

type conversationToolAuthorizationContract struct {
	key       string
	actionKey string
	version   string
}

// conversationToolAuthorizationCatalog is an immutable, compiled lookup used
// by both singular and collection authorization. A collection call compiles
// the complete built-in + product catalog once and never re-enters the
// singular authorization method for individual requests.
type conversationToolAuthorizationCatalog struct {
	contracts map[conversationToolAuthorizationContract]struct{}
}

// ConversationToolAuthorizationCatalog is an opaque, immutable compiled
// catalog. Runtime composition can build it once and reuse it for every
// singular or collection authorization request.
type ConversationToolAuthorizationCatalog struct {
	compiled conversationToolAuthorizationCatalog
}

// CompileConversationToolAuthorizationCatalog compiles built-in and selected
// product Tool contracts into an exact key/action/version lookup.
func CompileConversationToolAuthorizationCatalog(product []agentsdk.ConversationToolDefinition) ConversationToolAuthorizationCatalog {
	return ConversationToolAuthorizationCatalog{compiled: compileConversationToolAuthorizationCatalog(product)}
}

func compileConversationToolAuthorizationCatalog(product []agentsdk.ConversationToolDefinition) conversationToolAuthorizationCatalog {
	definitions := make([]agentsdk.ConversationToolDefinition, 0, 128+len(product))
	definitions = append(definitions, agentsdk.PersonalConversationTools()...)
	definitions = append(definitions, agentsdk.ArtifactConversationTools()...)
	definitions = append(definitions, agentsdk.AttachmentConversationTools()...)
	definitions = append(definitions, agentsdk.BusinessConversationTools()...)
	definitions = append(definitions, agentsdk.BusinessRelationConversationTools()...)
	definitions = append(definitions, agentsdk.BusinessActionConversationTools()...)
	definitions = append(definitions, agentsdk.BusinessWorkflowConversationTools()...)
	definitions = append(definitions, agentsdk.ConversationCollaborationTools()...)
	definitions = append(definitions, toolsdk.ReportQueryDefinitions()...)
	definitions = append(definitions, toolsdk.AnalysisDefinitions()...)
	definitions = append(definitions, toolsdk.MCPDefinitions()...)
	definitions = append(definitions, product...)
	return newToolAuthorizationCatalog(definitions)
}

func newToolAuthorizationCatalog(definitions []agentsdk.ConversationToolDefinition) conversationToolAuthorizationCatalog {
	contracts := make(map[conversationToolAuthorizationContract]struct{}, len(definitions))
	for _, d := range definitions {
		contracts[toolContract(d)] = struct{}{}
	}
	return conversationToolAuthorizationCatalog{contracts: contracts}
}

func toolContract(d agentsdk.ConversationToolDefinition) conversationToolAuthorizationContract {
	return conversationToolAuthorizationContract{key: d.Key, actionKey: d.ActionKey, version: d.Version}
}

func (catalog conversationToolAuthorizationCatalog) contains(definition agentsdk.ConversationToolDefinition) bool {
	_, found := catalog.contracts[toolContract(definition)]
	return found
}

// ConversationBusinessHost uses the ordinary Runtime read boundary, including
// its row scope, field policies and masking. It never obtains a Task credential
// or an internal Action/system principal on behalf of a conversation.
type ConversationBusinessHost struct {
	runtimeID    string
	application  identitysdk.ApplicationScope
	principals   identitysdk.PrincipalResolver
	schema       ConversationBusinessSchema
	records      ConversationBusinessRecords
	source       string
	evidenceKey  []byte
	actions      ConversationBusinessActions
	workflows    ConversationBusinessWorkflows
	reports      ConversationBusinessReports
	projectionMu sync.Mutex
	projections  map[string]*businessPolicyProjection
}

type ConversationBusinessHostOption func(*ConversationBusinessHost) error

// WithConversationBusinessIdentityIssuer binds saved sources and proofs to the
// actual Identity trust domain. Names shared by independent Identity deployments
// must not make their users or previously authorized evidence interchangeable.
func WithConversationBusinessIdentityIssuer(issuer string) ConversationBusinessHostOption {
	return func(h *ConversationBusinessHost) error {
		if issuer == "" || strings.TrimSpace(issuer) != issuer || len(issuer) > 2048 || strings.ContainsAny(issuer, "\r\n\x00") {
			return fmt.Errorf("conversation business Identity issuer is required")
		}
		h.source = "runtime-business-v2:" + conversationBusinessDigest([]string{h.runtimeID, string(h.application.TenantID), string(h.application.ApplicationKey), issuer})
		return nil
	}
}

func NewConversationBusinessHost(runtimeID string, application identitysdk.ApplicationScope, principals identitysdk.PrincipalResolver, schema ConversationBusinessSchema, records ConversationBusinessRecords, options ...ConversationBusinessHostOption) (*ConversationBusinessHost, error) {
	if strings.TrimSpace(runtimeID) == "" || application.TenantID == "" || application.ApplicationKey == "" || principals == nil || schema == nil || records == nil {
		return nil, fmt.Errorf("conversation business host dependencies are incomplete")
	}
	host := &ConversationBusinessHost{runtimeID: runtimeID, application: application, principals: principals, schema: schema, records: records,
		source: "runtime-business-v1:" + conversationBusinessDigest([]string{runtimeID, string(application.TenantID), string(application.ApplicationKey)})}
	for _, option := range options {
		if option == nil {
			return nil, fmt.Errorf("conversation business host option is nil")
		}
		if err := option(host); err != nil {
			return nil, err
		}
	}
	return host, nil
}

func conversationBusinessDigest(value any) string {
	raw, _ := json.Marshal(value)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}
func conversationBusinessError(class agentsdk.ErrorClass) error {
	return &agentsdk.Error{Class: class, Code: "runtime.conversation.business_" + string(class)}
}
func conversationBusinessReadError(err error) error {
	if err == nil {
		return nil
	}
	switch apperror.KindOf(err) {
	case apperror.KindForbidden:
		return conversationBusinessError("forbidden")
	case apperror.KindNotFound:
		return conversationBusinessError("not_found")
	case apperror.KindBadRequest, apperror.KindConflict:
		return conversationBusinessError("bad_request")
	default:
		return conversationBusinessError("unavailable")
	}
}

func (h *ConversationBusinessHost) principal(ctx context.Context, a agentsdk.ConversationAuthority) (principalmodel.Principal, error) {
	if !a.Known || a.RuntimeID != h.runtimeID || a.TenantID != string(h.application.TenantID) || strings.TrimSpace(a.UserID) == "" {
		return principalmodel.Principal{}, conversationBusinessError("forbidden")
	}
	resolved, err := h.principals.Resolve(requestcontext.WithTenantID(ctx, a.TenantID), identitysdk.PrincipalResolutionRequest{SubjectID: identitysdk.SubjectID(a.UserID), RoleKey: a.RoleKey})
	if err != nil {
		kind := apperror.KindOf(err)
		if kind == apperror.KindForbidden || kind == apperror.KindNotFound {
			return principalmodel.Principal{}, conversationBusinessError("forbidden")
		}
		return principalmodel.Principal{}, conversationBusinessReadError(err)
	}
	p := resolved.Principal
	if !p.Known || p.UserID != a.UserID || p.TenantID != a.TenantID {
		return principalmodel.Principal{}, conversationBusinessError("forbidden")
	}
	p.AccessBundle = &resolved.AccessBundle
	return principalmodel.NewPrincipalFromIdentity(p, ""), nil
}

func (h *ConversationBusinessHost) authorizeAction(ctx context.Context, a agentsdk.ConversationAuthority, key string) (agentsdk.ConversationToolAuthorization, error) {
	var out agentsdk.ConversationToolAuthorization
	p, err := h.principal(ctx, a)
	if err != nil {
		return out, err
	}
	return h.authorizeActionForPrincipal(a, p, key, time.Now().UTC())
}

func (*ConversationBusinessHost) authorizeActionForPrincipal(a agentsdk.ConversationAuthority, p principalmodel.Principal, key string, now time.Time) (agentsdk.ConversationToolAuthorization, error) {
	var out agentsdk.ConversationToolAuthorization
	separator := strings.LastIndexByte(key, '.')
	if separator < 1 {
		return out, nil
	}
	decision, err := evaluator.Evaluate(*p.AccessBundle, identitysdk.AccessRequest{ObjectKey: key[:separator], Action: key[separator+1:]}, identitysdk.ResourceFacts{"owner_user_id": a.UserID, "tenant_id": a.TenantID}, now)
	if err != nil {
		return out, conversationBusinessReadError(err)
	}
	out.Granted, out.Revision, out.UserTimezone = decision.Allowed, string(p.AccessBundle.AuthorizationRevision), p.User.Timezone
	return out, nil
}
func (h *ConversationBusinessHost) AuthorizeConversationTool(ctx context.Context, in agentsdk.ConversationToolRequest) (agentsdk.ConversationToolAuthorization, error) {
	return h.AuthorizeConversationToolCatalog(ctx, in, nil)
}

// AuthorizeConversationToolCatalog extends the Runtime-owned business
// authorization boundary with exact product tool contracts supplied by the
// source-selected ConversationToolsFactory. The Action grant still comes from
// current Identity state; catalog membership alone never grants execution.
func (h *ConversationBusinessHost) AuthorizeConversationToolCatalog(ctx context.Context, in agentsdk.ConversationToolRequest, product []agentsdk.ConversationToolDefinition) (agentsdk.ConversationToolAuthorization, error) {
	return h.authorizeConversationToolCatalog(ctx, in, compileConversationToolAuthorizationCatalog(product))
}

// AuthorizeConversationToolCatalogBatch is the Runtime collection boundary
// consumed structurally by the Agent ToolBatchAuthorizer. All requests must
// share one exact authority so current Identity state is resolved once. Item
// decisions and errors retain input order; a batch error means no item was
// evaluated.
func (h *ConversationBusinessHost) AuthorizeConversationToolCatalogBatch(ctx context.Context, requests []agentsdk.ConversationToolRequest, product []agentsdk.ConversationToolDefinition) ([]agentsdk.ConversationToolAuthorization, []error, error) {
	return h.authorizeConversationToolCatalogBatch(ctx, requests, compileConversationToolAuthorizationCatalog(product))
}

// AuthorizeConversationToolCompiledCatalog authorizes one request against a
// catalog compiled by Runtime composition.
func (h *ConversationBusinessHost) AuthorizeConversationToolCompiledCatalog(ctx context.Context, request agentsdk.ConversationToolRequest, catalog ConversationToolAuthorizationCatalog) (agentsdk.ConversationToolAuthorization, error) {
	return h.authorizeConversationToolCatalog(ctx, request, catalog.compiled)
}

// AuthorizeConversationToolsCompiledCatalog authorizes a same-authority
// collection without rebuilding the catalog or re-resolving the principal.
func (h *ConversationBusinessHost) AuthorizeConversationToolsCompiledCatalog(ctx context.Context, requests []agentsdk.ConversationToolRequest, catalog ConversationToolAuthorizationCatalog) ([]agentsdk.ConversationToolAuthorization, []error, error) {
	return h.authorizeConversationToolCatalogBatch(ctx, requests, catalog.compiled)
}

func (h *ConversationBusinessHost) authorizeConversationToolCatalog(ctx context.Context, in agentsdk.ConversationToolRequest, catalog conversationToolAuthorizationCatalog) (agentsdk.ConversationToolAuthorization, error) {
	authorizations, itemErrors, err := h.authorizeConversationToolCatalogBatch(ctx, []agentsdk.ConversationToolRequest{in}, catalog)
	if err != nil {
		return agentsdk.ConversationToolAuthorization{}, err
	}
	if itemErrors[0] != nil {
		return agentsdk.ConversationToolAuthorization{}, itemErrors[0]
	}
	return authorizations[0], nil
}

func (h *ConversationBusinessHost) authorizeConversationToolCatalogBatch(ctx context.Context, requests []agentsdk.ConversationToolRequest, catalog conversationToolAuthorizationCatalog) ([]agentsdk.ConversationToolAuthorization, []error, error) {
	authorizations := make([]agentsdk.ConversationToolAuthorization, len(requests))
	itemErrors := make([]error, len(requests))
	if len(requests) == 0 {
		return authorizations, itemErrors, nil
	}
	if len(requests) > conversationToolAuthorizationBatchLimit {
		return nil, nil, fmt.Errorf("Conversation Tool authorization batch size %d exceeds limit %d: %w", len(requests), conversationToolAuthorizationBatchLimit, conversationBusinessError("bad_request"))
	}
	authority := requests[0].Authority
	for index := 1; index < len(requests); index++ {
		if requests[index].Authority != authority {
			return nil, nil, fmt.Errorf("Conversation Tool authorization batch mixes authority at index %d: %w", index, conversationBusinessError("bad_request"))
		}
	}
	principal, err := h.principal(ctx, authority)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve Conversation Tool authorization batch principal: %w", err)
	}
	now := time.Now().UTC()
	for index, request := range requests {
		if (request.Definition.Key == "workflow_start" || request.Definition.Key == "workflow_get") && (h.workflows == nil || len(h.evidenceKey) == 0) {
			continue
		}
		if !catalog.contains(request.Definition) {
			continue
		}
		authorizations[index], err = h.authorizeActionForPrincipal(authority, principal, request.Definition.ActionKey, now)
		if err != nil {
			itemErrors[index] = fmt.Errorf("authorize Conversation Tool batch item %d: %w", index, err)
		}
	}
	return authorizations, itemErrors, nil
}
func (h *ConversationBusinessHost) AuthorizeConversationInteraction(ctx context.Context, a agentsdk.ConversationAuthority, _ agentsdk.ConversationInteraction) (agentsdk.ConversationToolAuthorization, error) {
	return h.authorizeAction(ctx, a, agentsdk.ConversationInteractionPermission().Key)
}

// AuthorizeConversationAttachment keeps private conversation files on the
// same live Identity boundary as Agent tools. An attachment is always scoped
// to its authenticated owner, so the caller cannot supply broader facts.
func (h *ConversationBusinessHost) AuthorizeConversationAttachment(ctx context.Context, operation string, a agentsdk.ConversationAuthority) error {
	permission := agentsdk.ConversationAttachmentPermission(operation)
	if permission == nil {
		return &agentsdk.Error{Class: "forbidden", Code: "agent.conversation.attachment_access_denied"}
	}
	authorization, err := h.authorizeAction(ctx, a, permission.Key)
	if err != nil {
		return err
	}
	if !authorization.Granted {
		return &agentsdk.Error{Class: "forbidden", Code: "agent.conversation.attachment_access_denied"}
	}
	return nil
}

// ResolveConversationAttachmentPermissions reads the current Identity bundle
// on every KB binding. Revoked organization membership therefore disappears
// from the upstream read request without trusting browser or model input.
func (h *ConversationBusinessHost) ResolveConversationAttachmentPermissions(ctx context.Context, a agentsdk.ConversationAuthority) (agentsdk.ConversationAttachmentPermissionScope, error) {
	var zero agentsdk.ConversationAttachmentPermissionScope
	p, err := h.principal(ctx, a)
	if err != nil {
		return zero, err
	}
	if p.AccessBundle == nil {
		return zero, conversationBusinessError("forbidden")
	}
	subject := p.AccessBundle.Subject
	ids := append([]string{subject.OrgID}, subject.OrgScopeIDs...)
	ids = append(ids, subject.SupportOrgID)
	ids = append(ids, subject.SupportOrgScopeIDs...)
	out := ids[:0]
	for _, id := range ids {
		if strings.TrimSpace(id) != "" {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return agentsdk.ConversationAttachmentPermissionScope{OrganizationIDs: slices.Compact(out)}, nil
}

// ResolveConversationIdentityPrincipal reuses the exact live Identity lookup
// used by Agent authorization so product adapters can compile owner-specific
// Integration account scope without accepting identity facts from tool input.
func (h *ConversationBusinessHost) ResolveConversationIdentityPrincipal(ctx context.Context, authority agentsdk.ConversationAuthority) (identitysdk.Principal, error) {
	principal, err := h.principal(ctx, authority)
	if err != nil {
		return identitysdk.Principal{}, err
	}
	return principal.Principal, nil
}

func (h *ConversationBusinessHost) AuthorizeConversationExecution(ctx context.Context, in agentsdk.ConversationExecutionAuthorizationRequest) (agentsdk.ConversationExecutionAuthorization, error) {
	p, err := h.principal(ctx, in.Authority)
	var denied *agentsdk.Error
	if errors.As(err, &denied) && (denied.Class == "forbidden" || denied.Class == "not_found") {
		return agentsdk.ConversationExecutionAuthorization{}, nil
	}
	if err != nil {
		return agentsdk.ConversationExecutionAuthorization{}, err
	}
	revision := strings.TrimSpace(p.EffectiveAuthorizationRevision())
	if revision == "" {
		return agentsdk.ConversationExecutionAuthorization{}, conversationBusinessError("unavailable")
	}
	return agentsdk.ConversationExecutionAuthorization{Granted: true, Revision: revision}, nil
}

var _ agentsdk.ConversationExecutionAuthorizer = (*ConversationBusinessHost)(nil)
var _ agentsdk.ConversationAttachmentAuthorizer = (*ConversationBusinessHost)(nil)
var _ agentsdk.ConversationAttachmentPermissionResolver = (*ConversationBusinessHost)(nil)

func (h *ConversationBusinessHost) BusinessSourceIdentity() string { return h.source }

func (h *ConversationBusinessHost) objects(ctx context.Context, p principalmodel.Principal) []definitionmodel.ObjectSchema {
	return h.businessProjection(ctx, p).objects
}

func readableBusinessObjects(snapshot appschemamodel.ApplicationSchemaSnapshot, p principalmodel.Principal) []definitionmodel.ObjectSchema {
	objects := make([]definitionmodel.ObjectSchema, 0, len(snapshot.Objects))
	for _, object := range snapshot.Objects {
		if !definitionmodel.EffectiveObjectCapabilities(object).Read || !recordpolicy.RecordAllowsObjectAction(p, object.Key, "read") {
			continue
		}
		fields := make([]definitionmodel.FieldSchema, 0, len(object.Fields))
		for _, field := range object.Fields {
			if field.DisabledAt == "" && recordpolicy.RecordCanReadObjectFieldForPrincipal(p, object, field) {
				fields = append(fields, field)
			}
		}
		object.Fields = fields
		objects = append(objects, object)
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Key < objects[j].Key })
	return objects
}

func businessField(field definitionmodel.FieldSchema, object string, p principalmodel.Principal) agentsdk.ConversationBusinessField {
	out := agentsdk.ConversationBusinessField{Key: field.Key, Label: field.Name, Type: field.Type}
	if recordpolicy.RecordFieldReadMaskedForPrincipal(p, object, field.Key) || recordpolicy.RecordFieldRequiresPolicyEvaluation(p, object, field.Key, "read") {
		return out
	}
	switch field.Type {
	case "text", "long_text", "email", "phone", "url", "select", "relation", "date", "datetime", "integer", "number", "currency", "percent", "boolean":
		out.FilterOperators = []string{"eq", "ne", "in", "not_in", "is_null", "is_not_null"}
		out.Sortable = true
	default:
		return out
	}
	switch field.Type {
	case "integer", "number", "currency", "percent", "date", "datetime":
		out.FilterOperators = append(out.FilterOperators, "gt", "gte", "lt", "lte")
	case "text", "long_text", "email", "phone", "url":
		out.FilterOperators = append(out.FilterOperators, "contains")
	}
	return out
}

func (h *ConversationBusinessHost) object(ctx context.Context, key string, a agentsdk.ConversationAuthority) (definitionmodel.ObjectSchema, principalmodel.Principal, error) {
	p, err := h.principal(ctx, a)
	if err != nil {
		return definitionmodel.ObjectSchema{}, p, err
	}
	for _, object := range h.objects(ctx, p) {
		if object.Key == key {
			return object, p, nil
		}
	}
	return definitionmodel.ObjectSchema{}, p, conversationBusinessError("forbidden")
}

func businessSelectFields(object definitionmodel.ObjectSchema, requested, optional []string) ([]string, error) {
	if len(requested)+len(optional) > 50 {
		return nil, conversationBusinessError("bad_request")
	}
	allowed := map[string]bool{}
	for _, field := range object.Fields {
		allowed[field.Key] = true
	}
	if len(requested) == 0 && len(optional) == 0 {
		for _, field := range object.Fields {
			requested = append(requested, field.Key)
		}
	}
	seen := map[string]bool{}
	selected := make([]string, 0, len(requested)+len(optional))
	for _, key := range requested {
		if !allowed[key] || seen[key] {
			return nil, conversationBusinessError("bad_request")
		}
		seen[key] = true
		selected = append(selected, key)
	}
	for _, key := range optional {
		if key == "" || seen[key] {
			return nil, conversationBusinessError("bad_request")
		}
		seen[key] = true
		if allowed[key] {
			selected = append(selected, key)
		}
	}
	return selected, nil
}

func businessRecord(record recordmodel.Record, fields []string) (agentsdk.ConversationBusinessRecord, error) {
	out := agentsdk.ConversationBusinessRecord{ID: record.RecordID, Version: record.UpdatedAt, Data: map[string]json.RawMessage{}}
	for _, key := range fields {
		if value, ok := record.Data[key]; ok {
			raw, err := json.Marshal(value)
			if err != nil {
				return out, conversationBusinessError("unavailable")
			}
			out.Data[key] = raw
		}
	}
	return out, nil
}

func (h *ConversationBusinessHost) GetBusinessRecord(ctx context.Context, q agentsdk.ConversationBusinessGet, a agentsdk.ConversationAuthority) (agentsdk.ConversationBusinessRecord, error) {
	var out agentsdk.ConversationBusinessRecord
	if q.RecordID == "" || len(q.RecordID) > 256 {
		return out, conversationBusinessError("bad_request")
	}
	object, p, err := h.object(ctx, q.ObjectKey, a)
	if err != nil {
		return out, err
	}
	fields, err := businessSelectFields(object, q.Fields, q.OptionalFields)
	if err != nil {
		return out, err
	}
	record, err := h.records.GetRecord(ctx, object.Key, q.RecordID, p)
	if err != nil {
		return out, conversationBusinessReadError(err)
	}
	if record.Deleted {
		return out, conversationBusinessError("not_found")
	}
	return businessRecord(record, fields)
}

func (h *ConversationBusinessHost) RevalidateBusiness(ctx context.Context, e agentsdk.ConversationBusinessEvidence, a agentsdk.ConversationAuthority) error {
	if e.Version != 1 || e.Source != h.source || e.ScopeSHA256 != conversationBusinessDigest([]string{h.source, a.RuntimeID, a.TenantID, a.UserID}) {
		return conversationBusinessError("forbidden")
	}
	if e.HostProof != "" {
		return h.revalidateBusinessSnapshot(ctx, e, a)
	}
	return h.revalidateBusinessExact(ctx, e, a)
}

func (h *ConversationBusinessHost) revalidateBusinessExact(ctx context.Context, e agentsdk.ConversationBusinessEvidence, a agentsdk.ConversationAuthority) error {
	var current any
	var err error
	switch e.Operation {
	case "business_catalog":
		var q agentsdk.ConversationBusinessCatalogQuery
		if json.Unmarshal(e.Input, &q) != nil {
			return conversationBusinessError("bad_request")
		}
		current, err = h.BusinessCatalog(ctx, q, a)
	case "query_records":
		var q agentsdk.ConversationBusinessQuery
		if json.Unmarshal(e.Input, &q) != nil {
			return conversationBusinessError("bad_request")
		}
		current, err = h.QueryBusinessRecords(ctx, q, a)
	case "query_related_records":
		var q agentsdk.ConversationBusinessRelatedQuery
		if json.Unmarshal(e.Input, &q) != nil {
			return conversationBusinessError("bad_request")
		}
		current, err = h.QueryRelatedBusinessRecords(ctx, q, a)
	case "get_record":
		var q agentsdk.ConversationBusinessGet
		if json.Unmarshal(e.Input, &q) != nil {
			return conversationBusinessError("bad_request")
		}
		current, err = h.GetBusinessRecord(ctx, q, a)
	default:
		return conversationBusinessError("forbidden")
	}
	if err != nil {
		return err
	}
	raw, err := json.Marshal(current)
	if err != nil || !bytes.Equal(raw, e.Data) {
		return conversationBusinessError("forbidden")
	}
	return nil
}

var _ agentsdk.ConversationBusinessSource = (*ConversationBusinessHost)(nil)
var _ agentsdk.ConversationToolAuthorizer = (*ConversationBusinessHost)(nil)
var _ agentsdk.ConversationInteractionAuthorizer = (*ConversationBusinessHost)(nil)

// Keep operator checks tied to the same catalog projection used by the model.
func businessOperatorAllowed(field agentsdk.ConversationBusinessField, operator string) bool {
	return slices.Contains(field.FilterOperators, operator)
}
