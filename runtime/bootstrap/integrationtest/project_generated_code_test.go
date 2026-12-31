package integrationtest

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const generatedCodeProject = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"Asia/Shanghai","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"reference":"text!;unique;max_length=28","note":"text!"},
 "field_policies":{"reference":{"generated_code":{"prefix":"PO"}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func purchaseCode(t *testing.T, record recordmodel.Record) string {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, record.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	local, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := record.Data["reference"].(string)
	if !regexp.MustCompile(`^PO-` + at.In(local).Format("20060102") + `-[A-Z2-7]{16}$`).MatchString(code) {
		t.Fatalf("bad code %q for %s", code, record.CreatedAt)
	}
	return code
}

func TestProjectGeneratedCodeReplayAndReadOnly(t *testing.T) {
	f := newProjectWriteFixture(t, generatedCodeProject)
	ctx := t.Context()
	const readOnly = "backend.validation.generated_code_read_only"
	input := map[string]any{"note": "test"}
	r, err := f.app.Records.CreateRecordIdempotent(ctx, "purchase", input, "po-1", f.user)
	if err != nil {
		t.Fatal(err)
	}
	code := purchaseCode(t, r)
	if _, ok := input["reference"]; ok {
		t.Fatal("code leaked into request")
	}
	replay, err := f.app.Records.CreateRecordIdempotent(ctx, "purchase", input, "po-1", f.user)
	if err != nil || replay.RecordID != r.RecordID || purchaseCode(t, replay) != code {
		t.Fatalf("replay: %v %+v", err, replay)
	}
	for _, value := range []any{"MANUAL", nil, "", code} {
		_, err := f.app.Records.CreateRecord(ctx, "purchase", map[string]any{"note": "test", "reference": value}, f.user)
		if apperror.CodeOf(err) != readOnly {
			t.Fatalf("create override %v: %v", value, err)
		}
		if err := f.update("purchase", r.RecordID, map[string]any{"reference": value}); apperror.CodeOf(err) != readOnly {
			t.Fatalf("update override %v: %v", value, err)
		}
	}
	if err := f.update("purchase", r.RecordID, map[string]any{"note": "new"}); err != nil {
		t.Fatal(err)
	}
	f.expect("purchase", r.RecordID, "reference", code)
	if len(f.rows("purchase")) != 1 {
		t.Fatal("unexpected duplicate")
	}
}

func TestProjectGeneratedCodeImportPreviewDoesNotAllocate(t *testing.T) {
	f := newProjectWriteFixture(t, generatedCodeProject)
	ctx := t.Context()
	for _, value := range []string{"manual", ""} {
		p, err := f.app.Records.PreviewImport(ctx, "purchase", []byte("note,reference\norder,"+value+"\n"), f.user)
		if err != nil || p.CanApply || !strings.Contains(fmt.Sprint(p.ErrorRows), "generated_code_read_only") {
			t.Fatalf("override preview: %v %+v", err, p)
		}
	}
	raw := []byte("note\nfirst\nsecond\n")
	p, err := f.app.Records.PreviewImport(ctx, "purchase", raw, f.user)
	if err != nil || !p.CanApply || len(p.Rows) != 2 || len(f.rows("purchase")) != 0 {
		t.Fatalf("preview: %v %+v", err, p)
	}
	for _, row := range p.Rows {
		if _, ok := row.Data["reference"]; ok {
			t.Fatal("preview allocated code")
		}
	}
	for i := range 2 {
		result, replayed, err := f.app.Records.ApplyImportIdempotent(ctx, "purchase", raw, "po-import", f.user)
		if err != nil || replayed != (i == 1) || result.Created != 2 {
			t.Fatalf("import %d: %v %v %v", i, result.Created, replayed, err)
		}
	}
	rows := f.rows("purchase")
	if len(rows) != 2 || purchaseCode(t, rows[0]) == purchaseCode(t, rows[1]) {
		t.Fatalf("stored rows: %+v", rows)
	}
}

func TestProjectGeneratedCodeConcurrentCreates(t *testing.T) {
	const count = 8
	f := newProjectWriteFixture(t, generatedCodeProject)
	ctx := t.Context()
	start := make(chan struct{})
	results := make(chan error, count)
	for i := range count {
		go func() {
			<-start
			_, err := f.app.Records.CreateRecord(ctx, "purchase", map[string]any{"note": fmt.Sprint(i)}, f.user)
			results <- err
		}()
	}
	close(start)
	for range count {
		if err := <-results; err != nil {
			t.Errorf("create: %v %v", apperror.CodeOf(err), err)
		}
	}
	seen := map[string]bool{}
	for _, r := range f.rows("purchase") {
		code := purchaseCode(t, r)
		if seen[code] {
			t.Fatal("duplicate generated code")
		}
		seen[code] = true
	}
	if len(seen) != count {
		t.Fatalf("stored distinct codes: %d", len(seen))
	}
}
