# 架构决策记录（ADR）

记录"当初为什么这样选"。一篇只讲一个决策，写完采纳后不再改正文；决策变了就新写一篇取代它。

## 什么时候写

- 在几个方案里做了取舍，而且以后改起来代价大（语言、框架、存储、协议、核心模型）。
- 引入一个新的第三方依赖。
- 违背或修改了已有的 ADR。

日常实现细节不需要 ADR。

## 怎么写

1. 复制 [template.md](template.md)，按下一个编号命名：`NNNN-简短英文标题.md`。
2. 状态先写"提议"，评审通过后改为"已采纳"。
3. 在下面的索引里加一行。

## 索引

| 编号 | 标题 | 状态 |
|---|---|---|
| [0001](0001-backend-go.md) | 后端使用 Go | 已采纳 |
| [0002](0002-frontend-vue3.md) | 前端使用 Vue 3 + TypeScript + Naive UI | 已采纳 |
| [0003](0003-desired-observed-reconcile.md) | 期望状态与观测状态分离，用调和模型 | 已采纳 |
| [0004](0004-provider-and-capabilities.md) | 用 Provider 抽象服务来源，能力驱动界面 | 已采纳 |
| [0005](0005-storage-files-and-sqlite.md) | 服务定义存文件，运行态存 SQLite | 已采纳 |
| [0006](0006-manager-restart-keeps-services.md) | 管理器重启不重启被托管的服务 | 已采纳 |
| [0007](0007-api-first-rest-sse.md) | API 优先，REST + SSE | 已采纳 |
| [0008](0008-ai-access-via-policy-layer.md) | AI 走同一套 API，经策略层授权 | 已采纳 |
| [0009](0009-docs-first-and-repo.md) | 文档先行；仓库放在服务器上 | 已采纳 |
| [0010](0010-crash-restart-is-provider-supervision.md) | 崩溃后的自动重启属于 Provider 监督，不走 Job | 已采纳 |
| [0011](0011-docker-engine-api.md) | 经 unix socket 直接调用 Docker Engine API，不引入官方 SDK | 已采纳 |
| [0012](0012-charts-and-fonts.md) | 图表：迷你曲线自绘 SVG，完整图表用 uPlot；等宽字体本地打包 | 已采纳 |
| [0013](0013-access-path-and-nginx.md) | 接入通道单元由策略分级保护；面板经 VPS 上的 nginx 按域名对外 | 已采纳 |
| [0014](0014-fine-grained-permissions.md) | 细粒度权限：权限 × 资源范围 × 效果，面向 AI 运维与告警处置设计 | 已采纳 |
| [0015](0015-systemd-dbus.md) | systemd 经 D-Bus 对接（引入 godbus/dbus），日志用 journalctl，资源读 cgroup | 已采纳 |
| [0016](0016-mcp-and-agent-credentials.md) | MCP 由客户端机器上的 `ops mcp` 提供（stdio）；AI 长期凭证只能换会话凭证 | 已采纳 |
| [0017](0017-exec-definitions-human-only.md) | 执行定义只归人：`units:exec` 进禁区，本机套接字不加凭据，子进程不进沙箱 | 已采纳 |
| [0018](0018-systemd-os-permissions.md) | 系统级单元能否操作由操作系统判断（修订 ADR-0015） | 已采纳 |
