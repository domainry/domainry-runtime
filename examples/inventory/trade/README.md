# 采购收货、销售出库和退货

[进销存项目](trade.go)把[采购审批](../../procurement/README.md)和[库存预占](../README.md)装配到同一个 Runtime 项目。采购仍负责审批、单据版本和明细，库存负责实物数量和固定成本。项目代码只调用公开的 Runtime 接口。宿主负责身份、事务、幂等回执和账本签名。单独使用采购项目时无需引入库存或配置账本。

## 复验

在同级 Plane 仓库运行 `make procurement-trade-integration`。也可以在 Runtime 根目录执行以下命令。

```sh
GOWORK=off go test -mod=readonly -count=1 ./examples/inventory/... ./examples/procurement/...
GOWORK=off go test -mod=readonly -count=1 -v -run '^TestTrade' ./runtime/bootstrap/integrationtest
GOWORK=off go run -mod=readonly ./examples/inventory/trade/cmd/model
```

最后一条命令将实际模型输出到标准输出。宿主将 `trade.Model()` 返回的 JSON 保存为项目模型文件，设置 `runtimehost.Options.ModelFile` 和 `ProjectExtensions: trade.Extensions`，启用 SQLite 并由宿主管理 `RUNTIME_LEDGER_SIGNING_KEY`。重启时使用相同密钥。不要把测试密钥复制到实际项目。

[联合测试](../../../runtime/bootstrap/integrationtest/project_trade_test.go)使用临时 SQLite 和模型中声明的角色。`TestTradeHTTP` 用 `httptest` 执行实际 Records 路由，通过测试主体模拟已经登录的用户。测试不启动监听端口，不修改采购浏览器演示库。以下浏览器步骤另外经过真实的本机 Identity、Runtime 和 SQLite。

## 浏览器验收

