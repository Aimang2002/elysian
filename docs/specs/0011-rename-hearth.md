# SPEC-0011 改名为 Hearth：命令、运行目录、服务名一起改

| 项 | 内容 |
|---|---|
| 状态 | 已批准（2026-12-04） |
| 日期 | 2026-12-04 |
| 依据 | 所有者 2026-12-04："名字改一下，叫 operations 太难受了"；选定 **Hearth**，范围选"连命令和运行目录一起改" |

## 1. 目标

把项目名从 Operations / ops 改为 **Hearth / hearth**：仓库、Go 模块、命令、运行目录、systemd 服务、界面品牌、文档、GitHub 仓库、VPS 上的哨兵、所有者 Mac 上的 MCP 配置，全部换成新名字。

迁移期间，被托管的服务不停止，进程号不变；面板本身只停约半分钟；两个 frpc 隧道全程不断开。

## 2. 改什么

| 项 | 现在 | 改为 |
|---|---|---|
| Go 模块 | `github.com/Aimang2002/operations` | `github.com/Aimang2002/hearth` |
| 命令 | `ops`（`cmd/ops`） | `hearth`（`cmd/hearth`），例如 `hearth serve`、`hearth mcp`、`hearth status` |
| 环境变量 | `OPS_HOME`、`OPS_LISTEN`、`OPS_TOKEN`、`OPS_SERVER`、`OPS_LOG_LEVEL` 等 | `HEARTH_*`。只设了旧名字时也照样生效，并在日志里提示改名；兼容到下一个大版本 |
| 本机套接字 | `run/ops.sock` | `run/hearth.sock` |
| 运行目录 | `~/Operations.v2` | `~/Hearth`，另留一个符号链接 `~/Operations.v2 → ~/Hearth`，见 3.2 |
| systemd 服务 | `ops.service` | `hearth.service`；旧的停用并删除 |
| 界面 | 左上角"OPERATIONS"，页面标题"Operations" | "HEARTH"、"Hearth" |
| MCP 服务名 | `ops` | `hearth`，工具名不变 |
| 仓库目录（服务器） | `~/workspace/operations` | `~/workspace/hearth` |
| GitHub | `Aimang2002/operations` | `Aimang2002/hearth`（`gh repo rename`；GitHub 会把旧地址自动跳转到新地址） |
| 发布脚本 | `~/publish-operations.sh` | `~/publish-hearth.sh` |
| VPS 哨兵 | `~/.local/bin/ops`、`ops-sentinel.service`、`~/.config/ops-sentinel/` | `~/.local/bin/hearth`、`hearth-sentinel.service`、`~/.config/hearth-sentinel/` |
| 所有者的 Mac | `~/.local/bin/ops`，Claude Code 的 MCP 服务名 `ops` | `~/.local/bin/hearth`，MCP 服务名 `hearth` |
| 文档 | README、架构、规格、指南里的 Operations 和 `ops` 命令 | Hearth 和 `hearth`。已关闭的规格、ADR 和验收记录是历史，不改 |

## 3. 不改什么，为什么

| 项 | 原因 |
|---|---|
| 凭证前缀 `ops_pat_`、`ops_agt_`、`ops_ses_` | 改了会让现有的令牌和 AI 代理凭证全部失效，包括你 Mac 上正在用的那个；而且脱敏规则靠这个前缀识别凭证 |
| OpenAPI 扩展字段 `x-ops-risk`、`x-ops-permission` | 内部标记，不对用户显示；改动约 450 行，没有收益 |
| 浏览器里存的设置（`ops.hostRate` 等） | 改了会把每个浏览器的偏好重置 |
| 域名 `ops.example.com`、frp 代理名 `ops-panel-v2` | 改域名要动 DNS、证书和 VPS 上的 nginx，不在这次范围内 |
| 数据库文件 `data/ops.db`、服务定义里的 `apiVersion: ops/v1` | 已经存下来的数据格式；改了要做数据迁移，用户也看不到（实现时补充，2026-12-04 架构师确认） |
| `frpc.service`、`frpc-panel.service` 的名字 | 它们是接入通道，名字里本来就没有 ops；只改它们文件里的路径 |

