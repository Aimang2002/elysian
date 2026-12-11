# Elysian

**一台 Linux 服务器上所有服务的控制台：进程、Docker、systemd 放在一个网页里看和管，出事发通知，也可以安全地交给 AI 处理。**

*A self-hosted control panel for one Linux box: processes, Docker containers and systemd units in one place, with alerts, a boot report, host resource charts and guarded AI access over standard MCP (works with any MCP client). Single Go binary.*

曾用名 Hearth、Operations。

---

## 它解决什么问题

如果你的服务器上同时跑着这些东西：

- 几个自己写的程序（Python 脚本、带虚拟环境的服务、Node 机器人）
- 几个 Docker 容器
- 几个 systemd 服务

那么每次重启、断电之后，你大概都要 SSH 上去挨个检查：哪个没起来？日志在哪？它当初是怎么启动的？

**Elysian 把它们放进同一个页面。** 打开就能看到哪些"应该在运行却没在运行"，点一下就能拉起来；出了问题，QQ、Bark、Server酱、webhook 或邮件会通知你。

## 一眼看懂

| | |
|---|---|
| **三种来源，一个视图** | 自有进程、Docker 容器、systemd 单元，用同一套状态、同一种操作方式。已经在跑的服务可以直接纳管，不用重新部署 |
| **"应该怎样"对比"现在怎样"** | 每个服务都记录期望状态和实际状态，两者不一致的就是要你处理的，放在总览最上面 |
| **进程托管** | 任意命令（二进制、脚本、Python 虚拟环境）都能登记、守护、看日志、崩溃后自动重启。**面板自己重启或升级时，被托管的服务不会跟着重启** |
| **开机报告** | 每次开机后记录每个服务的拉起顺序、就绪时间，以及哪些没起来 |
| **告警** | 服务挂了、反复重启、不健康、磁盘快满、内存不足、GPU 过热、断电改用电池……都会通知你。支持夜间免打扰、静默、按严重程度分路由；面板整台失联时，由另一台机器上的哨兵发邮件 |
| **主机资源** | CPU、内存、GPU（NVIDIA / AMD）、磁盘、网络、温度、电池的曲线，保留 7 天；刷新间隔可以调到 0.1 秒；没有 GPU、驱动出错也能正确显示 |
| **交给 AI，但有护栏** | 提供标准 MCP 服务，Claude Code、Cursor、VS Code、Codex CLI、Gemini CLI 等支持 MCP 的客户端都能接入。AI 能看状态、看日志、诊断、重启；停止、改配置要你在网页上批准；有预算、冷却、一键暂停和完整审计。日志里的内容会标为"数据，不是指令"，防提示注入 |
| **不会把自己锁在门外** | 面板自己的访问通道（例如 frp 隧道）可以标为"接入通道"并锁定，网页和 AI 都停不掉它 |
| **单文件部署** | 一个 Go 二进制，前端内嵌，数据存在 SQLite；运行时不需要 Node、Python 或数据库服务。空闲时只占约 0.6% 的一个 CPU 核 |

## 和常见工具的区别

| 工具 | 擅长 | Elysian 多做了什么 |
|---|---|---|
| Portainer | Docker / Kubernetes | 同时管自有进程和 systemd；告警、开机报告、AI 接入 |
| Cockpit | 系统管理（systemd、网络、存储） | 进程托管与守护；按"期望 vs 实际"找出要处理的服务；告警和 AI |
| supervisord / pm2 | 守护进程 | 同时看 Docker 和 systemd；网页、告警、资源曲线、权限与审计 |
| Uptime Kuma | 监控网址能不能访问 | 不只是监控，还能启动、停止、看日志、自动处置 |
| Prometheus + Grafana | 大规模指标与告警 | 开箱即用，一个文件就能跑；能直接操作服务，不只是看 |

Elysian 面向的是**一台（或几台）自己管的服务器**，例如家里的主机、实验室的机器、一台 VPS，不是大规模集群。

## 快速开始

需要：Linux（带 systemd 用户会话）；编译时需要 Go 1.27.5+、Node 24+ 和 pnpm。

```bash
git clone https://github.com/Aimang2002/elysian.git && cd elysian
make build
mkdir -m 700 -p ~/Elysian && make install DEST=$HOME/Elysian
echo 'listen: 127.0.0.1:7778' > ~/Elysian/config.yaml
ELYSIAN_HOME=$HOME/Elysian ~/Elysian/elysian admin init     # 设置管理员口令

mkdir -p ~/.config/systemd/user && cp deploy/elysian.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now elysian
```

然后打开 `http://127.0.0.1:7778`。面板默认只监听本机：要从别的机器访问，可以让面板自己提供 HTTPS 直接对外、经自己的反向代理，或者用 SSH 隧道（见部署指南的"远程访问"）。完整步骤（升级、回退、备份、告警渠道、外部哨兵）见[部署指南](docs/guides/deployment.md)。

