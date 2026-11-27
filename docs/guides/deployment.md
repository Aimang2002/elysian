# 部署指南

| 项 | 内容 |
|---|---|
| 状态 | M1：并行实例（`~/Operations.v2`，`127.0.0.1:7778`）的安装、升级、回退、备份；经 nginx/frp 对外在 M3 补充 |

本页的命令由运维者（所有者）执行。实现者只产出文件和文档，不执行部署。

## 端口与目录

| 端口 | 用途 |
|---|---|
| 7777 | 旧管理器（M3 切换前不动） |
| 7778 | 新实例（并行期间），只监听本机 |
| 7790 | 开发实例（仓库里的 `.dev/`） |

| 目录或文件 | 内容 |
|---|---|
| `~/Operations.v2/ops` | 二进制（前端内嵌其中，运行时不需要 Node） |
| `~/Operations.v2/ops.prev` | 上一个版本，`make install` 自动保留，用于回退 |
| `~/Operations.v2/config.yaml` | 监听地址等配置 |
| `~/Operations.v2/units.d/`、`groups.d/` | 服务与分组定义（可手改） |
| `~/Operations.v2/data/ops.db` | 事件、任务、审计、会话、开机记录、意图 |
| `~/Operations.v2/run/` | 运行态（被托管进程的 pid 与启动时间，接管用） |
| `~/Operations.v2/logs/` | 被托管服务的日志 |

旧管理器的目录是 `~/Operations`（里面有 `manager.py`）。`make install` 会拒绝写入这样的目录。

## 首次安装

```bash
cd ~/workspace/operations && make build          # 需要 Go 与 Node 24 + pnpm
mkdir -m 700 -p ~/Operations.v2
make install DEST=$HOME/Operations.v2            # 没有默认目录，必须显式指定
cat > ~/Operations.v2/config.yaml <<'EOF'
listen: 127.0.0.1:7778
EOF
OPS_HOME=$HOME/Operations.v2 ~/Operations.v2/ops admin init   # 交互输入管理员口令，同时生成命令行令牌
```

`make install` 只复制文件：它不启动、不停止任何进程，不碰 systemd 和 crontab。

## 启用用户单元

模板在 `deploy/ops.service`，内容与当前的手工部署一致（`%h/Operations.v2`、`Restart=always`、`RestartSec=3`、`KillMode=process`、`WantedBy=default.target`）。复制（不要软链接）后启用：

```bash
mkdir -p ~/.config/systemd/user
cp deploy/ops.service ~/.config/systemd/user/ops.service   # 运行目录不同时改其中三处路径
systemctl --user daemon-reload
systemctl --user enable --now ops
systemctl --user status ops
```

- **`KillMode=process` 必须保留。** 被托管的服务虽然在独立会话里，仍在管理器的 cgroup 中；默认的 `control-group` 会让 systemd 在停止或重启 `ops` 时杀掉所有服务（违反 ADR-0006）。
- 监听地址写在运行目录的 `config.yaml`（`listen: 127.0.0.1:7778`），也可以在单元里取消 `OPS_LISTEN` 那一行的注释。只监听本机。
- "频繁重启"的判定阈值默认是 10 分钟内重启 3 次，可在 `config.yaml` 里调整（`flapping: {restarts: 3, window: 10m}`；`restarts` 至少为 1，`window` 至少 1 秒）。
- 单元**永远不带 `--dev`**。`--dev` 打开模拟开机等开发用接口，只用于开发实例。
- 用户单元默认在用户登录时才启动；要让它随开机启动而不必登录，需要为该用户开启 linger（`loginctl enable-linger <用户>`，需要管理员权限，按需由所有者决定）。

## 升级

```bash
cd ~/workspace/operations && git pull && make build
make install DEST=$HOME/Operations.v2      # 旧二进制保留为 ops.prev，新二进制原子替换
systemctl --user restart ops               # 只重启管理器；KillMode=process 下被托管的服务不中断
OPS_HOME=$HOME/Operations.v2 ~/Operations.v2/ops version
OPS_HOME=$HOME/Operations.v2 ~/Operations.v2/ops status   # 各服务的 pid 应与升级前相同，备注为 adopted
```

数据库结构在启动时自动迁移（只增不删）。升级前后对比 `ops status` 的 pid，确认服务被重新接管而不是被重启。

## 回退

```bash
cd ~/Operations.v2
cp -p ops.prev .ops.rollback && mv -f .ops.rollback ops    # 原子替换回上一个版本
systemctl --user restart ops
```

新版本若已做过数据库迁移，旧版本仍能打开（迁移只加列和表）；若某次升级的说明里写了不兼容的迁移，回退前先按"备份与恢复"恢复升级前的备份。

