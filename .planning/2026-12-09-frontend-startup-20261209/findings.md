# Findings

- 基线 HEAD bdc792871；web/ 无已有未提交修改，后端 dirty 由其他任务维护。
- `web/src/routes/_authenticated/system-settings/request-policies/$section.tsx` 静态校验导入 `section-registry.tsx`，其 build 引入健康表单、路由表单、渠道亲和表格和 JSON 编辑器。
- 生产编译模块图确认这些模块在入口，包含 react-hook-form/table-core 等依赖。改为路由 beforeLoad 内动态 import，保留 filtering 特殊重定向。
- 同步 sidebar-view-registry 也引用设置注册表，属于后续按路由加载的布局依赖；本轮测量明确只报告 HTML 直接资源，不冒充 dashboard 完整传输量。
- #8572 https://github.com/QuantumNous/new-api/pull/8572：API Key 创建使用已有 Create 翻译键，更新态保持 Save changes；只修文案，不改 API 凭据或认证逻辑。
- #8571 https://github.com/QuantumNous/new-api/pull/8571：俄语/越南语 Timing 与 Time 同译，结合 use_time 与首字响应列改为 Длительность / Thời lượng。
- 英语词典同值条目 7750/7831，紧凑编码预计节省约 30 KB gzip，但需新的构建转换；本轮暂缓。
- 清理前统计：旧 Go 1.26.10 236025621 B、amd64/arm64 临时二进制 279703872 B、隔离前端 dist 68078475 B，共 583807968 B；当前 Go 1.27.4、Bun、数据库、node_modules、验证日志保留。

## 本轮测量结果

同一 Windows amd64、Bun 1.4.4、Rsbuild 2.2.0、生产配置，基线 bdc792871，未改依赖：

| 指标 | 前 | 后 |
| --- | ---: | ---: |
| HTML raw / gzip | 1538 / 793 B | 1538 / 793 B |
| HTML 直接 JS/CSS raw | 2392888 B | 1675745 B |
| HTML 直接 JS/CSS gzip -9 | 616509 B | 398250 B |
| 单次构建耗时 | 48.9 s | 58.2 s |

直接资源 gzip 减少 35.40%，raw 减少 29.97%；仅代表入口资源，不含语言、路由异步包、字体、图片，未测线上首屏时延。两次构建耗时受并发负载影响，未证实提速。模块图确认 channel-health-section、react-hook-form、table-core、json-code-editor 不在初始 chunk。

## 验证与审查

- `bun run test`：路由 8、i18n loading 2、日志表头 7；API Key 7 最终单独重跑通过，共 24 个相关用例。
- API Key 首轮修改测试误替换了编辑态按钮，最终 diff review 纠正；重跑 7/7 通过。类型检查发现 getByRole 不支持 exact 参数，移除后通过；未隐藏失败。
- `bun run typecheck`：1476 文件、2 projects，无错误。
- `bun x --no-install oxlint -c .oxlintrc.json <5个TS/TSX文件>`：0 errors / 0 warnings；同范围 oxfmt --check 通过。
- i18n 指定脚本+sync 只修改 ru/vi 两个 Timing 值，其他 locale 无 diff。
- 主代理检查完整 diff 和调用方；独立 default 只读审查 7 文件无阻塞，整合完成。
- 未运行真实浏览器、线上延迟或本地 Docker（本机无 Docker）；本轮无后端、数据库、认证逻辑改动。
