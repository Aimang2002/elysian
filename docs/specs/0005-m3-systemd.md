# SPEC-0005 M3：systemd 接入、跨范围依赖、接入通道、权限地基，切换并下线旧管理器

| 项 | 内容 |
|---|---|
| 状态 | 实现中（A1 已验收，A2、A3、A4 已实现，待浏览器验收；2026-11-27 批准） |
| 日期 | 2026-11-27 |
| 里程碑 | M3 |
| 依据 | [总体设计](../architecture/overview.md) 6.4、7.1–7.4、13.3–13.4、第 18–19 节；[AI 接入与安全](../architecture/ai-access.md)；[ADR-0013](../adr/0013-access-path-and-nginx.md)（接入通道）；[ADR-0014](../adr/0014-fine-grained-permissions.md)（细粒度权限）；[ADR-0015](../adr/0015-systemd-dbus.md)（本规格新提，systemd 对接方式）；ADR-0004、ADR-0006、ADR-0010、ADR-0011；SPEC-0003 |

---

## 1. 目标

M3 完成后：

1. **systemd 服务出现在同一个面板里**。用户级服务（例如 `bticket-monitor`）可以纳管、看状态、看日志、启停、改开机自启；系统级服务能纳管观测，但只读。"系统服务"板块自动出现。
2. **依赖跨出本次操作的范围**：
   - 启动一个服务时，没在运行的依赖会被一起拉起（在计划里列出，可以取消）；
   - 停止一个被依赖的服务时，会提示受影响的服务；
   - 自动修复会等依赖就绪，不会抢先拉起。
3. **frp 成为接入通道**（ADR-0013）：
   - 由 systemd 用户服务守护；
   - 重启带看门狗；
   - 本部署设为 `locked`，任何人都无法在远程把它关掉。
4. **权限有了地基**（ADR-0014）：
   - 令牌按"权限 × 资源范围"授权，强制过期，密钥带前缀；
   - 每个接口都标明所需权限；
   - 本机命令行改走 unix 套接字，按操作系统用户认证。
5. **旧管理器下线**：
   - frp 切到新系统，旧管理器的 cron 看门狗和 `manager.py` 停用（保留备份）；
   - 旧面板的 frp 代理与 VPS 站点移除；
   - 之后服务器上只剩一套管理系统。

## 2. 范围

### 包含

**A 部分（实现，在开发环境完成，不碰真实服务）**

| 包 | 内容 |
|---|---|
| A1 | systemd Provider（ADR-0015）：观测、推送、启停与重启、开机自启、日志、资源、发现与纳管；系统级只读；伪造的 systemd（`cmd/fake-systemd`）；界面上的"系统服务"板块与详情卡片 |
| A2 | 跨范围依赖：启动时带上依赖、停止时提示依赖方、自动修复遵守依赖；跨 Provider 依赖 |
| A3 | 权限地基（ADR-0014 的 M3 部分）、本机 unix 套接字通道、令牌创建页 |
| A4 | 接入通道（ADR-0013 的 M3 部分）：`access_path` 属性、`policy.access_path` 三档、看门狗重启、自动恢复定时器、"接入通道"板块 |

**B 部分（上线与切换，每一步都要所有者点头）**

| 步 | 内容 |
|---|---|
| B1 | 升级 7778 实例，纳管 `bticket-monitor` |
| B2 | 纳管 `frpc-panel`，标为接入通道；配置 `policy.access_path: locked` |
| B3 | 主 frpc 切到 systemd 用户服务 `frpc.service`，同时去掉旧面板的 `ops-panel` 代理；停用旧管理器的 cron 和 `manager.py` |
| B4 | 纳管 `frpc.service`，标为接入通道；所有者在 VPS 上运行脚本，移除旧面板站点（7777） |
| B5 | 验收记录，关闭规格 |

### 不包含

| 内容 | 处理 |
|---|---|
| 在面板里新建或编辑 systemd 单元文件 | 不做。M3 只纳管已有单元；新建服务仍用 process Provider |
| 系统级单元的控制（需要 root 或 polkit 授权） | 只读。将来如有需要另写规格 |
| `.timer`、`.socket` 等非 service 单元 | 不发现、不纳管 |
| 审批流、条件（预算、冷却、时段等）、`agent` 主体与会话凭证、`/policy/explain`、MCP | M5（ADR-0014 第 6 节） |
| 告警与通知、运行手册即时授权 | M4 |
| 面板自己（`ops.service`）出现在面板里 | 不做。面板不能管理自己，发现时排除 |
| 沿用 7777 端口 | 不做（见第 7 节问题 2）。对外已经走域名，端口不再重要 |

