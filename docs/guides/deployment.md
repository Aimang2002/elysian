# 部署指南

| 项 | 内容 |
|---|---|
| 状态 | M1：并行实例（`~/Hearth`，`127.0.0.1:7778`）的安装、升级、回退、备份；经 nginx/frp 对外在 M3 补充 |

本页的命令由运维者（所有者）执行。实现者只产出文件和文档，不执行部署。

## 端口与目录

| 端口 | 用途 |
|---|---|
| 7777 | 旧管理器（M3 切换前不动） |
| 7778 | 新实例（并行期间），只监听本机 |
| 7790 | 开发实例（仓库里的 `.dev/`） |

| 目录或文件 | 内容 |
|---|---|
| `~/Hearth/hearth` | 二进制（前端内嵌其中，运行时不需要 Node） |
| `~/Hearth/hearth.prev` | 上一个版本，`make install` 自动保留，用于回退 |
| `~/Hearth/config.yaml` | 监听地址等配置 |
| `~/Hearth/units.d/`、`groups.d/` | 服务与分组定义（可手改） |
| `~/Hearth/data/ops.db` | 事件、任务、审计、会话、开机记录、意图 |
| `~/Hearth/run/` | 运行态（被托管进程的 pid 与启动时间，接管用） |
| `~/Hearth/logs/` | 被托管服务的日志 |

旧管理器的目录是 `~/Operations`（里面有 `manager.py`）。`make install` 会拒绝写入这样的目录。

## 首次安装

```bash
cd ~/workspace/hearth && make build          # 需要 Go 与 Node 24 + pnpm
mkdir -m 700 -p ~/Hearth
make install DEST=$HOME/Hearth            # 没有默认目录，必须显式指定
cat > ~/Hearth/config.yaml <<'EOF'
listen: 127.0.0.1:7778
EOF
HEARTH_HOME=$HOME/Hearth ~/Hearth/hearth admin init   # 交互输入管理员口令，同时生成命令行令牌
```

`make install` 只复制文件：它不启动、不停止任何进程，不碰 systemd 和 crontab。

## 启用用户单元

模板在 `deploy/hearth.service`，内容与当前的手工部署一致（`%h/Hearth`、`Restart=always`、`RestartSec=3`、`KillMode=process`、`WantedBy=default.target`）。复制（不要软链接）后启用：

```bash
mkdir -p ~/.config/systemd/user
cp deploy/hearth.service ~/.config/systemd/user/hearth.service   # 运行目录不同时改其中三处路径
systemctl --user daemon-reload
systemctl --user enable --now hearth
systemctl --user status hearth
```

- **`KillMode=process` 必须保留。** 被托管的服务虽然在独立会话里，仍在管理器的 cgroup 中；默认的 `control-group` 会让 systemd 在停止或重启 `hearth` 时杀掉所有服务（违反 ADR-0006）。
- 监听地址写在运行目录的 `config.yaml`（`listen: 127.0.0.1:7778`），也可以在单元里取消 `HEARTH_LISTEN` 那一行的注释。只监听本机。
- "频繁重启"的判定阈值默认是 10 分钟内重启 3 次，可在 `config.yaml` 里调整（`flapping: {restarts: 3, window: 10m}`；`restarts` 至少为 1，`window` 至少 1 秒）。
- 单元**永远不带 `--dev`**。`--dev` 打开模拟开机等开发用接口，只用于开发实例。
- 用户单元默认在用户登录时才启动；要让它随开机启动而不必登录，需要为该用户开启 linger（`loginctl enable-linger <用户>`，需要管理员权限，按需由所有者决定）。

## 升级

```bash
cd ~/workspace/hearth && git pull && make build
make install DEST=$HOME/Hearth      # 旧二进制保留为 hearth.prev，新二进制原子替换
systemctl --user restart hearth               # 只重启管理器；KillMode=process 下被托管的服务不中断
HEARTH_HOME=$HOME/Hearth ~/Hearth/hearth version
HEARTH_HOME=$HOME/Hearth ~/Hearth/hearth status   # 各服务的 pid 应与升级前相同，备注为 adopted
```

数据库结构在启动时自动迁移（只增不删）。升级前后对比 `hearth status` 的 pid，确认服务被重新接管而不是被重启。

## 回退

```bash
cd ~/Hearth
cp -p hearth.prev .hearth.rollback && mv -f .hearth.rollback hearth    # 原子替换回上一个版本
systemctl --user restart hearth
```

