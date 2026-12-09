# Task Plan: 收尾 Codex 遗留改动、Claude 缓存修复与协议互转渠道

## Goal
接手 Codex 会话 01a25402 未提交的上游吸收改动并验证、提交、推送；按用户新需求修复 Claude 转 OpenAI 的前缀缓存失效（上游讨论 #4766），新增 OpenAI 转 Anthropic、Anthropic 转 OpenAI 两个渠道。每次提交后 push。

## Next Step
三项改动均已提交推送且 GHCR 镜像发布成功；服务器尚未部署。

## Current Phase
Phase 3

## Phases
### Phase 1: Codex 遗留收尾
- [x] 恢复 Go 1.26.10（goproxy.cn 镜像）与 Bun 1.4.5（npmmirror）工具链
- [x] 核对 #8579 typed-nil、sub2api #7609 客户端取消、ErrorLogEnabled 测试门已在生产代码与测试中落地
- [x] 根模块与 relaykit 独立构建、定向测试、前端日志测试/类型/lint
- [x] 提交推送 956115157，GHCR Action success
- **Status:** complete

### Phase 2: Claude 前缀缓存（#4766）
- [x] 转换为 OpenAI Chat/Responses 时剔除 x-anthropic-billing-header system 块
- [x] Claude→Responses 由 metadata.user_id 的 SHA-256 生成 prompt_cache_key
- [x] 提交推送 714a6e025，GHCR Action success
- **Status:** complete

### Phase 3: 协议互转渠道
- [x] 64 OpenAI to Anthropic、65 Anthropic to OpenAI，基于高级自定义渠道路由预设
- [x] 后端预设、API 类型、端点类型、默认地址；前端常量、图标、提示、七语言文案
- [x] 前端渠道全量测试复核：单 worker 42 文件 462 例，修复 5 处 `/^OpenAI /` 宽松名称匹配
- [x] 提交推送 dec4f12cd，GHCR Action success
- **Status:** complete

## Decisions Made
- prompt_cache_key 只注入 Responses 转换；Chat 转换面向大量兼容上游，严格实现会拒绝未知字段。
- OpenRouter 的 Anthropic 分支保持原样，不剔除计费头，避免改变其 cache_control 语义。
- 互转渠道复用 relaykit 现有转换器与高级自定义适配器，不新写协议转换。
- Anthropic 转 OpenAI 默认走 Chat Completions，兼容面最广；需要 Responses 的 Codex 上游使用 Codex 渠道。
- 不提交 .planning/.active_plan；不部署线上。

## Errors Encountered
- Codex 记录的 C:/Libs/go/1.27.4 与 Bun 已被清理；go1.24 自动下载工具链直连 proxy.golang.org 超时，改用 goproxy.cn。
- gh 未安装；讨论页用 curl 获取，Actions 状态用公开 REST API 查询。
- 首次前端渠道全量测试 4 个文件因 vitest worker 启动超时失败；降为单 worker 后完整运行，暴露 5 处测试名称匹配过宽，已收紧断言，未改用户可见渠道名。
