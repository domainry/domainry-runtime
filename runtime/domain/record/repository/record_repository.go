package repository

import (
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

	"context"

	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// RecordRepository is the ctx-first record aggregate contract.
type RecordRepository interface {
	ListRecords(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error)
	GetRecord(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, recordID string) (recordmodel.Record, bool, error)
	InsertRecord(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, record recordmodel.Record) error
	UpdateRecord(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, record recordmodel.Record) error
	UpdateRecordWhere(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, record recordmodel.Record, conditions map[string]any) (bool, error)
	DeleteRecord(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, recordID string) error
	CommitRecordMutation(ctx context.Context, tenantID string, commit transactionmodel.RecordMutationCommit) error
	CommitRecordMutationBatch(ctx context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) error
	UniqueExists(ctx context.Context, tenantID, objectKey, fieldKey, currentID string, value any) (bool, error)
}
