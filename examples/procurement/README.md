# 采购单项目样例

[项目模型](model.json)定义主单、明细、角色和关系。[装配入口](procurement.go)将项目的 Go 扩展交给 Runtime。本地演示宿主使用同一份模型及 `procurement.Extensions`。采购行为通过公开的 `pkg/runtimeext`、[`pkg/runtimeext/recordop`](../../pkg/runtimeext/recordop/record.go) 和 `pkg/runtimehost` 接入。运行样例无需 IM、Knowledge、外部数据库或独立服务。

## 在生成项目中使用采购页

启用 `ProjectHTTP` 后，业务项目负责注册采购接口。Plane 的采购联测将本例的 `internal/` 放到生成项目的 `backend/internal/`，调整本项目导入路径，在 `internal/composition` 中注册 `purchase.Handlers()`、`purchase.Policies()` 和[采购路由](internal/httpapi/purchase/routes.go)的 `Mount`。漏掉最后一步时，登录仍然可用，创建采购单会返回 404。

采购页注册 16 条明确的路由。Identity SDK 先核对每个操作的[权限](internal/domain/purchase/permissions.go)。[读取](internal/httpapi/purchase/read.go)通过 `runtimeengine.Engine` 按当前用户查询，关联明细先验证主单可读，报价响应不带扫描回执。[写入](internal/httpapi/purchase/write.go)要求幂等键，创建报价走 `CreateRecordIdempotent`，建单、修改草稿明细、发布规则、提交、复核和经理审批走 `InvokeAction`。合同版本和删单没有挂到该页面。下文独立宿主仍可用于验证完整的样例能力。

[创建人姓名](../../pkg/runtimeengine/engine.go)从 Identity 的当前显示信息读取，项目引擎单独提供 `CreatedByID` 和 `CreatedByName`。这两个值不进入业务字段，也不随通用记录自动序列化。采购接口只在已授权的申请人或审批记录操作者与创建人编号一致时返回姓名。当前负责人可以另有其人。姓名缺失时页面保留已授权的编号，权限判断始终使用身份编号。

**原请求重试**　页面用相同的请求编号和数据重试。Runtime 再次核对当前访问权限，只有返回已完成的回执时，[项目引擎](../../pkg/runtimeengine/engine.go)的 `ActionResult.Replayed` 才为真。报价创建由 `CreateRecordIdempotent` 单独返回重放结果。两种写入都由[采购接口](internal/httpapi/purchase/write.go)在成功重放时返回 `Idempotency-Replayed: true`。[采购页](web/app.js)还会核对单号、版本及回读内容。同一请求编号改金额会被拒绝。

在 Runtime 根目录运行 `go test -count=1 ./examples/procurement/cmd/review -run '^TestProjectPurchaseReplay$'`。[项目路由回归](cmd/review/project_http_test.go)使用同一份临时 SQLite，经过登录、发布门槛、建单、提交、复核，重启后再重放四个操作，核对数据量和冲突响应。不会访问开发实例。

## 本地浏览器验收

