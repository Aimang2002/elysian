# API

| 项 | 内容 |
|---|---|
| 状态 | 草案（M0 WP2 补全） |

接口定义的唯一事实来源是仓库根目录的 [`api/openapi.yaml`](../../api/openapi.yaml)。本页只写约定，不重复接口列表。

## 约定

| 项 | 约定 |
|---|---|
| 前缀与版本 | `/api/v1`；破坏性变更才升大版本 |
| 格式 | JSON；时间用 RFC 3339；时长用带单位的字符串（如 `15s`） |
| 命名 | 路径用小写加连字符，字段用 `snake_case` |
| 错误 | `{ "error": { "code", "message", "hint", "details" } }`，`code` 是稳定的枚举 |
| 变更操作 | 返回 `202` 和 Job；支持 `dry_run`、`Idempotency-Key`、`reason` |
| 幂等 | 同一主体、同一 `Idempotency-Key`、同一请求（24 小时内）→ 与第一次相同的响应（同一个 Job），先于任何预检；同一键用于不同请求 → `idempotency_key_reused` |
| 分页 | `limit`（默认 50，最大 200）加 `cursor` 或 `offset` 二选一（SPEC-0010）：`cursor` 是上一页的 `next_cursor`，一页接一页往后翻（AI、命令行、脚本照常用）；`offset` 跳过前面若干条，用来直接跳到某一页；两个同时给返回 400 `invalid_argument`。响应带 `total`（按当前筛选条件计算的总条数），游标方式还有 `next_cursor`。服务列表、收件箱、告警详情的时间线不带任何分页参数时返回全部（与以前一样）；`/audit/jobs` 按记录分页、`total` 是记录数；收件箱的 `count` 始终是全部对象数 |
| 实时 | SSE；支持 `Last-Event-ID` |
| 认证 | 浏览器用会话 Cookie；程序用 `Authorization: Bearer <令牌>` |
| 风险标注 | 每个操作带 `x-ops-risk`（R0 至 R3），见 [AI 接入与安全](../architecture/ai-access.md) |
| 权限标注 | 每个操作带 `x-ops-permission`（`资源:动作`，词表见 `components/schemas/Permission`）；`none` 表示任何已认证主体对自己可用，不能授予 |

## 先写接口、后写实现

接口变更先提交 `api/openapi.yaml`，实现随后提交。尚未实现的操作标注 `x-ops-status: planned`：路由一致性测试暂时跳过它们，所以文档先行的提交也能通过 `make check`；实现这个操作的提交必须去掉标注——路由已经存在而标注还在时，测试会失败并提示去掉它。

## 修改接口的步骤

1. 在规格里写明接口变更。
2. 修改 `api/openapi.yaml`，包括 `summary`、`description`、`x-ops-risk` 和 `x-ops-permission`。
   新权限名先加进 `components/schemas/Permission` 的枚举和 `internal/core/permissions.go` 的词表（词表只追加）。
3. 重新生成前端类型。
4. 实现后端，补测试。
5. 更新 `CHANGELOG.md`。

## 补充约定（M0）

| 项 | 约定 |
|---|---|
| Unit 标识在路径里 | `<node>/<provider>/<name>` 展开成三段：`/units/local/process/klein` |
| 单个操作 | 每个动作是独立的接口：`.../actions/start`、`.../actions/stop`、`.../actions/restart`（便于各自标注风险等级，也便于生成独立的 AI 工具） |
| Spec 请求体 | JSON（字段与 YAML 相同，Provider 段落如 `spec.process` 原样放在 `spec` 下），或 `Content-Type: application/yaml` 直接提交 YAML 文档（CLI 用这种方式，校验错误带行号） |
| 账号与令牌接口 | 登录、退出、令牌的创建和吊销不是对 Unit 的变更，同步返回（`200`/`201`/`204`），不生成 Job，但同样记入审计 |
| 受保护服务 | 停止、重启、删除受保护的 Unit 必须带 `confirm`（值为 Unit 名称；批量操作为所含受保护 Unit 名称的逗号分隔列表），否则 `428 confirmation_required`。演练不需要确认，计划里的 `confirm_required` 列出需要确认的 Unit |
| 请求体大小 | 默认上限 1 MiB，超出返回 `413 payload_too_large` |
| 写请求的内容类型 | 带请求体的写请求必须是 `application/json` 或 `application/yaml`，挡住浏览器表单式的跨站提交 |
| Spec 加载错误 | 在 `GET /overview` 的 `spec_problems` 里；某个文件出错时有 `spec.invalid` 事件，问题集合有任何变化（包括全部消失）时有 `spec.problems_changed` 事件，载荷就是新的完整列表 |

### 认证与 CSRF

- 浏览器：`POST /auth/login` 成功后服务端设置 `ops_session`（HttpOnly、SameSite=Strict、`Path=/`；面板自己启用 TLS 时，或经 TLS 反代时配置了 `http.secure_cookies`，加 `Secure`）和可读的 `ops_csrf`。响应体和 `GET /auth/me` 也返回 `csrf_token`。
- 用会话 Cookie 认证的写请求（POST、PUT、DELETE）必须带请求头 `X-CSRF-Token`，值等于该会话的 CSRF 令牌，否则 `403 csrf_token_invalid`。
- 程序：`Authorization: Bearer <令牌>`，不需要 CSRF 令牌。令牌形如 `opst_...`，只在创建时返回一次，库里只存哈希。
- 登录失败按来源地址计数：5 次失败后该地址锁定 5 分钟（`429 login_locked`，带 `Retry-After`）。来源地址默认取 TCP 对端地址；只有配置 `http.trusted_proxies` 列出的代理转发来的请求才使用 `X-Forwarded-For`。
- 登录接口不会把磁盘写满（SPEC-0012）：请求体最多 8 KiB，超出返回 `413 payload_too_large`，不写审计和事件；审计主体名和 `auth.failed` 事件里的用户名只有合法时才原样写，否则写 `<invalid len=N>`（N 是字节数）；地址被锁定后的尝试只在内存里计数，锁定结束（或这个地址登录成功）时补写一条 `auth.failed` 事件和一条审计（结果 `suppressed`），带 `suppressed: N`。
- 防冲击写在面板里（SPEC-0013），前面有没有代理都一样，`config.yaml` 的 `http.limits` 只能放宽：
  - 口令校验（登录、改自己的口令）每个地址每秒 2 次、突发 10 次；所有地址合计每秒 10 次（登录成功过的地址不占这个名额）；同时进行的校验不超过 CPU 核数的一半（至少 1）。超出直接返回 `429 rate_limited`，带 `Retry-After` 和 `details.retry_after_seconds`，不排队、不做校验、不算失败次数、不写审计和事件，面板每 30 秒在日志里记一条被拒次数。不存在的用户名也做一次同样成本的校验。
  - 没有有效凭证的请求（包括带了无效凭证的请求）每个地址同时最多 4 个，超出返回 `429 rate_limited`（`details.scope: address`）；全局同时最多 32 个，超出返回 `503 unavailable`（`details.scope: total`），都带 `Retry-After`，每分钟各记一条日志。登录成功过的地址不占全局的 32 个名额，只受每地址 4 个的限制。这类请求发送请求体最多 5 秒，慢的到时被断开、名额释放；请求头最多 5 秒（`http.read_header_timeout`）。带有效会话或令牌的请求、本机套接字、不带请求体的网页文件请求（`/api` 以外路径的 GET/HEAD，包括 `index.html`）不计入。
  - 事件流和日志跟随每个主体最多 8 条、全局最多 64 条，超出返回 `429 rate_limited`（`details.scope` 为 `principal` 或 `total`），断开后名额立即释放。

