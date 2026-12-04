# SPEC-0012 修复两项高危：执行定义只归人；登录不能写满磁盘

| 项 | 内容 |
|---|---|
| 状态 | 已完成（2026-12-04；待上线） |
| 日期 | 2026-12-04 |
| 依据 | 2026-12-04 安全审核报告（不在仓库里）的 H-01、H-02；所有者 2026-12-04："先修两项高危"；[AI 接入与安全](../architecture/ai-access.md)；[ADR-0016](../adr/0016-mcp-and-agent-credentials.md) |

## 1. 目标

1. **令牌和 AI 再也不能决定面板执行什么命令。** 现在持有 `units:edit` 的令牌，或者 AI 的一次"修改定义"申请被批准，就能新建一个自有进程服务，让它的命令去调本机套接字。本机套接字只认系统用户，于是这条命令成了"本机管理员"，可以签发令牌、批准审批、恢复自动化，绕过所有底线。
2. **公网上的未登录请求不能把磁盘写满。** 现在登录接口不限制用户名长度，每次失败（包括已被锁定的）都把用户名原样写进审计和事件，而这两张表从不清理。

## 2. 根因与思路

### 2.1 H-01

被托管的进程和面板以**同一个系统用户**运行。同一个用户的代码本来就能直接读写 `data/ops.db`、`secrets.yaml`，所以只在本机套接字上加凭据挡不住：子进程可以直接改数据库。

真正的问题在上游：**谁能决定面板执行什么，谁就拥有整台面板。** 所以把"执行定义"变成禁区级别的能力，只有人（网页登录会话、本机命令行）能做；令牌、AI 代理、系统主体一律不能，审批也不能放行。

本机套接字保持现状：它的调用者要么是人自己，要么是人亲手定义的命令。这和人在自己的终端里跑一个脚本是一回事。

### 2.2 H-02

三处一起收：
- 进库的内容有上限；
- 被锁定的来源不再逐条写库；
- 两张表有保留期限。

## 3. 设计

### 3.1 新权限 `units:exec`（禁区）

- 新增权限 `units:exec`，加进 `ForbiddenZone`。像其他禁区权限一样：不能写进令牌或代理的语句，策略解释（`/policy/explain`）对令牌、AI 代理和系统主体返回 `forbidden_zone`，审批单也不能放行它。
- **执行字段**：凡是决定面板会执行什么、在什么环境里执行的字段，至少包括：
  - `spec.process` 下的 `command`、`cwd`、`env`、`env_file`、`runtime`，以及任何决定运行身份或解释器的字段；
  - `cmd` 类健康检查的命令。
  - 实现者要逐个过一遍 `internal/registry` 的单元结构，把漏掉的同类字段补进来，并在代码里集中定义成一个列表，带测试。
- **何时需要 `units:exec`**：在原有的 `units:edit` / `inbox:manage` 之外额外要求它：
  - 新建一个 process 单元，或者新建任何带 `cmd` 健康检查的单元；
  - 修改单元时，执行字段和当前定义不同（按值比较，只改标题、分组、重启策略、tcp/http 健康检查等不需要）；
  - 纳管（adopt，单个和批量）时，请求里的覆盖改动了执行字段。原样纳管一个已在运行的进程，命令来自这台机器上已经在跑的进程，不需要 `units:exec`。
- 演练（`dry_run` / 计划）给出同样的结论。被拒时返回 `403 forbidden_zone`，`details.reason_code = exec_human_only`，`details.fields` 列出触发的字段。
- **已有的审批单**：批准时会重新判定。如果单子涉及执行字段，批准后任务记为 `rejected`（`reason_code = exec_human_only`），不执行。
- **AI 运维模板不变**：它仍然可以申请修改非执行字段；MCP 工具说明里写明"改命令、环境、工作目录只能由人在网页上做"。
- **界面**：
  - 令牌创建页的权限说明加一句："令牌不能新建或修改服务的执行命令"。
  - 审批详情里如果出现执行字段（理论上已不会发生），整块标红显示。

### 3.2 登录接口

- `/auth/login` 单独设请求体上限 **8 KiB**，超出返回 413，不写审计和事件。
- 写进审计主体名和 `auth.failed` 事件的用户名：
  - 如果匹配 `usernameRe`，原样写入；
  - 否则写 `<invalid len=N>`，N 是字节数，不写原文。