## 备份与恢复

需要备份的是：`config.yaml`、`units.d/`、`groups.d/`、`secrets.yaml`（如有）、`data/ops.db`。`run/` 和 `logs/` 不必备份。

```bash
systemctl --user stop ops                  # 只停管理器，服务继续运行；保证 ops.db 不在写入中
tar -C ~/Operations.v2 -czf ~/ops-backup-$(date +%F).tar.gz config.yaml units.d groups.d data $( [ -f ~/Operations.v2/secrets.yaml ] && echo secrets.yaml )
systemctl --user start ops
```

恢复：停管理器 → 解包覆盖上述文件 → 启动管理器。恢复后各服务按 `units.d/` 和保存的意图重新接管，不会被重启。

## 经 SSH 隧道访问

并行期间面板只监听本机，从自己的电脑通过 SSH 端口转发访问：

```bash
ssh -L 7778:127.0.0.1:7778 <用户>@<服务器>      # 然后打开 http://127.0.0.1:7778
```

## 经域名访问（frp + VPS 上的 nginx）

约定见 [ADR-0013](../adr/0013-access-path-and-nginx.md)。链路如下：

浏览器 →（HTTPS）→ VPS 上的 nginx → VPS `127.0.0.1:18778` → frps → **面板专用 frpc** → 服务器 `127.0.0.1:7778`

**面板专用 frpc**

它与承载 SSH 的主 frpc 分开运行，所以增改面板隧道时不会重启主 frpc，SSH 不会断。

| 项 | 位置 |
|---|---|
| 程序与配置 | `~/Operations.v2/frp-panel/`（`frpc`、`frpc.toml`，后者权限 0600，连接凭证与主 frpc 相同） |
| systemd 用户服务 | `~/.config/systemd/user/frpc-panel.service`，退出后总是重启，开机自启 |
| 模板 | 仓库 `deploy/frp/frpc-panel.toml.example`、`deploy/frp/frpc-panel.service` |
| 状态 | `curl -s http://127.0.0.1:7401/api/status`（本机管理接口，只监听回环地址） |
| 日志 | `~/Operations.v2/frp-panel/frpc.log` |

**VPS 上的 nginx**

- 模板在仓库 `deploy/nginx/ops-panel.conf.example`。把其中的域名换成自己的，先用 certbot 申请证书，再重载 nginx。
- 18778 端口只允许 VPS 本机访问；防火墙对外放行 80（证书验证）和 443。

**域名可以访问之后，再改面板配置**（`config.yaml`），然后执行 `systemctl --user restart ops`：

```yaml
listen: 127.0.0.1:7778
http:
  secure_cookies: true            # 只在 HTTPS 下发送登录 Cookie
  trusted_proxies: ["127.0.0.1/32"] # frpc 从本机连接，只采信它带来的 X-Forwarded-For
```

注意：

- 改完之后，内网的 `http://<IP>:7778` 不再可用。监听只在本机，而且浏览器不会在明文 HTTP 下发送安全 Cookie。
- 退回的方法：把这三项改回去，再重启面板。被托管的服务不受影响。

## Docker（M2）

- 面板经 unix socket 直接调 Docker Engine API。能访问 `docker.sock` 的程序等价于 root（可以创建带宿主机挂载的容器），所以运行面板的用户本来就在 `docker` 组里这一点要清楚：面板自己的能力边界靠代码白名单限制（只能列出、查看、启停、重启、改重启策略、读日志与资源、监听事件），没有创建、删除、执行命令、挂载的代码路径。
- 配置项（`config.yaml`）：

  ```yaml
  providers:
    docker:
      enabled: true                    # 默认开启；关闭后 docker 服务显示为来源不可用
      socket: /var/run/docker.sock     # 只支持 unix socket
      timeout: 10s                     # 每次调用的超时
      discover_interval: 60s           # 收件箱兜底的重新发现间隔（容器事件会立即触发）
  ```

- docker Provider 启用后立即连接并订阅事件（即使还没有 docker 服务），用于"未纳管"收件箱；没有 Docker 的主机上请把 `enabled` 设为 `false`，否则收件箱会一直显示"Docker 不可用"（日志里只在第一次失败时警告）。

- 面板要求守护进程支持 Engine API `v1.44`（当前服务器：1.40–1.54）。不支持时 docker 服务显示"Docker 不可用"及原因，进程类服务不受影响。
- 读容器日志属于只读操作（R0），日志里可能有隐私内容（例如聊天消息）；脱敏在 M5。

## 迁移

从旧管理器切换到新系统的步骤见 [总体设计](../architecture/overview.md) 第 18 节。**frp 最后迁移，且全程不重启 frpc。**