### 实时事件（SSE）

- `GET /events/stream?unit=<id>&type=a,b`：每条消息 `id: <事件 id>`、`event: <事件类型>`、`data: <Event JSON>`。
- 断线重连带 `Last-Event-ID`（或查询参数 `last_event_id`），服务端先从事件库补发缺失的事件，再接上实时流。
- 心跳：定期发送注释行 `: ping`。
- 客户端跟不上时服务端发送 `event: stream.reset` 并关闭连接，客户端带 `Last-Event-ID` 重连补齐即可。慢客户端不会拖慢服务端。
- `type` 里写了 `host.sample` 时还需要 `host:read`，没有就是 `403 forbidden`。
- `host_interval`（SPEC-0009）：这条连接自己的 `host.sample` 间隔，写成时长，例如 `100ms`、`250ms`、`1s`、`1m`；限制在 100 毫秒到 60 秒之间（`10ms` 按 100 毫秒、`5m` 按 60 秒），解析不了或不是正数时 `400 invalid_argument`。快于记录间隔（5 秒）时样本来自**按需启动的实时采样器**：有这样的连接时才运行，按其中最快的间隔采样，最后一个断开 10 秒后停止；每条连接仍按自己的间隔收到样本。实时样本的 `data` 多三项：`live: true`、`interval`（这条连接的间隔）、`sampled_at`（按类别给出不是在 `time` 读到的值的采样时间：`disk`、`temp`、`power` 沿用最近一次记录的值，`gpu` 最快每 500 毫秒读一次）。CPU、内存、交换区、负载、磁盘吞吐、网络在 `time` 读取，速率由相邻两次实时样本算出，不平滑。等于或慢于记录间隔时，收到每第 n 个记录样本。不带它时和以前一样，每个记录样本一条。记录（内存里的一小时、库里的分钟、告警）不受影响。
- `GET /units/{id}/logs?follow=1&tail=200` 也是 SSE：每行一条 `event: line`，`data` 为 `{"time","text"}`。日志轮转后补不回的部分以 `event: gap`（`data` 为 `{"time","text":"","gap":true}`）标出，表示此处可能有若干行被跳过；不跟随时它是 `lines` 里带 `"gap": true` 的一项。永远不会输出半行。

### 界面重做相关（SPEC-0004）

- `GET /providers` 的每一项带 `display`（`code`、`title`、`icon`、`order`）：由 Provider 自己声明（`core.Displayer`），客户端据此画总览的来源板块，不写死来源种类；没有声明的 Provider 取默认值（种类名大写、标题为种类名、`order` 1000）。`items` 已按 `display.order` 排序。`code` 大写、不超过 6 个字符；`title` 已是界面语言（简体中文），客户端不再翻译。
- `GET /units/{id}/stats` 增加 `range`（`15m`、`1h`、`6h`、`24h`），响应带 `range` 和实际粒度 `interval`（`10s` 或 `1m`）。`15m`、`1h` 取自细粒度缓冲（每次采样一个点，默认 10 秒一次，保留一小时）；`6h`、`24h` 取自每个服务 1440 个点的 1 分钟缓冲：每个点由该分钟内的细粒度样本聚合而成（`cpu_percent` 取平均，`rss_bytes` 取最大，`cpu_seconds` 和 `processes` 取最后一个，`time` 为该分钟的起点），一分钟结束后才写入；整分钟没有样本就没有点，客户端画成断开，不插值。不传 `range` 时与以前相同：返回细粒度缓冲的全部样本（响应里 `range` 为 `1h`）。取值不在列表里返回 `400 invalid_argument`。每个服务两个缓冲约 70KB，只在内存里，管理器重启后清空。
- `GET /stats/sparklines`（R0）一次返回所有服务近一小时的 CPU 迷你曲线：`window`（`1h`）、`points`（24）、`units`（服务 id → 24 个 `cpu_percent`，从旧到新）。近一小时切成 24 段，每段 150 秒，值为该段内样本的平均，没有样本的段为 `null`；近一小时内一个样本都没有的服务不出现在 `units` 里。数据与 `/units/{id}/stats` 同源，只在内存里，管理器重启后清空。客户端只在页面可见时每 30 秒拉取一次，不走 SSE。

### 新建、编辑与预检（M1）

- 表单由两份 JSON Schema 驱动：通用字段 `GET /schemas/unit`，Provider 专属字段 `GET /providers` 的 `schema`；新建时的起步模板也在 `GET /providers` 的 `templates` 里。Schema 里的界面提示用 `x-ops-*` 注解表达（词汇见 [开发指南](../guides/development.md)），前端不按 Provider 类型写逻辑。
- 预检：`POST /units` 或 `PUT /units/{id}` 带 `dry_run=true`。错误使请求失败（`422 validation_failed`，一次列出全部问题——名称、未知字段、缺少的必填项等不分先后阶段；`details.fields` 每项带 `field`、稳定的 `code` 与 `params`、英文 `message`，未知字段还带 `suggestion`。手改文件的配置错误同样一次列全）；成功时返回计划中的 Job，其中 `preflight.warnings`（不阻止保存）和 `preflight.effects`（保存后会发生什么）。警告只对有权新建服务的主体计算，避免借预检探测文件系统。
- "保存并重启"：`PUT /units/{id}?restart=true`。哪些字段要重启才生效由 Provider 决定；运行中的服务有这类未生效的修改时，状态里 `restart_required` 为真。
- 开机自启：`POST .../actions/enable` / `.../actions/disable` 只改 `spec.enabled`；启动时带 `enable_boot: true`、停止时带 `disable_boot: true` 可一并修改，这时整个操作至少是 R2。
- 新建、修改、删除的 Job 里保存 `spec_before` 和 `spec`，审计记录的 `details` 里也有变更前后的完整配置。
- `GET /audit/jobs` 按 Job 归并审计记录；`GET /audit?job_id=` 取一个 Job 的全部记录。