## 3. 设计

### 3.1 A1：systemd Provider

对接方式见 ADR-0015：

- 状态、控制、推送都经 D-Bus（`github.com/godbus/dbus/v5`）；
- 日志用 `journalctl` 子进程读取 JSON 输出；
- 资源从 cgroup v2 文件读取。

**Spec**（沿用总体设计 5.2）：

```yaml
spec:
  provider: systemd
  enabled: true
  systemd: { scope: user, unit: bticket-monitor.service }   # 纳管后不可改
```

- `scope` 取 `user` 或 `system`；`unit` 必须以 `.service` 结尾，不能是模板单元（`foo@.service`）。
- 通用字段（`depends_on`、`health`、`protected`、`access_path`、`auto_repair`）照常可用。`auto_repair` 默认关闭，因为 systemd 有自己的 `Restart=`（总体设计 7.1）。

**观测**：

- 读取 `ActiveState`、`SubState`、`Result`、`MainPID`、`ExecMainStartTimestamp`、`ExecMainStatus`、`NRestarts`、`UnitFileState`、`FragmentPath`、`ControlGroup`。
- 映射到核心的阶段：

| systemd | 阶段 |
|---|---|
| `active` / `running` | running |
| `activating` / `reloading` | starting |
| `deactivating` | stopping |
| `inactive` 且 `Result=success` | stopped |
| `inactive` 且 `Result≠success`，或 `failed` | failed（`ExecMainStatus` 作为退出码） |
| 单元不存在（`LoadState=not-found`） | unknown，原因码 `unit_not_found`（与 Docker 的 `container_not_found` 同样处理） |

**推送**：

- 订阅每个已纳管单元对象的 `PropertiesChanged` 信号，以及 Manager 的 `UnitNew` / `UnitRemoved` 信号；
- 总线断开时，相关单元标为 `unknown`，原因 `provider_unavailable`；
- 重连后做一次全量观测。

**控制**（只限 `scope: user`）：

| 动作 | D-Bus 调用 |
|---|---|
| 启动 | `StartUnit(name, "replace")` |
| 停止 | `StopUnit(name, "replace")` |
| 重启 | `RestartUnit(name, "replace")`（实现 `Restarter`） |
| 开机自启 | `EnableUnitFiles` / `DisableUnitFiles`，然后 `Reload`（实现 `BootToggler`） |

- 每个调用都等对应的 job 完成（订阅 `JobRemoved`，带超时），以 job 的结果作为成败。
- **可调用的方法有白名单**（ADR-0015），测试证明不会调用白名单之外的方法。

**系统级**：

- 只观测、读日志和资源。
- `CapabilityLimiter` 收回启动、停止、重启、开机自启四项能力，界面自动不显示这些按钮。

**日志**：

- 命令是 `journalctl [--user] -u <unit> -o json --no-pager`，支持行数与时间范围，跟随时加 `-f`；
- 解析 `MESSAGE`、`__REALTIME_TIMESTAMP`、`PRIORITY`；`PRIORITY` ≤ 3 的行标为错误流；
- 读不到时（例如系统级日志没有权限），返回 `logs_unavailable` 并说明原因，不报 500。

**资源**：

- 从 `ControlGroup` 定位 `/sys/fs/cgroup/<路径>`，读 `cpu.stat`（`usage_usec`）、`memory.current`、`cgroup.procs`（数进程个数）；
- 接入现有的采样器，所以迷你曲线和详情图表自动可用。

**发现与纳管**：

- 发现范围是用户级 service 单元，而且单元文件在 `~/.config/systemd/user/` 下（用户自己写的）。系统自带的 `dbus`、`gnome-*`、`evolution-*` 等不出现。
- **排除面板自己**：从 `/proc/self/cgroup` 得出自己所在的单元（`ops.service`），永不发现、不可纳管。手写的 Spec 指向它时，校验失败。
- 系统级单元不自动发现；可以在"新建服务 → 纳管已有 systemd 服务"里手动填写，纳管后为只读。
- 收件箱的列为：单元名、作用域、状态、开机自启、`Restart=` 策略、执行命令（截断显示）。
- 纳管时，按当前的 `UnitFileState` 预选开机自启，并写明"不会修改单元"。纳管既不启动也不停止单元，也不改单元文件。

