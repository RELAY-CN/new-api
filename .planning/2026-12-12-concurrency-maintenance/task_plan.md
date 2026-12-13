# 用户并发与渠道数据库维护

## Goal
续接已授权实现：用户最大并发、全局池保底名额、管理页面、渠道连续编号与历史迁移。

### Phase 1: 核对交接和现有 diff
**Status:** complete
- 保留原有 `.planning/.active_plan`。
- 已核对并发调用链和维护实现；旧协议/缓存计划已经完成。

### Phase 2: 修复一致性并补回归
**Status:** complete
- 共享数据库配置锁、版本化快照、Redis 恢复和只读状态查询。
- 独立任务提交的租约生命周期。
- 渠道维护事务、分页、历史 JSON、离线执行保护。

### Phase 3: 验证、审查、提交
**Status:** complete
- Go 定向测试、前端检查/构建、数据库矩阵；实测证据记入 progress。
- 只提交相关改动，不 push。

### Phase 4: 合并 QuantumNous/new-api 最新 main
**Status:** in_progress
- 保留自用模式、支付模块移除和渠道并发策略，核对自动合并，重跑测试与独立构建。
