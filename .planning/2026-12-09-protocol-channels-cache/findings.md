# Findings

- 接手时，Codex 遗留 50 个文件改动（请求取消、协议转换、计费和前端日志展示）。
- QuantumNous/new-api 兼容性记录中提到，Claude Code 在 system 首块写入 `x-anthropic-billing-header: cc_version=…; cc_entrypoint=cli; cch=<每次变化>;`，转换时拼进系统提示开头，OpenAI/DeepSeek 隐式前缀缓存在约 75 字节处失配。
- Codex 渠道适配器不改写 prompt_cache_key，转换生成的键可直达上游。
- 高级自定义渠道的命名预设会覆盖用户路由（model.Channel 校验与 GetOtherSettings 均强制写入），因此互转渠道路由固定。
- 既有失败（干净 HEAD 同样失败）：router TestAccessTokenRouteRulesCoverEveryDashboardRoute；relay TestRelayTaskSubmit* 5 项（query_data_error）；controller TestModelPricingConversionAcceptsDeclaredEndpointArray、TestPasskeyDomainEndpointRequiresRoot、TestTelegramOAuthConfigurationAndLegacyEndpoints。
- 仍暂缓的上游项沿用 2026-12-08 记录，包含并发准入、请求体读取和 WebSocket。
