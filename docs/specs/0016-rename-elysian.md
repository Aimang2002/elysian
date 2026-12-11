# SPEC-0016 改名为 Elysian：命令、运行目录、服务名一起改

| 项 | 内容 |
|---|---|
| 状态 | 已完成（2026-12-11 上线；Mac 上的 MCP 重新注册由所有者执行） |
| 日期 | 2026-12-11 |
| 依据 | 所有者 2026-12-11："我想换个名字，想叫Elysian"；范围选"全部改"。做法沿用 [SPEC-0011](0011-rename-hearth.md)（上一次改名） |

## 1. 目标

把项目名从 Hearth / hearth 改为 **Elysian / elysian**。仓库、Go 模块、命令、运行目录、systemd 服务、界面品牌、文档、GitHub 仓库、VPS 上的哨兵、所有者 Mac 上的 MCP 配置，全部换成新名字。

迁移期间，被托管的服务不停止，进程号不变。面板本身只停约半分钟，两个 frpc 隧道全程不断开。

## 2. 改什么

| 项 | 现在 | 改为 |
|---|---|---|
| Go 模块 | `github.com/Aimang2002/hearth` | `github.com/Aimang2002/elysian` |
| 命令 | `hearth`（`cmd/hearth`） | `elysian`（`cmd/elysian`），例如 `elysian serve`、`elysian mcp`、`elysian status` |
| 环境变量 | `HEARTH_*`（还兼容更早的 `OPS_*`） | `ELYSIAN_*`。只设了 `HEARTH_*` 或 `OPS_*` 时照样生效，并在日志里提示改名；同时设了多个时以 `ELYSIAN_*` 为准。进程单元继承环境时，这三种前缀都会去掉 |
| 本机套接字 | `run/hearth.sock` | `run/elysian.sock` |
| 运行目录 | `~/Hearth` | `~/Elysian`，另留符号链接 `~/Hearth → ~/Elysian`，见 3.2 |
| systemd 服务 | `hearth.service` | `elysian.service`；旧的停用并删除 |
| 界面 | 左上角"HEARTH"、右下角版本号、页面标题"Hearth" | "ELYSIAN"、"Elysian" |
| 通知 | 标题和分组里的"Hearth"，邮件握手名 `hearth-sentinel` | "Elysian"、`elysian-sentinel` |
| MCP 服务名 | `hearth` | `elysian`，工具名不变 |
| 仓库目录（服务器） | `~/workspace/hearth` | `~/workspace/elysian` |
| GitHub | `Aimang2002/hearth` | `Aimang2002/elysian`（`gh repo rename`；GitHub 会把旧地址自动跳到新地址） |
| 发布脚本 | `~/publish-hearth.sh` | `~/publish-elysian.sh` |
| VPS 哨兵 | `~/.local/bin/hearth`、`hearth-sentinel.service`、`~/.config/hearth-sentinel/` | `~/.local/bin/elysian`、`elysian-sentinel.service`、`~/.config/elysian-sentinel/` |
| 所有者的 Mac | `~/.local/bin/hearth`，Claude Code 的 MCP 服务名 `hearth` | `~/.local/bin/elysian`，MCP 服务名 `elysian` |
| 文档 | README、架构、指南里的 Hearth 和 `hearth` 命令 | Elysian 和 `elysian`。已关闭的规格、ADR 和验收记录是历史，不改；README 加一句"曾用名 Hearth、Operations" |

## 3. 不改什么，为什么

| 项 | 原因 |
|---|---|
| 凭证前缀 `ops_pat_`、`ops_agt_`、`ops_ses_` | 改了会让现有令牌和 AI 代理凭证全部失效，脱敏规则也靠这个前缀识别凭证 |
| OpenAPI 扩展字段 `x-ops-*`、浏览器里存的设置 `ops.*` | 内部标记 / 改了会重置每个浏览器的偏好 |
| 域名 `ops.example.com`、frp 代理名 `ops-panel-v2` | 改域名要动 DNS 和证书，不在这次范围 |
| 数据库文件 `data/ops.db`、服务定义里的 `apiVersion: ops/v1` | 已存下的数据格式，改了要做数据迁移，用户也看不到 |
| Mac 上的凭证文件 `~/.config/ops/agent` | 只是一个文件路径，挪了没有收益 |
| `frpc.service`、`frpc-panel.service` 的名字 | 名字里本来就没有 hearth；只改 `frpc-panel.service` 文件里的路径（见 3.2 第 4 步） |

### 3.1 代码

- 一次性机械替换（`hearth→elysian`、`Hearth→Elysian`、`HEARTH→ELYSIAN`），再人工检查；`cmd/hearth` 改为 `cmd/elysian`。
- 环境变量兜底链：`ELYSIAN_*` → `HEARTH_*` → `OPS_*`。新增测试：只设 `HEARTH_HOME` 时仍然生效；同时设时以 `ELYSIAN_HOME` 为准。
- `make check` 通过；用开发实例演练一遍 3.2。

### 3.2 线上迁移步骤（服务器）