**开机**：

- 用户级单元由 systemd 自己在开机时拉起。面板的 `boot.start` 见到已在运行，就按"已在运行"跳过，和 Docker 的处理一致。
- 没起来的，由 `boot.start` 补启动。

**展示**：

- `/providers` 的 `display`：`SYSD` / `系统服务` / `systemd` / 30；
- 详情页的来源卡片显示：作用域、单元文件路径、`ExecStart`、`Restart=`、`NRestarts`、`UnitFileState`。

**伪造的 systemd**（`cmd/fake-systemd`），用法与 `fake-docker` 相同：

- 在私有 D-Bus 总线上实现 Manager 和 Unit 接口中我们用到的部分，外加一个控制命令；
- 控制命令可以创建、删除单元，切换状态，制造失败、反复重启、总线断开，改开机自启；
- 日志用一个可替换的 `journalctl` 假实现。
- 开发实例和测试都用它。

**实现时的澄清（A1）**：

- 原因码：总线不可用时状态为 `provider_unavailable: true`，`reason_code` 为 `systemd_unavailable`（参数 `scope`、`cause`、`detail`），与 docker 的 `docker_unavailable` 对应；`unit_not_found` 带 `scope`、`unit`。
- `activating` 且子状态为 `auto-restart`（systemd 按 `Restart=` 等待再拉起）映射为"等待重试"（backoff），与 Docker 的 `restarting` 一致；其余 `activating` 仍是"启动中"。
- 系统总线不调用 `Subscribe`（不在 ADR-0015 给系统总线的白名单里），而 systemd 只对订阅者发信号，所以系统级单元另外每 10 秒观测一次；推送的 1 秒要求针对用户级单元。
- 按信号重读单元时先用 `GetUnit`，不加载单元；面板自己 `LoadUnit` 引起的 `UnitNew` / `UnitRemoved`（以及 systemd 随后卸载它）不算变化，避免"加载—卸载"循环。
- "API 返回能力不足"：对单个服务请求 Provider 不提供的动作（按 `core.UnitCapabilities` 判断，与 Provider 类型无关），任务引擎在提交时返回 `501 unsupported`（`details.capability`），不生成任务。
- 日志行的"错误流"是 `LogLine.error`；读不到日志的新错误码是 `logs_unavailable`（503，`details.cause`：`journalctl_missing`、`journalctl_failed`、`permission_denied`）。Provider 支持行数与起始时间（`LogQuery.Since`），`GET /units/{id}/logs` 目前只暴露行数，没有新增时间参数。
- 模板单元与面板自己的单元各有字段错误代码：`template_unit`、`self_unit`。
- 配置：`providers.systemd.user_bus`、`system_bus`、`journalctl`、`cgroup_root`、`timeout`。
- `scope`、`unit` 的"纳管后不可改"与 docker 的容器名相同，由表单（`x-ops-immutable`）保证，服务端不另做检查。
- 详情卡片与收件箱显示 `ExecStart`（规格要求）：这是 `attributes` "不含命令行"规则唯一写明的例外（`exec_start`，第一条命令，最多 512 个字符），它来自所有者自己写的单元文件；环境变量从不读取。

### 3.2 A2：跨范围依赖

现状（总体设计 7.3、7.4）：只在本次 Job 的范围内排序；范围外的依赖既不启动也不等待；`boot.start` 结束后的自动修复不看依赖。

**启动时带上依赖**：

- 启动类请求（单个、批量、整组）增加参数 `with_dependencies`，界面默认勾选，API 默认为 `false`，保持兼容。
- 勾选时，计划把目标的依赖闭包里所有"未在运行"的 Unit 加入本次范围，按拓扑分层；`condition: healthy` 照常等待。
- 演练（`dry_run`）的计划里，被带上的 Unit 单独标注"因依赖加入"。
- 被带上的 Unit 同样经过策略层：没有权限的依赖使整个计划被拒绝，并写明是哪一个。
- 不勾选时行为不变，但计划会给出警告："依赖 X 未在运行"。

**停止时提示依赖方**：

- 停止类请求的计划会列出所有正在运行、且依赖目标的 Unit（含间接依赖），给出警告。
- 增加参数 `with_dependents`（默认 `false`）：勾选后这些依赖方一起停止，按反向拓扑。