### Docker（M2）

- docker 服务的 Spec 是 `spec.docker.container`（容器名，创建后不可改）。容器是否存在是预检警告 `container_missing`，与可执行文件不存在一样只在授权之后计算。
- 状态里的 `reason_code`（参数在 `reason_params`）说明观测到的状态：`container_missing`、`container_paused`、`docker_unavailable`（`cause`：`socket_missing`、`permission_denied`、`connection_refused`、`api_version_unsupported`、`timeout`、`other`；`detail` 是技术细节）、`oom_killed`。有原因码时界面只显示翻译后的文字，`message` 与 `detail` 只出现在详情页折叠的"技术细节"里。
- 来源无法观测时 `provider_unavailable` 为真、`sync` 为 `unknown`（状态未知，不算漂移、不自动修复）。`sync` 为 `drifted` 时 `drift` 区分 `should_run`（应开未开）与 `should_stop`（不该运行却在运行）。`flapping` 标出频繁重启（默认 10 分钟内至少 3 次，`config.yaml` 的 `flapping.restarts` / `flapping.window`），`recent_restarts` 是窗口内的次数；来源不可用时 `flapping` 恒为假。`/overview` 的计数另有 `unknown`、`should_stop`、`flapping`。
- 进程类服务启动或自动重启失败时，状态带 `reason_code: start_failed`（`cause`：`executable_missing`、`not_executable`、`workdir_missing`、`permission_denied`、`other`；`path`；`detail`）。
- `attributes` 是只用于显示的容器信息（镜像、短 ID、创建时间、重启策略、网络模式、已发布端口、日志驱动），从不包含环境变量、挂载源路径或命令行。
- `capability_notes` 说明某个能力为什么不可用，例如日志驱动不支持读取：`{capability: "logs", code: "log_driver_unsupported", params: {driver}}`。
- **开机自启与外部设置**：`boot_setting` 存在时（docker 的重启策略），`enable` / `disable` 会同时修改外部设置（打开时取 `on_value`，关闭时取 `off_value`），客户端必须先确认并写明旧值和新值。外部被改过、与 `spec.enabled` 不一致时 `boot_mismatch` 为真；`POST .../actions/boot-push` 把外部设置改成与面板一致，`POST .../actions/boot-pull` 把面板的开机自启改成与外部一致，各自只改一边，都是 R2，都不会自动执行。
- **删除语义由 Provider 声明**：`delete_stops` 为假时（docker），删除只移除面板里的配置，不停止也不删除容器（界面上叫"取消纳管"）；为真时（process）先停止再删除。
- 自动修复对 docker 默认关闭（Docker 自己有重启策略）；新建 docker 服务从不启动或停止容器。
- 读日志是 R0，日志里可能有隐私内容（例如聊天消息），脱敏在 M5。

### 跨范围依赖（M3 A2）

- 启动（`POST .../actions/start`、`POST /actions/batch` 的 `start`）可带 `with_dependencies: true`：目标依赖闭包里没在运行的服务（任何 Provider）一起启动，先依赖、后目标，`condition: healthy` 照常等待。它们出现在计划里，步骤带 `added: dependency`，也记在 Job 的 `targets` 里；面板不能启动的依赖不加入。默认 `false`（界面默认勾选）。
- 停止（单个或批量 `stop`）可带 `with_dependents: true`：正在运行、直接或间接依赖目标的服务先停止（`added: dependent`）；其中受保护的同样要在 `confirm` 里写名字。默认 `false`。
- 两个参数只对各自的动作有效，用错是 `400 invalid_argument`。
- 计划的 `plan.warnings` 列出范围外的问题，不阻止执行：`dependency_not_running`（依赖 X 未在运行）、`dependency_not_startable`、`dependency_missing`、`dependent_running`；每项带 `unit`（被提到的服务）、`for`（需要它或依赖它的服务）、英文 `message`。
- 加入的服务和目标一起过策略层；不允许时整个任务被拒绝（`policy_denied`），消息写明是哪一个服务。
- 状态的 `waiting_for`：调和器想修复这个服务（应运行、已停止、允许自动修复），但它的直接依赖没就绪，所以在等；依赖就绪后自动修复。
- `depends_on` 可以写完整 ID 指向别的 Provider 的服务（`local/docker/db`）；ID 里的 Provider 与那个服务不符，或目标不存在，保存时都是字段错误 `unknown_ref`。
- 修改已有服务时，Schema 标了 `x-ops-immutable` 的字段（Provider、`docker.container`、`systemd.scope`、`systemd.unit`）不能改：`400 invalid_argument`，`details.reason: immutable_field`，`details.field` 是字段路径。

### systemd（M3 A1）