### 3.1 代码

- 一次性机械替换，加上人工检查：模块路径、`cmd/ops` 改为 `cmd/hearth`、环境变量（带旧名兜底）、套接字名、界面文字、OpenAPI 的 `info.title`、MCP 服务名、文档。
- 新增测试：只设 `OPS_HOME` 时仍然生效；两个都设时以 `HEARTH_HOME` 为准。
- `make check` 依次运行三次都通过；在开发实例上做一次 3.2 的完整演练。

### 3.2 线上迁移步骤（服务器）

1. 编译新版本，备份数据和配置。
2. 停面板（`systemctl --user stop ops`）。被托管的服务不受影响（KillMode=process）。
3. `mv ~/Operations.v2 ~/Hearth`，然后 `ln -s ~/Hearth ~/Operations.v2`。所以就算漏改了哪个旧路径，也照样能用。
4. 把 `frpc.service` 和 `frpc-panel.service` 里的路径改成 `%h/Hearth/...`，然后 `systemctl --user daemon-reload`。**不重启 frpc**：它们正在运行，挪目录不影响正在运行的进程，下次重启时会用新路径。
5. 写好 `hearth.service`（`HEARTH_HOME=%h/Hearth`），然后 `disable ops.service`、`enable --now hearth.service`，再删掉 `ops.service`。
6. 核对：9 个服务的进程号不变；`https://ops.example.com/api/v1/healthz` 正常；新套接字可用；日志没有错误。
7. 回退方案：任何一步出问题，就停 `hearth.service`、删掉符号链接、把目录挪回去，再启动 `ops.service`（备份的二进制是 `ops.prev`）。

符号链接 `~/Operations.v2` 先保留，观察一周没问题后再删。

### 3.3 其它机器

- **VPS**：上传 `hearth` 二进制，把配置目录挪到 `~/.config/hearth-sentinel/`，写好 `hearth-sentinel.service` 并启用，然后停用并删除 `ops-sentinel.service`。会发一封"哨兵已启动"邮件，可以用来确认。
- **你的 Mac**：把 `~/.local/bin/ops` 换成 `hearth`，删掉 MCP 服务 `ops`，再以 `hearth` 的名字重新注册，参数不变。这一步会改你 Claude Code 的配置，所以由你来执行，我给出命令。

## 4. 验收标准

- [ ] 仓库里除了第 3 节列出的保留项和历史文档，不再出现 `operations`、`Operations`、命令 `ops`（用脚本检查）。
- [ ] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。
- [ ] 开发实例上完整演练 3.2，演示服务的进程号不变。
- [ ] 线上迁移后：9 个服务的进程号不变；两个 frpc 全程没有重启；面板经域名访问正常；本机套接字是 `run/hearth.sock`。
- [ ] VPS 哨兵以新名字运行，发出"哨兵已启动"。
- [ ] Mac 上的 `hearth mcp` 能连上面板（握手、列出工具）。
- [ ] GitHub 仓库改名为 `Aimang2002/hearth`，发布脚本改名并试跑通过。

## 5. 风险

| 风险 | 应对 |
|---|---|
| 漏改某个旧路径，导致服务起不来 | 符号链接兜底；先在开发实例上完整演练 |
| frpc 意外重启时找不到文件，接入通道断开 | 先改 unit 文件，再 daemon-reload；符号链接也能兜住旧路径 |
| 改模块路径影响面大 | 机械替换后编译和测试会把漏改的地方全部报出来 |
| 已经写在文档和记录里的旧名字 | 已关闭的规格和验收记录是历史，保持原样；README 加一句"原名 Operations" |