在 Plane 根目录执行 `make procurement-trade-review`，或在 Runtime 根目录执行 `./examples/procurement/scripts/review.sh trade`。打开[进销存验收](http://127.0.0.1:8196/)，本地开发密码为 `Domainry!123`。角色链接只选中账号，登录后才会获取数据。请勿对外部署。

**数据与切换**　两个模式共用 8196 和 `.artifacts/procurement-review/data/runtime.db`，一次只开一个宿主。开发账号只在首次初始化租户时创建。已有独立采购库时，启动进销存会拒绝改写原库。需要切换时先停止宿主，运行 `make procurement-review-reset` 归档当前演示，保留输出的编号，再启动目标模式。普通重启跟随当前演示类型。切回时先归档新一轮，再执行 `make procurement-review-restore SNAPSHOT=原编号` 和 `make procurement-review`。详见[快照管理](../../procurement/README.md#重置和恢复演示数据)。

**本地签名**　[数据目录管理](../../procurement/reviewdata/trade.go)仅为空目录创建随机账本签名密钥。私有文件 `trade-ledger.key` 随快照一同保存，不能单独替换或分享。已有库缺少签名文件时禁止启动进销存。开发用密钥由本机宿主设置，普通采购项目无需配置。

### 手工走一笔

| 登录账号 | 页面操作 | 核对 |
|---|---|---|
| [规则管理员](http://127.0.0.1:8196/#role=rule_admin) | 发布 5,000 元，已有相同金额时跳过 | 当前门槛为 5,000 元 |
| [采购员](http://127.0.0.1:8196/#role=buyer) | 新建两行，物料名带本轮编号。第一行 10 件、单价 1.25 元，第二行 1 件、单价 5,000 元。保存并提交 | 5,012.50 元，待经理审批 |
| [仓管员](http://127.0.0.1:8196/#role=keeper) | 先筛选待经理审批，选择该单，点击验证审批前被拒 | HTTP 409，未创建库存卡 |
| [采购经理](http://127.0.0.1:8196/#role=manager) | 同意该单，再退出换人 | 采购单显示已通过 |
| [仓管员](http://127.0.0.1:8196/#role=keeper) | 选第一行，建立库存卡，再确认收货。点原请求重试 | 建卡后为 0，收货后为 10，重试仍为 10 |
| [销售员](http://127.0.0.1:8196/#role=clerk) | 选该物料，尝试越权对账。记录销售单号，预占 6 件，再确认出库 | 对账返回 403。预占后可用 4、冻结 6，出库后可用 4、冻结 0 |
| [仓管员](http://127.0.0.1:8196/#role=keeper) | 进入销售退货，选原销售单退 2 件。再用另一退货单号尝试退 5 件 | 仅成功退回 2 件，超量被拒。仓管员的出库记录不返回预占人和冻结分录字段 |
| [对账员](http://127.0.0.1:8196/#role=auditor) | 执行对账，展开流水凭据，重启后复验 | 可用 6、冻结 0、净出库 4、净成本 5 元、4 条流水 |

### 自动走查和记录

停止手动启动的样例后，在 Plane 执行 `make procurement-trade-review-check`，需要本机 Chrome 和 Python Playwright。每次追加一张合成采购单和两种独立物料，设定 5,000 元门槛。已有业务记录保留。[走查脚本](../../procurement/scripts/check_trade.py)使用[同一页面](../../procurement/web/stock.js)，额外丢弃首笔收货响应，检查同键、换键重试仍返回同一分录。第二种物料由同一销售账号的两个浏览器会话用不同单号同时申请最后 1 件。请求在发送前同步，期望一笔成功、另一笔库存不足。该检查只验证业务结果，不能据此估计吞吐量。

[本地工程记录](../../procurement/scripts/trade_evidence.py)写到 `.artifacts/procurement-review/trade-check-<批次>.json`。包含 Runtime 基线、样例源码摘要、前后端构建摘要、Chrome 版本、拒绝码、两笔请求结果、重启前后账面值和自动执行时长。失败时记录阶段和错误类型。业务人员独立确认、人工分钟数和成本未采集，保留为空。截图仅供本机查看，不作为客户签字或发布授权。

## 走完一张单

下面的请求均为 POST。每个新操作带独立的 `Idempotency-Key`，请求体用 `{"data": ...}` 包裹表中输入。网络重试沿用原键和原输入。对账时用新键查询新的余额。金额输入单位为分，报告金额单位为元。

| 执行人 | 操作 | 输入和核对 |
|---|---|---|
| 规则管理员 | `purchase.publish_rule` | 首次发布 `{"expected_version":0,"limit_cents":500000}` |
| 采购员 | `purchase.open_draft` | `{"supplier":"示例供应商","lines":[{"sku":"USB","quantity":10,"unit_cents":125},{"sku":"SSD","quantity":1,"unit_cents":500000}]}`。取响应 `output.id` 为 P，`output.added_ids[0]` 为 L |
| 采购员 | `purchase.submit` | 对 P 提交 `{"revision":1}`，合计 5,012.50 元，等待经理审批 |
| 仓管员 | `stock.register` | 先尝试 `{"purchase_id":"P","line_id":"L"}`，应返回 409 和 `stock.purchase_not_approved` |
| 采购经理 | `purchase.approve` | 对 P 审批 `{"revision":2}`，审批人与申请人不同 |
| 仓管员 | `stock.register` | 使用新的幂等键再次提交上述两个 ID，获得库存卡 `output.id`。首次建卡数量为 0，已有同 SKU 卡直接复用 |
| 申请人 | `stock.receive` | 用同一条明细尝试收货，应返回 403，库存仍为 0 |
| 仓管员 | `stock.receive` | `{"purchase_id":"P","line_id":"L"}`，按明细整行入库 10 件，重试仍只有 1 条收货流水 |
| 申请人 | `stock.reserve`、`stock.confirm` | 先传 `{"request_no":"S","quantity":6,"ttl_seconds":3600}`，再传 `{"request_no":"S"}`，由同一人确认出库 6 件 |
| 仓管员 | `stock.return` | `{"request_no":"S","return_no":"R","quantity":2}`。再用新退货单 R2 申请退 5 件，应返回 409 和 `stock.return_exceeds_shipment` |
| 对账员 | `stock.reconcile` | `{}`。收货 10 件，可用 6 件，冻结 0 件，净出库 4 件，累计退货 2 件。收货金额 12.50 元，净出库成本 5.00 元，4 条流水 |

采购路径见[采购接口](../../procurement/README.md)。库存建卡用 `/records/stock/actions/stock.register`，其余库存请求用 `/records/stock/items/{库存卡ID}/actions/stock.{操作名}`。P、L 需替换成实际 ID。

## 防重、记账与边界

- [收货](../internal/runtimebindings/stock/flow.go)锁定采购单和明细，核对审批状态和归属，从明细取 SKU、单价、数量。一个租户内 SKU 唯一。组合项目不注册 `stock.open`，仓管员不能自填期初数。不同采购单同 SKU 同单价能继续收货，异价拒绝。
- [退货](../internal/domain/stock/flow.go)必须关联原确认出库。`release` 只解除未出库的冻结。已出库 6 件可分两次退 2 和 4 件，原预占单保持 `consumed`，累计退回数单独更新。退货产生新成本扣减分录，业务流水保留原销售成本分录 ID。
- [写入](../internal/runtimebindings/stock/write.go)在同一事务内完成。除 Action 幂等键外，收货按库存卡、明细 ID 和状态去重，退货按库存卡、退货单号和状态去重。原操作人换键重试可取回原分录。复用退货单号更换出库单、数量或操作人会被拒绝。
- [对账](../internal/domain/stock/reconcile.go)逐笔回查收货来源，按出库单核销退货，重算期初加收货是否等于可用加冻结加净出库，并核对累计收货、冻结、净出库三个成本余额。退货后可再次销售，累计退货不等于当前可用量。
- 范围限整件、单 SKU 库存卡、固定成本、整行收货和按出库单退货。销售以请求号标识。未包含分批收货、变价计价、多仓调拨、销售定价、退款或逐笔读取账本原始凭证。对账遍历该库存卡的历史，尚未验证大规模历史数据的延迟。

## 可查的失败与恢复

| 测试 | 核对内容 |
|---|---|
| `TestTradeReceiptScope` | 拒绝跨租户建卡、越权收货、输入覆盖数量、错单、错 SKU 和异价，合法的两条明细合计 20 件、25 元 |
| `TestTradeConcurrentSalesAndReturns` | 同一明细 8 次并发收货只记一笔，20 人各争 1 件，10 成功、10 库存不足。8 个退货单并发退同一件只允许 1 笔。重开同一 SQLite 文件后仍为可用 1 件、净出库 9 件、11.25 元，再次销售后可用 0 件 |
| `TestTradePartialReturns` | 未出库不能退，分次全部退回后重放确认和退货，净出库成本仍为 0 元 |
| `TestTradeRollback` | 在数量和账本已暂存后使最后一条收货或退货流水失败，检查整笔回滚 |
| `TestTradeHTTP` | 用 HTTP 回执完成上表场景，核验 403、409 和最终对账报告 |

这些结果只覆盖本地功能正确性。独立用户验收、正式版本归档、成本和容量验证仍需单独开展。