- systemd 服务的 Spec 是 `spec.systemd: {scope, unit}`：`scope` 为 `user`（用户级，经用户总线）或 `system`（系统级，经系统总线）；`unit` 是以 `.service` 结尾的单元名，不能是模板单元（字段错误代码 `template_unit`），也不能是面板自己所在的单元（`self_unit`）。两者创建后不可改（表单只读，与容器名相同）。单元是否存在是预检警告 `unit_not_found`。
- 状态映射：`active`→运行，`activating`/`reloading`→启动中（`activating` 且子状态 `auto-restart`，即等待 systemd 自己的 `Restart=` 再拉起时→等待重试），`deactivating`→停止中，`inactive` 且结果成功→已停止，`inactive` 且结果失败或 `failed`→失败（`ExecMainStatus` 为退出码，被信号结束时为信号），单元不存在→未知（`reason_code: unit_not_found`，参数 `scope`、`unit`），总线不可用→未知（`provider_unavailable` 为真，`reason_code: systemd_unavailable`，参数 `scope`、`cause`：`socket_missing`、`permission_denied`、`connection_refused`、`timeout`、`manager_missing`、`disconnected`、`other`，`detail`）。用户总线不可用只影响用户级单元，系统总线同理。
- `boot_setting` 的 `kind` 为 `unit_file_state`：`value` 是 `UnitFileState`（`enabled`、`disabled`、`static` 等），`on_value` / `off_value` 为 `enabled` / `disabled`。`enable` / `disable` 调用 `EnableUnitFiles` / `DisableUnitFiles` 再 `Reload`；没有 `[Install]` 段的单元不能切换（`unsupported`）。`boot_mismatch`、`boot-push`、`boot-pull` 与 docker 相同。
- `attributes`：`scope`、`unit`、`description`、`fragment_path`、`exec_start`（第一条 `ExecStart` 的命令行，最多 512 个字符；SPEC-0005 要求在详情和收件箱里显示，它来自所有者自己写的单元文件）、`restart`（`Restart=`）、`unit_file_state`、`n_restarts`、`state`（`ActiveState (SubState)`）。不含环境变量。
- **系统级单元按面板运行账户的系统权限操作**（SPEC-0015）：面板以 root 运行时全部能管；否则按 polkit 的授权。系统不允许的操作不出现在 `capabilities` 里，`capability_notes` 对它们给出 `system_scope_not_permitted`（`params.user` 是面板运行的账户）。系统的回答缓存约 1 分钟。对单个服务强行请求这些动作仍会生成任务，systemd 拒绝时任务失败，步骤的错误写明账户、操作和单元名（`forbidden`，提示用 root 运行面板或用 polkit 授权这个账户）。批量和整组操作把它们记为"不支持"跳过。系统级单元的停止不能带 `restore_in`（自动恢复的定时器在用户管理器里，`unsupported`）。
- 启动、停止、重启分别是 `StartUnit` / `StopUnit` / `RestartUnit`（模式 `replace`），等对应的 systemd job 结束（`JobRemoved`），以 job 的结果为成败：失败为 `conflict`，等待超时（默认 90 秒）为 `timeout`。
- 自动修复对 systemd 默认关闭（systemd 有自己的 `Restart=`）；纳管不启动、不停止单元，也不改单元文件；删除只移除面板里的配置（`delete_stops` 为假）。
- 日志经 `journalctl [--user] -u <单元> -o json` 读取：`LogLine` 增加 `error`（journald 优先级 err 或更严重时为真）。读不到时返回 `503 logs_unavailable`，`details.cause` 为 `journalctl_missing`、`journalctl_failed` 或 `permission_denied`（例如系统级单元的日志需要 `adm` 组），`details.detail` 是 journalctl 的原话；服务本身不受影响。
- 资源来自单元的 cgroup（`ControlGroup` 下的 `cpu.stat`、`memory.current`、`cgroup.procs`），与其它来源一样进 `GET /units/{id}/stats` 和迷你曲线。
- 收件箱：systemd 只列出单元文件在 `~/.config/systemd/user/` 下的用户级 service 单元（模板单元本身不列，它们已加载的实例列出），不含面板自己的单元，从不列系统级单元（系统级单元在"新建服务 → 纳管已有 systemd 服务"里手动填写）。对象名是单元名，`ref` 为 `{scope, unit}`，`suggested.enabled` 取自 `UnitFileState`，`suggested_name` 为去掉 `.service`、转小写、`@` 换成 `-` 后的名字。属性为 `scope`、`unit_file_state`、`restart`、`exec_start`、`state`。

### 发现与收件箱（M2）

- `GET /discovered` 返回未纳管、未忽略的对象（`items`）、每个支持发现的来源是否可用（`providers`，不可用时带与服务状态相同的原因码）和总数 `count`；`include_ignored=true` 时另带忽略列表 `ignored`。对象的 `attributes` 与服务状态的属性同一份白名单（不含环境变量、命令行、挂载源）。
- 纳管一个对象（`POST /discovered/{provider}/{name}/adopt`）生成完整 Spec 并提交 `unit.apply` 任务；名称不合法或重名是 `validation_failed`，字段 `metadata.name`，代码 `invalid_name` / `duplicate`。纳管不改对象本身（容器的重启策略不变，`enabled` 由它推出）。
- 忽略、取消忽略各是一个一步的任务（`discovered.ignore` / `discovered.unignore`）；批量纳管与批量忽略（`POST /discovered/adopt`、`POST /discovered/ignore`）是一个任务、每个对象一步。对象步骤用 `object`（`provider`、`name`）而不是 `unit` 标识，失败时带 `error_code`（`invalid_name`、`duplicate`、`not_found`、`already_adopted`、`ignored`、`failed`）与 `error_params`，一步失败不影响其余。
- `providers[].reason_code` 除与服务状态相同的原因码（如 `docker_unavailable`）外，还有 `not_asked_yet`（刚启动，还没问过这个来源，客户端不当作不可用）和 `provider_unavailable`（来源返回了没有原因码的错误，`detail`）。
- 收件箱的内容变化时发布 `discovered.changed`。

### 告警与通知（M4）

- `GET /alerts` 按 `state`（`pending`、`firing`、`acknowledged`、`resolved`，或 `active` 表示前三者）、`severity`、`unit`、`rule` 筛选（逗号分隔），最新的在前，带 `counts`（可见的活动告警按状态计数，`unacknowledged` 是导航角标）。`pending` 的告警只在内存里，同样列出。`GET /alerts/{id}` 返回 `{alert, timeline}`。
- 告警的 `suppressed`（`code`：`boot_grace` 开机中、`dependency` 依赖已在告警，带 `unit`、`alert_id`）和 `silenced_by`（静默 id）说明它为什么没有单独通知；时间线条目的 `kind` 有 `pending`、`fired`、`notified`、`notify_failed`、`held`（夜间攒进汇总）、`no_channel`（`detail`：`no_route` / `no_available_channel`）、`channel_skipped`（`channel` 与原因）、`suppressed`、`silenced`、`escalated`、`acknowledged`、`resolved`；通知类条目用 `reminder`、`recovery` 标出重复提醒和恢复通知。
- `POST /alerts/{id}/ack`：`firing` → `acknowledged`；对已确认的再确认原样返回；`pending` 或已恢复的是 `conflict`。`manager_restarted` 这类一次性告警确认即恢复。
- `PUT /alert-rules/{name}` 只改给出的字段（`enabled`、`severity`、`for`、`params`），把与默认不同的部分写进 `$ELYSIAN_HOME/alerts.d/<name>.yaml`；未知规则 `not_found`，未知参数或越界值 `invalid_argument`。
- `POST /silences` 要求至少一个匹配项（`units`、`providers`、`rules`、`severities`），`ends_at` 与 `duration` 二选一，最长 90 天；受资源范围限制的令牌只能静默范围内的服务。`DELETE /silences/{id}` 立即解除。
- `GET /notify/channels` 返回渠道配置（只有 `secret_ref`，**从不返回密钥**）、`secret_configured`、`available` 与 `unavailable_reason`（`disabled`、`unknown_type`、`invalid`、`secrets_file`、`secret_missing`、`dependency_missing`、`dependency_down`）、最近一次发送结果 `status`；`secrets_problem` 说明 `secrets.yaml` 不能用的原因（例如权限不是 0600）。`PUT /notify/channels` 替换渠道、`public_url` 与 `sentinel_note`，路由引用了被删除的渠道时拒绝。`GET /notify/routes` 带 `warnings`（`critical_single_channel`：通用的 critical 路由可用渠道少于两个）和服务器时区；`PUT /notify/routes` 替换路由与夜间时段。
- `POST /notify/channels/{name}/test` 立即发一条测试消息（一次尝试、不合并、不受夜间时段限制），返回 `{ok, error, reason, duration_ms}`；渠道不可用时 `ok: false` 并给出 `reason`，不是 HTTP 错误。结果记为渠道的最近一次发送。

