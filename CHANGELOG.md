# 变更日志

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/)，版本号遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## 未发布

### 新增

- 项目文档骨架：总体设计、AI 接入与安全、告警、ADR-0001 至 0009、SPEC-0001（M0 骨架）、开发与部署指南、文档规范。
- 给 AI 实现者的规则（`CLAUDE.md`）与参与流程（`CONTRIBUTING.md`）。
- 后端骨架（SPEC-0001 WP1）：Go 模块与 `Makefile`（`make check` 含格式、vet、构建、依赖方向检查和测试）；领域模型与全部扩展点接口；事件总线；`units.d/` Spec 文件存储（校验错误定位到文件、字段和行号，监听手改）；SQLite 状态存储与自动迁移；`config.yaml` 与 `OPS_*` 环境变量。
- process Provider（native Runner）：独立会话启动、输出直写日志文件、`always`/`on-failure`/`never` 重启策略与指数退避、`daemon`/`oneshot`、停止时清理整个进程树、管理器重启（包括被强杀）后按 pid + 启动时间重新接管、pidfd 监听退出（不可用时轮询 `/proc`）、日志按大小轮转与跨轮转跟随、`/proc` 资源统计；运行环境预设 `python-venv`、`shell-login`。
- 健康检查 tcp/http/cmd 与带抖动的调度器；调和器（事件驱动 + 定时全量核对、自动修复、不健康重启）；Job 引擎（单 Unit 互斥、依赖分层、演练、幂等键、策略层、落库与审计）；内置策略；开机会话。
- `ops serve` 与 `ops version`。
- REST API（SPEC-0001 WP2）：`api/openapi.yaml` 描述全部 M0 接口并标注风险等级；登录与会话（HttpOnly、SameSite=Strict Cookie，CSRF 令牌）、5 次失败锁定 5 分钟；带作用域和过期时间的 API 令牌；服务的增删改查、启停与批量操作（202 + Job，支持演练、幂等键、理由，受保护服务需确认，删除先停止）；日志（可 SSE 跟随）、事件时间线、资源统计；全局 SSE 事件流（断线续传、心跳）；Job、分组、Provider、节点、开机记录、审计查询。
- CLI：`status`、`start`/`stop`/`restart`（支持 `@group`）、`logs [-f]`、`apply -f`、`delete`、`token create`、`admin init`/`admin passwd`、`import-legacy`。
- 内嵌前端托管（WP3 之前为占位页）。
