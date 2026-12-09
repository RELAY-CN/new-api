# Task Plan: 首屏依赖增量优化与上游修复

## Goal
继续优化首次加载资源，采纳适用上游修复，验证后 commit、push；清理本任务旧工具与产物。

## Next Step
代码已提交推送，GHCR 双架构镜像成功发布；服务器尚未部署。

## Current Phase
Phase 3

## Phases
### Phase 1: Discovery
- [x] 记录 bdc792871 前端基线，保护后端未提交改动
- [x] 定位请求策略路由同步导入组件注册表
- [x] 筛选最新 30 个上游开放 PR，接受 #8571/#8572
- **Status:** complete

### Phase 2: Implementation and Verification
- [x] 请求策略注册表按路由加载
- [x] 先复现创建按钮和日志翻译错误，再定向修复
- [x] 核验并清理本任务旧工具/产物，保留当前工具与数据
- [x] 生产构建体积对比、定向测试、类型检查、lint、格式检查
- **Status:** complete

### Phase 3: Delivery
- [x] 审查 diff、commit、push 并核验 Action
- [x] 记录结果及未验证项
- **Status:** complete

## Decisions Made
- 不将局部基准推广为整站百倍性能。
- 不为约 30 KB gzip 的英语词典收益新增构建编码机制，保留词典语义。
- 延续已有动态 import 模式；不修改认证、计费、DB 行为。
- 用户已授权 commit、push 与清理本任务老旧依赖；不部署线上。

## Errors Encountered
- 初始化计划时磁盘为 0 字节，稍后空间恢复，基线构建成功。
- 初次清理被自动规则拒绝，未执行；用户明确要求清理后，用 PowerShell 7 验证路径与进程占用后执行。
- 清理最初发现旧 Go 仍有进程，保留；再次检查无占用后清理。首次清理超时，随后完成剩余产物清理。