### 主机资源（SPEC-0008）

- `GET /host`：当前快照。`supported` 为 `false` 时（非 Linux）其余都不填。`capabilities` 说明这台机器有什么（`gpu`、`battery`、`ac`、`temperatures`、`memory_pressure`、`swap`）；速率类数值（CPU 百分比、磁盘与网络吞吐）在第一次采样时缺省，界面显示"采集中"。`temperatures` 每个 hwmon 设备一条（SPEC-0024）：`id` 唯一，也是曲线 `temp{<id>}` 的标签，名字只出现一次时就是名字，多个设备同名时是 `名字/设备`（`nvme/nvme0`）；`device`、`model` 是设备名和型号；`warning_celsius`、`critical_celsius` 是硬件自带的偏高线和危险线（`temp*_max`、`temp*_crit` 的最小值，只认 1–150 °C），没有就不填；显卡的 hwmon 不在这里，温度见 `gpus`。`gpus[].state` 是 `ok`、`no_metrics`、`driver_error`（`message` 是错误的第一行）、`stale`；一块卡都没有时 `gpu_detected: false`、`gpus: []`。`sampler` 是采样器自身的健康（最近一次采样时间与耗时、失败的来源、`nvidia_smi` 读取进程的状态与重启次数）。`live` 是 SPEC-0009 的实时采样器：`running`、`interval`（运行时最快的间隔）、`subscribers`（要求快于记录间隔的连接数）、`gpu_interval`（额外的 `nvidia-smi` 运行时的周期）、`last_duration_ms`、`samples`；快照里的数值始终是记录的值。
- `GET /host/series?range=1h|6h|24h|7d&metrics=cpu,mem,…`：`times`（Unix 秒）为所有序列共用；每个序列有 `key`（例如 `net.rx{enp2s0f1}`）、`unit`、`kind`（`gauge` / `rate`）、`interval`、`values`，聚合范围里的量值另有 `max`。面板没在采样的地方插一个全为 `null` 的点，客户端画断开，不连线、不插值。类别：`cpu`、`cpu_cores`、`load`、`mem`、`swap`、`disk`、`diskio`、`net`、`temp`、`power`、`gpu`；未知类别 `invalid_argument`。
- `GET /host/top?by=cpu|mem|gpu_mem&limit=5`：托管服务的占用排行（`cpu` 以单核为 100%，`mem`、`gpu_mem` 为字节），`total` 是主机自己的用量，`other` 是总量减去所有服务之和（最小为 0，调用者看不到的服务也算在其中）。
- 三个接口都要 `host:read`（R0）。词表因此升到版本 4；令牌的 `read`、`operate`、`admin` 模板（因此 `viewer`、`operator`、`admin` 角色）和"AI 运维""AI 观察员"两个代理模板都含有它；升级时，按这些模板创建、内容没改过的令牌和代理自动补上它（审计动作 `grants.migrate`）。

### 分组、批量操作与开机（M1）

- **分组**是 `groups.d/<name>.yaml` 里的声明式对象（`kind: Group`，`metadata.title`、`spec.order`、`spec.description`）。`PUT /groups/{name}` 写定义、`DELETE /groups/{name}` 删定义，都不改任何服务。`GET /groups` 的顺序：已定义的按 `order`、再按名称；随后是服务引用了但没有定义的（`defined: false`，按名称）；最后是未分组（名称为空）。手改 `groups.d/` 下的文件在下次读取时生效（不推送事件）；通过接口修改时推送 `groups.changed`。
- **批量操作**：`POST /actions/batch` 的演练（`dry_run=true`）就是预览——界面只展示服务器给出的计划，不在浏览器里重算：`plan.layers` 是执行顺序，演练时已标为 `skipped` 的步骤带 `skip_code`（`already_running`、`already_stopped`、`unsupported`），`plan.confirm_required` 是需要逐个输入名称确认的受保护服务（停止和重启需要；启动不需要，与单个服务一致）。执行时某个服务失败，与它无依赖关系的继续；在所选范围内依赖它（含间接依赖）的步骤标为 `skipped`，`skip_code: dependency_failed`，`skip_params.unit` 指出是哪个依赖。结束时 Job 带 `summary`（成功、失败、跳过的步骤数），有失败时 Job 为 `failed`。
- **开机**：检测到新的一次开机后，所有 `enabled` 的服务由一个 `boot.start` Job（系统主体 `system:boot`，`reason_code: boot`）按依赖顺序分层拉起。开机会话（`GET /boots`、`GET /boots/{id}`）记录每个服务的启动时间、就绪时间或未就绪原因（`reason_code`：`start_failed`、`dependency_failed`、`still_starting`、`unstable`、`provider_unavailable`、`not_ready`）；没有被开机任务拉起的服务没有 `started_at`，而有 `skip_code` 说明原因（如 `already_running`、`dependency_failed`、`not_in_job`）。启动时间取自任务的持久化步骤记录（引擎在宣布每一步变化之前先落库），不依赖是否收到事件。"就绪"只看本次拉起之后的状态：配置了健康检查的要求运行且 `healthy`（`starting`、`unknown` 不算），没有健康检查的要求连续运行满 `boot.stable_period`（默认 10 秒），一次性任务看本次那一轮的退出。全部就绪或超过 `boot.settle_timeout` 时会话结束，`summary` 在那一刻写入并不再重算；管理器在开机过程中重启时，会话接着跟踪，只给还没拉起的服务补一个 `boot.start` Job（记在 `job_ids`）。进行中时会话带 `progress`。
- **模拟开机**只在开发实例上可用：`POST /dev/simulate-boot` 要求管理器以 `elysian serve --dev` 启动，否则返回 `unsupported`（501）。它像一次重启一样先停掉所有运行中的服务，再开一个新会话（`simulated: true`）并提交 `boot.start`。生产实例的 systemd 单元不带 `--dev`，这个接口在那里永远不可用。

## 错误码

