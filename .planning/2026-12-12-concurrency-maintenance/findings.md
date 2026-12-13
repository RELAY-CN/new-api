# Findings

- `service/user_capacity.go` 准入覆盖 reservation、状态查询部分清理租约、Redis 恢复仅在启动执行，存在真实一致性缺陷。
- `model/user.go` 匿名结果的 reservation 查询缺少 Model；正 reservation 行锁不能防止并发从零新增。
- `controller/plugin_protocol.go` 独立提交会脱离客户端取消，需要让租约覆盖实际提交生命周期。
- MySQL ALTER TABLE 隐式提交；不能放入重排历史数据事务并声称原子。PostgreSQL setval 也不是事务回滚序列，需事务型 RESTART。
- 当前渠道重排使用 FindInBatches 的投影没有主键，500 条以上会失败；孤儿历史、离线屏障和 audit_info.params 仍需处理。

## 复核结论
- 已补版本化配置、数据库行锁、两层租约交接、跨批重排与审计路径回写。已删除渠道的历史引用归档到互不冲突的负数。
- 屏障与数据一同提交，事务回滚时普通实例仍可启动。迁移提交后的序列或缓存错误需要在维护模式重试。独立日志库明确阻止执行。
- 认证缓存不参与并发判断，保底只保护共享池名额，不豁免渠道及上游限制。
- 未定价任务的回归夹具应显式关闭自用模式，否则默认倍率会使请求进入预扣流程。HTTP/2 测试在客户端重连后再关闭旧连接，避免 Windows 抢先重置连接。