**自动修复遵守依赖**：

- 调和器为某个 Unit 发起修复前，先检查它的直接依赖：依赖未运行，或者 `condition: healthy` 时依赖未健康，就不提交，Unit 的状态注明"等待依赖 X"；依赖就绪后的下一次核对再发起。
- 依赖本身也处于漂移状态并允许自动修复时，按拓扑顺序处理。
- 这样也补上了总体设计 7.4 的已知限制：`boot.start` 之后的修复同样遵守依赖。

**跨 Provider**：`depends_on` 可以用完整 ID 指向别的 Provider 的 Unit（例如 process 依赖 docker 容器）。现有的环检测、拓扑排序和上面的规则都适用；保存时检查目标存在。

**实现时的澄清（A2）**：

- 计划步骤的 `added`（`dependency` / `dependent`）标出因依赖加入的服务；它们也记在 Job 的 `targets` 里。计划警告 `plan.warnings` 的代码：`dependency_not_running`、`dependency_not_startable`（没有 `start` 能力的依赖不加入，只警告）、`dependency_missing`、`dependent_running`。
- "被带上的 Unit 同样经过策略层"：整体判定拒绝时，任务引擎再分别判定原目标和每个加入的服务，拒绝理由写明是哪一个加入的服务。
- "等待依赖 X"是状态字段 `waiting_for`，界面上归"进行中"（它会自己恢复，要处理的是依赖本身）。
- 单个服务的启动（没有确认对话框时）默认带上依赖；需要确认的启动和停止对话框里有对应的勾选框，并显示演练计划里的加入项和警告。

### 3.3 A3：权限地基（ADR-0014 的 M3 部分）

**权限词表与标注**：

- 按 ADR-0014 第 1 节建立词表（`internal/core/permissions.go`），带版本号。
- OpenAPI 里每个操作增加 `x-ops-permission`。测试保证：
  - 每个操作都有标注，且取值在词表内；
  - 路由表与 OpenAPI 一一对应。
- 禁区权限（`tokens:manage`、`policy:manage`、`automation:resume`）不能授予任何令牌。

**授权语句**：

- 令牌持有若干条语句 `{permissions, resources, effect}`。效果在 M3 只实现 `allow` 和 `deny`；`require_approval` 和 `conditions` 字段在 M3 一律拒绝创建，并提示"M5 提供"。
- 资源范围：`{all: true}`、`{providers: [...]}`、`{units: [...]}`。
- 判定顺序（ADR-0014 第 2 节，M3 范围内）：禁区 → 显式拒绝 → 语句覆盖与资源范围 → 接入通道档位（A4）→ 允许。
- 策略层实现替换现有的"按 `read` / `operate` / `admin` 放行到某个风险等级"。风险等级仍然计算并写入审计，为 M5 的审批做准备。
- 批量和整组请求要求每个目标都被覆盖；任何一个不覆盖，就整体拒绝，并写明是哪一个。只读接口（列表、总览、事件流）按资源范围过滤结果，不报错。

**令牌**：

- 必须设过期时间：默认 30 天，最长 1 年；"永不过期"只有管理员会话能设，需要显式确认。
- 密钥格式为 `ops_pat_` 加随机部分和校验位。旧格式的令牌继续有效，直到过期或被吊销；列表上标注"旧格式"。
- 权限不能超过创建者本人；令牌不能创建令牌。
- 记录最近使用的时间和 IP（经可信代理得到的真实 IP）。

**迁移**：

- 现有令牌按范围转换为预设模板：`read` → 只读，`operate` → 运维，`admin` → 管理员（去掉禁区权限）；
- 转换写入审计；
- 已有的过期时间保留；原本永不过期的保持不变，但列表上标注"建议设置过期时间"。

**`GET /auth/me`** 返回 `effective_permissions`：展开后的语句，以及当前主体对接入通道的档位。

**本机通道**（unix 套接字）：

- 面板同时监听 `$OPS_HOME/run/ops.sock`，权限 0600。
- 用 `SO_PEERCRED` 取得对端进程的 uid。等于面板自身的 uid 时，视为本机管理员：主体为 `user:<管理员>`，渠道标为 `local`。
- 本地 CLI 改为默认走套接字，不再需要 `cli-token`。
- **原因**：面板现在只监听 127.0.0.1，而 frpc 也从 127.0.0.1 连进来，单凭来源地址已经无法区分"本机"和"经域名来的远程请求"。套接字加 uid 才是可靠的本机身份。
- 现有的 `cli-token` 文件保留可用，直到所有者确认 CLI 走套接字正常后吊销（B 部分）。
- 套接字上的请求同样经过策略层和审计，不跳过 CSRF 之外的任何检查。套接字不用 Cookie，所以没有 CSRF 问题。