| `code` | HTTP | 含义 |
|---|---|---|
| `invalid_argument` | 400 | 参数格式错误 |
| `validation_failed` | 422 | Spec 校验失败，`details.fields` 列出文件、行号、字段和原因 |
| `not_found` | 404 | 对象不存在 |
| `already_exists` | 409 | 已存在（如新建同名 Unit） |
| `conflict` | 409 | 与当前状态冲突（如删除仍被依赖的 Unit） |
| `unit_busy` | 409 | 该 Unit 正有一个 Job 在执行，`details.job_id` 给出是哪一个 |
| `dependency_cycle` | 422 | 依赖成环，`details.cycle` 给出环 |
| `idempotency_key_reused` | 422 | 同一个幂等键用于不同的请求 |
| `unauthenticated` | 401 | 未登录、会话过期、令牌无效或已吊销 |
| `agent_credential_needs_session` | 401 | 用代理的长期凭证（`ops_agt_`）调用了 `POST /agents/session` 以外的接口（M5） |
| `forbidden` | 403 | 当前主体不能做这件事（接口级） |
| `forbidden_zone` | 403 | 禁区（`tokens:manage`、`policy:manage`、`automation:resume`、`approvals:decide`、`agents:manage`、`units:exec`、`notify:manage`）：只有人能做，令牌和 AI 无论持有什么都得到它（M5；`units:exec` 自 SPEC-0012，`details.reason_code: exec_human_only`；`notify:manage` 自 SPEC-0013） |
| `policy_denied` | 403 | 策略层拒绝，Job 以 `rejected` 记录；`details.reason_code` 写明原因 |
| `approval_required` | 202 | 保留未用：需要审批的变更直接返回 202 和处于 `pending_approval` 的 Job（带 `approval_id`），不当作错误 |
| `confirmation_required` | 428 | 操作受保护服务需要 `confirm` |
| `csrf_token_invalid` | 403 | Cookie 认证的写请求缺少或带错 `X-CSRF-Token` |
| `login_locked` | 429 | 登录失败过多，暂时锁定 |
| `rate_limited` | 429 | 请求过于频繁；口令校验超过登录限速（`details.retry_after_seconds`），或长连接超过上限（`details.scope` 为 `principal` 或 `total`，`details.limit`）（SPEC-0013） |
| `payload_too_large` | 413 | 请求体超过上限 |
| `unsupported` | 501 | 该 Unit 的 Provider 不支持此能力（如没有日志） |
| `provider_unavailable` | 503 | Provider 不可用 |
| `timeout` | 504 | 超时 |
| `unavailable` | 503 | 管理器尚未就绪或正在关闭；或者同时进行的未认证请求已满（SPEC-0013，带 Retry-After；同一地址超过上限时是 429 `rate_limited`） |
| `internal` | 500 | 内部错误 |

每个错误都带 `hint`，说明下一步可以怎么做。

### 字段错误码与系统原因码

界面上显示的文字一律由客户端按稳定的代码加参数生成，服务器的 `message` 只是英文兜底，不直接展示给用户。

- **字段错误** `details.fields[].code`（参数在 `params`）：`unknown_field`（`suggestion`）、`required`（`example`）、`type`（`expected`：string、string_list、map、scalar、integer、boolean、duration、size、mapping；`value`）、`one_of`（`values`）、`absolute_path`、`empty`、`invalid_name`（`value`）、`min`（`min`）、`range`（`min`、`max`）、`not_less`（`other`）、`unknown_ref`（`kind`：unit、runner、runtime、provider、probe、group；`value`；`known`）、`self_dependency`、`const`（`value`）、`duplicate`（`value`）、`invalid`（只有 `message` 可用）。
- **开机记录的原因** `units[].reason_code`：`start_failed`（`cause`、`path`、`detail`，同服务状态）、`dependency_failed`（`unit`）、`still_starting`、`unstable`、`not_ready`、`provider_unavailable`。
- **步骤的错误** 单元步骤失败时若错误带原因码（如 `start_failed`），`steps[].error_code` / `error_params` 同服务状态的原因码；对象步骤的 `steps[].error_code`（参数在 `error_params`）：`invalid_name`（`value`）、`duplicate`（`value`）、`not_found`、`already_adopted`（`unit`）、`ignored`、`failed`。
- **系统创建的 Job** 带 `reason_code`（参数在 `reason_params`）：`auto_repair`（应运行但已停止）、`unhealthy`（`message`：健康检查输出）、`boot`（`session`）。人发起的 Job 只有自由文本 `reason`。
- **策略拒绝的原因码**（M5，`error.details.reason_code`，也在 `decision.reason_code`）：`forbidden_zone`、`budget_exhausted`、`cooldown`、`blast_radius`、`outside_time_window`、`source_ip`、`plan_required`、`plan_stale`、`automation_paused`、`approval_not_supported`（不生成 Job 的接口命中了 `require_approval`）、`access_path_locked`、`access_path_needs_permission`；没有执行的待审批 Job 另有 `approval_rejected`、`approval_expired`。
- 新增代码时同时更新 `api/openapi.yaml`、本节和前端的 `zh-CN` 文案（`fieldError.*`、`jobs.reasonCode.*`）。

## 事件类型与载荷

所有事件的公共字段：`id`、`type`、`version`（当前为 1）、`time`、`unit`（如有）、`job_id`（如有）、`actor`（`kind:id`，如有）、`data`。

| 类型 | `data` |
|---|---|
| `unit.phase_changed` | `from`、`to`、`restarts`，以及有值时的 `pid`、`adopted`、`next_restart_at`、`exit`、`message` |
| `unit.health_changed` | `from`、`to`、`message` |
| `unit.sync_changed` | `from`、`to` |
| `unit.spec_changed` | `change`：`added` / `updated` / `removed` |
| `unit.status_changed` | 其它状态事实变化（原因码、开机设置或不一致、属性、能力、频繁重启）：`reason_code`、`boot_mismatch`，或 `flapping` |
| `spec.invalid` | `file`、`errors`（同 `validation_failed` 的字段列表） |
| `spec.problems_changed` | `problems`：当前全部无法加载的文件（同 `GET /overview` 的 `spec_problems`，可能为空）；`count` |
| `job.started` / `job.finished` | `action`、`state`、`targets`，失败时 `error` |
| `job.updated` | 某个步骤的状态变化：`action`、`state`、`step`（`unit`、`state`、`started_at`、`error`、`skip_code`、`skip_params`）；界面据此实时显示步骤进度 |
| `boot.started` | `boot_id`、`started_at`、`simulated` |
| `boot.updated` | 开机过程中某个服务的结果变化：`boot_id`、`ready`、`total`、`unit`、`outcome` |
| `boot.settled` | `boot_id`、`total`、`ready`、`not_ready`、`failed`（同 `not_ready`，兼容 M0）、`duration_seconds` |
| `groups.changed` | `name`、`change`：`put` / `delete` |
| `discovered.changed` | 收件箱的对象、属性或来源可用性变化：`count`（未纳管且未忽略的总数）、`providers`（每个来源的数量） |
| `alert.pending` / `alert.fired` / `alert.acknowledged` / `alert.resolved` | 事件的 `unit` 是告警的服务（有的话）；`data`：`alert_id`、`rule`、`severity`、`target`、`state`、`summary`，确认时另有 `by` |
| `alert.suppressed` | 同上，另有 `code`（`boot_grace`、`dependency`、`silenced`）与 `by_unit` 或 `silence_id` |
| `notify.failed` | `channel`、`error`（不含密钥）、`alert_ids`；渠道测试失败时是 `test: true` |
| `approval.created` / `approval.updated` | `job_id` 是审批单的 Job；`data`：`id`、`state`、`action`、`targets`（或 `objects`）、`requester`、`requester_name`、`reason`、`expires_at`、`night`，结束后另有 `result_code`（M5） |
| `automation.changed` | `paused`、`by`、`by_name`、`reason`（M5） |
| `auth.login` | `username`、`source` |
| `auth.failed` | `username`、`source`、`locked`（是否因此被锁定） |
| `stream.reset` | 只出现在 SSE 流里，不落库：`reason` |
| `host.sample` | **临时事件**（SPEC-0008）：没有 `id`、不落库、不重放，只发给 `type` 里点名要它的 SSE 连接，每个采样间隔一次；`data`：`time`、`values`（`/host/series` 的序列键 → 当前值）；带 `host_interval` 时按连接自己的间隔，实时样本另有 `live`、`interval`、`sampled_at`（SPEC-0009，见上文“实时事件”） |

