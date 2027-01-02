package purchase

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/domainry/domainry-foundation/httpresponse"
	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
)

// Project only fields consumed by the desk. Missing protected fields must
// remain absent even when an order has been submitted.
type orderView struct {
	Supplier    string `json:"supplier"`
	Applicant   string `json:"applicant"`
	Status      string `json:"status"`
	Revision    int64  `json:"revision"`
	LineCount   int    `json:"line_count"`
	TotalCents  int64  `json:"total_cents"`
	Quote       string `json:"quote,omitempty"`
	RuleVersion *int64 `json:"rule_version,omitempty"`
	LimitCents  *int64 `json:"limit_cents,omitempty"`
}

type lineView struct {
	domain.Item
	Purchase string `json:"purchase"`
}

type ruleView struct {
	domain.Rule
	EffectiveAt string `json:"effective_at"`
}

type decisionView struct {
	Purchase     string `json:"purchase"`
	Actor        string `json:"actor"`
	Revision     int64  `json:"revision"`
	BeforeStatus string `json:"before_status"`
	AfterStatus  string `json:"after_status"`
	DecidedAt    string `json:"decided_at"`
}

type documentView struct {
	FileID      string `json:"file_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SHA256      string `json:"content_sha256"`
	Size        int64  `json:"size"`
}

type quoteView struct {
	Supplier string       `json:"supplier"`
	Document documentView `json:"document"`
}

type row[T any] struct {
	ID           string `json:"record_id"`
	Data         T      `json:"data"`
	CreateBy     string `json:"create_by,omitempty"`
	CreateByName string `json:"create_by_name,omitempty"`
}

type page[T any] struct {
	Items   []row[T] `json:"items"`
	Total   int      `json:"total"`
	HasNext bool     `json:"has_next"`
}

func project[T any](record runtimeengine.Record) (row[T], error) {
	fields, err := runtimeengine.DecodeFields[T](record)
	if err != nil {
		return row[T]{}, err
	}
	out := row[T]{ID: record.ID, Data: fields}
	// Never infer who submitted or approved an order from current ownership.
	// Only decorate an identity the caller can already see.
	var participant string
	switch view := any(fields).(type) {
	case orderView:
		participant = view.Applicant
	case decisionView:
		participant = view.Actor
	}
	if participant != "" && participant == record.CreatedByID {
		out.CreateBy, out.CreateByName = participant, record.CreatedByName
	}
	return out, nil
}

func detail[T any](engine runtimeengine.Engine, object string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record, err := engine.Get(r.Context(), object, r.PathValue("id"))
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		writeRecord[T](w, r, http.StatusOK, record)
	})
}

func writeRecord[T any](w http.ResponseWriter, r *http.Request, status int, record runtimeengine.Record) {
	value, err := project[T](record)
	if err != nil {
		engineFailure(w, r, err)
		return
	}
	httpresponse.WriteJSON(w, status, value)
}

type listOptions struct {
	number, size int
	sort         []runtimeengine.Sort
	filters      map[string]any
}

// One equality condition per list. Read the key before decoding its value
// so duplicate keys cannot silently select a different published version.
func deskFilter(object, raw string) (map[string]any, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, false
	}
	key, err := dec.Token()
	if err != nil {
		return nil, false
	}
	var filter map[string]any
	switch {
	case object == domain.OrderObject && key == "status":
		var status string
		if dec.Decode(&status) != nil || status == "" {
			return nil, false
		}
		filter = map[string]any{"status": status}
	case object == domain.RuleObject && key == "rule_version":
		var version int64
		if dec.Decode(&version) != nil || version < 1 || version > domain.MaxInteger {
			return nil, false
		}
		filter = map[string]any{"rule_version": version}
	default:
		return nil, false
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return filter, true
}

func deskQuery(object, raw string) (listOptions, bool) {
	query := listOptions{number: 1, size: 25}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return query, false
	}
	for key, args := range values {
		if len(args) != 1 {
			return query, false
		}
		value := args[0]
		switch key {
		case "page", "page_size":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > 1000000 || key == "page_size" && n > 100 {
				return query, false
			}
			if key == "page" {
				query.number = n
			} else {
				query.size = n
			}
		case "sort":
			if !(object == domain.OrderObject && value == "-created_at" || object == domain.RuleObject && value == "-rule_version") {
				return query, false
			}
			query.sort = []runtimeengine.Sort{{Field: value[1:], Direction: "desc"}}
		case "filters":
			filters, ok := deskFilter(object, value)
			if !ok {
				return query, false
			}
			query.filters = filters
		default:
			return query, false
		}
	}
	return query, true
}

func list[T any](engine runtimeengine.Engine, object string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query, ok := deskQuery(object, r.URL.RawQuery)
		if !ok {
			failure(w, r, http.StatusBadRequest, "purchase.invalid_query", nil)
			return
		}
		if parent := r.PathValue("id"); parent != "" {
			if _, err := engine.Get(r.Context(), domain.OrderObject, parent); err != nil {
				engineFailure(w, r, err)
				return
			}
			query.filters = map[string]any{"purchase": parent}
		}
		result, err := engine.List(r.Context(), object, runtimeengine.Query{
			Pagination: runtimeengine.OffsetPage(query.number, query.size),
			Sorts:      query.sort,
			Filters:    query.filters,
		})
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		info := result.PageInfo.Offset
		if info == nil {
			failure(w, r, http.StatusInternalServerError, "backend.pagination_unavailable", nil)
			return
		}
		view := page[T]{Items: make([]row[T], len(result.Items)), Total: info.Total, HasNext: info.HasNext}
		for i, record := range result.Items {
			view.Items[i], err = project[T](record)
			if err != nil {
				engineFailure(w, r, err)
				return
			}
		}
		httpresponse.WriteJSON(w, http.StatusOK, view)
	})
}
