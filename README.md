# Hearth

> 原名 Operations（命令 `ops`），2026-12 改名为 Hearth（[SPEC-0011](docs/specs/0011-rename-hearth.md)）。

把散落在服务器各处的服务统一到一个页面：重启后一眼看清哪些该开的没开，一键拉起或暂停。

- **统一视图**：自有进程、Docker 容器、systemd 单元用同一套状态模型展示。
- **期望与实际分离**：每个服务都有"应该怎样"和"现在怎样"，差异就是需要你关注的东西。
- **进程托管**：任意命令（二进制、脚本、带虚拟环境的 Python）都能登记、守护、看日志；管理器重启不影响被托管的服务。
- **API 优先**：网页、命令行、自动化和 AI 使用同一套接口，权限、审批、审计可控。
- **单文件部署**：Go 后端内嵌 Vue 3 前端，运行时不依赖任何解释器。

> 当前状态：M0–M3（骨架、进程托管、Docker、systemd）已完成并在作者的服务器上运行；M4（告警与外部哨兵）、M5（AI 接入：审批、AI 代理、MCP、自动处置）已完成。进度见 [路线图](docs/roadmap.md)。

## 部署架构

下图是作者自己的部署，可作为参考：面板跑在没有公网 IP 的内网服务器上，经 frp 隧道和 VPS 上的 nginx 对外提供 HTTPS；VPS 上另有一个哨兵，在整台服务器失联时发邮件。

```mermaid
flowchart LR
    subgraph USER["使用者"]
        browser["浏览器 / 手机"]
        qqgroup["QQ 运维群"]
        mailbox["邮箱"]
    end

    subgraph VPS["VPS（公网）"]
        nginx["nginx :443<br/>TLS 证书 · 反向代理"]
        frps["frps<br/>转发端口只监听 127.0.0.1"]
        sentinel["hearth sentinel<br/>每 60 秒检查 /api/v1/healthz"]
    end

    subgraph LAN["内网服务器（无公网 IP）"]
        frpcPanel["frpc-panel.service<br/>只转发面板 · 接入通道（锁定）"]
        frpc["frpc.service<br/>SSH 等其它端口 · 接入通道"]
        hearth["hearth serve<br/>127.0.0.1:7778<br/>Go 单文件 + 内嵌前端 + SQLite"]
        sock["run/hearth.sock<br/>本机通道"]
        cli["hearth 命令行 / 本机 AI 代理"]
        units["被管理的服务<br/>自有进程 · Docker · systemd"]
        onebot["LLOneBot<br/>OneBot 11 HTTP"]
    end

    browser -- "HTTPS" --> nginx
    nginx -- "127.0.0.1:18778" --> frps
    frpcPanel -. "主动连出，建立隧道" .-> frps
    frpc -. "主动连出，建立隧道" .-> frps
    frpcPanel -- "127.0.0.1:7778" --> hearth
    cli -- "unix socket（SO_PEERCRED）" --> sock --> hearth
    hearth -- "启动 · 停止 · 监控 · 日志" --> units
    hearth -- "告警" --> onebot -- "群消息" --> qqgroup
    sentinel -- "HTTPS 健康检查" --> nginx
    sentinel -- "失联 / 恢复（SMTP）" --> mailbox
```

- **只出不进**：内网服务器不开放任何入站端口；两个 frpc 主动连到 VPS，VPS 上的转发端口只监听本机，由 nginx 对外，或经 VPS 防火墙放行。
- **面板自己的通道与其它通道分开**：`frpc-panel` 只转发面板，被标记为"接入通道"并锁定，网页和接口都不能停掉它，避免误操作把自己关在门外（[ADR-0013](docs/adr/0013-access-path-and-nginx.md)）。
- **本机通道**：本机的命令行和 AI 代理走 unix socket，按进程的用户身份认证；经 TCP 来的请求一律不算本机（[ADR-0014](docs/adr/0014-fine-grained-permissions.md)）。
- **两层告警**：服务层面的问题由面板发到 QQ 运维群；整台服务器断电、断网或隧道全断时面板发不出通知，由 VPS 上的哨兵发邮件（[SPEC-0006](docs/specs/0006-m4-alerting.md)）。
- 部署步骤见[部署指南](docs/guides/deployment.md)。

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
cmd/hearth/        唯一入口：serve 及各个命令行子命令
internal/       后端实现
api/            openapi.yaml，接口的唯一事实来源
web/            Vue 3 前端
deploy/         部署相关文件
docs/           文档
```


## 开发方式

本项目文档先行：先写规格，批准后再实现。详见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 许可证

[MIT](LICENSE)