## 权限与接口（M3 起）

每个接口需要的权限就是它的 `x-ops-permission`（`api/openapi.yaml`），下面按类别列一遍。角色和令牌持有的授权语句决定它们能不能做，判定顺序见 [AI 接入与安全](../architecture/ai-access.md) 第 5 节；风险等级仍然记录，但不再决定放行。

| 接口 | `x-ops-permission` | 风险 |
|---|---|---|
| 所有 GET（含 SSE、日志、统计、审计、任务、开机记录） | `units:read`、`logs:read`、`jobs:read`、`boots:read`、`audit:read` | R0 |
| `POST .../actions/start`、`.../actions/restart` | `units:control`（`start` 带 `enable_boot` 时另需 `units:stop`） | R1 |
| `POST .../actions/stop`、`.../actions/enable`、`.../actions/disable`、`.../actions/boot-push`、`.../actions/boot-pull` | `units:stop` | R2 |
| `POST /actions/batch`、整组操作 | `units:control`（停止的步骤另需 `units:stop`） | R2 |
| `POST /units`、`PUT /units/{id}`、`POST /dev/simulate-boot` | `units:edit`（碰到执行字段时另需 `units:exec`，见下；`PUT` 带 `restart=true` 时另需 `units:control`；新建 `enabled: true` 或 `PUT` 改了 `enabled` 时另需 `units:stop`；新建后或 `PUT` 打开自动修复后会被立即拉起时另需 `units:control`） | R3 |
| `DELETE /units/{id}` | `units:delete`（删除前要停掉一个活动中的服务时另需 `units:stop`） | R3 |
| `PUT /groups/{name}`、`DELETE /groups/{name}` | `groups:write` | R2 |
| `POST /discovered/...`（纳管、忽略、取消忽略，单个与批量） | `inbox:manage`（纳管出的单元带执行字段时另需 `units:exec`） | R3 |
| `GET /alerts`、`GET /alerts/{id}`、`GET /alert-rules`、`GET /silences`、`GET /notify/channels`、`GET /notify/routes` | `alerts:read`（按资源范围过滤） | R0 |
| `POST /alerts/{id}/ack`、`POST /silences`、`DELETE /silences/{id}` | `alerts:ack` | R1 |
| `PUT /alert-rules/{name}` | `alerts:rules` | R3 |
| `PUT /notify/channels`（含 `public_url`）、`PUT /notify/routes`、`POST /notify/channels/{name}/test` | `notify:manage`（禁区，SPEC-0013） | 禁区 |
| `GET/POST /tokens`、`DELETE /tokens/{token_id}` | `tokens:manage`（禁区：只有 `user`） | forbidden |
| `GET /automation`、`POST /policy/explain` | `units:read`（explain 不执行、不写审计） | R0 |
| `POST /automation/pause` | `automation:pause` | R1 |
| `POST /automation/resume` | `automation:resume`（禁区） | forbidden |
| `GET /approvals`、`GET /approvals/{id}` | `jobs:read`（按资源范围过滤） | R0 |
| `POST /approvals/{id}/approve`、`.../reject` | `approvals:decide`（禁区，且写死只有 `user`） | forbidden |
| `GET/POST /agents`、`GET/PUT/DELETE /agents/{name}`、`POST/DELETE /agents/{name}/credential` | `agents:manage`（禁区） | forbidden |
| `POST /agents/session` | `none`：长期凭证换自己的会话；`user` 委托给 `agent`；其它主体 403 | R0 |
| `GET /units/{id}/diagnosis` | `units:read`（日志部分另需 `logs:read`） | R0 |
| `GET /runbooks` | `alerts:read` | R0 |
| `PUT /runbooks/{name}` | `alerts:rules`（只开关；内容在 `notify.yaml`） | R3 |
| `GET /host`、`GET /host/series`、`GET /host/top` | `host:read` | R0 |
| `POST /auth/login`、`/auth/logout`、`GET /auth/me`、`GET /healthz`、`POST /auth/password` | `none` | R0 |

