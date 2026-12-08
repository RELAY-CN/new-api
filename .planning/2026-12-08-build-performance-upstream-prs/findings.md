# Findings & Decisions

## Requirements
- 用户要求继续优化、期望百倍提升，并从上游 PR 中寻找可接受的修复和功能。
- 当前 HEAD ad20ae386；已有 GHCR workflow、宿主交叉编译及 Go cache mount 持久化。

## Research Findings
- 上游开放 PR 已获取最新 30 项（按 updated 排序）；重点性能候选 #8560、#8559、#8561，修复 #8509、#7579、#8565、#8552，功能 #8329、#7911。
- 本机没有 Docker；可进行 Go/Bun 编译与热点基准，不可声称容器构建百倍提速。
- 没有可用 GitHub connector，使用 GitHub API 只读检索；grok-build skill/bridge 不在会话工具与技能中，本地搜索也未发现，使用宿主默认只读子代理。

## Technical Decisions
| Decision | Rationale |
|----------|-----------|
| #8559 | 工具参数改 strings.Builder；保留完整快照，不采用上游仅存未发送后缀的方式 |
| #8561 | UTF-16 游标 + 有序 mark 扫描；去掉 Grow(end)，补齐代理对重叠合并 |
| #8552 | 流关闭主动取消上游；扩展至所有流式 HTTP 调用，含 Chat→Responses 桥接 |
| #8565 | 保留 Gemini 视频字段、snake_case 别名与服务器工具轨迹 |
| #8509、#8560 | 暂缓：与现有并发准入冲突，涉及 DB/缓存行为，需三库验证 |
| #7579 | 暂缓整包：包含无关模型列表和 ReadAll 失败后转交已消费 body 的问题 |
| #8329 | 暂缓：WebSocket 控制事件需关联、连接复用和结算完整验证 |
| 前端语言包 | 七种语言原先全部静态导入；保留英语，动态加载当前语言 |
| Docker Hub cache | 按工作流和架构隔离 scope，避免矩阵互相覆盖 |
| 首屏路由依赖 | 7 类设置页的 14 个路由按需导入注册表，避免路由校验将整套设置表单带入入口包 |
| 默认分包 | 删除强制 vendor 分包，让异步页面依赖保持可拆分；未新增依赖 |

## Measured Results

Go 1.27.4、Windows amd64、Xeon Platinum 8151；同基准前后各 3 次，500ms，中位数：

| 场景 | 优化前 ns/op | 优化后 ns/op | 提升 |
|------|-------------:|-------------:|-----:|
| 工具参数正常顺序 4000×16B | 47,964,608 | 2,112,285 | 22.71× |
| 工具参数乱序 pending | 50,830,730 | 381,258 | 133.32× |
| Buffered pending | 64,606,180 | 316,534 | 204.11× |
| releaseReply 512 masks | 21,716,715 | 256,104 | 84.80× |
| shiftMarks 512×512 | 19,505,557 | 61,282 | 318.29× |

前端在隔离 worktree、相同 HEAD ad20ae386 上回放前后生产构建，排除其他会话修改：

| 产物 | 优化前 | 优化后 |
|------|-------:|-------:|
| HTML 原始大小 | 1,683 B | 1,537 B |
| HTML gzip | 834 B | 791 B |
| HTML 直接引用 JS/CSS 原始大小 | 7,271,856 B | 2,398,469 B |
| HTML 直接引用 JS/CSS gzip | 2,013,982 B | 617,341 B |

直接引用资源 gzip 减少 69.35%；简体中文首次加载另需 180,081 B 的语言包，合计 797,422 B（减少 60.41%）。此口径不包括当前页面的异步路由、字体和图片，不能当作完整页面网络传输量或加载耗时。

局部热点达到百倍不代表整站/API 总延迟百倍。Docker 缓存隔离已校验语法，未实测容器构建加速倍数。

## Issues Encountered
| Issue | Resolution |
|-------|------------|
| 工作区出现他人持续修改 | 仅暂存本轮明确写集，保留付款/模型映射等改动 |
| HTTP/2 graceful GOAWAY Windows 连接中止 | 同用例与流取消用例单独重复三次通过，最终再验证包级测试 |
| Vitest 预设 lng=en | 测试移除初始化固定语言后验证真实检测逻辑 |

## Resources
- https://github.com/QuantumNous/new-api/pulls
- API 缓存：C:/Users/Administrator/AppData/Local/Temp/4/new-api-upstream-pulls.json
