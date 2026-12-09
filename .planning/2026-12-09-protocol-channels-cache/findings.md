# Findings

- 基线 HEAD 35d58164f；Codex 遗留 50 个文件改动（#8321、#8231、#8079、#8181、#8391、#8579、sub2api #7609 与前端日志展示）。
- #4766 https://github.com/QuantumNous/new-api/discussions/4766：Claude Code 在 system 首块写入 `x-anthropic-billing-header: cc_version=…; cc_entrypoint=cli; cch=<每次变化>;`，转换时拼进系统提示开头，OpenAI/DeepSeek 隐式前缀缓存在约 75 字节处失配。
- Codex 渠道适配器不改写 prompt_cache_key，转换生成的键可直达上游。
- 高级自定义渠道的命名预设会覆盖用户路由（model.Channel 校验与 GetOtherSettings 均强制写入），因此互转渠道路由固定。
- 既有失败（干净 HEAD 同样失败）：router TestAccessTokenRouteRulesCoverEveryDashboardRoute；relay TestRelayTaskSubmit* 5 项（query_data_error）；controller TestModelPricingConversionAcceptsDeclaredEndpointArray、TestPasskeyDomainEndpointRequiresRoot、TestTelegramOAuthConfigurationAndLegacyEndpoints。
- 仍暂缓的上游项沿用 2026-12-08 记录：#8509/#8560、#7579、#8329。