- 角色：`admin` 角色持有整个词表（含禁区），`operator` 是运维模板，`viewer` 是只读模板；令牌的 `admin` 模板是词表里除禁区的全部权限。
- **通知发往哪里由人决定**（SPEC-0013 B2，词表版本 6）：修改通知渠道、路由和面板地址 `public_url`，以及测试渠道，需要禁区权限 `notify:manage`，令牌和 AI 得到 `403 forbidden_zone`，`/policy/explain` 也这样回答；`alerts:rules` 只管告警规则本身（和手册开关）。渠道的 `url` 只接受 `http://`、`https://`（邮件渠道用自己的 SMTP 设置）。服务链接 `links[].url` 只接受 `http://`、`https://`（否则 `validation_failed`，字段错误码 `invalid`）。健康检查和接入通道检查只报告通/不通、状态码和失败的种类（拒绝连接、超时、不是有效的 HTTP 应答等），不把对方返回的内容带进状态消息、事件或告警。
- **定义里的密钥只给人看**（SPEC-0013 B1）：对不持有 `units:exec` 的主体（令牌、AI、只读的人），所有响应和事件流里出现的服务定义，`env` 的值一律是 `<redacted>`（变量名保留），`command`（以及 systemd 单元属性 `exec_start`）里形似密钥的参数换成 `<redacted>`：脱敏规则和 `secrets.yaml` 能认出的值、名字像密钥的选项的值（`--token X`、`--db-password=X`）、网址里的口令。范围包括服务、任务（`spec`、`spec_before`、步骤）、审批单、审计详情、收件箱、诊断、事件流。`env_file` 只是路径，文件内容从不返回。这类主体把定义原样提交回来时，已有变量的 `<redacted>` 和与清理后相同的命令代表当前值。
- **执行字段只归人**（SPEC-0012，词表版本 5）：新建带执行字段的单元，或者修改时执行字段的值和当前定义不同，另需禁区权限 `units:exec`。执行字段是自有进程 `process` 下的 `command`、`cwd`、`env`、`env_file`、`runtime`、`runner`，以及 `cmd` 健康检查的 `command`、`cwd`。令牌和 AI 碰到它们时，演练和执行都返回 `403 forbidden_zone`，`details.reason_code: exec_human_only`，`details.fields` 每项的 `code` 为 `exec_human_only`、`field` 是字段路径；不会生成审批单。已有的这类审批单批准时作废（`exec_human_only`），任务记为 `rejected`；`GET /approvals/{id}` 对待审批的单子返回 `exec_fields`。
- 路由层拒绝返回 `403 forbidden`（`details.permission` 是缺的权限；禁区是 `forbidden_zone`）；任务引擎层的拒绝（例如批量里有未覆盖的目标、条件不满足、自动化已暂停）返回 `policy_denied`，写明是哪个服务，`details.reason_code` 写明原因。
- **自动处置**（M5）：手册动作的 Job 由 `system:alert/<规则名>` 提交，`reason_code: remediation`（参数 `runbook`、`rule`、`alert_id`、`attempt`、`attempts`）；告警时间线多了 `remediation`、`remediation_failed`、`remediation_refused`、`remediation_exhausted`，`detail` 为 `动作|第几次|共几次|Job ID 或原因码`。
- **AI 代理**（M5）：会话凭证的主体类型是 `agent`，`principal.chain` 是主体链，`principal.bounds` 是与之取交集的语句（委托人的、会话收窄的）；`GET /audit?chain=agent:<id>` 列出经过它的所有记录。日志、单元事件、事件流和诊断的文字都经过脱敏（`[REDACTED:<类型>]`）。
- **审批与先计划后执行**（M5）：命中 `require_approval` 的变更返回 202 和 `pending_approval` 的 Job（带 `approval_id`），由人在 `/approvals/{id}` 批准或拒绝；语句带 `require_plan` 时先 `dry_run`，再把返回的 `plan.id` 作为 `plan_id`（请求体字段，或没有请求体的接口用查询参数）在 10 分钟内执行。
- 只读接口按资源范围**过滤**结果，不报错：令牌只能看 `providers: [docker]` 时，列表、总览、分组、迷你曲线、事件流、任务、收件箱都只含范围内的服务。

### 令牌（M3）

- `POST /tokens` 用 `template`（`read` / `operate` / `admin` / `custom`）或 `statements` 给出授权；`scopes` 是旧形式，按模板映射，保持兼容。
- 过期：`expires_in`（默认 30 天，最长 1 年）；`never_expires` 加 `confirm_never_expires` 只有管理员会话或本机通道能用。
- 密钥形如 `ops_pat_` 加 30 位随机字符和一个 6 位 CRC32 校验位，只在响应里出现一次；旧的 `opst_` 密钥继续有效，列表里 `format: legacy`。
- 令牌不能创建令牌（`403`）；不能授予自己都没有的权限（`403`）。
- 列表与详情的字段：`template`、`statements`、`format`、`expires_at`、`last_used_at`、`last_used_ip`、`created_by`。
- 未知权限名、禁区权限、`require_approval`、`conditions` 都是 `400 invalid_argument`（后两者提示"M5 提供"）。
- `GET /auth/me` 的 `effective_permissions`：`version`（词表版本）、`statements`（展开后的语句）、`channel`（本机通道为 `local`）、`access_path_level`。

### 接入通道（M3 A4）

- 单元属性 `spec.access_path: true`（自动包含 `protected`：停止、重启、删除都要带名称确认）。只有管理员会话或本机通道能设置或清除它；令牌会得到 `403 forbidden`。把单元从 `access_path: true` 改成 `false` 也算"关闭"。
- 实例配置 `policy.access_path`（`locked` / `confirm` / `off`，默认 `confirm`）**只能改配置文件后重载或重启面板**；没有接口能改它，单元文档里写 `policy` 是未知字段。
- 关闭类动作：`POST .../actions/stop`、`.../actions/disable`、`DELETE /units/{id}`，以及丢掉 `access_path` 的 `PUT /units/{id}`。被拒绝时返回 `403 forbidden`，`details.reason_code` 为 `access_path_locked`（`locked` 档）或 `access_path_needs_permission`（`confirm` 档下令牌没有 `access_path:close`）；`dry_run` 给出同样的结论。重启（`.../actions/restart`）在任何档位都允许。
- `GET /units`、`GET /units/{id}` 的每一项带 `access`：`{path, level, closable, close_blocked_reason}`。界面据此显示关闭类动作，自己不判断档位。
- 批量与整组操作（`POST /actions/batch`）跳过接入通道单元，步骤带 `skip_code: access_path`（界面写"跳过：接入通道"），其余步骤照常执行；受保护服务的 `confirm` 也不含它们。
- **看门狗重启**：对 `access_path` 单元的 `restart` 在服务端原子执行（停止 → 启动 → 等待恢复）。恢复由 Provider 的可选接口 `RecoveryChecker` 判定：systemd 要求单元回到 `active` 并连续运行满 10 秒（`providers.systemd.recovery_stable`）；单元配了 `spec.access_check` 时，本机 HTTP 探测也要通过（`expect: frp_all_running` 要求 frpc 管理接口报告所有代理都在 `running`）。默认 30 秒（`policy.access_path_recovery_timeout`）内没恢复就再启动一次；仍失败时任务失败、步骤的 `error_code` 是 `access_path_recovery_failed`，单元保持"应运行"。
- **自动恢复**：`POST .../actions/stop` 可以带 `restore_in`（例如 `10m`，只在 `confirm` 档下对 `access_path` 单元有意义）。Provider 用 `systemd-run --user --on-active=<N>m --unit=ops-restore-<单元> systemctl --user start <单元>` 建一个临时定时器；任务的 `restore` 记录 `{timer, at}`。定时器由 systemd 持有，面板被停掉也照样触发；手动启动先取消它。不支持定时器的 Provider 返回 `501 unsupported`。
- 重启和恢复判定都在服务端执行，不依赖浏览器连接（面板自己也经过这条通道）。

### 本机通道

面板在 `$ELYSIAN_HOME/run/elysian.sock`（0600）上提供同一套 API。同一 uid 的进程连上来就是本机管理员会话（`principal.channel: "local"`），其它 uid 被拒绝；本地 CLI 默认用它，不需要令牌。经 TCP 的请求永远不算本机，即使来源是 127.0.0.1 或带了 `X-Forwarded-For`。