新版本若已做过数据库迁移，旧版本仍能打开（迁移只加列和表）；若某次升级的说明里写了不兼容的迁移，回退前先按"备份与恢复"恢复升级前的备份。

## 备份与恢复

需要备份的是：`config.yaml`、`units.d/`、`groups.d/`、`alerts.d/`、`notify.yaml`、`secrets.yaml`（如有）、`data/ops.db`。`run/` 和 `logs/` 不必备份。

```bash
systemctl --user stop hearth                  # 只停管理器，服务继续运行；保证 ops.db 不在写入中
tar -C ~/Hearth -czf ~/hearth-backup-$(date +%F).tar.gz config.yaml units.d groups.d data $(cd ~/Hearth && ls -d alerts.d notify.yaml secrets.yaml 2>/dev/null)
systemctl --user start hearth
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
| 程序与配置 | `~/Hearth/frp-panel/`（`frpc`、`frpc.toml`，后者权限 0600，连接凭证与主 frpc 相同） |
| systemd 用户服务 | `~/.config/systemd/user/frpc-panel.service`，退出后总是重启，开机自启 |
| 模板 | 仓库 `deploy/frp/frpc-panel.toml.example`、`deploy/frp/frpc-panel.service` |
| 状态 | `curl -s http://127.0.0.1:7401/api/status`（本机管理接口，只监听回环地址） |
| 日志 | `~/Hearth/frp-panel/frpc.log` |

**VPS 上的 nginx**

- 模板在仓库 `deploy/nginx/ops-panel.conf.example`。把其中的域名换成自己的，先用 certbot 申请证书，再重载 nginx。
- 18778 端口只允许 VPS 本机访问；防火墙对外放行 80（证书验证）和 443。

**域名可以访问之后，再改面板配置**（`config.yaml`），然后执行 `systemctl --user restart hearth`：

```yaml
listen: 127.0.0.1:7778
http:
  secure_cookies: true            # 只在 HTTPS 下发送登录 Cookie
  trusted_proxies: ["127.0.0.1/32"] # frpc 从本机连接，只采信它带来的 X-Forwarded-For
```

注意：

- 改完之后，内网的 `http://<IP>:7778` 不再可用。监听只在本机，而且浏览器不会在明文 HTTP 下发送安全 Cookie。
- 退回的方法：把这三项改回去，再重启面板。被托管的服务不受影响。

## 接入通道（登录前必读）

frpc 这样的服务是**接入通道**：面板和 SSH 都要经过它。一旦在远程把它停掉，你就再也连不进来，只能到机器前面或在内网里恢复。面板为此提供一处部署者策略（[ADR-0013](../adr/0013-access-path-and-nginx.md)、SPEC-0005 3.4），**只能在配置文件里改，没有任何 API 能改它**：

```yaml
policy:
  access_path: locked            # locked | confirm | off，默认 confirm
  access_path_recovery_timeout: 30s  # 看门狗等恢复的时间
```

| 档位 | 管理员（网页会话、本机 CLI） | 令牌、AI |
|---|---|---|
| `locked` | 拒绝一切关闭动作 | 拒绝 |
| `confirm`（默认） | 输入名称确认后可以关闭，可设"N 分钟后自动恢复" | 只有带 `access_path:close` 权限的令牌才行 |
| `off` | 与普通受保护服务相同 | 按普通权限 |

- "关闭"指停止、禁用、删除、取消纳管，以及把单元上的 `access_path` 改成 `false`。**重启在任何档位都允许**。
- 拒绝时返回 `403 forbidden`，`details.reason_code` 写明原因（`access_path_locked`、`access_path_needs_permission`）；演练（`dry_run`）给出同样的结论。
- 批量操作和整组操作会跳过接入通道单元，计划里写"跳过：接入通道"。
- 改档位要**改配置文件后重载或重启面板**（`systemctl --user reload hearth`，或重启）：`policy.access_path` 只在启动/重载时读取一次，故意不提供修改它的接口，这样远程登录者、被盗令牌或 AI 都无法先把锁解开再关闭。
- `locked` 下确实要停掉 frpc 时，只能在这台机器的本机终端里用 `systemctl --user stop <单元>`；面板只会显示"应开未开"。