**让 AI 接入**：在面板的"设置 → AI 代理"里新建一个代理，然后在你用的 AI 客户端里把 `elysian mcp` 注册为 MCP 服务（任何支持 MCP 的客户端都可以），见 [AI 接入指南](docs/guides/ai.md)。

**命令行**：`elysian status`、`elysian start <服务>`、`elysian logs <服务>` 等，在本机经 unix socket 直接使用，不需要令牌。

## 部署架构

下图是作者自己的部署，可作为参考：面板跑在没有公网 IP 的内网服务器上，经 frp 隧道和 VPS 上的 nginx 对外提供 HTTPS；VPS 上另有一个哨兵，在整台服务器失联时发邮件。

```mermaid
flowchart LR
    subgraph USER["使用者"]
        browser["浏览器 / 手机"]
        ai["AI 客户端（任意 MCP 客户端）<br/>elysian mcp"]
        qqgroup["QQ 运维群"]
        mailbox["邮箱"]
    end

    subgraph VPS["VPS（公网）"]
        nginx["nginx :443<br/>TLS 证书 · 反向代理"]
        frps["frps<br/>转发端口只监听 127.0.0.1"]
        sentinel["elysian sentinel<br/>每 60 秒检查 /api/v1/healthz"]
    end

    subgraph LAN["内网服务器（无公网 IP）"]
        frpcPanel["frpc-panel.service<br/>只转发面板 · 接入通道（锁定）"]
        frpc["frpc.service<br/>SSH 等其它端口 · 接入通道"]
        elysian["elysian serve<br/>127.0.0.1:7778<br/>Go 单文件 + 内嵌前端 + SQLite"]
        sock["run/elysian.sock<br/>本机通道"]
        cli["elysian 命令行"]
        units["被管理的服务<br/>自有进程 · Docker · systemd"]
        onebot["LLOneBot<br/>OneBot 11 HTTP"]
    end

    browser -- "HTTPS" --> nginx
    ai -- "HTTPS（会话凭证）" --> nginx
    nginx -- "127.0.0.1:18778" --> frps
    frpcPanel -. "主动连出，建立隧道" .-> frps
    frpc -. "主动连出，建立隧道" .-> frps
    frpcPanel -- "127.0.0.1:7778" --> elysian
    cli -- "unix socket（SO_PEERCRED）" --> sock --> elysian
    elysian -- "启动 · 停止 · 监控 · 日志" --> units
    elysian -- "告警" --> onebot -- "群消息" --> qqgroup
    sentinel -- "HTTPS 健康检查" --> nginx
    sentinel -- "失联 / 恢复（SMTP）" --> mailbox
```

- **只出不进**：内网服务器不开放任何入站端口；两个 frpc 主动连到 VPS，VPS 上的转发端口只监听本机，由 nginx 对外。
- **面板自己的通道单独锁定**：`frpc-panel` 只转发面板，被标记为"接入通道"，网页和 AI 都不能停掉它。
- **本机通道**：本机的命令行走 unix socket，按进程的用户身份认证；经 TCP 来的请求一律不算本机。
- **AI 不直接碰服务器**：AI 所在的机器上运行 `elysian mcp`，经 HTTPS 调用面板接口；长期凭证只能换 1 小时的会话凭证。
- **两层告警**：服务层面的问题由面板发到 QQ 运维群；整台服务器断电、断网或隧道全断时，由 VPS 上的哨兵发邮件。

## 现状

作者自己的服务器上，Elysian 每天都在用，管理着 9 个服务：3 个 Docker 容器、3 个自有进程、3 个 systemd 单元，其中包括它自己的 frp 隧道。已完成的部分：进程托管、Docker、systemd、告警与外部哨兵、AI 接入（审批、代理、MCP、自动处置）、主机资源、界面重做。

接下来：多节点（把 VPS 也作为节点接入）、插件、内置 AI 助手。

## 文档

| 想了解 | 看这里 |
|---|---|
| 怎么安装、升级、备份、远程访问、配置告警 | [部署指南](docs/guides/deployment.md) |
| 怎么让 AI 接入 | [AI 接入指南](docs/guides/ai.md) |
| 想参与开发 | [CONTRIBUTING.md](CONTRIBUTING.md) |

## 仓库结构

```text
cmd/elysian/     唯一入口：serve、mcp、sentinel 及各个命令行子命令
internal/       后端实现
api/            openapi.yaml，接口的唯一事实来源（AI 的工具也由它生成）
web/            Vue 3 前端
deploy/         systemd 单元、frp 与哨兵的配置样例
docs/           文档
```

项目原名 Operations（命令 `ops`），2026 年 12 月改名为 Elysian。

## 许可证

[MIT](LICENSE)
