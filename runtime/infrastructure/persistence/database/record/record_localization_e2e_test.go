package record

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-orm/query"
	ormschema "github.com/domainry/domainry-orm/schema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestRecordLocalizationCreateSearchSortFallbackAndDelete(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "record-localization.db")
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: databasePath})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureApplicationSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	createTestRecordTable(t, store, "product", ormschema.Column("sku", ormschema.Text()).NotNull(), ormschema.Column("name", ormschema.Text()).NotNull())
	if _, err := store.DB().Exec(`CREATE UNIQUE INDEX product_tenant_sku_unique ON product(tenant_id, sku)`); err != nil {
		t.Fatal(err)
	}
	localized := map[string]any{"localized": true}
	object := definitionmodel.ObjectSchema{Key: "product", Fields: []definitionmodel.FieldSchema{
		{Key: "sku", Type: "text", Unique: true},
		{Key: "name", Type: "text", Config: localized},
	}}
	repository := NewRecordStore(store)
	create := func(tenant, id, sku, base string, translations recordmodel.RecordTranslations) {
		values, err := recordmodel.RecordNormalizeTranslations(object, translations)
		if err != nil {
			t.Fatal(err)
		}
		record := recordmodel.Record{RecordID: id, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Data: map[string]any{"sku": sku, "name": base}}
		if err := repository.CommitRecordMutation(t.Context(), tenant, transactionmodel.RecordMutationCommit{Operation: "create", Object: object, Record: record, LocalizedValues: values}); err != nil {
			t.Fatal(err)
		}
	}
	create("tenant-a", "p1", "P-1", "Default phone", recordmodel.RecordTranslations{"en-US": {"name": "IPhone"}, "zh-CN": {"name": "苹果手机"}})
	create("tenant-a", "p2", "P-2", "Default tablet", recordmodel.RecordTranslations{"en-US": {"name": "Tablet"}, "zh-CN": {"name": "平板电脑"}})
	create("tenant-b", "p1-b", "P-1", "Private phone", recordmodel.RecordTranslations{"zh-CN": {"name": "其他租户商品"}})

	queryValue := recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 10), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Search: "苹果", SearchFields: []string{"name"}, Locale: "zh-CN", FallbackLocale: "en-US"}
	page, err := repository.ListRecords(t.Context(), "tenant-a", object, queryValue)
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].RecordID != "p1" || page.Items[0].Data["name"] != "苹果手机" {
		t.Fatalf("localized search page=%+v err=%v", page, err)
	}
	if page.Items[0].Localization == nil || page.Items[0].Localization.FieldSources["name"] != "zh-CN" {
		t.Fatalf("localization evidence=%+v", page.Items[0].Localization)
	}

	queryValue.Search = "iPhone"
	page, err = repository.ListRecords(t.Context(), "tenant-a", object, queryValue)
	if err != nil || page.Total != 1 || page.Items[0].RecordID != "p1" {
		t.Fatalf("fallback search page=%+v err=%v", page, err)
	}

	queryValue.Search = ""
	queryValue.Locale = "en-US"
	queryValue.Sort = []recordmodel.RecordSortRule{{Field: "name", Direction: "desc"}}
	page, err = repository.ListRecords(t.Context(), "tenant-a", object, queryValue)
	if err != nil || len(page.Items) != 2 || page.Items[0].RecordID != "p2" || page.Items[1].RecordID != "p1" {
		t.Fatalf("localized sort page=%+v err=%v", page, err)
	}
	if page.Items[0].Data["sku"] != "P-2" {
		t.Fatalf("stable field changed during localization: %+v", page.Items[0].Data)
	}
	cursorQuery := queryValue
	cursorQuery.Pagination = recordmodel.CursorPage("", 1, true)
	cursorQuery.Sort = []recordmodel.RecordSortRule{{Field: "name", Direction: "desc"}, {Field: "id", Direction: "asc"}}
	firstCursorPage, err := repository.ListRecords(t.Context(), "tenant-a", object, cursorQuery)
	if err != nil || firstCursorPage.Page != 1 || firstCursorPage.Total != 2 || !firstCursorPage.TotalKnown || !firstCursorPage.HasNext || firstCursorPage.Items[0].RecordID != "p2" {
		t.Fatalf("localized first cursor page=%+v err=%v", firstCursorPage, err)
	}
	cursorQuery.Pagination = recordmodel.CursorPage(firstCursorPage.NextCursor, 1, false)
	secondCursorPage, err := repository.ListRecords(t.Context(), "tenant-a", object, cursorQuery)
	if err != nil || secondCursorPage.Page != 2 || secondCursorPage.Total != 2 || !secondCursorPage.TotalKnown || secondCursorPage.HasNext || secondCursorPage.Items[0].RecordID != "p1" || secondCursorPage.Items[0].Data["name"] != "IPhone" {
		t.Fatalf("localized cursor continuation=%+v err=%v", secondCursorPage, err)
	}

	fallback, found, err := repository.GetRecordLocalized(t.Context(), "tenant-a", object, "p1", "ja-JP", "en-US")
	if err != nil || !found || fallback.Data["name"] != "IPhone" || fallback.Localization.FieldSources["name"] != "en-US" {
		t.Fatalf("fallback record=%+v found=%v err=%v", fallback, found, err)
	}

	private, found, err := repository.GetRecordLocalized(t.Context(), "tenant-b", object, "p1-b", "zh-CN", "en-US")
	if err != nil || !found || private.Data["name"] != "其他租户商品" {
		t.Fatalf("tenant isolation record=%+v found=%v err=%v", private, found, err)
	}

	base, found, err := repository.GetRecord(t.Context(), "tenant-a", object, "p1")
	if err != nil || !found {
		t.Fatal(err)
	}
	base.UpdatedAt = "2026-01-02T00:00:00Z"
	updateValues, _ := recordmodel.RecordNormalizeTranslations(object, recordmodel.RecordTranslations{"zh-CN": {"name": "新苹果手机"}})
	if err := repository.CommitRecordMutation(t.Context(), "tenant-a", transactionmodel.RecordMutationCommit{Operation: "update", Object: object, Record: base, ExpectedUpdatedAt: "2026-01-01T00:00:00Z", LocalizedValues: updateValues}); err != nil {
		t.Fatal(err)
	}
	updated, _, err := repository.GetRecordLocalized(t.Context(), "tenant-a", object, "p1", "zh-CN", "en-US")
	if err != nil || updated.Data["name"] != "新苹果手机" {
		t.Fatalf("localized update=%+v err=%v", updated, err)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: databasePath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	repository = NewRecordStore(restarted)
	persisted, found, err := repository.GetRecordLocalized(t.Context(), "tenant-a", object, "p1", "zh-CN", "en-US")
	if err != nil || !found || persisted.Data["name"] != "新苹果手机" {
		t.Fatalf("localized value did not survive Runtime restart: record=%+v found=%v err=%v", persisted, found, err)
	}

	if err := repository.CommitRecordMutation(t.Context(), "tenant-a", transactionmodel.RecordMutationCommit{Operation: "delete", Object: object, Record: base, RecordID: "p1", ExpectedUpdatedAt: "2026-01-02T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	values, err := repository.ListRecordLocalizedValues(t.Context(), "tenant-a", object, []string{"p1"}, []string{"name"}, []string{"zh-CN", "en-US"})
	if err != nil || len(values) != 0 {
		t.Fatalf("localized values survived delete: values=%+v err=%v", values, err)
	}
}

func TestRecordLocalizedQuerySQLIsDialectAwareAndNonMultiplying(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "product", Fields: []definitionmodel.FieldSchema{{Key: "sku", Type: "text"}, {Key: "name", Type: "text", Config: map[string]any{"localized": true}}}}
	queryValue := recordmodel.RecordListQuery{AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Search: `phone%_~`, SearchFields: []string{"sku", "name"}, Sort: []recordmodel.RecordSortRule{{Field: "name", Direction: "asc"}}, Locale: "zh-CN", FallbackLocale: "en-US"}
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			store := openRuntimeStore(t)
			if err := store.SetEngineForTesting(driver); err != nil {
				t.Fatal(err)
			}
			predicate, err := recordLocalizedSearchPredicate(store, "tenant-a", object, queryValue)
			if err != nil {
				t.Fatal(err)
			}
			statement, args, err := query.NewTenantSelectBuilder(store.SQLRenderer, object.Key, "tenant-a").Columns("id").Where(predicate).OrderBy(recordLocalizedOrders("tenant-a", object, queryValue)...).Build()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(statement, "EXISTS (SELECT") || strings.Contains(statement, " JOIN ") || !strings.Contains(statement, "COALESCE((SELECT") || strings.Count(statement, "ESCAPE '~'") != 3 {
				t.Fatalf("driver=%s statement=%s", driver, statement)
			}
			patternCount := 0
			for _, argument := range args {
				if argument == `%phone~%~_~~%` {
					patternCount++
				}
			}
			if patternCount != 3 {
				t.Fatalf("driver=%s literal contains arguments=%#v", driver, args)
			}
			if driver == "postgres" && (!strings.Contains(statement, "$1") || strings.Contains(statement, "?")) {
				t.Fatalf("postgres placeholders statement=%s", statement)
			}
		})
	}
}

func TestRecordLocalizationContractRejectsUnstableFields(t *testing.T) {
	for _, field := range []definitionmodel.FieldSchema{
		{Key: "price", Type: "currency", Config: map[string]any{"localized": true}},
		{Key: "sku", Type: "text", Unique: true, Config: map[string]any{"localized": true}},
	} {
		if err := recordmodel.RecordValidateLocalizedFieldContract(definitionmodel.ObjectSchema{Key: "product", Fields: []definitionmodel.FieldSchema{field}}); err == nil {
			t.Fatalf("localized contract accepted %+v", field)
		}
	}
}
