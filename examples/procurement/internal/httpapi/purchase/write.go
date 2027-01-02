package purchase

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/domainry/domainry-foundation/httpresponse"
	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
)

type openInput struct {
	Supplier string        `json:"supplier"`
	QuoteID  string        `json:"quote_id,omitempty"`
	Lines    []domain.Item `json:"lines"`
}

type amendInput struct {
	Revision int64          `json:"revision"`
	Changes  domain.Changes `json:"changes"`
}

type ruleInput struct {
	ExpectedVersion int64 `json:"expected_version"`
	LimitCents      int64 `json:"limit_cents"`
}

type revisionInput struct {
	Revision int64 `json:"revision"`
}

type quoteInput struct {
	Supplier string `json:"supplier"`
	Document struct {
		documentView
		ScanReceipt string `json:"scan_receipt"`
	} `json:"document"`
}

type actionOutput struct {
	ID          string   `json:"id,omitempty"`
	Revision    int64    `json:"revision,omitempty"`
	Status      string   `json:"status,omitempty"`
	RuleVersion int64    `json:"rule_version,omitempty"`
	LimitCents  int64    `json:"limit_cents,omitempty"`
	LineCount   int      `json:"line_count,omitempty"`
	TotalCents  int64    `json:"total_cents,omitempty"`
	AddedIDs    []string `json:"added_ids,omitempty"`
}

type actionResponse struct {
	Output actionOutput    `json:"output"`
	Record *row[orderView] `json:"record,omitempty"`
}

func input[T any](w http.ResponseWriter, r *http.Request) (*T, string) {
	var envelope struct {
		Data *T `json:"data"`
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if key == "" || len(r.Header.Values("Idempotency-Key")) != 1 || decoder.Decode(&envelope) != nil || envelope.Data == nil || decoder.Decode(new(any)) != io.EOF {
		failure(w, r, http.StatusBadRequest, "purchase.invalid_request", nil)
		return nil, ""
	}
	return envelope.Data, key
}

func createQuote(engine runtimeengine.Engine) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, key := input[quoteInput](w, r)
		if data == nil {
			return
		}
		writer, ok := engine.(runtimeengine.IdempotentRecordEngine)
		if !ok {
			failure(w, r, http.StatusServiceUnavailable, "purchase.quote_unavailable", nil)
			return
		}
		record, replayed, err := writer.CreateRecordIdempotent(r.Context(), domain.QuoteObject, *data, key)
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		view, err := project[quoteView](record)
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		writeReceipt(w, http.StatusCreated, view, replayed)
	})
}

func invoke[T any](engine runtimeengine.Engine, action string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, key := input[T](w, r)
		if data == nil {
			return
		}
		result, err := engine.InvokeAction(r.Context(), runtimeengine.ActionRequest{
			ActionKey: action, ObjectKey: domain.OrderObject, RecordID: r.PathValue("id"),
			Input: *data, IdempotencyKey: key,
		})
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		output, err := runtimeengine.DecodeFields[actionOutput](runtimeengine.Record{Fields: result.Output})
		if err != nil {
			engineFailure(w, r, err)
			return
		}
		view := actionResponse{Output: output}
		if result.Record != nil {
			item, err := project[orderView](*result.Record)
			if err != nil {
				engineFailure(w, r, err)
				return
			}
			view.Record = &item
		}
		writeReceipt(w, http.StatusOK, view, result.Replayed)
	})
}

func writeReceipt(w http.ResponseWriter, status int, view any, replayed bool) {
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	httpresponse.WriteJSON(w, status, view)
}
