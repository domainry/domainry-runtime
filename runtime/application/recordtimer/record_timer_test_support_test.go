package recordtimer

import (
	"context"
	"sync"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type recordTimerSchemaStub struct {
	snapshot appschemamodel.ApplicationSchemaSnapshot
}

func (s recordTimerSchemaStub) SchemaForPrincipal(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot {
	return s.snapshot
}

type recordTimerRepositoryFake struct {
	mu         sync.Mutex
	get        func(context.Context, string, definitionmodel.ObjectSchema, string) (recordmodel.Record, bool, error)
	list       func(context.Context, string, definitionmodel.ObjectSchema, recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error)
	update     func(context.Context, string, definitionmodel.ObjectSchema, recordmodel.Record, map[string]any) (bool, error)
	commit     func(context.Context, string, []transactionmodel.RecordMutationCommit) error
	tenantList func(context.Context, definitionmodel.ObjectSchema, time.Time) ([]string, error)
	getCalls   int
	committed  [][]transactionmodel.RecordMutationCommit
	tenants    []string
}

func (f *recordTimerRepositoryFake) ListDueRecordTimerTenants(ctx context.Context, object definitionmodel.ObjectSchema, now time.Time) ([]string, error) {
	if f.tenantList != nil {
		return f.tenantList(ctx, object, now)
	}
	return nil, nil
}

func (f *recordTimerRepositoryFake) GetRecord(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, id string) (recordmodel.Record, bool, error) {
	f.mu.Lock()
	f.getCalls++
	f.tenants = append(f.tenants, tenantID)
	f.mu.Unlock()
	if f.get != nil {
		return f.get(ctx, tenantID, object, id)
	}
	return recordmodel.Record{}, false, nil
}

func (f *recordTimerRepositoryFake) ListRecords(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error) {
	if f.list != nil {
		return f.list(ctx, tenantID, object, query)
	}
	return recordmodel.RecordPageResult{}, nil
}

func (f *recordTimerRepositoryFake) UpdateRecordWhere(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, record recordmodel.Record, conditions map[string]any) (bool, error) {
	if f.update != nil {
		return f.update(ctx, tenantID, object, record, conditions)
	}
	return true, nil
}

func (f *recordTimerRepositoryFake) CommitRecordMutationBatch(ctx context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) error {
	f.mu.Lock()
	f.tenants = append(f.tenants, tenantID)
	f.committed = append(f.committed, commits)
	f.mu.Unlock()
	if f.commit != nil {
		return f.commit(ctx, tenantID, commits)
	}
	return nil
}

type recordTimerFixedClock struct{ now time.Time }

func (c recordTimerFixedClock) Now() time.Time { return c.now }

func recordTimerTestPrincipal(permissions ...string) principalmodel.Principal {
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{
		Known: true, UserID: "operator-1", TenantID: "tenant-a",
	}}, accessfixture.Bundle{Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")})
}

func recordTimerTestSchema() recordTimerSchemaStub {
	return recordTimerSchemaStub{snapshot: appschemamodel.ApplicationSchemaSnapshot{Objects: []definitionmodel.ObjectSchema{{Key: "record_timer"}, {Key: "record_timer_event"}}}}
}