**界面**（设置 → API 令牌）：

- 新建令牌页的布局像 GitHub 细粒度令牌：
  - 名称、过期时间（预设 7 / 30 / 90 天 / 自定义）；
  - 模板（只读 / 运维 / 管理员 / 自定义）；
  - 逐行列出权限，每行选"无 / 允许"；
  - 资源范围：全部 / 选择来源 / 选择服务。
- 创建后只显示一次密钥，带复制按钮。
- 列表显示：名称、模板或"自定义"、资源范围摘要、过期时间、最近使用的时间和 IP、格式。

### 3.4 A4：接入通道（ADR-0013 的 M3 部分）

- **单元属性** `access_path: true`：只能由管理员会话或本机通道设置，自动包含 `protected` 的全部行为。
- **实例配置** `policy.access_path: locked | confirm | off`，默认 `confirm`。只能改配置文件后重载（`systemctl --user reload ops`，或重启面板），没有修改它的 API。
- **"关闭"动作**（停止、禁用、删除、取消纳管、把 `access_path` 改为 `false`）按 ADR-0013 第 2 节的表格判定。在 `confirm` 档下，令牌要有 `access_path:close` 权限。
- 本机通道（3.3）视为管理员会话，同样受档位约束。`locked` 档下要停，只能在本机终端直接用 `systemctl --user stop`。
- **看门狗重启**：
  - 重启接入通道单元是一个服务端原子执行的 Job：停止 → 启动 → 等待恢复。
  - "恢复"由 Provider 的可选接口 `RecoveryChecker` 判定。systemd Provider 的默认做法：单元回到 `active`，并连续运行满 10 秒。
  - 单元可以另外配置一个本机 HTTP 探测（`access_check: {http: "http://127.0.0.1:7400/api/status", expect: frp_all_running}`）。其中 `frp_all_running` 是内置的判定：frpc 管理接口返回的所有代理都是 `running`。
  - 默认 30 秒内没有恢复，就再启动一次；仍然失败，Job 标为失败，Unit 保持"应运行"。
- **自动恢复定时器**（`confirm` 档下关闭时可选）：
  - systemd Provider 用 `systemd-run --user --on-active=<N>m --unit=ops-restore-<名称> systemctl --user start <单元>` 创建临时定时器；
  - 关闭的 Job 记录定时器的名字和触发时间；
  - 手动启动单元时，先取消这个定时器。
- **重启和恢复判定都在服务端执行**，不依赖浏览器连接（面板本身也可能经过这条通道）。
- **界面**：
  - 接入通道单元集中在总览最上方的 `ACCESS · 接入通道` 板块，带锁标记，不再出现在来源板块里；
  - 行内主操作是"重启"；
  - 关闭类操作按后端返回的可用动作显示，`locked` 时注明"已由部署者锁定"；
  - 批量操作和整组操作的计划里，接入通道单元显示为"跳过：接入通道"。

### 3.5 B 部分：上线与切换

每一步开始前，架构师会话写出命令和回退步骤，所有者确认后执行。涉及 frp 的步骤，要求所有者能从内网或本机控制台接管。

1. **B1**：
   - 备份数据和配置，`make install`，只重启面板，确认所有服务的进程号不变；
   - 收件箱里出现 `bticket-monitor` 和 `frpc-panel`；
   - 纳管 `bticket-monitor`，核对 `Restart=always` 与开机自启没有变化。
2. **B2**：
   - 纳管 `frpc-panel` 并设 `access_path: true`；
   - 配置 `policy.access_path: locked` 并重载；
   - 在面板上确认它在"接入通道"板块，看不到关闭按钮；用令牌调用停止接口，返回 `access_path_locked`。