- **锁定期间不逐条写库**：来源被锁定后，同一来源、同一锁定窗口内的后续尝试只在内存里计数。窗口结束（或下一次成功登录）时补写一条 `auth.failed` 事件和一条审计，带上 `suppressed: N`。锁定本身（第一次进入锁定）照常记一条。
- 每次尝试仍然经过现有的按来源限速。

### 3.3 保留期限

- `config.yaml` 新增：

  ```yaml
  retention:
    events: 90d     # 至少 7d
    audit: 400d     # 至少 30d
  ```

- 每小时清理一次，用已有的时间索引分批删除，每批至多 5000 行，避免长时间锁库。清理条数写进日志。
- 清理只按时间，不删"未处理"的东西：开着的告警、待处理的审批不在这两张表里，不受影响。实现者要确认这一点。
- 部署指南的"备份与恢复"一节说明保留期限。

### 3.4 nginx 样例

- 更新 `deploy/nginx/ops-panel.conf.example`：对 `/api/v1/auth/login` 加 `limit_req`（每个 IP 每秒 2 次，突发 10）和 `client_max_body_size 16k`。
- VPS 上的实际 nginx 配置**不在本次实现范围**：架构师另给所有者一个脚本执行。

### 3.5 文档

- `docs/architecture/ai-access.md`：在不变量里写明"执行定义只归人"和原因（同一系统用户）。
- `docs/guides/ai.md`：说明 AI 不能改命令、环境和工作目录。
- `docs/guides/deployment.md`：`retention` 配置；登录限速的 nginx 写法。
- `CHANGELOG.md`。
- 一份 ADR，记录为什么选"执行定义只归人"，而不是给本机套接字加凭据或把子进程放进沙箱：同一用户下前者无效，后者会破坏进程托管的接管模型。

## 4. 验收标准

- [x] H-01 复现脚本失败。复现方法：管理员模板令牌新建一个 process 单元，命令为 `curl --unix-socket …/hearth.sock …/api/v1/tokens`。现在返回 `403 forbidden_zone`、`exec_human_only`；`dry_run` 同样拒绝。
- [x] 令牌只改 process 单元的标题或分组：成功。改 `command`、`env`、`cwd`、`env_file`、`runtime` 中任一项：拒绝。新增 `cmd` 健康检查：拒绝。
- [x] AI 代理（AI 运维）申请修改执行字段：申请阶段即被拒，不生成审批单。用数据库造一张涉及执行字段的待批单，批准后任务是 `rejected`。
- [x] 网页登录会话和本机命令行照常可以新建和修改 process 单元。
- [x] 原样纳管一个进程（不覆盖执行字段）：令牌成功；带执行字段覆盖：拒绝。
- [x] `units:exec` 不能写进令牌或代理的语句（创建时报错），`/policy/explain` 对代理返回 `forbidden_zone`。
- [x] H-02 复现脚本：8 次 900 KB 用户名的登录请求全部返回 413，数据库大小不变。
- [x] 64 字节以内的非法用户名记为 `<invalid len=N>`。锁定后再发 100 次：库里只多一条带 `suppressed` 的汇总（窗口结束时）。
- [x] 保留期限的测试：过期的事件和审计被删除，未过期的保留；分批删除正确。
- [x] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

## 5. 不包含

| 项 | 处理 |
|---|---|
| 被托管服务改用另一个系统用户运行、沙箱 | 更彻底，但会改变进程托管和接管方式。记入路线图，另立规格 |
| 报告里的中、低危项（M-01 起） | 下一批；修完高危后再决定哪些开公开 issue |
| VPS 上 nginx 的实际修改 | 所有者执行脚本 |

## 验收记录

**实现与验收**（实现者：Claude 子代理，2026-12-04；上线由架构师安排）：

| 部分 | 提交 | 验收 |
|---|---|---|
| H-01 执行定义只归人 | 746b3e2 | 接口测试 `TestExecHumanOnlyTokens`、`TestExecHumanOnlyPeople`、`TestExecHumanOnlyAgentsAndApprovals`、`TestExecHumanOnlyAdopt`；字段归类测试 `TestExecFieldsReviewed`、`TestExecChanges` |
| H-02 登录不能写满磁盘 | a506432 | `TestLoginCannotFillTheDisk`、`TestLogName`、`TestLockedAttemptsAreSummed`、`TestLoginLockout` |
| 保留期限 | 005f72c | `TestPruneEventsAndAudit`（分批 5、3，过期删、未过期留、最新一条事件保留）、`TestRetentionPrunesByConfig`、`TestRetention` |

