package runtime

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	dataexchangemodule "github.com/domainry/domainry-data-exchange/module"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

const (
	exportPages     = 128
	rowsPerPage     = 128
	interruptedPage = exportPages / 2
)

type batchExport struct {
	mu    sync.Mutex
	reads [exportPages]int
}

func (b *batchExport) ReadExportPage(_ context.Context, req dataexchange.ExportPageRequest) (dataexchange.ExportPage, error) {
	page := 0
	if req.Cursor != "" {
		cursor, err := strconv.Atoi(req.Cursor)
		if err != nil || cursor <= 0 || cursor >= exportPages {
			return dataexchange.ExportPage{}, fmt.Errorf("invalid export cursor %q", req.Cursor)
		}
		page = cursor
	}
	b.mu.Lock()
	b.reads[page]++
	attempt := b.reads[page]
	b.mu.Unlock()
	if page == interruptedPage && attempt == 1 {
		return dataexchange.ExportPage{}, errors.New("transient page read failure")
	}
	result := dataexchange.ExportPage{Columns: []string{"id"}, Total: exportPages * rowsPerPage}
	for i := range rowsPerPage {
		result.Rows = append(result.Rows, []string{strconv.Itoa(page*rowsPerPage + i + 1)})
	}
	if page+1 < exportPages {
		result.NextCursor = strconv.Itoa(page + 1)
	}
	return result, nil
}

func TestDataExchangeLongBatchResumesCommittedPages(t *testing.T) {
	principal := realBindingReportPrincipal()
	ctx := identitysdk.WithRequestIdentity(t.Context(), identitysdk.RequestIdentity{Principal: principal.Principal})
	db, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "long-export.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	provider := &batchExport{}
	providers := recordapplication.NewDataExchangeProviders(nil)
	if err = providers.RegisterExportProvider("reports", provider); err != nil {
		t.Fatal(err)
	}
	binding, err := openDataExchangeBinding(ctx, dataexchangemodule.NewFactory(dataexchangemodule.Options{}), dataexchange.ApplicationRef{
		ApplicationID: "batch-recovery", RuntimeID: "runtime-integration",
	}, dataExchangeModuleHost{store: db, providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	var done <-chan struct{}
	defer func() {
		if err := binding.Close(context.WithoutCancel(ctx)); err != nil {
			t.Error(err)
		}
		if done != nil {
			<-done
		}
	}()
	scope := dataexchange.Scope{TenantID: principal.TenantID, ActorID: principal.UserID}
	started := time.Now()
	job, _, err := binding.SubmitExport(ctx, dataexchange.ExportRequest{Scope: scope, Provider: "reports", ObjectKey: "customer", IdempotencyKey: "long-export"})
	if err != nil {
		t.Fatal(err)
	}
	done = binding.Start(ctx, dataexchange.WorkerConfig{Enabled: true, PollInterval: 10 * time.Millisecond, LeaseTTL: time.Second, BatchSize: 1})
	completed := waitRealBindingReportJob(t, ctx, binding, principal, job.JobID)
	const rows = exportPages * rowsPerPage
	if completed.Checkpoint != rows || completed.ResultChunks != exportPages || completed.Total != rows {
		t.Fatalf("expected %d rows in %d chunks, got %+v", rows, exportPages, completed)
	}
	artifact, err := binding.Download(ctx, dataexchange.JobRequest{Scope: scope, JobID: job.JobID, Provider: "reports", Operation: "export"})
	if err != nil {
		t.Fatal(err)
	}
	defer artifact.Content.Close()
	reader := csv.NewReader(artifact.Content)
	for i := 0; i <= rows; i++ {
		want := strconv.Itoa(i)
		if i == 0 {
			want = "id"
		}
		fields, err := reader.Read()
		if err != nil || len(fields) != 1 || fields[0] != want {
			t.Fatalf("line %d expected %s got %v err=%v", i+1, want, fields, err)
		}
	}
	if extra, err := reader.Read(); err != io.EOF {
		t.Fatalf("trailing rows %v err=%v", extra, err)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	for page, count := range provider.reads {
		want := 1
		if page == interruptedPage {
			want = 2
		}
		if count != want {
			t.Fatalf("page %d read %d times, want %d", page+1, count, want)
		}
	}
	t.Logf("verified %d rows in %d chunks, only page %d retried, elapsed %s", rows, exportPages, interruptedPage+1, time.Since(started))
}
