package record

import (
	"context"
	"fmt"
	"strings"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type recordExportProjectedPage struct {
	columns []string
	rows    [][]string
	hasNext bool
	next    string
}

// projectExportPage is the sole Record-policy projection used by both direct
// delivery and the external Data Exchange owner.
func (s *RecordExportApplicationService) projectExportPage(ctx context.Context, prepared recordExportPrepared, cursor string) (recordExportProjectedPage, error) {
	if err := ctx.Err(); err != nil {
		return recordExportProjectedPage{}, err
	}
	queryOptions := prepared.options.Query
	queryOptions.Pagination = recordmodel.CursorPage(strings.TrimSpace(cursor), recordExportBatchSize, false)
	// Export iteration has one canonical order. This makes the cursor stable and
	// prevents deep OFFSET pagination while preserving all filter/search scope.
	queryOptions.Sort = []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}}
	query := queryOptions
	if s.dependencies.NormalizeQuery != nil {
		query = s.dependencies.NormalizeQuery(prepared.object, queryOptions, prepared.principal)
	}
	page, err := s.dependencies.Repository.ListRecords(ctx, prepared.principal.TenantID, prepared.object, query)
	if err != nil {
		return recordExportProjectedPage{}, recordExportInternalError("export records", err)
	}
	relationLabels := s.relationLabels(ctx, prepared.object, prepared.fields, page.Items, prepared.principal)
	projectedByID := map[string]recordmodel.Record{}
	if s.dependencies.ProjectRecords != nil {
		projectedRecords, projectErr := s.dependencies.ProjectRecords(ctx, prepared.principal, prepared.object, page.Items, "export")
		if projectErr != nil {
			return recordExportProjectedPage{}, projectErr
		}
		for _, projected := range projectedRecords {
			projectedByID[projected.RecordID] = projected
		}
	}
	rows := make([][]string, 0, len(page.Items))
	for _, record := range page.Items {
		if err := ctx.Err(); err != nil {
			return recordExportProjectedPage{}, err
		}
		projected := record
		if s.dependencies.ProjectRecords != nil {
			projected = projectedByID[record.RecordID]
		}
		row := []string{record.RecordID, record.CreatedAt, record.UpdatedAt}
		for _, field := range prepared.fields {
			value := ""
			if s.dependencies.ProjectRecords != nil {
				if projectedValue, present := projected.Data[field.Key]; present && projectedValue != nil {
					value = fmt.Sprint(projectedValue)
				}
			} else {
				value, err = recordExportFieldValue(prepared.principal, prepared.object.Key, field, record.Data[field.Key])
				if err != nil {
					return recordExportProjectedPage{}, err
				}
			}
			row = append(row, value)
			if field.Type == "relation" {
				display := ""
				if _, visible := projected.Data[field.Key]; visible {
					display = relationLabels[field.Key][strings.TrimSpace(fmt.Sprint(record.Data[field.Key]))]
				}
				row = append(row, display)
			}
		}
		rows = append(rows, row)
	}
	if page.HasNext && strings.TrimSpace(page.NextCursor) == "" {
		return recordExportProjectedPage{}, recordExportInternalError("advance export cursor", fmt.Errorf("record page returned no continuation"))
	}
	return recordExportProjectedPage{columns: recordExportHeader(prepared.fields), rows: rows, hasNext: page.HasNext, next: page.NextCursor}, nil
}
