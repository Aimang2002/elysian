# Operations

把散落在服务器各处的服务统一到一个页面：重启后一眼看清哪些该开的没开，一键拉起或暂停。

- **统一视图**：自有进程、Docker 容器、systemd 单元用同一套状态模型展示。
- **期望与实际分离**：每个服务都有"应该怎样"和"现在怎样"，差异就是需要你关注的东西。
- **进程托管**：任意命令（二进制、脚本、带虚拟环境的 Python）都能登记、守护、看日志；管理器重启不影响被托管的服务。
- **API 优先**：网页、命令行、自动化和 AI 使用同一套接口，权限、审批、审计可控。
- **单文件部署**：Go 后端内嵌 Vue 3 前端，运行时不依赖任何解释器。

> 当前状态：设计已评审，M0（骨架）尚未开始实现。进度见 [路线图](docs/roadmap.md)。

## 文档

| 想了解 | 看这里 |
|---|---|
| 系统整体设计 | [docs/architecture/overview.md](docs/architecture/overview.md) |
| AI 如何接入、如何保证安全 | [docs/architecture/ai-access.md](docs/architecture/ai-access.md) |
| 告警 | [docs/architecture/alerting.md](docs/architecture/alerting.md) |
| 为什么这样设计 | [docs/adr/](docs/adr/README.md) |
| 现在在做什么 | [docs/roadmap.md](docs/roadmap.md)、[docs/specs/](docs/specs/README.md) |
| 怎么开发 | [docs/guides/development.md](docs/guides/development.md) |
| 怎么参与、提交规范 | [CONTRIBUTING.md](CONTRIBUTING.md) |
| 全部文档的地图 | [docs/README.md](docs/README.md) |

## 仓库结构

```text
cmd/ops/        唯一入口：serve 及各个命令行子命令
internal/       后端实现
api/            openapi.yaml，接口的唯一事实来源
web/            Vue 3 前端
deploy/         部署相关文件
docs/           文档
```

代码目录在 M0 实现时创建。

## 开发方式

本项目文档先行：先写规格，批准后再实现。详见 [CONTRIBUTING.md](CONTRIBUTING.md)。
