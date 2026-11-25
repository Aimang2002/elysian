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
- 内嵌前端托管。
- `POST /auth/password`：登录用户修改自己的密码。
- 网页界面（SPEC-0001 WP3）：登录、总览（四类计数、应开未开置顶、一键全部启动、分组卡片、开机摘要、配置错误提示）、服务列表（按状态/分组筛选、搜索，手机上为卡片列表）、服务详情（状态与操作、实时日志的暂停/筛选/ANSI 颜色/虚拟滚动、事件时间线、只读配置）、任务、设置（令牌管理、修改密码）；状态由 SSE 实时更新，断线自动重连并显示连接状态；受保护服务操作需输入名称确认；明暗主题；全部文字走 i18n（简体中文）。

- 新建、编辑、复制、删除服务（SPEC-0002 A1）：按 Provider 模板新建；Schema 驱动的表单（界面提示来自后端的 `x-ops-*` 注解）与 YAML 双向切换，未知字段原样保留；保存前演练，返回字段错误、警告（如可执行文件不存在或不可执行、工作目录或虚拟环境不存在）与影响（如需重启、新建后保持停止）；拼错的字段名给出最接近的建议（API 和手改文件都有）；`restart_required` 在管理器重启后依然正确；"保存"与"保存并重启"；审计记录修改前后的 Spec。
- 开机自启开关与启停时顺带修改（A2）：`POST /units/{id}/actions/enable|disable`，`stop` 可带 `disable_boot`，`start` 可带 `enable_boot`。
- 健康检查宽限期 `start_period`（A6）：宽限期内失败不计数，状态显示"启动中"。
- 任务在每个页面实时更新、任务详情（每一步的状态与错误）、详情页 `links` 快捷入口、按 Job 归并的审计查询 `GET /audit/jobs`（A8）。

### 修复

- 浏览器验收发现的界面问题：表单/YAML 切换的选中状态与按钮错位（改为单选按钮组）；YAML 模式下校验失败只显示一句概括（现在列出每个错误的路径、行号与说明）；服务器的英文错误和系统任务原因直接显示（字段错误带稳定的 `code`/`params`，系统 Job 带 `reason_code`，界面按代码翻译）；模板把 `/path/to/program` 这类假值填进字段（改为占位提示）；长表单滚动后看不到保存按钮和模式切换（改为吸顶工具栏，不常用的字段收进"更多设置"）；开关与标签分离；服务列表在约 1024px 宽时"运行中""健康"被拆行；表格和任务详情里的链接是浏览器默认的蓝色下划线。
- 表单/YAML 切换按钮没有文字（无内容的 `NTabPane` 不渲染标签，改用 `NTab`）；从新建页直接进入编辑页时沿用上一页的草稿（同一页面实例不随路由重新初始化）。均在发布前由冒烟测试发现。

- 通过 API 新建的开机自启服务要等到下一次全量核对（默认 30 秒）才被拉起；现在在创建任务结束后立即拉起。
