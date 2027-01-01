# Bind record options to published dictionaries

Plane's selected Runtime `v0.1.392` supports multi-select limits and dictionary references. The workspace adds malformed cell diagnostics and fresh authorization for every validation chunk. Check the version selected by a generated project with `GOWORK=off go list -m github.com/domainry/domainry-runtime`.

## Project model

Use `select!@lead_channels` for one required code and `multi_select@lead_tags;max_items=2` for up to two distinct codes. Static lists such as `select![new|contacted]` continue to use their inline values. Use `import_columns` for alternative column headers. The map goes from header to field key.

```json
{
  "schema_version": "1",
  "project": {
    "key": "sales",
    "name": "Sales",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "admin"
  },
  "objects": {
    "lead": {
      "name": "Lead",
      "fields": {
        "title": "text!",
        "channel": "select!@lead_channels",
        "tags": "multi_select@lead_tags;max_items=2"
      },
      "import_columns": {"客户": "title", "来源": "channel", "Lead tags": "tags"}
    }
  },
  "roles": {
    "admin": {
      "name": "Admin",
      "permissions": [
        "lead.read;all", "lead.create;all", "lead.update;all",
        "lead.import;all", "lead.reclassify;all"
      ]
    }
  }
}
```

This example registers the [lead.reclassify handler](../../runtime/bootstrap/integrationtest/project_dictionary_test.go) for the last permission. The [project checks](../../runtime/bootstrap/integrationtest/project_entrypoints_test.go) exercise this model and handler together. Review role scopes for your project. Reading candidates requires object read access and a field readable in clear text without evaluating a row-dependent policy. Mutating a selection requires the relevant record operation and field write permission. Removing an option also counts as a write.

- Dictionary keys use lowercase identifiers. URLs, expressions, inline options mixed with references and fixed defaults on a dictionary field are rejected.
- Model checks cover syntax and references to project fields. Availability of a published definition is checked at execution time. The field name and reference affect the model hash. Changing the published list leaves the project model unchanged.
- Header comparison ignores case, whitespace and underscores. Reject collisions between aliases and keys, unknown targets, generated fields, reserved display suffixes and translation notation. Two input columns resolving to the same field invalidate the row even if one cell is empty.

## Operator setup in Metadata

A trusted installation operator publishes the dictionary through Metadata's definition store. The binding uses the publication's `ObjectKey` and the model's dictionary key. The business project has no publication, query-expression or URL setting. Each revision needs a new schema version and the expected current version ID.

**Use non-confidential labels and codes.** Metadata v0.1.47 exposes its own authenticated dictionary-items route. Its action key `metadata.dictionary_items.list` has no role grant. The record picker projects only the authorized field, but it cannot make the underlying Metadata catalog private. Use scoped business records for restricted reference data.

The following operator helper uses `github.com/domainry/domainry-metadata-sdk`. Supply a trusted store and authenticated operator identity. For the first publication pass `metadatasdk.DefinitionNoCurrentVersion`. For an edit pass the returned `CurrentVersionID`.

```go
func publishChannels(ctx context.Context, store metadatasdk.DefinitionStore,
    operator, expected, revision, webStatus string) (metadatasdk.DefinitionPublishResult, error) {
    catalog := metadatasdk.Dictionary{
        Key: "lead_channels",
        Items: []metadatasdk.DictionaryItem{
            {Key: "web", Label: "Website", Status: webStatus, SortOrder: 1},
            {Key: "web", Label: "官网", Locale: "zh-CN"},
            {Key: "phone", Label: "Telephone", Status: "active", SortOrder: 2},
        },
    }
    payload, err := json.Marshal(catalog)
    if err != nil {
        return metadatasdk.DefinitionPublishResult{}, err
    }
    return store.Publish(ctx, metadatasdk.DefinitionPublishCommand{
        Owner: metadatasdk.DefinitionOwnerMetadata, ResourceType: "dictionary",
        ResourceKey: catalog.Key, ObjectKey: "lead", Payload: payload,
        SourceKind: "catalog", SourceID: "sales", PublishedBy: operator,
        SchemaVersion: revision, ExpectedCurrentVersionID: expected,
    })
}
```

Before using `tags`, publish `lead_tags` for `lead` in the same way. A missing, disabled, malformed or differently bound dictionary cannot authorize new selections. The base item's `Key` is the stored code. Its status governs selection. The default empty status and `active` permit selection. Locale-specific labels cannot activate a retired code. Keep retired codes in the catalog with status `disabled` to preserve their display names.

## Read, edit and import

The paths below are relative to the API mount. The client specifies an object and field. The server resolves the dictionary from the checked model.

| Request | Result |
|---|---|
| `GET /records/lead/fields/channel/options?locale=zh-CN&limit=20` | Active options as `id` and `name`. Search by code or label with `query`. Pagination uses `page` and `limit`, with a maximum of 50 per page |
| `POST /records/lead` with an idempotency key and the body below | Stores `web`. An unknown code or a translated display label is rejected |
| Same options request after disabling `web` | Only `phone` appears |
| Append `&record_id={id}` for a readable lead that already selected `web` | Also returns `web` with `disabled: true`. No other retired entries appear |
| Update only the lead title | Retains the original code. Once replaced or removed, a retired code cannot be selected again |

```json
{"data": {"title": "Acme", "channel": "web"}}
```

Preview a CSV with canonical codes. When a code is invalid, an authorized reader receives up to ten current candidate codes in the issue's `params.options`. Hidden and masked fields omit these suggestions. The project can use different column names while keeping values independent of the language of the picker.

```csv
客户,来源
Acme,web
North,phone
```

Import apply rebuilds the preview. Even after planning succeeds, the record transaction reloads the current Metadata definition through the same database executor. It compares updates to the persisted row before writing. A late failure rolls back the batch including earlier rows. One Data Exchange batch is the atomic unit. Reuse the request key for retries. Stored receipts contain the outcome of successful imports.

For a multi-select column, send a JSON array of codes inside one CSV cell.
Whitespace and duplicates are removed before enforcing `max_items`. A blank
cell omits the field. An empty array fails a required collection. A literal
`null` or a non-string member yields `backend.import.invalid_multi_select`
on that row and field. The invalid batch writes no records.

```csv
客户,来源,Lead tags
Acme,web,"[""a"",""b"",""a""]"
```

Data Exchange reauthorizes each chunk during validation and again at apply.
The provider tracks unique values within the same tenant, job and attempt.
Disabling a code blocks new selections. Retrying a committed chunk returns
its original receipt. Restoring a soft-deleted record preserves its existing
codes, including retired ones.

## Verify in the Runtime repository

```sh
export GOWORK=off
go test -count=1 -run '^TestCheckModel(Dictionary|MultiSelect)' ./pkg/runtimehost
go test -count=1 -run '^TestProject(BusinessEntrypoints|Dictionary|ImportColumn|MultiSelect)' ./runtime/bootstrap/integrationtest
go test -count=1 -run '^Test(DictionaryDataExchange|RecordImportProvider)' ./runtime/application/record
go test -count=1 -run '^TestChoice' ./runtime/bootstrap/transport
```

The [HTTP test](../../runtime/bootstrap/integrationtest/project_dictionary_http_test.go) injects the caller at the router and uses real Metadata and SQLite. The [commit tests](../../runtime/bootstrap/integrationtest/project_dictionary_test.go) change published revisions after planning. The [provider test](../../runtime/bootstrap/transport/project_choice_exchange_test.go) submits structured chunks to the registered Record provider with a compiled project, Metadata and SQLite. External databases, a deployed identity gateway and a separately running Data Exchange worker remain unverified.
