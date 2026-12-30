# 工作日历

公共 Go 包 `github.com/domainry/domainry-runtime/pkg/workcalendar`。调用方显式传入国家，地区可选。不读取员工资料、设备位置或登录身份。没有常驻进程、定时扫描或额外数据库。

```go
service, err := workcalendar.New("data/workcalendar")
if err != nil { return err }

// 国家必填，地区省略时只查全国规则。
cal, err := service.Lookup(ctx, workcalendar.Request{
    Country: "CN", Year: 2026,
})
if err != nil { return err }
open, specified := cal.Exceptions["2026-01-04"] // true, true，周日补班
fmt.Println(open, specified, cal.Stale)

// 同一日期，调用方可选择不同地区。
result, err := service.Count(ctx, workcalendar.Range{
    Country: "DE", Region: "DE-BY",
    Start: "2026-01-06", End: "2026-01-06",
})
if err != nil { return err }
fmt.Println(result.Count, result.Dates)
```

- 按进程共享一个 Service。传空目录只在内存缓存。Lookup 首次按需加载，距上次成功满 24 小时后再次读取时刷新。Sync 可主动刷新并返回失败原因。相同国家和年份的并发 Lookup 合并拉取，不同地区独立筛选。
- 国家使用 ISO 两字母代码，地区使用完整 ISO 3166-2 代码。校验地区格式和国家前缀，不保证供应商覆盖该地区。只传国家时不合并各地假日。地区未命中时只应用全国规则。中国大陆 CN 使用 [holiday-cn 年度数据](https://github.com/NateScarlet/holiday-cn)，其中 isOffDay 为 false 表示补班。该社区数据覆盖全国安排，地方额外假期由调用方补充。其他国家用 [Nager.Holidays v4](https://nagerholidays.com/api) 中的 Public 类型及其地区范围。外部请求只含国家和年份，中国使用专用年度 URL。
- Count 输入本地民用日期，首尾均计。默认周一到周五，Week 可显式设置。Roster 覆盖 Company，Company 覆盖发布的休假和补班，最后查工作周。每个日期映射 true 表示上班，false 表示休息。跨年最多十个自然年，缺一年即返回错误。按整天计算，不推断时区、半天或小时。
- 数据源不可用或响应校验失败时，Lookup 允许使用距成功同步不超过 30 天的已校验缓存并标记 Stale。15 分钟后可再次按需尝试。没有可用数据时返回错误，尤其是尚未发布安排的未来年份。严格业务可拒绝任何 Stale 结果。避免在数据库写事务内请求网络。
- 目录仅保存公开年度数据、同步时间和内容摘要。刷新时原子替换。业务单据需自行保存实际计费日期、覆盖规则、国家地区和来源版本，历史记录不随刷新重算。未修改已有工作流定时器。
- 在线检查使用 `DOMAINRY_CALENDAR_LIVE=1 GOWORK=off go test -count=1 -run TestLive -v ./pkg/workcalendar`。常规测试离线执行。
