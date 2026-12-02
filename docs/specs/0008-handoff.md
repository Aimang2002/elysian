# SPEC-0008 实现交接：主机资源

| 项 | 内容 |
|---|---|
| 写给 | 接手实现的编码代理 |
| 日期 | 2026-12-02 |
| 分支 | `spec/0008-host-resources`（已切出，规格已批准） |
| 验收 | 每一批完成后，架构师会话审阅报告、审阅代码，并做浏览器验收 |

**请完整读完本文再动手。**本次派单只做其中一批，派单消息里会写明是哪一批。

## 0. 先读

1. `CLAUDE.md`。
2. `docs/specs/0008-host-resources.md`：**已批准的规格，是唯一依据**；第 7 节的建议已全部批准。
3. `docs/specs/0007-handoff.md` **第 2 节"硬性规则"和第 3、4 节"完成标准、报告"**：全部同样适用。分支改为 `spec/0008-host-resources`；日志和报告文件名用 `.dev/res-b<批号>-…`。
4. 现有代码：`internal/stats`（服务的资源采样，磁盘的 `statfs`）、`internal/alert`（规则、`disk_usage` 的写法）、`internal/core/permissions.go`（词表，只追加）、`internal/mcp`（工具目录由 OpenAPI 生成，`make mcp-gen`）、`web/` 里现有的 uPlot 图表组件与 `ui-design.md`。

## 1. 分批

| 批 | 规格章节 | 内容 |
|---|---|---|
| 第一批 | §3.1–§3.4、§3.6 | 采集、GPU、存储、接口、`host.sample` 事件、4 条告警规则、夹具和伪造的 `nvidia-smi`、开发实例的夹具切换 |
| 第二批 | §3.5 | 资源页、总览顶部摘要、告警规则设置里的新阈值、各种状态的显示 |

## 2. 额外的硬性规则

- **测试和开发实例都不运行真实的 `nvidia-smi`**，也不依赖所在机器的硬件。开发实例默认使用夹具（`host.proc_root`、`host.sys_root`、`host.nvidia_smi` 指向 `testdata/host/…` 和伪造脚本）。
- 夹具里取自所有者机器的结构要脱敏：不保留 MAC 地址、序列号、UUID、主机名。
- 不新增 Go 依赖，不用 cgo。