在 Runtime 根目录执行 `./examples/procurement/scripts/review.sh`。本地验收宿主支持 macOS 和 Linux，需要 Go、Bash 和 Python 3。打开 [采购验收](http://127.0.0.1:8196/)，选账号后输入本机开发密码 `Domainry!123`。管理员登录邮箱为 `admin@example.com`，初始项目角色是采购员。开发账号无需首次改密。

**同时验收进销存**　首次启动使用 `./examples/procurement/scripts/review.sh trade`，或在 Plane 执行 `make procurement-trade-review`。在原有六个账号之外，增加仓管员、销售员、对账员。见[角色、实操步骤与浏览器复验](../inventory/trade/README.md#浏览器验收)。普通启动使用当前演示库的模式，空库默认只启用采购。两个模式不能同时运行，也不在已有租户上增改验收账号。切换前请先按下文归档。

[本地宿主](cmd/review/main.go)只在开发模式下使用 SQLite 与单个回环地址。它通过 Runtime 的公开宿主接口装配 Identity、Audit、Metadata 和 Lifecycle，复用原有项目模型及扩展。启动脚本将[页面](web/index.html)、[样式](web/app.css)与[操作逻辑](web/app.js)打成同源资源包。页面没有自己的审批接口，登录、登出、查询和写操作均经过 Runtime 的 HTTP 入口。审批规则由[采购领域对象](internal/domain/purchase/approval.go)执行。

| 选择账号 | 可复核的操作 |
|---|---|
| [规则管理员](http://127.0.0.1:8196/#role=rule_admin) | 首次发布 5,000 元。若已是该金额，直接换人。旧版发布应返回 409 |
| [采购员](http://127.0.0.1:8196/#role=buyer) | 新建采购单、修改草稿明细、原请求重试、提交。5,000 元交复核，5,000.01 元交经理。尝试越权审批和发布门槛 |
| [复核员](http://127.0.0.1:8196/#role=reviewer) | 通过等于或低于门槛的单据，尝试处理经理待办应被拒绝 |
| [采购经理](http://127.0.0.1:8196/#role=manager) | 通过超过门槛且由其他人提交的单据 |
| [兼任经理](http://127.0.0.1:8196/#role=buyer_manager) | 同一账号提交超额单并尝试本人审批，应收到 `purchase.self_approval`，状态和审批记录数不变 |
| [查阅人](http://127.0.0.1:8196/#role=viewer) | 查看已提交单的金额与明细。列表和详情不返回门槛与规则版本。申请人和系统创建人仍可见。不能读取审批记录或发布记录，建单应被拒绝 |

**供应商报价单**　采购员在新建草稿时可选一份 PDF 或纯文本文件，最大 1 MiB。保存后在详情下载原件。切换查阅人后，列表和详情均隐藏报价引用。其他采购员、复核员和经理没有原件下载权限。兼任经理可以建单，但没有上传报价权限。

[页面](web/app.js)先上传文件，等扫描通过，使用独立的幂等键创建仅本人可读的 `purchase_quote`，再把 `quote_id` 交给 `purchase.open_draft`。[运行时适配器](internal/runtimebindings/purchase/records.go)核对原上传人、文件、字段、摘要和扫描回执。[采购领域](internal/domain/purchase/order.go)检查供应商是否一致。报价只允许追加，建单后不能换报价。该流程不解析文件中的金额。报价和草稿分别提交，建单失败时已保存的报价仍归上传人所有。

**同项目改规则**　保留一张已批单和一张 6,000 元待经理审批单。将门槛改成 8,000 元，按 Ctrl+C 停止后用同一命令启动。旧单保留提交时版本，已通过单据不变，新提交的 6,000 元单交复核。用不同采购单号核对同一供应商的新旧记录。

**操作边界**　验证按钮会发出真实写请求。页面展示实际拒绝原因和回读结果。只有登录成功后才能操作，角色链接只预选邮箱。刷新或退出会清除该页操作上下文，原请求重试仅在当前回执可见时可用。若网络中断导致结果未知，页面会暂停新写入，请直接点击原请求重试。启动脚本复用 `.artifacts/procurement-review/data/runtime.db`，不会清库。数据、初始凭据文件和截图仅供本机开发，禁止对外部署此宿主。

**浏览器自动复验**　先停止手动启动的样例，再在 Runtime 根目录执行 `python3 examples/procurement/scripts/check_review.py`。需要 Python Playwright 和本机 Chrome。[脚本](scripts/check_review.py)依次启动、停止、重启同一宿主，结束时关闭进程。每轮用独立批次名新增五张合成采购单，保留历史数据，成功后发布回 5,000 元门槛。截图在 `.artifacts/procurement-review/`。使用 Plane 的 `make procurement-review-check` 还会逐个检查样例验收单的六个角色入口。运行中的 8196 端口不会被抢占。

### 重置和恢复演示数据

正常重启继续使用原数据。每次演示需要从空白状态开始时，先退出演示账号并停止宿主。在 Runtime 根目录操作，或在同级 Plane 使用表中命令。

| 操作 | Runtime 根目录 | Plane 根目录 |
|---|---|---|
| 归档当前轮，返回快照编号 | `./examples/procurement/scripts/review.sh reset` | `make procurement-review-reset` |
| 列出已保留的快照编号 | `./examples/procurement/scripts/review.sh snapshots` | `make procurement-review-snapshots` |
| 恢复原演示 | `./examples/procurement/scripts/review.sh restore "$ID"` | `make procurement-review-restore SNAPSHOT="$ID"` |
| 启动 | `./examples/procurement/scripts/review.sh` | `make procurement-review` |

1. 重置后记录输出的 64 位编号。下一次启动由 Runtime 在同一路径初始化账号与空库。以规则管理员发布 5,000 元门槛后，就能按上表建单。也可以在停止状态运行浏览器自动复验来生成五张测试单。
2. 要回到原演示，先停止宿主。若已经启动过新一轮，先对新一轮执行一次重置并另存其编号。把原编号赋给 `ID`，执行恢复，再启动并重新登录。恢复会把快照移回 `data`，原编号不再列出。当前 `data` 仍在时拒绝覆盖。
3. [离线数据管理](reviewdata/store.go)与[启动入口](cmd/review/data.go)共用独占锁。每次只移动一个私有目录，包含数据库、可能存在的 WAL、共享内存文件、初始凭据和 `data/uploads/` 下的附件。进销存模式的私有账本签名文件也随库归档和恢复。编号由相对路径、长度和内容生成，恢复前校验。目录内有链接、非私有文件或独立于数据目录的上传区已有文件时拒绝切换。禁止上传或分享快照。日志、截图、程序及源码不随数据切换。

在 Plane 执行 `make procurement-review-data-test` 可用临时 SQLite 复验[跨轮恢复和幂等重放](../../runtime/bootstrap/integrationtest/project_purchase_reviewdata_test.go)，无需停止当前服务。该测试不启动浏览器，也不读取现用演示库。

## 建单和差量修改

在[采购页](web/app.js)选择草稿，点“修改明细”。同租户有改单权限的采购员可以协作，只有申请人能提交。供应商和原有报价单保持不变。物料允许改名、增行和移除，保存时至少保留一行，最多 100 行。点击“取消”放弃本次输入。已提交的单据不再显示修改按钮。

用下面第 1 步的 5,000 元草稿测试审批边界。把 USB 数量改为 3，移除 SSD，新增 CPU，数量 1，单价 4,995.51 元。合计应为 5,000.01 元。保存后仍是原单，修订号为 2。门槛为 5,000 元时，提交后应由经理审批。另一位采购员若还停留在第 1 次修订，保存会提示“草稿已被修改”，显示最新数据。请核对后重新编辑。

[项目接口](internal/httpapi/purchase/routes.go)将改单操作限定在 `POST /api/records/purchase/items/{id}/actions/purchase.amend_draft`，用 `Idempotency-Key` 和 `{"data":…}` 传递修改内容。下方第 2 步演示另一组金额的差量格式。网络断开后点“原请求重试”，沿用同一操作和输入。[HTTP 回归](cmd/review/project_http_test.go)可在 Runtime 根目录执行 `GOWORK=off go test -mod=readonly -count=1 ./examples/procurement/cmd/review -run '^TestProjectAmendDraft$'`。下方第 3 步的作废操作仅用于独立宿主测试。

下列 JSON 是 Action 的输入。由宿主提供当前租户、操作者、目标记录和幂等键。每次新操作使用新键，同一次重试复用原键和原输入。

1. 采购员在对象上执行 `purchase.open_draft`。HTTP 响应的 `output.id` 是采购单 ID，`output.added_ids` 与新增行顺序一致。示例合计 500000 分，初始修订号为 1。

```json
{"supplier":"示例供应商","lines":[{"sku":"USB","quantity":2,"unit_cents":150},{"sku":"SSD","quantity":1,"unit_cents":499700}]}
```

2. 对刚创建的记录执行 `purchase.amend_draft`。替换下例中两处明细 ID。未列出的行保留原记录和更新时间。下例增加 CPU、修改 USB、删除 SSD，金额变为 500451 分，修订号变为 2。

```json
{"revision":1,"changes":{"add":[{"sku":"CPU","quantity":1,"unit_cents":500001}],"replace":[{"id":"USB明细ID","item":{"sku":"USB","quantity":3,"unit_cents":150}}],"remove":["SSD明细ID"]}}
```

3. 放弃草稿时，对同一记录执行 `purchase.discard_draft`，输入 `{"revision":2}`。显式删除全部明细，再软删除主单。没有配置自动级联或恢复入口。明细物理删除后，不支持恢复原单。

## 按交付时间选合同

[合同版本](internal/domain/purchase/contract.go)以租户、供应商和合同号区分，版本标签在这个范围内唯一。项目的 `purchase_contract` 对象只允许追加，R11 拒绝重叠的有效期。输入采用带时区的 RFC 3339，精度到毫秒，起点包含、终点不包含。样例用约定交付时间选择版本，普通采购仍可不带合同。

用 `POST` 调用以下路径，输入放入 `data`，每次操作给出独立的 `Idempotency-Key`。

1. 合同管理员向 `/records/purchase_contract/actions/purchase_contract.publish` 发布合同。下例可将版本改为 V2，起点改为 V1 终点，终点改为下一年，再发布一次。

```json
{"supplier":"示例供应商","contract_no":"C-17","edition":"V1","valid_from":"2027-01-01T00:00:00+08:00","valid_until":"2027-07-01T00:00:00.001+08:00","terms":"交付条件-V1"}
```

2. 用 `/records/purchase_contract/actions/purchase_contract.as_of` 读取历史版本。下例命中 V1。时刻加一毫秒即命中 V2。正文通过 Runtime 的展示读取返回，按当前读权限过滤，幂等重放不返回正文。重新读取要使用新请求键。

```json
{"supplier":"示例供应商","contract_no":"C-17","as_of":"2027-06-30T16:00:00Z"}
```

3. 采购员向 `/records/purchase/actions/purchase.open_contract_draft` 提交交付时间。绑定层仅查选版所需字段，查不到或结果不唯一时拒绝建单。主单存放选中的不可变版本 ID 和交付时间，修改明细、审批时不重新选版。合同正文由原记录保管，读原文仍受合同读权控制。

```json
{"supplier":"示例供应商","contract_no":"C-17","delivery_at":"2027-06-30T16:00:00Z","lines":[{"sku":"USB","quantity":2,"unit_cents":150}]}
```

[按时点查询实现](internal/runtimebindings/purchase/contract.go) · [SQLite 换版、并发和隔离用例](../../runtime/bootstrap/integrationtest/project_purchase_contract_test.go)

## 规则与审批

角色和操作由[项目模型](model.json)声明。测试通过宿主注入已登录的主体。实际项目还需按角色分配用户和授权。每次 HTTP 请求都发 `POST`，携带 `Idempotency-Key`，请求体用 `{"data":...}` 包住表内输入。`{id}` 取自建单响应。同一草稿只能选择提交或作废其中一种操作。

| 操作人 | 请求路径 | 输入与效果 |
|---|---|---|
| 规则管理员 | `/records/purchase/actions/purchase.publish_rule` | `{"expected_version":0,"limit_cents":500000}` 发布第 1 版。没有已生效规则时禁止提交 |
| 申请人 | `/records/purchase/items/{id}/actions/purchase.submit` | `{"revision":1}` 提交未修改的草稿。修改过的草稿使用最新修订号 |
| 普通复核员 | `/records/purchase/items/{id}/actions/purchase.review` | `{"revision":2}` 审核状态为 `pending_review` 的单据，金额小于或等于门槛 |
| 采购经理 | `/records/purchase/items/{id}/actions/purchase.approve` | `{"revision":2}` 审核状态为 `pending_manager` 的单据，金额严格大于门槛 |
| 规则管理员 | `/records/purchase/actions/purchase.publish_rule` | `{"expected_version":1,"limit_cents":800000}` 发布第 2 版。新提交的 6000 元采购单由普通复核员审核 |

两条审核路径分别只需一人。申请人来自建单时的登录用户，即使切换成审批角色也不能批准自己的单据。示例中采用普通复核员处理小额单，这是项目规则。采购员的草稿权限按模型配置为租户内全范围，只有原申请人可以提交。项目未开放采购对象的通用增删改和导入。

[审批领域规则](internal/domain/purchase/approval.go)按租户和本项目采购流程确定作用范围。[规则绑定](internal/runtimebindings/purchase/approval.go)只追加新版本，写入发布人和 UTC 生效时间，事务提交即可见，不支持预约发布。版本号唯一，两个管理员从同一版本发布时，仅一人成功。旧版本冲突由业务版本检查或提交时的唯一约束拒绝，调用方应重新读取规则。

草稿提交时固定规则版本和门槛。已提交的 6000 元单即便在第 2 版发布后审批，仍按第 1 版由经理处理。每次提交和审核都在更新主单的事务内追加 `purchase_decision`，记录操作者、金额、修订号、状态变化、规则版本和门槛。更新失败或审批记录写入失败均整笔回滚。R17 校验状态转换，R19 锁定已提交的交易条件。金额门槛始终由项目管理。

**跨版本重试**　在两个浏览器分别登录采购员和规则管理员。采购员按 5,000 元门槛保存 6,000 元草稿，保留该页。管理员将门槛调到 8,000 元。采购员直接提交，页面会说明门槛变化并显示“待复核”。另一人复核通过后，采购员在原页面点“原请求重试”。[采购页](web/app.js#L181)按原单号、修订号、申请人、审批人和审批路径核对两条记录，同时展示提交去向和当前状态。

规则管理员可在旧页面重试发布，页面会分别显示原版本和当前版本。版本超出最近 10 条时，[项目接口](internal/httpapi/purchase/read.go#L124)允许有规则读取权限的账号按 `rule_version` 精确查询。`GET /api/records/purchase_rule` 的 `filters` 参数传入经过 URL 编码的 `{"rule_version":1}`。查阅人无此权限。[接口复验](cmd/review/project_http_test.go#L178)覆盖连续发布 11 版后的重试、旧版本读取和拒绝访问。

规则版本并发发布时，读到新版或在创建校验时发现 `rule_version` 重复，项目返回 `purchase.rule_conflict`。若两个写入都通过校验，提交时唯一约束仍会拒绝重复版本，Runtime 返回 `backend.mutation.unique_conflict`。两种情况都应重新读取当前版本，不能自动覆盖已发布内容。

## 代码边界

- [采购单](internal/domain/purchase/order.go)让新增与修改共用同一个差量计算过程。只接受 1 到 100 行，SKU 区分大小写、不可重复。整数量和分单价必须为正，合计不能超过 JSON 可精确表达的整数上限。业务方不能传入汇总金额或明细归属。
- [Handler](internal/handlers/purchase/drafts.go)按操作声明所需方法。[绑定层](internal/runtimebindings/purchase/records.go)按主单过滤明细，并核对页尾、行数、归属和金额。缺行、外单 ID、重复目标、旧版本或无变化均不写入。修改以修订号和草稿状态为条件提交。模型另用关联计数约束阻止超额行。
- [权限声明](internal/runtimebindings/purchase/registry.go)只为每个操作授予所需的查询和写入能力。采购员无通用增删改权限。Runtime 负责鉴权、事务、关系校验和幂等回执。
- [显式删除回归](../../runtime/bootstrap/integrationtest/project_explicit_delete_test.go)验证漏删、缺少权限时仍拒绝整单删除。修复涉及[删除引用检查](../../runtime/domain/record/service/record_delete_relation_domain_service.go)及[软删除授权](../../runtime/application/record/record_delete_application_service.go)。旧版本 v0.1.391 不含这两处修复。

## 复验

在 Runtime 仓库根目录运行。公开项目检查校验模型、绑定和动作契约。[SQLite 用例](../../runtime/bootstrap/integrationtest/project_purchase_test.go)通过真实应用服务调用已注册的 Action。故障注入只把第二行的数量改为 0，先确认主单和第一行都已暂存，再检查两张表均未留下记录。另测领域层提前拒绝非法输入。[HTTP 测试](../../runtime/bootstrap/integrationtest/project_purchase_entrypoints_test.go)用 `httptest` 走实际 Records 路由和本地 SQLite，登录主体由测试提供，另通过应用服务检查 CSV 导入、Agent、Scheduler 和 Workflow 来源。[审批测试](../../runtime/bootstrap/integrationtest/project_purchase_approval_test.go)验证门槛边界、并发审批、并发发布、同号异租户规则及同库改版。[适配器测试](../../runtime/bootstrap/transport/project_purchase_adapters_test.go)直接调用 Agent 工具适配器和 Scheduler 目标执行服务。Identity 测试实现解析操作者与受管任务身份。先验证不能创建已批准单据，再验证双方可以合法建单，最后核对两个申请人。测试授权只在该用例内有效，普通项目不需要接入 Agent 或 Scheduler。这些 Go 测试无需浏览器、生产身份服务、模型推理或后台轮询。浏览器复验另见上文。

```sh
GOWORK=off go test -mod=readonly -count=1 ./examples/procurement/...
GOWORK=off go test -mod=readonly -count=1 ./runtime/bootstrap/integrationtest -run '^Test(PurchaseDraft|PurchaseApproval|PurchaseViewer|PurchaseContract|PurchaseIterationRestart|ProjectExplicitChildDeletesBeforeParent)'
GOWORK=off go test -mod=readonly -count=1 ./runtime/bootstrap/transport -run '^TestPurchaseAgentAndSchedulerAdapters$'
```

[采购迭代回归](../../runtime/bootstrap/integrationtest/project_purchase_restart_test.go)在三个先后启动的测试进程中复用同一 SQLite 文件。初始管理员角色配置错误时，公开预检返回字段位置和修复建议。修复后校验原记录，调高门槛，再次重启后核对 3 张采购单、6 行明细、2 版规则、6 条审批记录。另检查旧版本、越权和重复执行。

[观察值采集](../../runtime/bootstrap/integrationtest/project_purchase_observation_test.go)仅在外部测试指定私有临时目录时启用。它输出实际业务字段，验收规则由独立调用方维护。
