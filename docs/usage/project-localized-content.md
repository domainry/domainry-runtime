# Translate individual record fields

Plane selects Runtime `v0.1.392` with `runtimeext-v77`, including the project declaration and Action types below. The workspace also fixes the formatting of `updated_at` on replay. Verify your project's dependency with `GOWORK=off go list -m github.com/domainry/domainry-runtime`.

## Declare fields in model.json

A product has one stable SKU. Its title and description can have translations. Keep the required title in the base record even when the requested language has a translation.

```json
{
  "schema_version": "1",
  "project": {
    "key": "store",
    "name": "Store",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "admin"
  },
  "objects": {
    "product": {
      "name": "Product",
      "fields": {
        "title": "text!;max_length=32",
        "sku": "text!;unique",
        "description": "long_text",
        "status": "select![draft|published]=draft"
      },
      "field_policies": {
        "title": {"localized": true},
        "description": {"localized": true}
      }
    }
  },
  "roles": {"admin": {"name": "Admin", "permissions": []}}
}
```

Run `runtimehost.CheckModel` and `runtimehost.CheckProject` with your registered handlers. Only business fields of type `text` and `long_text` qualify. Exclude every unique key, including composite and conditional keys. Use `localized: true` as the only policy on that field. Omit the policy to disable translations. UI labels and object names belong to the metadata catalog.

## Write and read over HTTP

Use the record routes relative to your API mount. Send an `Idempotency-Key` on every create and update. Retry the same write with the same key. Use a fresh key for changed input.

`POST /records/product`

```json
{
  "data": {"sku": "P1", "title": "Base phone"},
  "translations": {
    "zh-CN": {"title": "手机"},
    "en-US": {"title": "Mobile phone", "description": "Device"}
  }
}
```

Use `GET /records/product/items/{recordID}?locale=zh-CN&fallback_locale=en-US` for a detail view. The list route accepts the same parameters. Each field resolves independently.

| Requested language | Fallback | Returned title | localization.field_sources.title |
|---|---|---|---|
| zh-CN | en-US | 手机 | zh-CN |
| de-DE | en-US | Mobile phone | en-US |
| ja-JP | fr-FR | Base phone | base |

The first request also returns `Device` for the description. Explicit query parameters may select languages outside the UI catalog. If omitted, HTTP uses the supported request language and the host's default fallback. Language tags are normalized, so `zh_CN` and `zh-cn` address the same override. Duplicate normalized language keys, invalid tags, undeclared fields and violations of field rules are rejected.

To remove only the Chinese title, send the following body to `PATCH /records/product/items/{recordID}`. Use `If-Match` with the version returned by the current record when editing concurrently.

```json
{"data": {}, "translations": {"zh-CN": {"title": ""}}}
```

Whitespace-only text also clears an override. Omitted entries remain unchanged. A subsequent Chinese request with English fallback returns `Mobile phone`. A write commits the base record and translation changes together. Read again after commit to obtain the projected display.

## Use a project Action

Declare `ObjectCapabilityUpdate` for the first helper and `ObjectCapabilityGet` for the second on the `product` object in the relevant handler descriptors. The caller also needs the actual record and field permissions. Use separate commands for editing and viewing. The [complete project handlers](../../runtime/bootstrap/integrationtest/project_localized_action_test.go) also demonstrate create and list.

```go
func translateTitle(ctx context.Context, exec runtimeext.ActionExecution, id, title string) error {
    _, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
        Operation: runtimeext.MutationUpdate, ObjectKey: "product", RecordID: id,
        Fields: map[string]any{},
        Translations: runtimeext.RecordTranslations{"zh-CN": {"title": title}},
    })
    return err
}

func readProduct(ctx context.Context, exec runtimeext.ActionExecution, id string) (runtimeext.RecordQueryResult, error) {
    return exec.QueryRecords(ctx, runtimeext.RecordQuery{
        Operation: runtimeext.QueryGet, ObjectKey: "product", RecordID: id,
        Display: &runtimeext.RecordLocale{Locale: "zh-CN", FallbackLocale: "en-US"},
    })
}
```

- Only `MutationCreate` and `MutationUpdate` accept translations. Field locks and transition rules that require unchanged fields cover both editing and clearing.
- Only `QueryGet` and `QueryList` accept `Display`. Omit it for ordinary business facts. Use the projected record's `Fields` and `LocaleSources` for presentation. Read newly created translations after the writing Action commits.
- Runtime evaluates access rules against base facts. Masked and hidden fields suppress language provenance. A display read makes the handler's output transient. The first response is marked `NoStore`. Retrying the same Action key yields the execution receipt without the earlier display payload. Request a fresh view to apply current permissions.
- Translation audit metadata records the affected fields, normalized language tags and number of edits. It omits translated text. Keep private content out of custom handler logs and outputs.

## Import products

Use canonical field keys with an `@language` suffix. Supply the required base fields. Preview first, then apply the same file through the authorized import route.

```csv
sku,title,title@zh-CN,title@en-US,description@en-US
P1,Base phone,手机,Mobile phone,Device
P2,Base tablet,,Tablet,Device
```

Translated rows are planned together and committed in one batch. Invalid input rejects that batch. The preview response omits translation values. Atomicity is scoped to one submitted batch. A file split into multiple batches has multiple commits.

## Verify from the Runtime repository

```sh
export GOWORK=off
go test -count=1 -run '^Test(CheckModelLocalized|LocalizedRecordContract)' ./pkg/runtimehost ./pkg/runtimeext
go test -count=1 -run '^TestProject(BusinessEntrypoints|Localized)' ./runtime/bootstrap/integrationtest
go test -count=1 -run '^TestLocalizedEntryPoints$' ./runtime/bootstrap/transport
go test -count=1 -run '^Test(RecordLocalization|CreateRecordHTTPAcceptsLocalized|Localized)' ./runtime/infrastructure/persistence/database/record ./runtime/transport/http/records
```

The [HTTP scenarios](../../runtime/bootstrap/integrationtest/project_localized_http_test.go) use registered routes, an injected principal and SQLite. They reuse a replayed `updated_at` in `If-Match`, reject a stale write and check field visibility on both detail and list responses. The [Action scenarios](../../runtime/bootstrap/transport/project_localized_entrypoints_test.go) check validation, replay and fallback through HTTP, Agent, Workflow and Scheduler. The tests run locally without an external database or authentication gateway.
