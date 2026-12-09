# Findings

- 接手时，Codex 遗留 50 个文件改动（请求取消、协议转换、计费和前端日志展示）。
- QuantumNous/new-api 兼容性记录中提到，Claude Code 在 system 首块写入 `x-anthropic-billing-header: cc_version=…; cc_entrypoint=cli; cch=<每次变化>;`，转换时拼进系统提示开头，OpenAI/DeepSeek 隐式前缀缓存在约 75 字节处失配。
- Codex 渠道适配器不改写 prompt_cache_key，转换生成的键可直达上游。
- 高级自定义渠道的命名预设会覆盖用户路由（model.Channel 校验与 GetOtherSettings 均强制写入），因此互转渠道路由固定。
- router TestAccessTokenRouteRulesCoverEveryDashboardRoute 原为既有失败：请求统计新增 /api/log/analytics 与 /api/log/self/analytics 未声明访问令牌规则，作用域令牌被默认拒绝并记录系统错误；已按同组路由补 log:read / usage:read，路由本身仍由 AdminAuth / UserAuth 把关。
- 既有失败（干净 HEAD 同样失败）：middleware TestAccessAndPanicLogsFollowLogRotation（logger_test.go:79）；relay TestRelayTaskSubmit* 5 项（query_data_error）；controller TestModelPricingConversionAcceptsDeclaredEndpointArray、TestPasskeyDomainEndpointRequiresRoot、TestTelegramOAuthConfigurationAndLegacyEndpoints。
- 仍暂缓的上游项沿用 2026-12-08 记录，包含并发准入、请求体读取和 WebSocket。
