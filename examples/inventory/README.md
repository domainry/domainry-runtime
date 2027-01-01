# 库存预占、释放与对账

用 [项目模型](model.json) 和 [inventory.Extensions](inventory.go) 注册业务项目。业务代码通过 Runtime 的公开接口和 [recordop](../../pkg/runtimeext/recordop/record.go) 操作当前租户和当前库存记录，宿主启用账本并提供签名密钥。测试里的密钥只用于临时 SQLite 库。项目不需要 IM 或 Knowledge 服务。

从采购单开始操作可用[进销存组合项目](trade/README.md)。它只允许从审批通过的明细入库。下表使用独立库存项目，允许仓管员录入期初数。

## 用一笔订单验证

每个 Action 指定独立的幂等键。网络重试复用原键与原输入。下表给出业务输入，身份、租户和目标记录由宿主传给 Action。开账返回库存 ID，其余操作都针对这个 ID，预占单 ID 不用作后续 Action 的目标。

| 角色 | Action | 输入 | 预期效果 |
|---|---|---|---|
| 仓管员 | `stock.open` | `{"sku":"USB","quantity":10,"unit_cents":125}` | 可用 10 件，单价 125 分 |
| 申请人 | `stock.reserve` | `{"request_no":"PO-1","quantity":3,"ttl_seconds":60}` | 可用 7 件，冻结 3 件，冻结金额 3.75 元 |
| 同一申请人 | `stock.confirm` | `{"request_no":"PO-1"}` | 60 秒内确认，冲回冻结金额，记入已消耗 3.75 元 |
| 对账员 | `stock.reconcile` | `{}` | 可用 7 件、冻结 0 件、已消耗 3 件，1 张预占单、2 条库存流水 |

要验证归还库存，可以用新请求号 PO-2 再预占 2 件。到期前由同一申请人执行 `stock.release`，或到期后由过期处理员执行 `stock.expire`。两者都传 `{"request_no":"PO-2"}`。归还后可用量回到 7，已消耗金额保持 3.75 元。

已确认的 PO-1 需要仓管员调用 `stock.return`，传入 `{"request_no":"PO-1","return_no":"R-1","quantity":2}`。退货后可用量为 9，净出库 1 件，已消耗金额为 1.25 元。剩余 1 件可用另一退货单号分次退回。原确认流水始终保留。

## 为什么有两种流水

- [库存领域对象](internal/domain/stock/stock.go)只处理整件和固定单价。期初数量加累计收货等于可用、冻结和净出库三者之和。净出库为已确认出库减去退货。单价和总金额按分计，乘积上限为 2⁵³−1，避免 JSON 数值损失。时间取宿主 UTC 时钟，精确到毫秒，持有时长为 1 到 86400 秒。
- [业务处理](internal/handlers/stock/actions.go)先锁定库存，再查预占单。同一租户、同一库存和同一请求号只产生一笔预占。换键重试时，申请人、数量和时长必须一致，已结束的预占不能重新冻结。确认、释放、到期三者只允许从持有中转出一次。到达截止时间后，申请人不能再确认或释放，需要过期处理员调用 Action，样例没有启动后台扫描。
- [Action 授权](internal/runtimebindings/stock/registry.go)按操作授予条件更新、创建、读取余额、记账或冲正权限。[写入适配](internal/runtimebindings/stock/write.go)通过条件更新移动数量，记录预占单和只追加的库存流水 `stock_move`。R27 账本 `stock_value` 按 CNY 分别记录冻结和已消耗金额，确认时先冲回原冻结分录再记成本。库存、预占单、流水和分录共用一个事务。
- [读取适配](internal/runtimebindings/stock/read.go)分页读取本库存的预占单和流水，并取得宿主校验过的账户余额。[对账](internal/domain/stock/reconcile.go)检查每笔预占的初始和终结流水、操作者、时间、数量、分录引用及重复引用，再独立推算库存数量、冻结和净出库成本。存在采购收货时另核对收货来源与累计收货金额。项目没有按分录 ID 逐笔读取账本明细，余额核对不能证明所有引用都指向正确的远端凭证。

## 复验

在 Runtime 仓库根目录执行以下命令。

```sh
GOWORK=off go test -mod=readonly -count=1 -race ./examples/inventory/...
GOWORK=off go test -mod=readonly -count=20 ./examples/inventory -run '^TestInventoryConcurrentReservations$'
GOWORK=off go test -mod=readonly -count=20 ./runtime/bootstrap/integrationtest -run '^TestProjectActionReusesConnectionForMetadata$'
```

[集成测试](integration_test.go)覆盖 20 个请求争 10 件、预占后确认或释放、失效处理、最后一条库存流水出错时整笔回滚、越权拒绝、101 笔预占跨页核对以及重开数据库。[竞争测试](concurrency_test.go)覆盖同一来源 10 次并发重试、截止时间前 1 毫秒及截止时刻的确认和过期竞争、确认和主动释放竞争。[领域反例](internal/domain/stock/stock_test.go)覆盖错账、漏账、时间错序及数值边界。

Plane 选用的 Runtime v0.1.391 在默认 SQLite 连接池下曾出现并发超时。持有写事务的 Action 为读取自动化规则再申请连接，其他连接又在等待写锁。工作区的[事务上下文](../../runtime/infrastructure/persistence/database/action_execution_context.go)把原事务传给元数据模块，[回归测试](../../runtime/bootstrap/integrationtest/project_action_connection_test.go)同时验证单连接和默认连接池。升级正式依赖后需复验此场景。当前样例还使用了 v0.1.391 尚未包含的 recordop 子包。