1. 编译新版本，备份数据和配置。
2. 停面板（`systemctl --user stop hearth`）。被托管的服务不受影响（`KillMode=process`，ADR-0006）。
3. `mv ~/Hearth ~/Elysian`，然后 `ln -s ~/Elysian ~/Hearth`。这样就算漏改了哪个旧路径，也照样能用。
4. 把 `frpc-panel.service` 里的路径从 `%h/Hearth/...` 改成 `%h/Elysian/...`，然后 `systemctl --user daemon-reload`。**不重启 frpc**：挪目录不影响正在运行的进程，下次重启时才用新路径；符号链接也兜着旧路径。`frpc.service` 用的是 `~/Operations.v2/frp`（指向同一目录的旧符号链接），不动。
5. 写好 `elysian.service`（`ELYSIAN_HOME=%h/Elysian`，其余同现在的 `hearth.service`），然后 `disable hearth.service`、`enable --now elysian.service`，再删掉 `hearth.service`。
6. 核对：18 个服务的进程号不变；两个 frpc 进程号不变；`/healthz` 正常；新套接字可用；日志没有错误。
7. 回退：任何一步出问题，就停 `elysian.service`，删掉符号链接，把目录挪回去，再启动 `hearth.service`（旧二进制留作 `hearth.prev`）。

符号链接 `~/Hearth` 先保留，观察一周没问题再删（更早的 `~/Operations.v2` 链接一起处理）。

### 3.3 其它机器

- **VPS**：上传 `elysian` 二进制，把配置目录挪到 `~/.config/elysian-sentinel/`，写好 `elysian-sentinel.service` 并启用，然后停用并删除 `hearth-sentinel.service`。会发一封"哨兵已启动"邮件，可以用来确认。
- **你的 Mac**：把 `~/.local/bin/hearth` 换成 `elysian`，删掉 MCP 服务 `hearth`，再以 `elysian` 的名字重新注册，参数不变。这一步会改你 Claude Code 的配置，由你执行，我给出命令。

## 4. 验收标准

- [ ] 仓库里除了第 3 节的保留项和历史文档，不再出现 `hearth`、`Hearth`、`HEARTH`（用脚本检查；兜底读取 `HEARTH_*` 的代码和测试除外）。
- [ ] `make check` 通过。
- [ ] 线上迁移后：18 个服务的进程号不变；两个 frpc 全程没有重启；面板经域名访问正常，右下角显示 `ELYSIAN · 版本号`；本机套接字是 `run/elysian.sock`。
- [ ] VPS 哨兵以新名字运行，发出"哨兵已启动"。
- [ ] Mac 上的 `elysian mcp` 能连上面板（握手、列出工具）。
- [ ] GitHub 仓库改名为 `Aimang2002/elysian`，发布脚本改名并试跑通过。

## 5. 风险

| 风险 | 应对 |
|---|---|
| 漏改某个旧路径，导致服务起不来 | 符号链接兜底；先在开发实例上演练 |
| frpc 意外重启时找不到文件 | 先改 unit 文件再 daemon-reload；符号链接也兜着旧路径 |
| 改模块路径影响面大 | 编译和测试会报出所有漏改 |
| 会话里的 MCP 工具名会变（`mcp__hearth__*` → `mcp__elysian__*`） | Mac 上重新注册后重开 Claude Code 会话即可 |

## 6. 验收记录（2026-12-11）

- 代码：提交 1f60b79。Go 测试、前端 304 个测试、类型检查、代码规范检查、改名检查都通过。`make check` 里的漏洞扫描没通过：Go 1.27.4 标准库有 4 个新公告，要升级到 1.27.5；改名前的代码也一样报，与本规格无关。
- 没有用开发实例演练 3.2：新程序启动时会自动对齐真实服务的状态，用真实数据演练有误操作的风险。改为由迁移脚本兜底：任何一步检查失败就自动回退。
- 服务器迁移：备份 `~/Elysian/backup-rename-20261211-1107`。两个 frpc 和 18 个服务的进程号不变；`elysian.service` 在运行，`hearth.service` 已删除；`frpc-panel.service` 改成新路径，没有重启；本机套接字是 `run/elysian.sock`；`~/Hearth → ~/Elysian` 符号链接保留一周。
- 经域名访问：页面标题"Elysian"，左上角"ELYSIAN"，右下角"ELYSIAN · 1f60b79"。
- VPS 哨兵：`elysian-sentinel.service` 在运行，发出了"🔔 哨兵已启动"；旧的服务文件和二进制已删除。
- GitHub：仓库改名为 `Aimang2002/elysian`；发布脚本改为 `~/publish-elysian.sh`，试跑推送成功。
- Mac：`~/.local/bin/elysian` 已就位，用它做 MCP 握手，服务名 `elysian`，能列出工具。在 Claude Code 里重新注册由所有者执行。

## 补充：界面里的乐土意味（2026-12-11）

所有者希望界面融合名字背后的意境，只做氛围，不用任何游戏角色、图像、台词或音乐。所有者选定：

- 总览状态卡的小标签由旧名 `OPS · …` 改为 `REALM · SERENE` / `REALM · ATTENTION` / `REALM · DEGRADED`；大字照旧写清服务数量和状态。
- 背景光晕改为低饱和的玫瑰粉和香槟金（所有者："高级粉，类似黑金那种设计哲学"），只改颜色，不改形状和动效；主色不变。
- 右下角版本号悬停时展开一句原创短句「此处即是乐土」。
- 登录页保持"登录控制台"。
