package recordmodel

import querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"

const IDField = "id"

type Record struct {
	// QuerySortValues is an internal cursor projection populated only for
	// explicitly requested sort fields. It preserves NULL versus empty text;
	// display Data may omit empty values. It is never serialized to clients.
	QuerySortValues map[string]any                `json:"-"`
	ID              int64                         `json:"id"`
	TenantID        string                        `json:"tenant_id"`
	RecordID        string                        `json:"record_id"`
	Data            map[string]any                `json:"data"`
	CreatedAt       string                        `json:"created_at"`
	UpdatedAt       string                        `json:"updated_at"`
	Deleted         bool                          `json:"deleted"`
	ExtInfo         map[string]any                `json:"ext_info,omitempty"`
	CreateBy        string                        `json:"create_by,omitempty"`
	UpdateBy        string                        `json:"update_by,omitempty"`
	OwnerUserID     string                        `json:"owner_user_id,omitempty"`
	OwnerOrgID      string                        `json:"owner_org_id,omitempty"`
	CreateByName    string                        `json:"create_by_name,omitempty"`
	UpdateByName    string                        `json:"update_by_name,omitempty"`
	OwnerUserName   string                        `json:"owner_user_name,omitempty"`
	OwnerOrgName    string                        `json:"owner_org_name,omitempty"`
	Localization    *RecordLocalizationResolution `json:"localization,omitempty"`
}

// RecordLocalizedValue is one translated business-record field. Stable facts
// such as SKU, price and inventory remain on the owning Record.
type RecordLocalizedValue struct {
	RecordID  string `json:"record_id"`
	FieldKey  string `json:"field_key"`
	Locale    string `json:"locale"`
	TextValue string `json:"text_value"`
}

// RecordLocalizedValueMutation is persisted in the same transaction as its
// owning Record mutation. An empty TextValue removes that locale override.
type RecordLocalizedValueMutation struct {
	FieldKey  string `json:"field_key"`
	Locale    string `json:"locale"`
	TextValue string `json:"text_value"`
}

type RecordLocalizationResolution struct {
	// Original business facts are used only during authorization and dropped
	// when the presentation is projected for the caller.
	base            map[string]any
	RequestedLocale string            `json:"requested_locale"`
	FallbackLocale  string            `json:"fallback_locale,omitempty"`
	FieldSources    map[string]string `json:"field_sources,omitempty"`
}

type RecordSortRule struct {
	Field     string `json:"field"`
	Direction string `json:"direction"`
}

// RecordScopeExpression is the storage-neutral authorization predicate produced
// from a role data-scope filter. Relation segments are resolved against the
// installed object graph before the query reaches persistence.
type RecordScopeExpression struct {
	Operator string                   `json:"operator"`
	FieldKey string                   `json:"field_key,omitempty"`
	Path     []RecordScopePathSegment `json:"path,omitempty"`
	Values   []string                 `json:"values,omitempty"`
	Children []RecordScopeExpression  `json:"children,omitempty"`
	// RelationExists is set only by Repository scope resolution when the
	// resolved permission ID set exceeds the published IN threshold.
	RelationExists bool `json:"-"`
}

type RecordScopePathSegment struct {
	SourceObjectKey  string `json:"source_object_key"`
	Direction        string `json:"direction"`
	RelationFieldKey string `json:"relation_field_key"`
	TargetObjectKey  string `json:"target_object_key"`
}

type RecordQueryAuthorizationMode string

const (
	RecordQueryAuthorizationUnrestricted RecordQueryAuthorizationMode = "unrestricted"
	RecordQueryAuthorizationPredicate    RecordQueryAuthorizationMode = "predicate"
	RecordQueryAuthorizationDeny         RecordQueryAuthorizationMode = "deny"
)

type RecordAuthorizationDiagnostic struct {
	Code      string                       `json:"code"`
	ObjectKey string                       `json:"object_key"`
	Mode      RecordQueryAuthorizationMode `json:"mode"`
	Path      string                       `json:"path,omitempty"`
	Detail    string                       `json:"detail,omitempty"`
}

type RecordListQuery struct {
	Pagination              querypagemodel.Request         `json:"pagination"`
	Search                  string                         `json:"search,omitempty"`
	SearchFields            []string                       `json:"search_fields,omitempty"`
	Filters                 map[string]any                 `json:"filters,omitempty"`
	FilterExpression        *RecordFilterExpression        `json:"filter,omitempty"`
	Sort                    []RecordSortRule               `json:"sort,omitempty"`
	SelectFields            []string                       `json:"select_fields,omitempty"`
	LockIntent              string                         `json:"lock_intent,omitempty"`
	AuthorizationMode       RecordQueryAuthorizationMode   `json:"-"`
	ScopeExpression         *RecordScopeExpression         `json:"-"`
	AuthorizationDiagnostic *RecordAuthorizationDiagnostic `json:"-"`
	RootObjectKey           string                         `json:"-"`
	Locale                  string                         `json:"-"`
	FallbackLocale          string                         `json:"-"`
	// StableNullsLast opts a trusted query owner into portable ordering when
	// that owner supplies a typed keyset predicate through FilterExpression.
	StableNullsLast bool `json:"-"`
	// CursorSubject binds a continuation to the current Identity principal and
	// authorization revision. Persistence still re-applies RLS on every page.
	CursorSubject string `json:"-"`
	// OwnerOrganizationScopeID is a Runtime-internal, narrowing predicate.
	// External record query DTOs and project Handlers cannot populate it.
	OwnerOrganizationScopeID string `json:"-"`
}

func OffsetPage(page, pageSize int) querypagemodel.Request {
	return querypagemodel.Offset(page, pageSize)
}

func CursorPage(cursor string, pageSize int, includeTotal bool) querypagemodel.Request {
	return querypagemodel.Cursor(cursor, pageSize, includeTotal)
}

type RecordPageResult struct {
	Items      []Record `json:"items"`
	Page       int      `json:"page"`
	PageSize   int      `json:"page_size"`
	Total      int      `json:"total"`
	TotalKnown bool     `json:"total_known"`
	HasNext    bool     `json:"has_next"`
	NextCursor string   `json:"next_cursor,omitempty"`
}
