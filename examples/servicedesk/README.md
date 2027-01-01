# 售后维修工单

[模型](model.json)定义工单和角色，[servicedesk.Extensions](servicedesk.go)注册四个 Action 和状态机。维修员从待处理列表领取指定工单，可以退回，其他维修员随后可以重新领取。样例聚焦于工单权限和版本一致性，未接入 IM、Knowledge、照片或交付服务。

## 操作示例

每次调用由 Runtime 提供租户、操作者和幂等键。重试使用相同键和输入。登记返回的 `id` 作为其余三个操作的目标记录，客户端不能指定维修员。

| 操作者 | Action | 输入 | 成功后的版本和状态 |
|---|---|---|---|
| 报修登记员 | `work_order.open` | `{"customer":"华东仓","equipment":"扫码器"}` | 第 1 版，待处理 |
| 维修员甲 | `work_order.claim` | `{"revision":1}` | 第 2 版，甲持有 |
| 维修员甲 | `work_order.release` | `{"revision":2}` | 第 3 版，待处理 |
| 维修员乙 | `work_order.claim` | `{"revision":3}` | 第 4 版，乙持有 |
| 维修员乙 | `work_order.finish` | `{"revision":4}` | 第 5 版，完工 |

乙重新领取后，甲即使知道最新版本，也无法用自己的账号完工。完工后不允许退回。旧版本提交返回 `work_order.revision_conflict`，调用方应重新读取后由用户确认。

## 哪些代码可复用

[工单对象](internal/domain/workorder/order.go)根据当前状态、版本和登录用户决定合法变更。[Handler](internal/handlers/workorder/actions.go)只接收登记或派工需要的类型化接口。[绑定层](internal/runtimebindings/workorder/records.go)使用公开的 [recordop](../../pkg/runtimeext/recordop/record.go) 锁定目标、解码整数、创建和条件更新。工单和采购分别定义自己的状态及版本字段，Runtime 保留授权、提交、回滚和幂等处理。

[权限和状态机](internal/runtimebindings/workorder/registry.go)只给登记操作创建能力，给领取、退回和完工操作锁定读取与条件更新能力。模型角色没有普通写入权限。撤销领取操作的所有写权限会被项目检查拒绝。只保留普通更新授权，条件更新仍会返回 `backend.action.effect_authority_denied`。

## 复验

在 Runtime 仓库根目录执行以下命令。

```sh
GOWORK=off go test -mod=readonly -count=1 ./examples/servicedesk/... ./pkg/runtimeext/recordop
GOWORK=off go test -mod=readonly -count=1 ./runtime/bootstrap/integrationtest -run '^TestServiceDesk' -v
GOWORK=off go test -mod=readonly -count=50 ./runtime/bootstrap/integrationtest -run '^TestServiceDeskConcurrentClaim$'
```

[项目检查](servicedesk_test.go)和[SQLite 集成测试](../../runtime/bootstrap/integrationtest/project_service_desk_test.go)覆盖同键重放、跨租户、角色误用、直接改记录、维修员变更、终态、缺少操作授权和 8 人同时领取。此样例使用 Runtime 工作区的新公开子包，Plane 当前的 v0.1.391 依赖尚未包含它。