3. **B3**：主 frpc 切换。这是唯一会让 SSH 闪断的一步。
   - **准备**（不影响运行）：
     - 新目录 `~/Operations.v2/frp/`，复制 frpc 程序；
     - 新配置 = 旧配置去掉 `ops-panel` 代理，加上本机管理接口 `127.0.0.1:7400`，文件权限 0600；
     - 写好 `~/.config/systemd/user/frpc.service`，开机自启，退出后总是重启，先不启动；
     - `frpc verify` 检查配置。
   - **切换脚本**：用 `systemd-run --user` 在后台执行，所以 SSH 断开也不会中断。依次：
     1. 备份并移除 crontab 里旧管理器的两行；
     2. 按 pid 文件停止 `manager.py`，先核对 cmdline；
     3. 确认旧 frpc 仍在运行；
     4. 停止旧 frpc（按 pid，先核对 cmdline）；
     5. `systemctl --user start frpc`；
     6. 30 秒内经管理接口确认所有代理都是 `running`。
   - **自动回退**：第 6 步失败时，停止新 frpc，用原来的方式启动旧 frpc（`~/Operations/frp` 下 `nohup ./frpc -c frpc.toml`），并恢复 crontab。切换期间面板经 `frpc-panel` 仍然可用，可以在面板上看进度。
   - **之后**：确认 SSH 恢复，`~/Operations` 目录原样保留，作为备份。
4. **B4**：
   - 纳管 `frpc.service`，设 `access_path: true`，`access_check` 指向 7400；
   - 所有者在 VPS 上运行架构师准备的脚本，移除 nginx 的 `ops-panel` 站点（7777 → 18080），重载 nginx；
   - CLI 确认走套接字后，吊销 `cli-token`。
5. **B5**：
   - 写验收记录，关闭规格，更新路线图；
   - 下一次真实开机后，补记一条开机结果：所有接入通道单元和 `bticket-monitor` 都应由 systemd 拉起。

## 4. 验收标准

**A1 systemd**

- [ ] 伪造的 systemd 上，用户级单元可以纳管、观测、启停、重启、改开机自启；状态变化在 1 秒内推送到界面（经 `PropertiesChanged`，不靠轮询）。
- [ ] 系统级单元纳管后只读：界面没有控制按钮，API 返回能力不足。
- [ ] 单元被删除时显示"单元不存在"；总线断开时显示"状态未知"，重连后恢复，不刷屏。
- [ ] 日志可以读、可以跟随；读不到时给出明确原因。
- [ ] 资源曲线可用。
- [ ] 发现只列出 `~/.config/systemd/user/` 下的用户单元，不含面板自己；纳管不改动单元。
- [ ] "系统服务"板块由 `/providers` 的 `display` 自动生成。
- [ ] 测试证明只调用白名单内的 D-Bus 方法。

**A2 依赖**

- [ ] 启动 A（依赖 B，B 未运行），勾选"带上依赖"：计划先 B 后 A，B 标注"因依赖加入"；不勾选：给出警告。
- [ ] 依赖没有权限时，计划被拒绝并写明是哪一个。
- [ ] 停止 B（A 依赖它且在运行）：计划列出 A；勾选 `with_dependents` 时，按先 A 后 B 停止。
- [ ] B 未就绪时，调和器不修复 A，A 显示"等待依赖 B"；B 就绪后自动修复 A。
- [ ] 跨 Provider 依赖（process 依赖 docker）在启动、停止、自动修复中都按上述规则工作。

**A3 权限**

- [ ] 所有 OpenAPI 操作都有 `x-ops-permission`（测试保证）；未知权限名创建失败。
- [ ] 只有 `units:read` + `units:control` 并限定 `providers: [docker]` 的令牌：能重启 docker 单元；对 process 单元得到 `forbidden`；停止任何单元都得到 `forbidden`；列表只返回 docker 单元。
- [ ] 显式拒绝优先于允许；禁区权限无法授予。
- [ ] 令牌必须设过期时间（管理员会话显式确认的除外），密钥以 `ops_pat_` 开头；权限不能超过创建者。
- [ ] 老令牌迁移后行为不变（三个模板各有测试）。
- [ ] `/auth/me` 返回实际权限。
- [ ] CLI 经 unix 套接字工作，不需要 `cli-token`；其它 uid 的进程连接套接字被拒绝。
- [ ] 经域名来的请求（带 `X-Forwarded-For`）即使来源是 127.0.0.1，也不会被当作本机通道。
- [ ] 令牌创建页按 3.3 的布局工作，三种宽度、两种主题都已验收。

**A4 接入通道**