逐条：

- H-01 复现：管理员模板令牌新建命令为 `curl --unix-socket …/hearth.sock … /api/v1/tokens` 的进程单元，演练和执行都是 403 `forbidden_zone`、`exec_human_only`，`details.fields` 为 `spec.process.command`；单元文件没有写出。测试和临时实例都验证了。
- 令牌改标题、分组、tcp 健康检查成功；改 `command`、`env`、`cwd`、`env_file`、`runtime` 和新增 `cmd` 健康检查，演练和执行都拒绝，定义不变。
- AI 运维代理改命令：演练、执行、带 `plan_id` 都在申请阶段被拒，没有审批单。改标题照常生成审批单。把这张单子在库里改成设置命令后，审批页返回 `exec_fields`，批准返回 403，单子 `invalidated`（`exec_human_only`），任务 `rejected`，命令没变。
- 网页会话新建带 `cmd` 健康检查的进程单元、修改 `cwd` 和 `env`；本机套接字新建、修改命令：都成功。
- 令牌原样纳管 Docker 容器成功；纳管时带执行字段覆盖（单个、批量）返回 400（覆盖项本来就不含执行字段，见下）；引擎直接收到带 `cmd` 健康检查的纳管任务时返回 403 `exec_human_only`。
- 令牌和代理的语句写 `units:exec`：创建时 400。`/policy/explain` 对令牌和代理返回 `forbidden_zone`，对人返回允许。
- H-02 复现：8 次 900 KB 用户名的登录全部 413，审计条数和 `auth.failed` 事件数不变；不带 Content-Length 的也是 413。临时实例上库文件大小前后都是 896488 字节。
- `Admin!` 记为 `<invalid len=6>`，8000 字节的用户名记为 `<invalid len=8000>`。锁定后再发 100 次：审计和事件都没有增加；锁定结束后多一条审计（结果 `suppressed`，`suppressed: 100`）和一条 `auth.failed` 事件，再取一次不会重复。临时实例上（锁定 5 分钟，每 30 秒检查一次）连发 101 次，74 次被计数，其余 27 次应是先被按来源限速挡掉了（默认每秒 20 次、突发 60；这类请求本来就不写库，没有逐个核对）；锁定期间审计 18 条、`auth.failed` 5 条不变，结束后各多 1 条，`suppressed: 74`。
- `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

**和规格的出入：**

- `details.fields` 沿用接口里已有的字段错误格式：每项是 `{field, code: exec_human_only, message}`，不是纯字符串列表。网页里纳管对话框等处已经按这个格式读 `details.fields`。
- 执行字段比 3.1 列的多了 `process.runner`（决定进程怎么启动）和 `cmd` 健康检查的 `cwd`。Docker 容器名、systemd 单元名不算：它们指向人在机器上建好的对象。
- 纳管的覆盖项只有名字、标题、分组、开机自启、受保护，本来就带不进执行字段；带了的请求按未知字段返回 400。引擎仍然按"和当前定义比较（新单元为空）"检查纳管写入的定义，作为兜底。目前能发现对象的只有 Docker 和 systemd，它们的建议定义不含执行字段。
- 事件表没有时间索引。清理按 id 进行（id 随时间递增，删掉第一条未过期事件之前的全部），不新加索引；审计用已有的 `audit_time` 索引。
- 锁定期间的计数在面板重启时丢失（只在内存里）。
- `admin` 角色本来就持有整个词表，所以网页登录的管理员和本机套接字自动获得 `units:exec`；操作员、只读角色没有 `units:edit`，不受影响。

**上线时要做的：**

- 不需要数据迁移；`retention` 不写就用默认值（事件 90 天、审计 400 天），第一次启动会删掉更早的记录，需要保留的话先备份 `data/`。
- 本机命令行默认走套接字，不受影响；如果有脚本用令牌（`HEARTH_TOKEN` 或 `cli-token`）新建或修改进程单元，会被拒绝，要改为走套接字。
- VPS 上的 nginx 按样例给登录接口加限速，由所有者执行脚本。
