package reportmodulehost

import (
	"context"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	auditcontract "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type ReportCrossTenantAuditAdapter struct {
	appender auditcontract.AuditAppender
}

func NewReportCrossTenantAuditAdapter(appender auditcontract.AuditAppender) *ReportCrossTenantAuditAdapter {
	return &ReportCrossTenantAuditAdapter{appender: appender}
}

func (a *ReportCrossTenantAuditAdapter) AppendCrossTenantExecution(ctx context.Context, report reportmodel.ReportSchema, summary reportmodel.ReportSummary, principal principalmodel.Principal) error {
	return a.appender.AppendAudit(ctx, auditcontract.AuditAppendRequest{
		Family: auditmodel.EventFamilyRuntimeReport, Event: "report_cross_tenant_aggregate_executed", ObjectKey: "report", RecordID: report.Key, Principal: principal,
		Summary:  "Executed governed cross-tenant aggregate report",
		Metadata: map[string]any{"report_key": report.Key, "execution_scope": report.ExecutionScope.Mode, "result_row_count": summary.RowCount, "execution_mode": summary.ExecutionMode},
	})
}