- [ ] `locked`：管理员会话、本机通道和任何令牌，对接入通道单元的每个关闭动作都得到 `access_path_locked`；重启可用。
- [ ] `confirm`：管理员会话能在名称确认后关闭；不带 `access_path:close` 的令牌被拒绝，带的被允许。
- [ ] `off`：与普通受保护服务相同。
- [ ] 没有任何 API 能修改档位（测试遍历所有路由）。
- [ ] 看门狗：恢复判定超时后自动再启动；仍失败时 Job 为失败，Unit 保持"应运行"。在伪造的 systemd 上演示。
- [ ] 自动恢复定时器到时拉起单元；面板在此期间被停掉也照样拉起（在伪造的 systemd 上模拟）；手动启动时定时器被取消。
- [ ] 批量操作和整组操作跳过接入通道单元并写明原因。
- [ ] "接入通道"板块的显示符合 3.4。

**B 部分**

- [ ] B1–B4 每一步都有执行记录：命令、时间、结果、进程号前后对比。
- [ ] B3 之后，SSH 和所有 frp 代理恢复；crontab 里没有旧管理器的条目；`manager.py` 不在运行；`~/Operations` 原样保留。
- [ ] 旧面板的代理和 VPS 站点已移除；`https://ops.example.com` 全程可用。
- [ ] 面板上：`bticket-monitor` 在"系统服务"板块；`frpc`、`frpc-panel` 在"接入通道"板块，且 `locked`。

**通用**

- [ ] OpenAPI 先于代码修改，`pnpm gen:check` 通过；新接口都有 `x-ops-risk` 和 `x-ops-permission`。
- [ ] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过（不并行）。
- [ ] 文档按第 6 节更新。

## 5. 约束与风险

**实现者的硬性约束**（延续开发指南，并补充）：

- 不使用 7777、7778 端口；不碰 `~/Operations`、`~/Operations.v2`、`ops.service`、`frpc`、`frpc-panel`、frp 的任何配置。
- 不启动、停止、重启、启用或禁用任何真实的 systemd 单元；不读取真实单元的日志内容。只能用伪造的 systemd。
- 如果需要在真实 systemd 上验证，只能用临时的 `opstest-*.service`（内容为 sleep 循环）。每次都要先经所有者批准，用完删除。
- 不碰 Docker 容器（同 M2）。
- 不用 sudo；不 `pkill` 或按名字结束进程；结束 pid 文件里的进程前，先核对 cmdline。
- SSH 主连接断开时立刻停止并报告，不重试、不新开连接。

**风险**：

| 风险 | 应对 |
|---|---|
| B3 切换失败，SSH 与 frp 失联 | 脚本在后台执行并自动回退；面板经 `frpc-panel` 仍可用；所有者能从内网或本机控制台接管；`~/Operations` 不删 |
| 新面板误把自己停掉 | 发现时排除自身单元；手写 Spec 指向自身时校验失败 |
| 面板与 systemd 的重启机制打架 | 对接类单元的 `auto_repair` 默认关闭（总体设计 7.1） |
| 新依赖 `godbus/dbus` 带来供应链与维护风险 | ADR-0015 评估；锁定版本；方法白名单限制能力 |
| 权限迁移导致现有令牌失效 | 迁移有测试；旧格式的密钥继续有效；迁移写入审计 |
| 本机通道被误用为提权入口 | 只认同一 uid；照常经过策略层与审计；不跳过接入通道档位 |
| 规格较大 | 分四批实现，每批都经浏览器验收后再继续 |

## 6. 测试要求

- **伪造的 systemd**：所有 A1、A4 的行为都在伪造的总线上测；包括总线断开、单元消失、job 失败、信号乱序。
- **策略层**：覆盖"语句 × 资源范围 × 主体类型（会话、令牌、本机通道）× 接入通道档位 × 每个会导致关闭的动作"的组合（表驱动）。
- **路由遍历**：
  - 每个路由都有权限标注；
  - 没有能修改 `policy.access_path` 的路由；
  - 本机通道只在 unix 套接字上生效。
- **依赖**：环检测、闭包、带上依赖与依赖方、自动修复等待；跨 Provider 场景。
- **迁移**：三种旧范围的令牌，迁移前后对同一组请求的判定一致。
- **浏览器验收**：架构师会话在真实浏览器里检查每一批的界面（1440 / 1024 / 390，两种主题）。
- **B 部分**：没有自动化测试，以执行记录和面板截图为准。

## 7. 未决问题