**把 frpc 标成接入通道**：在单元上加两个字段，只能由管理员会话或本机 CLI 设置（令牌会得到 403）：

```yaml
spec:
  provider: systemd
  enabled: true
  access_path: true                                   # 自动包含 protected 的全部行为
  access_check: {http: "http://127.0.0.1:7400/api/status", expect: frp_all_running}
  systemd: {scope: user, unit: frpc.service}
```

`access_check` 是可选的本机 HTTP 探测：重启后除了单元回到运行，frpc 管理接口还要报告所有代理都是 `running`，才算恢复。

**看门狗重启**：重启接入通道单元是一个在服务器上原子执行的任务（停止 → 启动 → 等待恢复）。默认 30 秒内没恢复就再启动一次；仍然失败时任务标为失败、单元保持"应运行"，由 Provider 的监督继续重试。判定要连续运行满 10 秒（`providers.systemd.recovery_stable` 可调）。

**自动恢复**：`confirm` 档下停止时可选"N 分钟后自动恢复"，面板用 `systemd-run --user --on-active=<N>m --unit=ops-restore-<单元> systemctl --user start <单元>` 建一个临时定时器。**定时器由 systemd 持有，面板在这期间被关掉也照样恢复**；手动启动单元时先取消它。

**没有 API 能改档位**：有测试遍历所有路由，确认没有能改 `policy.access_path` 的接口，单元文档里写 `policy` 也是未知字段。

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

## 告警通知（M4）

告警的渠道、路由和夜间时段在 `~/Hearth/notify.yaml`（可以在"设置 → 通知渠道与路由"里改，不含任何密钥）；规则对默认值的覆盖在 `alerts.d/`。**渠道的密钥只写在服务器上的 `~/Hearth/secrets.yaml`，由所有者自己填写**，面板和接口永远只显示"已配置 / 未配置"。

1. 建文件并收紧权限（权限不是 0600 时整个文件不会被使用，设置页会提示）：

   ```bash
   install -m 600 /dev/null ~/Hearth/secrets.yaml   # 已存在就只执行 chmod 600
   ```

2. 用编辑器填写，名字与渠道的 `secret_ref` 对应（默认配置用的名字如下，用不到的删掉）：

   ```yaml
   onebot_token: <LLOneBot（或 NapCat）的 OneBot HTTP access token，没设就不填>
   bark_key: <Bark App 里的设备 key>
   serverchan_key: <Server酱 的 SendKey>
   # webhook_key: <自定义 webhook 的签名密钥>
   ```

   改完立即生效，不用重启面板。
3. 在"设置 → 通知渠道与路由"里补全渠道：QQ 渠道填 LLOneBot（或 NapCat）的 OneBot 11 HTTP 地址（例如 `http://127.0.0.1:3000`）和接收通知的**群号**（发给个人则填 QQ 号），"依赖的服务"填这个 QQ 客户端的服务 ID（没有纳管就留空）；Bark、Server酱 的地址留空即用官方服务器。"面板地址"填 `https://ops.example.com`，通知里的链接用它。
4. 每个渠道点"发送测试"，确认收到。`critical` 路由可用渠道少于两个时设置页会提示；只用 QQ 时，QQ 客户端挂掉会让面板告警发不出去，而整台服务器失联由下面的哨兵发邮件兜底。

## 主机资源（SPEC-0008）

面板自己采样这台机器的 CPU、内存、GPU、磁盘、网络、温度和电源，不需要额外安装。`config.yaml` 里可选的 `host` 一节：

```yaml
host:
  nvidia_smi: /usr/bin/nvidia-smi   # 默认从 PATH 里找；没有 NVIDIA 卡时不用填
  net_exclude: [lo, "veth*", "br-*"] # 不显示的网卡（glob），写了就替换默认的这三项
  # interval: 5s                     # 采样间隔，至少 1s
  # proc_root / sys_root / statfs_file 只给测试和开发实例指向夹具用，线上不要设
```

- NVIDIA 卡：面板常驻一个 `nvidia-smi … -lms 5000`，每 30 秒再查一次占用显存的进程；`nvidia-smi` 15 秒没有输出会被重启（退避最长 5 分钟），资源页显示"stale"。驱动坏了显示"driver_error"和错误的第一行。面板退出时它一起退出。
- 历史：每分钟一行存在 `data/ops.db` 的 `host_minutes`，保留 7 天、每小时清理，约几 MB；备份数据库时一起备份。
- 断电告警 `power_on_battery`（笔记本当服务器时）：交流电断开 30 秒后按 `critical` 通知；电量低于 20% 时再通知一次。

