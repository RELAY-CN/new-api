# Progress

- 交接核对完成，所有旧子代理已完成；没有可用 close_agent 工具。
- 旧实现编译通过；前端定向 oxlint 10 文件 0 错误。router 测试发现五个新增路由未声明 PAT scope，已补声明，待复验。
- 修复交接、搜索失焦、日志分库预览和失败回滚后，service、controller、middleware、model、router 与 go build ./... 通过。前端 7 个用例、定向 oxlint、类型检查、构建通过。
- SQLite 3.50.4、MySQL 5.7.44、PostgreSQL 17.6 在临时库中通过两个 DatabaseMatrix 测试。另用 Go overlay 换入上游 v1.0.0-rc.52 的 User 定义建表，再连续两次 AutoMigrate 并检查原用户与唯一性，三库均通过。
- 已获取上游版本。先提交本轮功能，随后保留本地业务取舍并合并上游。此前全量 Go 超时，relay 与 relay/channel 的失败需要复核。