| # | 问题 | 建议 |
|---|---|---|
| 1 | 采纳 ADR-0015：systemd 经 D-Bus（引入 `godbus/dbus/v5`），日志用 `journalctl`，资源读 cgroup？ | 采纳 |
| 2 | 不再沿用 7777 端口（总体设计第 18 节第 6 步作废），新面板保持 7778，对外只用域名？ | 是 |
| 3 | 本机 CLI 改走 unix 套接字，按 uid 认证，之后吊销 `cli-token`？ | 是 |
| 4 | 实现者：Opus 5.5 中等思考（原定规则），分四批（A1 → A2 → A3 → A4）？界面部分沿用 SPEC-0004 的组件。 | 是 |
| 5 | B3 主 frpc 切换时，需要你在能从内网或本机控制台接管的时候进行。时间由你定？ | 是 |
| 6 | 系统级单元只读；不自动发现，需要时手动纳管？ | 是 |

---

## 验收记录

**实现与验收：**

| 批次 | 实现者 | 提交 | 验收 |
|---|---|---|---|
| A1 systemd Provider | Claude Opus 5.5 | b507610 | 架构师在浏览器里看过总览和"系统服务"板块；三轮完整测试通过 |
| A2 跨范围依赖（含 A1 的三处修正） | Claude Opus 5.5 | 33217da、ae0c1df | 架构师在 375 宽度看过详情页，也试过一键启动；三轮完整测试通过 |
| A3 权限地基 | deepseek-flash（按交接文档 `0005-handoff-a3-a4.md`） | b422e40 | 架构师审阅报告，在浏览器里看过令牌创建页；三轮完整测试通过 |
| A4 接入通道 | deepseek-flash | 510762f、16d4687 | 架构师审阅报告，在浏览器里看过"接入通道"板块；三轮完整测试通过 |

A3 和 A4 的 7 处偏离已被接受，见实现报告第 3 节：

- 自动恢复定时器按秒设置；
- `locked` 档对系统自动任务同样生效；
- 重启接入通道单元也要名称确认；
- 其余四处见报告。

"接入通道"板块放在"需要处理"卡片下方，而不是总览最上方，这一点也已接受。

**B 部分执行记录**（2026-11-27，线上 7778 实例）：

| 步 | 时间 | 内容 | 结果 |
|---|---|---|---|
| B1 | 21:42 | 备份数据和配置（`*.bak-20261127-2142-before-m3`），安装 16d4687，只重启面板 | 5 个服务的进程号不变；老令牌完成迁移；本机套接字可用 |
| B1 | 21:43 | 纳管 `bticket-monitor` | pid 1369、`Restart=always`、开机自启均不变 |
| B2 | 21:44–21:47 | 纳管 `frpc-panel` 并标为接入通道；配置 `policy.access_path: locked` | 演练停止被拒（`access_path_locked`）；演练重启允许；pid 不变 |
| B3 | 21:52:53–58 | 后台运行 `switch-frpc.sh`：移除旧管理器的 crontab 条目、停止 `manager.py`、启动 `frpc.service` | SSH 中断约 4 秒；所有代理 2 秒内运行（samba 除外，见遗留）；没有触发回退 |
| B4 | 21:55 | 纳管 `frpc` 并标为接入通道；吊销 `cli-token` 并删除文件；所有者在 VPS 上移除旧面板站点 | 演练停止返回 403；旧令牌返回 401；CLI 经套接字正常；7777 不再响应 |

**现状**：服务器上只有新系统在管理服务。

- 面板 `ops.service`、主隧道 `frpc.service`、面板隧道 `frpc-panel.service` 都由 systemd 守护。
- 旧管理器已停用，`~/Operations` 原样保留，作为备份。
- 面板地址为 <https://ops.example.com>。

**遗留：**

- **samba 代理一直失败**：VPS 上的 445 端口被占用，切换前就是这样。因此主 frpc 没有启用 `access_check: frp_all_running`，恢复判定用默认的"运行满 10 秒"。处理好 samba 后再启用。
- **纳管请求不接受 `access_path` 字段**：现在要先纳管，再改服务定义。可以在下一轮改进。
- **真实开机还没验证**：下一次真实开机后补记一条。预期 `frpc`、`frpc-panel`、`bticket-monitor` 由 systemd 拉起，面板的开机记录显示它们"已在运行"。
- **收件箱里还有 `com.zhipu.zcode.server…`**：是否纳管，由所有者决定。