## 外部哨兵（VPS）

服务器整台失联时它发不出任何通知，所以由 VPS 上的 `hearth sentinel` 盯着它：每 60 秒请求一次 `https://ops.example.com/api/v1/healthz`，连续 3 次失败发"服务器失联"，之后每 30 分钟提醒一次，恢复后发"服务器已恢复"并附失联时长。它只用邮件、Bark、Server酱（不依赖这台服务器），不需要数据库，也不需要面板的任何令牌。以下命令在 **VPS** 上由所有者执行：

```bash
# 二进制就是 hearth（同一个文件），拷到 VPS
install -m 755 hearth ~/.local/bin/hearth
mkdir -p ~/.config/hearth-sentinel ~/.config/systemd/user
cp deploy/sentinel/config.yaml.example ~/.config/hearth-sentinel/config.yaml
install -m 600 /dev/null ~/.config/hearth-sentinel/secrets.yaml
# 编辑 secrets.yaml：smtp_password: <邮箱的 SMTP 密码或授权码>（用 Bark / Server酱 时另填 bark_key / serverchan_key）
# 编辑 config.yaml 的 channels：smtp_host、username、to 等，见样例里的说明
~/.local/bin/hearth sentinel --check     # 校验配置和凭证
~/.local/bin/hearth sentinel --test      # 每个渠道发一条测试消息
cp deploy/sentinel/hearth-sentinel.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now hearth-sentinel
loginctl enable-linger "$USER"        # 没有登录会话时也保持运行
journalctl --user -u hearth-sentinel -f  # 看日志
```

启动后会收到一条"哨兵已启动"（`startup_notice: false` 可关闭）。演练失联：在**服务器本机**执行 `systemctl --user stop frpc-panel` 停掉面板隧道几分钟（接入通道档位是 `locked`，面板上不能关），约 3 分钟后收到"服务器失联"，再 `systemctl --user start frpc-panel`，下一次检查成功后收到"服务器已恢复"；SSH 走主 frpc，不受影响。哨兵的状态不回写面板，"设置 → 通知渠道与路由"里的"哨兵说明"只用于记录它部署在哪里。

## 从 Operations 改名为 Hearth（SPEC-0011）

线上实例从 `~/Operations.v2` + `ops.service` 切换到 `~/Hearth` + `hearth.service` 的步骤见 [SPEC-0011](../specs/0011-rename-hearth.md) 3.2（被托管的服务不停，进程号不变；回退用 `ops.prev`）。新二进制为此保留了这些兼容：

| 旧名字 | 兼容方式 |
|---|---|
| 环境变量 `OPS_HOME`、`OPS_LISTEN`、`OPS_TOKEN`、`OPS_SERVER`、`OPS_LOG_LEVEL`、`OPS_NODE`、`OPS_RECONCILE_INTERVAL` | 没设对应的 `HEARTH_*` 时照样生效，每个旧名字第一次用到时在标准错误（服务的日志）里记一行 `deprecated environment variable`；两个都设时以 `HEARTH_*` 为准。兼容到下一个大版本 |
| 本机套接字 `run/ops.sock` | 管理器只监听 `run/hearth.sock`；命令行和 `hearth mcp --agent` 在 `run/hearth.sock` 不存在时改连 `run/ops.sock`，所以迁移中途用新旧哪个二进制都能操作还在运行的旧管理器 |
| 哨兵配置目录 `~/.config/ops-sentinel/` | `~/.config/hearth-sentinel/` 不存在时用旧目录 |
| 运行目录 `~/Operations.v2` | 迁移时留一个指向 `~/Hearth` 的符号链接，观察一周后删除 |

不改名的有：数据库文件 `data/ops.db`、服务定义里的 `apiVersion: ops/v1`、凭证前缀 `ops_pat_` / `ops_agt_` / `ops_ses_`、OpenAPI 的 `x-ops-*` 扩展、浏览器里存的设置（`ops.*`）、域名 `ops.example.com` 与 frp 代理名（见 SPEC-0011 第 3 节）。

## 迁移

从旧管理器切换到新系统的步骤见 [总体设计](../architecture/overview.md) 第 18 节。**frp 最后迁移，且全程不重启 frpc。**
