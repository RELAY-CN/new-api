# Task Plan: 构建性能与上游 PR 筛选

## Goal
继续优化构建及可测量的热点，筛选上游可接受的错误修复和功能；只报告有实测依据的性能提升。

## Next Step
代码已提交推送，GHCR 双架构镜像发布成功；等待用户在服务器拉取并重建容器。

## Current Phase
Phase 5

## Phases

### Phase 1: Requirements & Discovery
- [x] 默认围绕 Docker 构建；已异步询问百倍目标的具体指标
- [x] 用户已授权 commit 后 push；不自动部署，不承诺未实测百倍，保留计费和权限约束
- [x] 记录候选 PR 的本地适用性
- **Status:** complete

### Phase 2: Baseline & Selection
- [x] 测量当前热点或构建基线
- [x] 确定最小优化和可接受 PR 清单
- **Status:** complete

### Phase 3: Implementation
- [x] 落实有证据的优化及低风险修复
- **Status:** complete

### Phase 4: Testing & Verification
- [x] 定向回归、构建、性能前后对比
- [x] 记录完整 Docker 或线上验证限制
- **Status:** complete

### Phase 5: Delivery
- [x] 审查 diff 并提交本轮修改，push 后核对镜像发布成功
- [x] 记录实测提升、PR 接受/暂缓理由和剩余风险
- **Status:** complete

## Decisions Made
| Decision | Rationale |
|----------|-----------|
| 覆盖 API、前端、构建，分别报告指标 | 用户确认目标为“全部”，不能用局部倍数冒充整站提升 |
| 优先保留下游流式语义 | 用户澄清指上游 API 选择；补齐原生 Gemini 自定义渠道 |
| 修改后 commit 并 push | 用户明确授权推送，覆盖此前默认不 push |
| 采纳 #8559、#8561 核心优化并修边界；#8552、#8565 定向移植 | 不覆盖本地并发准入；保留短快照偏移并避免整段遮罩预分配 |

## Errors Encountered
| Error | Resolution |
|-------|------------|
