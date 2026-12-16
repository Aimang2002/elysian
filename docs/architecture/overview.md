# 总体设计

| 项 | 内容 |
|---|---|
| 状态 | 已评审 v0.2（2026-11-24） |
| 范围 | 重写 `~/Operations`：后端、前端、数据模型、部署方式 |
| 取代 | 现有 `manager.py`（Python 单文件，1461 行）+ `web/index.html` |
| 相关 | [AI 接入与安全](ai-access.md) · [告警](alerting.md) · [决策记录](../adr/README.md) · [路线图](../roadmap.md) |

本文是全局架构的唯一权威描述。单项决策的理由见 ADR，每个迭代的具体需求见 `docs/specs/`。

---

## 1. 背景与目标

### 1.1 要解决的问题

服务器重启后，无法快速点清"哪些服务该开、哪些已开、哪些没起来"，也无法在一个地方把它们拉起或停掉。根源是服务散落在多种启动方式里：

| 启动方式 | 现状举例 |
|---|---|
| 手动在终端里起 | KleinBot、xray |
| cron `@reboot` + tmux | Shigure-Kira 前端静态服务 |
| 现有 Elysian 管理器 | frp |
| Docker | napcat、if_napcat、xunlei |
| systemd 用户级 | bticket-monitor |
| systemd 系统级 | ddns-go、redis、tomcat9（不归本人管） |
| 没人管、需要时才起 | GPT-SoVITS（Python + 虚拟环境） |

### 1.2 目标

1. **一个页面看全**：所有来源的服务用同一套状态模型展示，重点突出"应开未开"。
2. **快速拉起/暂停**：单个、按分组、全部，一键完成；开机后自动把该开的拉起。
3. **统一托管散落进程**：任意命令（二进制、脚本、带虚拟环境的 Python、Node）都能登记、守护、看日志。
4. **在网页上维护**：新增、编辑、删除服务不需要 SSH 上去手写配置。
5. **高可扩展**：新的服务来源、检查方式、通知渠道、认证方式、节点，都通过既定扩展点接入，不改核心。
6. **可被 AI 接管**：人能在网页上做的事，AI 都能通过同一套 API 做到；同时权限、审批、审计可控（见 [AI 接入与安全](ai-access.md)）。
7. **运维告警**：服务异常时主动通知，告警可以触发自动处置（见 [告警](alerting.md)）。

### 1.3 非目标

- 不做通用服务器面板（文件管理、网站、数据库管理等，那是 1Panel 的领域）。
- 不做容器编排，不替代 Docker / systemd，只对接它们。
- 不做时序监控系统；只保留短期资源曲线，长期指标留 Prometheus 出口。

---

## 2. 设计原则

1. **期望状态与实际状态分离**。每个服务都有"应该怎样"（期望）和"现在怎样"（观测）。两者之差就是首页要展示的东西，也是自动拉起的依据。
2. **核心不认识具体来源**。核心只操作抽象的 Unit；进程、容器、systemd 单元都是 Provider 的实现细节。
3. **能力驱动**。每个 Unit 声明自己支持哪些操作（启动、日志、编辑……），前端按能力渲染按钮。新增 Provider 不需要改前端。
4. **配置即文件，运行态进数据库**。服务定义是可手改、可进 Git 的声明式文件；历史、事件、会话放 SQLite。
5. **管理器是可重启的**。管理器自身升级或崩溃，不能连带重启它托管的服务。
6. **所有变更都是可追溯的异步任务**。谁在什么时候对什么做了什么，有记录、有进度、有结果。
7. **API 优先**。网页、命令行、将来的自动化和 AI 接入，都是同一套版本化 API 的客户端。
8. **从第一天就带上 Node 维度**。现在只有本机一个节点，但标识、API、存储都按多节点设计。

---

## 3. 核心概念

| 概念 | 说明 |
|---|---|
| **Node** | 一台机器。当前只有 `local`；将来 VPS 可作为第二个节点接入。 |
| **Unit** | 一个被管理的服务，是全系统的基本对象。 |
| **Provider** | 服务来源的驱动：`process`、`docker`、`systemd`……负责发现、观测、控制。 |
| **Spec** | Unit 的声明式定义（期望），存为文件。 |
| **Status** | Unit 的观测结果（实际），由 Provider 上报，只在内存和事件里。 |
| **Capability** | Unit 支持的操作集合，决定前端显示哪些按钮。 |
| **Group / Tag** | 分组用于批量操作和首页布局，是声明式对象（`groups.d/*.yaml`，见 5.4）：标题、说明、排序；Unit 用 `metadata.group` 按名称引用，引用未定义的名称同样有效（排在已定义的之后），删除分组不改任何 Unit。标签用于筛选。 |
| **Probe** | 健康检查方式：tcp、http、cmd……与 Provider 无关。 |
| **Job** | 一次变更操作（启动、停止、整组拉起……），异步执行、可查进度。 |
| **Event** | 状态变化或操作记录，经事件总线分发给推送、通知、审计。 |
| **Boot Session** | 一次开机的记录：每个 `enabled` 的 Unit 何时被拉起、何时就绪或为何没有就绪，以及会话结束时写定的结论（就绪数、未就绪数、总用时，见 7.4）。 |

### 3.1 Unit 标识

```text
<node>/<provider>/<name>
local/process/klein
local/docker/napcat
local/systemd-user/bticket-monitor
```

标识全局唯一、URL 安全、创建后不可改；显示名（`title`）另存，可随时改。

### 3.2 纳管模型：发现 → 纳管 / 忽略

`docker` 和 `systemd` 这类 Provider 的对象本来就存在，系统会自动**发现**它们，放进"未纳管"收件箱。用户对每个对象二选一：

- **纳管**：生成一份 Spec，进入主列表，参与期望状态和批量操作。
- **忽略**：不再提示（例如 ddns-go、redis、tomcat9）。

- 收件箱 = 来源列出的全部对象（docker 含已退出的容器）− 已纳管的（同一 Provider、同一引用，例如同一容器名）− 已忽略的。发现的时机：来源启用后立即、来源报告对象创建 / 删除 / 改名 / 状态变化时、以及每 `providers.<来源>.discover_interval`（默认 60 秒）兜底一次；来源不可用时收件箱说明原因而不是显示为空。
- 每个对象带 Provider 无关的 `suggested`（建议的 Spec 片段，docker 是容器名引用和由重启策略推出的 `enabled`）、`suggested_name`（对象名转小写）和只用于显示的 `attributes`（与详情面板同一份白名单）。
- 纳管 = 用建议加上用户的覆盖（名称、标题、分组、开机自启、受保护）生成一份 Spec，走普通的 `unit.apply` 任务；不改对象本身。名称不合法或重名时在名称字段报错，不静默改名。批量纳管、批量忽略是一个任务、每个对象一步，部分失败不影响其余。
- 忽略按 Provider 与对象名记在 SQLite，对象删除后同名重建仍被忽略；可取消忽略。取消纳管后对象回到收件箱；改名等同于旧对象消失、新对象出现。

`process` Provider 的对象由用户直接创建，天然是纳管状态。

### 3.3 状态模型

每个 Unit 的状态由三个互相独立的维度组成：

| 维度 | 取值 | 含义 |
|---|---|---|
| `phase`（运行阶段） | `unknown` `stopped` `starting` `running` `stopping` `backoff` `exited` `failed` | 进程/容器此刻的生命周期位置 |
| `health`（健康） | `disabled` `unknown` `starting` `healthy` `unhealthy` | 探活结果；`starting` 表示检查未通过但仍在健康检查的启动宽限期（`start_period`）内 |
| `intent`（当前意图） | `running` `stopped` | 用户此刻希望它怎样 |

由此派生出首页用的 `sync`：

| `sync` | 条件 | 首页呈现 |
|---|---|---|
| `ok` | 意图与阶段一致，且健康 | 正常 |
| `converging` | 正在启动/停止/退避重试 | 进行中 |
| `drifted` | 意图是运行，但没在运行或不健康 | **应开未开（醒目）** |
| `held` | `enabled` 为真但被手动停止 | 手动暂停（提示，不报警） |
| `unknown` | 来源暂时无法观测（例如 Docker 守护进程不可用） | 状态未知（单独计数，按来源合并成一条提示，不算应开未开，不自动修复） |

`drifted` 再分两种（`drift`）：`should_run` 是"应开未开"（该运行却没在运行或不健康），`should_stop` 是"不该运行却在运行"。两者的文字和计数分开，任何地方都不把一个正在运行的服务叫"应开未开"。

另外有一个与 `sync` 无关的标记 `flapping`（频繁重启）：在 `flapping.window`（默认 10 分钟）内重启了至少 `flapping.restarts`（默认 3）次，不管此刻是否在运行，都在列表、卡片和"需要处理"里提示，免得两次崩溃之间看起来一切正常。

状态里还有几项补充信息（都由 Provider 观测、核心汇总，与上面三个维度互不影响）：

- `reason_code` / `reason_params`：用稳定的代码说明观测到的状态（例如容器不存在、守护进程不可用），界面按代码翻译。
- `boot_setting` 与 `boot_mismatch`：对接类对象自己的开机设置（Docker 的重启策略）；它与 `enabled` 不一致时标出，由用户选择以哪边为准。
- `attributes`：只用于显示的事实（镜像、端口、日志驱动……），永不包含密钥。
- 按当前状态收窄的能力（暂停的容器不能启动、不存在的容器不能启停），以及说明某项能力为何不可用的 `capability_notes`。
- 服务停止后，健康一栏清除（配了健康检查的为"未知"，否则为"未启用"），重新启动后重新计算；新进程实例的健康也从"未知"开始。

`enabled` 与 `intent` 的区别沿用 systemd 的习惯：

- `enabled`（写在 Spec 里）：开机后是否应该运行。
- `intent`（运行态）：现在是否应该运行。开机时重置为 `enabled` 的值；点"停止"只改 `intent`，除非同时勾选"取消开机自启"。

---

## 4. 总体架构

```text
┌──────────────────────────────────────────────────────────────┐
│  客户端：Web（Vue 3）  │  CLI（elysian）  │  自动化 / 将来的 AI 接入  │
└───────────────┬──────────────────────────────────────────────┘
                │  REST /api/v1  +  SSE 事件流
┌───────────────▼──────────────────────────────────────────────┐
│ 接入层   路由 · 认证中间件 · 限流 · OpenAPI · 静态资源（内嵌）    │
├──────────────────────────────────────────────────────────────┤
│ 应用层   Job 引擎 · 调和器 · 依赖编排 · 开机会话 · 发现/纳管      │
├──────────────────────────────────────────────────────────────┤
│ 领域层   Unit · Spec · Status · Capability · Group · Event     │
├───────────────┬──────────────┬───────────────┬───────────────┤
│ Provider      │ Probe        │ LogSource     │ Notifier      │
│ process       │ tcp/http/cmd │ file          │ webhook       │
│ docker        │ （可扩展）    │ docker        │ onebot（QQ）   │
│ systemd       │              │ journald      │ （可扩展）     │
│ （可扩展）     │              │               │               │
├───────────────┴──────────────┴───────────────┴───────────────┤
│ 基础设施  事件总线 · Spec 文件存储 · SQLite · 密钥存储 · 调度器   │
└──────────────────────────────────────────────────────────────┘
```

依赖方向只能自上而下。领域层不依赖任何具体 Provider；Provider 之间互不依赖。

---

## 5. Spec 格式

每个 Unit 一个 YAML 文件，放在 `units.d/`。带 `apiVersion`，以后字段演进时可以自动迁移。

### 5.1 进程类（带虚拟环境的 Python）

```yaml
apiVersion: ops/v1
kind: Unit
metadata:
  name: gpt-sovits
  title: GPT-SoVITS API
  group: ai
  tags: [python, gpu]
spec:
  provider: process
  enabled: false              # 开机不自动起，需要时手动拉起
  protected: false
  process:
    type: daemon              # daemon | oneshot
    command: [python, api_v2.py]
    cwd: /home/you/GPT-soVITS
    runtime:                  # 运行环境预设，展开为 PATH 等环境变量
      type: python-venv
      path: env
    env: { HF_ENDPOINT: "https://hf-mirror.com" }
    env_file: .env
    restart: { policy: on-failure, delay: 3s, max_delay: 60s, stable_after: 60s }
    stop: { signal: TERM, timeout: 10s, kill_tree: true }
    logs: { max_size: 20MB, keep: 5 }
  health:
    type: http
    url: http://127.0.0.1:9880/
    interval: 15s
    timeout: 3s
    failures: 3
    start_period: 180s        # 启动宽限期：期间检查失败不计数，健康显示为 starting
    on_unhealthy: restart     # none | restart | notify
  depends_on: []
```

`runtime` 是预设机制：`python-venv`、`node-nvm`、`shell-login` 等只是把环境变量和解释器路径展开成普通的 `command`/`env`，核心不认识它们。以后加 `conda`、`uv` 只是加一个预设。

### 5.2 对接类（Docker / systemd）

对象的生命周期定义归外部系统所有，Spec 只是一层"覆盖"：

```yaml
apiVersion: ops/v1
kind: Unit
metadata: { name: napcat, title: NapCat QQ, group: bot }
spec:
  provider: docker
  enabled: true
  docker: { container: napcat }   # 按容器名引用，创建后不可改
  health: { type: tcp, port: 6099 }
---
apiVersion: ops/v1
kind: Unit
metadata: { name: bticket-monitor, title: B站票务监控, group: monitor }
spec:
  provider: systemd
  enabled: true
  systemd: { scope: user, unit: bticket-monitor.service }   # 纳管后不可改
```

### 5.3 通用字段

| 字段 | 说明 |
|---|---|
| `enabled` | 开机后是否应运行 |
| `protected` | 受保护服务，停止/重启需要二次确认（见 13.3） |
| `access_path` | 接入通道单元（见 13.3）；自动包含 `protected` 的全部行为，只能由管理员会话或本机通道设置 |
| `depends_on` | 依赖的 Unit 及条件（`started` / `healthy`），决定批量启动顺序 |
| `health` | 健康检查；与 Provider 无关，任何 Unit 都能配。`start_period` 是启动宽限期：实例启动后这段时间内检查失败不计入失败次数，健康显示为 `starting`，第一次通过即结束宽限期 |
| `notify` | 该 Unit 的通知规则（覆盖全局规则） |
| `links` | 相关链接（Web 界面地址等），在详情页显示为快捷入口 |
| `auto_repair` | 可选；`drifted` 时是否由调和器自动修复。缺省取 Provider 的默认值（进程类开启，对接类关闭，见 7.1） |

修改何时生效由 Provider 决定：Provider 通过 `ConfigFingerprinter` 给出"进程相关配置"的指纹，启动时记入运行态；保存后的指纹与运行中实例的不同，状态里就有 `restart_required`，需要重启才生效，其余修改立即生效。process Provider 把整个 `process` 段落算作进程相关配置。

Unit 名称（`metadata.name`）在同一节点内唯一，与 Provider 无关；`units.d/` 下一个文件可以包含多个以 `---` 分隔的 Unit。

### 5.4 分组（`kind: Group`）

每个分组一个文件 `groups.d/<name>.yaml`，文件名与 `metadata.name` 一致：

```yaml
apiVersion: ops/v1
kind: Group
metadata:
  name: bot
  title: 机器人
spec:
  order: 10            # 小的在前；相同时按名称
  description: QQ 机器人及其依赖
```

排列顺序：已定义的分组按 `order`、名称；然后是 Unit 引用了但没有定义的名称；最后是"未分组"。手改文件在下次读取时生效；有错误的文件和 Unit 的 Spec 错误一样出现在总览的配置错误里，不影响其它分组。

---

## 6. Provider

### 6.1 接口

必须实现的最小接口，加上若干**可选接口**。核心用接口断言判断某个 Provider 是否具备某项能力，并据此生成 Unit 的 Capability。

```go
// 必须实现
type Provider interface {
    Kind() string
    Validate(spec RawSpec) error
    Schema() JSONSchema                           // 驱动前端表单
    Observe(ctx, ref Ref) (Observation, error)    // 拉取当前状态
    Start(ctx, ref Ref, opt StartOptions) error
    Stop(ctx, ref Ref, opt StopOptions) error
}

// 可选能力
type Watcher    interface { Watch(ctx, sink chan<- Observation) error }      // 推送式状态变化
type Discoverer interface { Discover(ctx) ([]Discovered, error) }            // 自动发现
type Logger     interface { Logs(ctx, ref Ref, q LogQuery) (LogStream, error) }
type Statser    interface { Stats(ctx, ref Ref) (Stats, error) }             // CPU / 内存
type Restarter  interface { Restart(ctx, ref Ref) error }                    // 原生重启，否则核心用停+启
type BootToggler interface { SetBoot(ctx, ref Ref, on bool) error }          // 同步外部的开机自启设置
type Execer     interface { Exec(ctx, ref Ref, cmd []string) (ExecSession, error) } // 预留：网页终端
type Adopter    interface { Adopt(ctx, ref Ref) (Observation, error) }       // 管理器启动时重新接管存活的实例
type Forgetter  interface { Forget(ctx, id UnitID) }                         // Unit 被删除后释放监督状态（不停止任何东西）
type Defaulter  interface { Defaults() ProviderDefaults }                   // 通用字段的 Provider 级默认值（如 auto_repair）
type CapabilityLimiter interface { DeniedCapabilities(ref Ref) []Capability } // 按 Unit 收回能力（如 systemd 单元没有 exec）
type Templater  interface { Templates() []Template }                        // 新建表单的起步模板
type Preflighter interface { Preflight(ctx, spec RawSpec) []PreflightIssue } // 保存前检查文件、目录等，只产生警告
type ConfigFingerprinter interface { Fingerprint(spec RawSpec) (string, error) } // 进程相关配置的指纹，决定哪些修改需要重启才生效
```

所有扩展点接口（Provider 及可选接口、Probe、LogSource、SpecStore/StateStore、AuthProvider、Policy、Notifier、AlertEvaluator、Responder）都定义在 `internal/core`，实现包只依赖 `core`。注册表是 `core.Registry[T]` 的实例，由组装层（`internal/app`）创建并登记实现，不使用包级全局注册。process Provider 内部的 `Runner` 与 `Runtime` 两个扩展点只对 process 有意义，接口与注册表放在 `internal/provider/process` 下。

Provider 在启动时向注册表登记。核心对 Provider 的调用都带超时和错误隔离：一个 Provider 挂掉（比如 Docker 守护进程没起），只影响它名下的 Unit，标记为 `unknown`，不影响其它。

### 6.2 process（自有进程托管）

这是替代现有 `manager.py` 核心能力的部分，有三个相对现状的关键改进：

**管理器重启不连带重启服务。** 现有实现在管理器重启时会先清理旧进程再重新拉起，frp 因此断一下，SSH 22022 会闪断。新实现：

- 子进程用独立会话（`setsid`）启动，管理器退出不影响它们。
- 标准输出/错误直接写到日志文件的文件描述符，不经过管理器的管道。
- 运行态记录 `pid + 进程启动时间`（取自 `/proc/<pid>/stat`），管理器启动时据此**重新接管**；启动时间不匹配说明 pid 已被复用，按进程已退出处理。
- 接管后的进程不是管理器的子进程，无法 `wait`，改用 `pidfd`（内核 6.8 可用）监听退出。

**进程树完整清理。** 停止时先向进程组发 `TERM`，超时再 `KILL`，避免留下孤儿。

**Runner 抽象。** process Provider 内部再分一层 Runner：

| Runner | 说明 | 阶段 |
|---|---|---|
| `native` | fork/exec + 进程组 + pidfd，零外部依赖 | 首个实现 |
| `systemd-run` | 用 systemd 用户级临时单元托管，获得 cgroup 级进程跟踪和资源限制（内存上限、CPU 配额） | 预留 |

本机 `Linger=yes`，`systemd-run` 路线可行；先做 `native` 是为了不依赖 systemd 也能跑。

其它：`oneshot` 类型用于开机只跑一次的脚本；重启退避沿用现有策略（延迟翻倍到上限，稳定运行一段时间后重置）。

### 6.3 docker

- 经 unix socket（`providers.docker.socket`，默认 `/var/run/docker.sock`）直接调 Docker Engine API，不用官方 SDK（ADR-0011）。请求固定 API 版本 `v1.44`，连接时核对守护进程支持的版本范围。
- **接口白名单**：只调用列出容器、查看容器、启动、停止、重启、更新重启策略、读日志、单次资源统计、事件流、版本这几个端点；创建、删除、执行命令、拉取镜像、网络、卷没有代码路径，测试用的伪造守护进程拒绝白名单之外的任何请求。
- **敏感信息**：查看容器的返回只解析白名单字段，环境变量、挂载源路径、命令行参数不读、不存、不出 API。
- Spec 是 `spec.docker.container`（按容器名引用，容器重建后服务仍有效）。`Validate` 只查格式；容器不存在是预检警告。
- 状态映射：`created`→停止，`running`→运行（pid、启动时间），`restarting`→退避（重启次数），`removing`→停止中，`exited` 0→已退出，`exited` 非 0 与 `dead`→失败（OOM 时原因码 `oom_killed`），`paused`→未知（`container_paused`，只能停止、重启），容器不存在→未知（`container_missing`），守护进程不可用→未知（`docker_unavailable`）。容器自己的 `HEALTHCHECK` 在 Spec 没配健康检查时作为健康值。
- 订阅事件流实现 `Watcher`：每次连上先订阅、再全量观测、再处理事件，断线期间的变化不会漏；守护进程不可用时只有 docker 服务变为未知，按退避重连。
- 启动、停止、重启幂等，重启用 Docker 原生的重启。自动修复默认关闭（Docker 自己有重启策略）。
- **开机自启 = 容器的重启策略**：纳管不改容器；面板里切换开关时同步修改重启策略（开→本来非 `no` 则不变，否则 `unless-stopped`；关→`no`），界面先确认并写明旧值和新值。外部改了策略导致不一致时状态带 `boot_mismatch`，由用户选"以面板为准"或"以容器为准"，不自动修复。
- **删除 = 取消纳管**：只移除面板里的配置，不停止、不删除容器（Provider 通过 `DeletePolicy` 声明）。
- 日志支持尾部与跟随（有无 TTY 两种流格式），断线后按最后一行的时间戳续接、去掉重复；日志驱动不可读时不提供日志能力并说明原因。资源统计用单次统计接口，CPU 按 Docker 的公式由相邻两次采样计算。
- 实现 `Discoverer`：Provider 启用即连接并订阅事件（不等第一个服务），列出全部容器并逐个查看白名单字段；容器的创建、删除、改名和状态事件都会触发一次发现（见 3.2）。
- 预留：按 Compose 项目聚合成一个逻辑 Unit。

### 6.4 systemd

对接方式见 [ADR-0015](../adr/0015-systemd-dbus.md)，行为规格见 [SPEC-0005](../specs/0005-m3-systemd.md) 3.1。

- **Spec** 是 `spec.systemd: {scope, unit}`：`scope: user` 走用户总线（面板自己的用户管理器），`scope: system` 走系统总线；`unit` 以 `.service` 结尾，不能是模板单元。`Validate` 只查格式；单元不存在是预检警告。
- **D-Bus 用 `github.com/godbus/dbus/v5`，方法有白名单**：两条总线都可以调用读取方法（`GetUnit`、`LoadUnit`、`ListUnitsByPatterns`、`Properties.Get` / `GetAll`）和控制方法（`StartUnit`、`StopUnit`、`RestartUnit`、`EnableUnitFiles`、`DisableUnitFiles`、`Reload`）；用户总线另外可以调用 `ListUnitFilesByPatterns`、`Subscribe`，系统总线另外只能问 polkit 的 `CheckAuthorization`。白名单在调用处强制，测试用的伪造 systemd 记录收到的每个调用并证明没有白名单外的成员。
- **系统级单元按面板运行账户的系统权限操作**（[ADR-0018](../adr/0018-systemd-os-permissions.md)、[SPEC-0015](../specs/0015-systemd-os-permissions.md)）：控制经系统总线，由 systemd 决定能不能做。面板观测系统级单元时事先判断：进程的有效用户是 root 则全部允许；否则问 polkit（主体是面板在系统总线上的连接，不允许交互），启停、重启问 `org.freedesktop.systemd1.manage-units`（带 `unit`、`verb`），开机自启问 `manage-unit-files` 和 `reload-daemon`；回答缓存约 1 分钟，问不到按不允许。不允许的能力在这次观测里不可用，`capability_notes` 写 `system_scope_not_permitted`（`params.user` 是运行账户），界面因此不显示这些按钮。声明的能力（`CapabilityLimiter`）不随系统权限变，所以单独请求这些动作仍会生成任务，systemd 拒绝时任务失败，错误是 `forbidden`，写明账户、操作和单元名，提示用 root 运行面板或用 polkit 授权。批量和整组操作按当前能力把它们记为"不支持"跳过。
- **状态映射**：`active`→运行，`activating` / `reloading`→启动中（子状态 `auto-restart` 是 systemd 按 `Restart=` 等待重启→等待重试），`deactivating`→停止中，`inactive` 且 `Result=success`→已停止，其余 `inactive` 与 `failed`→失败（`ExecMainStatus` 为退出码），单元不存在（`LoadState=not-found`）→未知（`unit_not_found`，与 `container_missing` 同样处理），总线不可用→未知（`systemd_unavailable`，`provider_unavailable`）。`NRestarts` 是重启次数，`UnitFileState` 是开机设置（`boot_setting.kind: unit_file_state`）。
- **Watcher**：每次连上总线，先订阅信号（Manager 的 `JobRemoved`、`UnitNew`、`UnitRemoved`，单元对象的 `PropertiesChanged`，以及 systemd 的总线名换主人；用户总线再调 `Subscribe`），再全量观测，再按信号重读对应单元（不信任信号里的值，所以信号乱序无害）。systemd 会卸载没人引用的不活动单元并为此发信号，重新加载又会发信号；面板自己加载引起的这类信号不算变化，按信号重读时也不加载单元，避免"加载—卸载"循环。总线断开时只把这条总线上的单元标为未知，每次断开只发一次观测、只记一次日志，按退避重连（1 秒起，最长 30 秒），重连后全量观测。系统总线不调 `Subscribe`（不在它的白名单里），系统级单元因此另外每 10 秒观测一次。
- **控制**（用户级经用户总线，系统级经系统总线）：`StartUnit` / `StopUnit` / `RestartUnit`（模式 `replace`，实现 `Restarter`），每个都等对应 job 的 `JobRemoved`（带超时，信号先于回复到达也能对上；系统总线不订阅，systemd 照样把 job 的结束信号发给提交它的连接），以 job 结果为成败；开机自启是 `EnableUnitFiles` / `DisableUnitFiles` 后 `Reload`（实现 `BootToggler`）。自动修复默认关闭（`Defaulter`），systemd 有自己的 `Restart=`；删除只移除面板配置（`DeletePolicy`）。
- **日志**：`journalctl [--user] -u <单元> -o json --no-pager`，带行数、起始时间，跟随时加 `-f`；参数由代码固定拼装、不经 shell。`PRIORITY` ≤ 3 的行标为错误。journalctl 不存在、失败或没有权限读系统日志时返回 `logs_unavailable` 并写明原因。可执行文件路径可配置，测试和开发实例用假的 journalctl。
- **资源**：按单元的 `ControlGroup` 读 `/sys/fs/cgroup/<路径>` 下的 `cpu.stat`、`memory.current`、`cgroup.procs`，接入现有采样器。
- **发现**：只列出单元文件在 `~/.config/systemd/user/` 下的用户级 service 单元（模板单元不列，它们已加载的实例列出）；系统自带的单元和系统级单元不列。**面板自己所在的单元**（由 `/proc/self/cgroup` 得出）永不发现，手写的 Spec 指向它时校验失败。纳管按 `UnitFileState` 预选开机自启，既不启动也不停止单元，也不改单元文件。
- **开机**：用户级单元由 systemd 自己在开机时拉起，`boot.start` 看到已在运行就按"已在运行"跳过；没起来的由 `boot.start` 补启动。
- **配置**：`providers.systemd.user_bus` / `system_bus`（D-Bus 地址，默认当前用户的会话总线和 `/run/dbus/system_bus_socket`）、`journalctl`、`cgroup_root`、`timeout`。测试进程拨号默认总线会直接 panic，开发与测试一律用伪造的 systemd（`cmd/fake-systemd`，见开发指南）。

### 6.5 预留的 Provider

| Provider | 用途 |
|---|---|
| `probe` | 只探活、不控制。用于不归自己管但想看状态的东西（VPS 上的端口、外部网站） |
| `remote` | 通过节点代理控制另一台机器上的 Unit（见第 15 节） |
| `exec-plugin` | 外部可执行文件按约定协议（标准输入输出上的 JSON-RPC）实现 Provider，不用重新编译主程序 |

---

## 7. 调和器、Job 与依赖编排

### 7.1 调和器

事件驱动为主，定时全量核对兜底：

1. Provider 上报观测 → 更新 Status → 计算 `sync`。
2. `sync` 为 `drifted` 且该 Unit 允许自动修复 → 提交一个启动 Job。
3. 每 N 秒做一次全量核对，防止漏事件。

对接类 Unit 的自动修复默认关闭（Docker、systemd 自己有重启机制，避免两套机制打架），只展示漂移；进程类默认开启。新建对接类 Unit（纳管）既不启动也不停止对象。默认值由 Provider 通过 `Defaulter` 给出，单个 Unit 可以用 `auto_repair` 覆盖。

自动修复的边界：

- 只对"意图是运行、`sync` 为 `drifted`、阶段为 `stopped`"的 Unit 发起启动 Job（例如开机后还没起、管理器停机期间被外部停掉）。阶段为 `exited`、`failed` 的 Unit 是按自身重启策略结束的，调和器不覆盖重启策略，只展示漂移。
- 同一个 Unit 两次自动修复之间有最小间隔，避免反复提交。
- **等待依赖**（SPEC-0005 3.2）：发起修复前先看 Unit 的直接依赖（任何 Provider 的都算）：依赖不存在、没在运行，或 `condition: healthy` 时没健康，就不提交，状态的 `waiting_for` 写明依赖名，界面显示"等待依赖 X"；依赖的状态一变就重新看等它的 Unit，就绪时立即修复。依赖本身也漂移并允许修复时，它先被修复，于是整条链按拓扑顺序恢复。
- 健康检查配置了 `on_unhealthy: restart` 时，每个"不健康期"只提交一次重启 Job；重启后是新的实例，健康状态从 `unknown` 重新开始计算。
- 崩溃后的退避重启是 Provider 自身的监督行为（process Provider 按 `restart` 策略执行，Docker、systemd 用各自的机制），不经过调和器，也不生成 Job（见 [ADR-0010](../adr/0010-crash-restart-is-provider-supervision.md)）。
- 调和器发起的 Job 使用 `system` 主体（`system:reconciler`），同样经过策略层、落库和审计。

### 7.2 Job

所有变更（包括调和器自己发起的）都走 Job。"变更"指所有改变期望状态或绕开已声明策略的操作；Provider 执行 Spec 里已经声明的监督策略（崩溃后按退避重启）不生成 Job，但每次阶段变化都发布到事件总线（[ADR-0010](../adr/0010-crash-restart-is-provider-supervision.md)）。Job 的特点：

- 有唯一 ID、发起者（用户 / 令牌 / 系统）、目标、步骤、进度、结果。
- 同一个 Unit 同一时刻只允许一个 Job，后来的排队或被拒绝，避免"启动中又点停止"的竞态。
- 批量操作是一个 Job，每个 Unit 一个步骤，前端显示每一步的进度。演练得到的计划就是界面上的预览：执行顺序、计划时就能确定的跳过（启动时已在运行、停止时已停止、不支持该操作）、需要确认的受保护服务。
- 部分失败：某一步失败时，与它无依赖关系的步骤继续；在本次范围内依赖它（含间接依赖，停止时是被依赖的一方）的步骤标为"已跳过"并写明是哪个依赖。结束时 Job 带汇总（成功、失败、跳过各多少）。
- Job 记录落库，同时就是审计日志的来源。

### 7.3 依赖编排

`depends_on` 构成有向无环图。批量启动时按拓扑顺序、分层并行；`condition: healthy` 会等依赖健康后才启动下一层。停止时反向。保存 Spec 时检查环，并检查依赖目标存在。依赖可以跨 Provider：`depends_on` 写名字或完整 ID（例如 process 服务依赖 `local/docker/db` 或 `local/systemd/x`），完整 ID 里的 Provider 必须与那个服务一致。

依赖跨出本次操作的范围时（SPEC-0005 3.2，任务引擎提交时由 `jobs.Expand` 计算）：

- **启动**（单个、批量、整组）：请求带 `with_dependencies` 时，目标依赖闭包里所有没在运行的服务一起加入本次 Job（步骤标 `added: dependency`，界面写"因依赖加入"），按拓扑分层、照常等 `condition: healthy`；面板不能启动的依赖（没有 `start` 能力，例如系统不允许面板启动的系统级单元）不加入，只给警告。不带时计划只给警告"依赖 X 未在运行"。API 默认不带，界面默认勾选。
- **停止**：计划列出所有正在运行、且直接或间接依赖目标的服务作为警告；带 `with_dependents` 时它们一起停止（`added: dependent`），按反向拓扑先停依赖方；受保护的依赖方同样要确认名称。
- 加入的服务和目标一起经过策略层；任何一个不被允许，整个计划被拒绝，拒绝理由写明是哪一个。加入的服务也记在 Job 的 `targets` 里。
- 计划的 `warnings` 只是提示，不阻止执行。

### 7.4 开机

1. 管理器启动时用内核的 boot id 判断是否是新的一次开机。是：清空保存的意图（回到各 Spec 的 `enabled`），新建开机会话。
2. 单元表加载完、调和器开始修复之前，提交一个 `boot.start` Job（系统主体 `system:boot`），目标是所有 `enabled` 的 Unit，按 7.3 分层启动、按 7.2 处理部分失败。它先占住这些 Unit，所以开机拉起不会和自动修复抢。
3. 会话跟踪这些 Unit：步骤开始的时间、就绪时间，或未就绪的原因（启动失败、依赖失败、仍在启动、不稳定、到时仍未就绪）。就绪只看本次拉起之后的状态（实例启动时间、一次性任务的退出时间晚于步骤开始）；配置了健康检查的要求 `healthy`（`starting`、`unknown` 不算，新实例的健康状态从 `unknown` 开始）；没有健康检查的要求连续运行满 `boot.stable_period`（默认 10 秒）。
4. 全部就绪或超过 `boot.settle_timeout`（默认 5 分钟）时会话结束，结论写入数据库并发布 `boot.settled`；此后结论只读，管理器重启不会重算。
5. 管理器在开机过程中重启（同一个 boot id）：会话接着跟踪；被中断的 `boot.start` 标为中断，只给还没起来的 Unit 补提交一个 `boot.start`。

开发实例可以模拟一次新的开机（`elysian serve --dev` 才有，见开发指南）。`boot.start` 结束后，调和器按 `auto_repair` 修复失败或被跳过的 Unit 时同样遵守依赖（见 7.1 的"等待依赖"）：直接依赖没在运行（或 `condition: healthy` 时没健康）就不提交修复，状态的 `waiting_for` 写明在等谁，依赖就绪后的下一次核对再修复；依赖链按拓扑顺序依次修复。

---

## 8. 健康检查

Probe 是独立扩展点，接口只有一个 `Check(ctx) Result`。内置：

| 类型 | 判定 |
|---|---|
| `tcp` | 端口可连接 |
| `http` | 状态码在期望集合内，可选校验响应内容 |
| `cmd` | 命令退出码为 0 |

预留：`log`（日志中出现/未出现某模式）、`script`、`grpc`。检查由统一调度器驱动，带抖动避免同时触发；连续失败达到阈值才判为不健康。

---

## 9. 事件、通知、审计

### 9.1 事件总线

进程内发布订阅。事件类型有稳定的命名和版本：

```text
unit.phase_changed   unit.health_changed   unit.sync_changed
unit.spec_changed    unit.status_changed   spec.invalid
spec.problems_changed                      job.started   job.updated   job.finished
groups.changed       discovered.changed
boot.started         boot.updated          boot.settled
auth.login           auth.failed
alert.pending        alert.fired           alert.acknowledged
alert.resolved       alert.suppressed      notify.failed
approval.created     approval.updated      automation.changed
host.sample（临时事件）
```

`spec.invalid` 表示 `units.d/` 下某个文件校验失败（原有服务不受影响），载荷里带文件名和逐字段的错误。`spec.problems_changed` 在加载失败的文件集合发生任何变化时发布（文件变为无效、修好、或无效文件被删除），载荷是当前完整的问题列表，客户端用它替换已显示的错误，不会留下过期的提示。

`discovered.changed` 在收件箱内容（对象集合、属性与状态、来源可用性）变化时发布，载荷是当前数量，前端据此刷新导航角标与收件箱。阶段、健康、状态事件只在值真的变化时发布（`from` 与 `to` 不同）。

`alert.*` 是告警生命周期的每一步（M4），`notify.failed` 是一条通知重试后仍然失败；AI 将来订阅它们来响应告警。

`host.sample` 是**临时事件**（SPEC-0008）：主机采样器每次采样发布一次，只带当前值；它没有事件编号、不落库、不重放，只送给过滤条件里点名要它的订阅者（告警子系统、在 `type` 里写了它的 SSE 连接）。SSE 连接带 `host_interval` 快于记录间隔时（SPEC-0009），它的 `host.sample` 改由实时采样器直接送给这条连接，不经过事件总线，所以告警子系统只看到记录样本。

订阅者：SSE 推送、事件落库（历史时间线）、告警子系统、指标。新增订阅者不影响发布方。

### 9.2 通知

Notifier 接口 `Send(ctx, Message)`，只负责"把一条消息送到某个渠道"；`NotifierFactory` 按渠道配置创建它。内置 `qq`（OneBot 11 HTTP，复用机器上的 NapCat）、`bark`、`serverchan` 和带 HMAC 签名的 `webhook`（M4）。渠道配置在 `notify.yaml`，密钥只在 `secrets.yaml`（0600），接口从不返回原文。预留邮件、Telegram 等。

什么情况下发、发给谁、如何去重、静默、合并、夜间免打扰，以及开机报告，由告警子系统决定，见 [告警](alerting.md)。服务器整台失联时由 VPS 上的 `elysian sentinel` 发通知（告警设计第 8 节）。

### 9.3 审计

登录、Spec 变更（保留变更前后内容）、所有 Job 都记录，可在界面上按 Unit 或时间查询。

---

## 10. 日志与资源统计

- **LogSource** 接口统一三种来源：文件、Docker、journald。能力包括取尾部 N 行、按时间范围取、实时跟随。
- 实时日志用 SSE 推给前端；前端用虚拟滚动，支持暂停、搜索、ANSI 颜色。
- 自有进程的日志由本系统轮转（大小和份数可配）。因为进程直接写日志文件（不经过管理器的管道），轮转用"复制后截断"（进程以 `O_APPEND` 打开文件，截断后接着写在新的文件末尾）；复制与截断之间写入的极少量内容可能丢失。实时跟随能识别截断和改名两种轮转：截断按内容判断（读取位置之前的一小段指纹不再吻合即视为已轮转，文件长回原来的长度也认得出；一次读取还要再读一遍确认，防止读到新旧拼接的内容），从 `.1` 副本补回尚未读到的内容（副本必须能证明是接着读的那份内容），然后从新文件开头继续。永远不输出半行；补不回来时不猜测，输出一个"此处可能有日志被跳过"的标记（API 里是 `gap`），界面据此提示。
- 资源统计（CPU、内存）采样进内存环形缓冲：细粒度（每 10 秒一个点，一小时）和每分钟一个点（聚合，24 小时，`range=6h|24h` 用），供详情页画图和总览的迷你曲线（`/stats/sparklines` 把近一小时切成 24 段求平均，一次返回所有服务）。每个结束的分钟同时写进 SQLite 表 `unit_minutes`（平均与最大的 CPU、内存，最后的 CPU 秒数与进程数），保留 `retention.metrics`（默认 30 天）；启动时用它把分钟缓冲（24 小时）和细缓冲之前的一小时垫上，所以重启只丢正在累计的那一分钟（SPEC-0019）。`range=7d|30d` 从表里读，在 SQLite 里聚合成 10 分钟、1 小时，正在累计的桶不返回，带弱 ETag。预留 `/metrics` 给 Prometheus。

### 10.1 主机资源（SPEC-0008）

`internal/host` 采样面板所在的机器本身，和上面按服务的采样互相独立：

- **来源**：只读 `/proc`、`/sys`（根目录可配置：`host.proc_root`、`host.sys_root`，测试和开发实例指向 `testdata/host/` 的夹具），不用 cgo。CPU（`/proc/stat`、`/proc/loadavg`）、内存与压力（`/proc/meminfo`、`/proc/pressure/memory`）、磁盘容量（`/proc/mounts` 里的真实文件系统，复用 `statfs`）、磁盘吞吐（`/proc/diskstats`，只算 `/sys/block` 里的物理盘）、网络（`/proc/net/dev`，默认排除 `lo`、`veth*`、`br-*`）、温度（`/sys/class/hwmon`，每个设备一条取最高值；同名多设备按设备拆开，带硬件的 `temp*_max`、`temp*_crit` 作为偏高线和危险线；显卡的 hwmon 不算，见 SPEC-0024）、电源（`/sys/class/power_supply`）。
- **采样**：每 5 秒一次；速率类由两次采样的差值算出，第一次只做基线；计数器回退或网卡重新出现时丢弃这一个差值。主采样器从不等待 GPU。
- **GPU**：扩展点 `GPUCollector`，按 NVIDIA、AMD、其它的顺序探测 `/sys/class/drm/card*`，每块卡只归一个采集器。NVIDIA 用一个常驻的 `nvidia-smi --query-gpu=… -lms 5000`（15 秒没有输出判 `stale`，杀掉后退避重启，最长 5 分钟；进程带 `Pdeathsig`，随面板退出），每 30 秒再查一次 `--query-compute-apps` 把显存归到服务。每块卡有状态 `ok`、`no_metrics`、`driver_error`、`stale`。
- **显存归属**：进程是服务的主进程或其子孙（看 `Status.PID`），或者它所在的 cgroup 属于某个服务。后者由 Provider 的可选接口 `ProcessOwner` 判断：systemd 看单元的 `ControlGroup`，docker 看 cgroup 路径里的容器 ID；核心代码不按 Provider 类型分支。
- **存储**（SPEC-0019）：5 秒样本在内存里保留 1 小时；每分钟的平均值和最大值（速率只存平均值）压成 JSON 写进 SQLite 表 `host_minutes`。每写完一分钟，跨过 10 分钟边界就由这 10 分钟写一条 10 分钟汇总，跨过整点再由 6 条 10 分钟汇总写一条 1 小时汇总（表 `host_rollups`，格式同分钟）；启动时补齐停机期间漏掉的桶。三者都保留 `retention.metrics`（默认 30 天），每小时清理。内存里常驻 7 天的 10 分钟汇总和保留期内的 1 小时汇总（共约 1700 个点）。`GET /host/series` 的 `1h` 用 5 秒样本（启动后先用库里最近一小时的分钟垫上），`6h`、`24h` 读分钟，`7d`、`30d` 直接用内存里的汇总，正在累计的桶不返回，数值按显示精度取整；编码好的响应按「范围 + 类别」缓存，新桶写入时作废，带弱 ETag，`If-None-Match` 匹配时回 304。面板没在采样的时间留空，不插值。
- **实时采样器**（SPEC-0009）：和记录采样器完全分开、按需运行。有 SSE 连接要求快于 5 秒的 `host_interval` 时才启动，按所有连接里最快的间隔采样，最后一个连接断开 10 秒后停止；它有自己的 `Collector`（自己的上一次计数器），只读便宜的来源（`CollectFast`：CPU 与负载、内存、磁盘吞吐、网络），磁盘容量、温度、电源沿用记录样本的最新值并带上它的采样时间。GPU 最快每 500 毫秒读一次：NVIDIA 另起一个 `nvidia-smi -lms <间隔>`（不查进程，显存归属沿用主读取进程的），只在需要时运行；AMD 的 sysfs 同样不快于 500 毫秒。实时样本直接分发给订阅的连接（每条连接只保留最新的一个，按自己的间隔取），不进事件总线、不进内存环形缓冲、不写库，所以记录和告警完全不变。
- **接口与事件**：`GET /host`（含实时采样器的状态 `live`）、`/host/series`、`/host/top`（权限 `host:read`），以及临时事件 `host.sample`（9.1；事件流的 `host_interval`）。
- **告警**：四条内置规则 `host_memory_low`、`host_cpu_saturated`、`gpu_overheat`、`power_on_battery`，硬件不存在时"不适用"，见 [告警](alerting.md) 第 3 节。
- 非 Linux 系统上采样器不运行，`GET /host` 返回 `supported: false`。

---

## 11. 存储

| 数据 | 位置 | 理由 |
|---|---|---|
| Unit Spec | `units.d/*.yaml` | 可手改、可进 Git、可整目录备份迁移 |
| 分组定义 | `groups.d/*.yaml` | 同上；与 Unit 分开，删分组不动 Unit |
| 全局配置 | `config.yaml` | 监听地址、Provider 开关、通知渠道 |
| 密钥 | `secrets.yaml`（权限 600） | 与 Spec 分离；Spec 里用 `secret://名字` 引用，API 永不返回明文 |
| 资源数据（`retention.metrics`，默认 30 天） | `data/ops.db` 的 `host_minutes`、`host_rollups`、`unit_minutes` | SPEC-0008、SPEC-0019；每小时清理 |
| 事件、Job、审计、会话、开机记录、忽略列表、Unit 的当前意图 | `data/ops.db`（SQLite） | 需要查询和保留策略；意图在新的一次开机时清空，回到 Spec 的 `enabled`；忽略列表（表 `discovered_ignored`：Provider、对象名、时间、操作人）按名字匹配，同名重建仍忽略 |
| 进程运行态（pid、启动时间） | `run/*.json` | 管理器重启后接管用，必须在数据库不可用时也能读 |

规则：

- 网页上的编辑最终都落成对 `units.d/` 的原子写入；监听目录变化，手改文件同样即时生效。两条路径走同一套校验。
- SQLite 用纯 Go 驱动，不需要 CGO，交叉编译简单。
- 数据库结构带版本号，启动时自动迁移。
- 存储层有接口隔离，将来多节点时可换成中心化存储。
- 文件权限（SPEC-0013 B7）：运行目录和面板自己的目录（`units.d/`、`groups.d/`、`alerts.d/`、`data/`、`logs/`、`run/`）0700，其中的文件和 `config.yaml`、`notify.yaml`、`secrets.yaml`、`cli-token` 0600（可执行文件 0700）。面板新建的文件都按这个权限创建；每次启动时检查这些路径，更宽的就去掉组和其他人的权限并逐条记日志。只动属于面板用户的文件，不跟随符号链接；运行目录里不是面板的东西（`frp/`、备份文件、二进制本身）不动，运行目录 0700 已经挡住了其他用户。

---

## 12. API

### 12.1 约定

- 前缀 `/api/v1`，JSON；破坏性变更才升大版本。
- 用 OpenAPI 描述，前端的类型定义和 CLI 都从它生成。
- 统一错误结构：`{ "error": { "code": "unit_busy", "message": "...", "details": {} } }`。
- 变更类接口返回 `202` 和 Job ID，不阻塞等待结果。
- 变更类接口都支持 `dry_run=true`：只返回"将要做什么、按什么顺序、是否需要审批"，不执行。
- 变更类接口都接受 `Idempotency-Key` 请求头，重复提交不会重复执行。
- 每个请求都归属于一个主体（Principal：用户、令牌或 AI 代理），先过策略层再执行（见 13.4）。
- 实时更新用 SSE（单向推送足够，穿透 nginx 和 frp 更省心）；WebSocket 留给将来的网页终端。

### 12.2 资源

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/overview` | 首页汇总：各 `sync` 计数、分组概览、本次开机摘要 |
| GET | `/units` | 列表，支持按节点、分组、标签、Provider、`sync` 筛选 |
| POST | `/units` | 新建（进程类）或纳管（对接类） |
| GET / PUT / DELETE | `/units/{id}` | 详情（Spec + Status + Capability）/ 修改 / 删除 |
| POST | `/units/{id}/actions/{start\|stop\|restart}` | 单个操作 |
| POST | `/actions/batch` | 批量操作，目标可以是 ID 列表、分组、标签或全部 |
| GET | `/units/{id}/logs` | 日志；`follow=1` 时为 SSE 流 |
| GET | `/units/{id}/stats` | 资源曲线 |
| GET | `/stats/sparklines` | 所有服务近一小时的 CPU 迷你曲线（24 段，每段 150 秒平均，空段为 `null`），总览和列表一次请求画完所有行 |
| GET | `/units/{id}/events` | 该 Unit 的历史时间线 |
| GET | `/discovered` | 未纳管收件箱（可按 Provider 筛选、带 `include_ignored`），附各来源是否可用 |
| POST | `/discovered/{provider}/{name}/{adopt\|ignore\|unignore}` | 纳管（生成 Spec，走 `unit.apply`）、忽略、取消忽略一个对象（R3） |
| POST | `/discovered/adopt`、`/discovered/ignore` | 批量纳管 / 忽略：一个任务、每个对象一步，部分失败不影响其余（R3） |
| GET | `/groups`、`/providers`、`/nodes` | 分组、Provider（表单 Schema、模板，以及 `display`：板块代码、标题、图标、排序，由 Provider 自己声明）、节点 |
| GET | `/jobs`、`/jobs/{id}` | 任务列表与进度 |
| GET | `/boots`、`/boots/{id}` | 开机会话 |
| GET | `/events/stream` | 全局 SSE 事件流 |
| GET | `/audit` | 审计日志 |
| POST | `/auth/login`、`/auth/logout`；GET `/auth/me` | 会话 |
| GET / POST / DELETE | `/tokens` | API 令牌管理 |
| GET | `/units/{id}/diagnosis` | 排障用的打包信息：状态、最近事件、日志尾部 |
| GET | `/host`、`/host/series`、`/host/top` | 主机资源：当前值与能力、曲线（`1h`/`6h`/`24h`/`7d`）、托管服务按 CPU、内存、显存的占用排行（SPEC-0008） |
| GET | `/alerts`；POST `/alerts/{id}/ack` | 告警列表与确认 |
| GET / POST / PUT / DELETE | `/alert-rules` | 告警规则 |
| GET | `/approvals`；POST `/approvals/{id}/{approve\|reject}` | 待审批的操作 |
| GET / PUT | `/policy` | 策略规则 |
| POST | `/automation/pause`、`/automation/resume` | 一键暂停/恢复所有自动化与 AI 操作 |
| GET | `/healthz` | 存活检查，免认证 |

### 12.3 CLI

`elysian` 是同一个二进制的子命令，只是 API 客户端：`elysian status`、`elysian start <unit|@group>`、`elysian logs -f <unit>`、`elysian apply -f unit.yaml`。本机默认读本地令牌，免登录：`elysian admin init` 创建第一个管理员时，同时生成一个 `admin` 作用域的令牌，存在 `$ELYSIAN_HOME/cli-token`（权限 600）；CLI 从运行中的管理器写下的 `run/http.addr` 得知监听地址。

例外：`serve`（运行管理器）、`admin init` / `admin passwd`（直接操作本机数据库，管理器不必运行）、`import-legacy`（离线转换文件）不经过 API。

---

## 13. 认证与安全

### 13.1 认证

- **AuthProvider 接口**。首个实现是本地账号密码（argon2id 哈希），会话用 HttpOnly + SameSite Cookie。
- 登录失败按来源限流并临时锁定（沿用现有 5 次锁 5 分钟的策略）。
- **API 令牌**带作用域（只读 / 操作 / 管理），供 CLI 和自动化使用，可单独吊销。
- 预留：TOTP 二次验证、OIDC 单点登录。
- 数据模型里保留用户和角色（管理员 / 操作员 / 只读），当前只有一个管理员。

### 13.2 安全边界

- 默认只监听 `127.0.0.1`。对外有三种形态，面板的防护在每种形态下都一样（SPEC-0013 C1–C5，见 13.5）：面板自己提供 HTTPS（`tls`，证书文件或 ACME）直接对外；经部署者自己的 TLS 反向代理；SSH 隧道。
- 本系统的本质是"通过网页执行任意命令"，所以：编辑 Spec 仅管理员可做；所有写操作校验 CSRF；所有变更进审计。
- 密钥不进 Spec、不进日志、不出 API。

### 13.3 受保护服务与接入通道

`protected: true` 的 Unit 停止或重启需要输入名称确认。原因很具体：**面板本身经 frp 对外，SSH 也经 frp**，在网页上停掉 frp 等于把自己锁在外面。

`access_path: true` 是更强的属性（[ADR-0013](../adr/0013-access-path-and-nginx.md)）：它自动包含 `protected` 的全部行为，并且"能不能远程关掉它"由部署者在配置文件里定的档位决定，API 改不了档位。关闭类动作指停止、禁用、删除、取消纳管，以及修改定义里能让它不再可用的字段：把 `access_path` 改为 `false`、改 `enabled`、改 `provider` 或来源自己的一节（`systemd`、`docker`、`process`）（SPEC-0013 B3，`core.AccessPathSpecChanges`；`locked` 下对所有主体返回 403 并在 `details.fields` 列出字段，对这些字段原有的"创建后不可改"检查排在档位之后）。其余字段照常可改。接入通道单元管理的对象（systemd 单元、容器）不能再被另一个单元管理（校验器拒绝，`duplicate`），否则另建一个普通单元就能把它停掉。

| `policy.access_path` | 管理员会话（含本机通道） | 令牌、AI |
|---|---|---|
| `locked` | 拒绝 | 拒绝 |
| `confirm`（默认） | 允许，输入名称确认 | 只有带 `access_path:close` 的语句才允许 |
| `off` | 与普通受保护服务相同 | 按普通权限 |

- 拒绝时返回 `forbidden`，原因码 `access_path_locked`，写明当前档位；演练（`dry_run`）给出同样的结论。
- 批量与整组操作默认跳过接入通道单元，计划里写"跳过：接入通道"，其余步骤照常执行。
- **重启**在所有档位下都允许，并且带看门狗：后端把它做成一个原子 Job（停止 → 启动 → 等待恢复），恢复由 Provider 的可选接口 `RecoveryChecker` 判定（systemd：回到 `active` 并连续运行满 10 秒；单元可以另配本机 HTTP 探测，内置判定 `frp_all_running` 要求 frpc 管理接口报告所有代理都在运行）。默认 30 秒内没恢复就再启动一次，仍失败则 Job 失败、Unit 保持"应运行"。
- **自动恢复定时器**：`confirm` 档下关闭时可选择 N 分钟后自动恢复，定时器由 systemd 持有（`systemd-run --user --on-active=…`），面板在这期间被关掉也照样触发；手动启动时先取消定时器。
- 界面把接入通道单元集中在总览最上方的 `ACCESS · 接入通道` 板块（带锁标记），主操作是"重启"；关闭类操作按后端返回的可用动作显示，`locked` 时注明"已由部署者锁定"。
- 重启和恢复判定都在服务端执行，不依赖浏览器连接（面板自己也可能经过这条通道）。

### 13.4 主体、权限与策略层

每个请求都归属于一个**主体**（Principal），类型有四种：`user`（登录的人）、`token`（脚本和 CLI）、`agent`（AI）、`system`（管理器自身的组件：调和器、健康检查、开机会话；不能通过 API 获得）。

主体持有若干**授权语句**，每条是"权限 × 资源范围 × 效果"（[ADR-0014](../adr/0014-fine-grained-permissions.md)）：

- 权限是固定词表（`internal/core/permissions.go`，带版本），格式 `资源:动作`，例如 `units:read`、`units:control`、`units:stop`、`access_path:close`、`automation:pause`；`tokens:manage`、`policy:manage`、`automation:resume`、`approvals:decide` 是**禁区**，只有 `user` 主体能做，任何令牌或 AI 都拿不到，写死在代码里。
- 资源范围三选一：全部、按来源（`providers`）、按服务（`units`）。
- 效果有 `allow`、`require_approval`、`deny`（`deny` 优先于 `require_approval`，后者优先于 `allow`）；`allow` 和 `require_approval` 语句可以带条件：预算、冷却、影响范围、时段、来源 IP、先计划后执行（M5，SPEC-0007 3.1）。

每个 API 操作在 `api/openapi.yaml` 里用 `x-ops-permission` 标注它需要的权限，测试保证没有遗漏、取值在词表内、路由与文档一一对应。用户按角色取语句（管理员、操作员、只读），令牌按创建时的模板或逐项选择取语句。

所有变更在生成 Job 之前都经过**策略层**：输入是（主体、权限、动作、目标、来源地址、计划状态），输出是 `allow`、`require_approval` 或 `deny`。判定顺序：禁区 → 显式拒绝 → 语句覆盖与资源范围 → 条件 → 接入通道档位（13.3）→ 效果 → 全局总开关；默认拒绝，批量和整组要求每个目标都被覆盖。只读接口按资源范围过滤结果而不是报错。风险等级仍然计算并写进审计，但 M3 起不再决定放行。策略层是独立扩展点；`POST /policy/explain` 用同一段代码给出每一步的结论。

**审批与总开关**（M5，SPEC-0007 3.1–3.2）：命中 `require_approval` 的变更生成 `pending_approval` 的 Job 和一张审批单（计划及其哈希、主体链、理由、命中的语句、过期时间），经 `approval` 路由提醒；只有 `user` 能批准或拒绝，批准时重新计算计划、哈希不同就作废。`POST /automation/pause` 拉手刹后，`agent`、`token` 和告警处置主体的变更一律拒绝，只有人能 `resume`，状态持久化。

**本机通道**：面板同时监听 `$ELYSIAN_HOME/run/elysian.sock`（0600；改名前叫 `run/ops.sock`，客户端在新套接字不存在时仍会尝试旧名字，SPEC-0011），用 `SO_PEERCRED` 取对端 uid，等于面板自身 uid 时按本机管理员会话处理（渠道 `local`），其它 uid 拒绝；本地 CLI 默认走它，不再需要 `cli-token`。经 TCP 来的请求永不算本机，不论来源地址和 `X-Forwarded-For` 是什么。套接字上的请求同样过策略层和审计。

**AI 代理**（M5，SPEC-0007 3.3）：代理是有名字的 `agent` 主体；长期凭证 `ops_agt_` 只能换会话凭证 `ops_ses_`；人委托时有效权限取交集，主体类型仍是 `agent`；吊销与删除级联作废会话。审计记录主体链，可按链筛选。日志、事件和诊断输出前统一脱敏。

**MCP**（M5，ADR-0016）：`elysian mcp` 是跑在 AI 所在机器上的 stdio MCP 服务，工具从 OpenAPI 生成并按权限过滤，所有判定仍在面板；配置见 [接入 AI](../guides/ai.md)。

**告警自动处置**（M5，SPEC-0007 3.6）：告警可以绑定运行手册，由面板以 `system:alert/<规则名>` 的即时授权自动重启或启动，经过同一个策略层，默认全部关闭，见[告警设计](alerting.md)第 9 节。

完整设计见 [AI 接入与安全](ai-access.md)。

### 13.5 自身加固（SPEC-0013）

面板的稳定和安全只靠它自己，前面有没有反向代理都一样。下面几条是写死的不变量：

- **后台循环不会把面板带走**（A6）：每个长期运行的循环（调和与各来源的监听、健康检查、资源与主机采样、实时采样、告警与接入通道检查、发现、定义目录的监听、开机会话、事件落库、审批过期、保留期清理、登录与准入的汇总日志、systemd 信号分发、进程日志轮转）都经 `core.RunLoop` 运行：panic 被恢复，记一条带调用栈的错误日志，按 1 秒起、每次加倍、最多 1 分钟的退避重新运行这个循环。循环自己启动的子任务在退出（包括 panic）时先取消再等待，所以重跑不会留下重复的子任务；只在正常结束时关闭的订阅在 panic 后继续使用。发送一条通知、执行任务的一个步骤这类一次性的工作用 `core.Guard` 或同样的恢复包住：panic 只让这条通知丢失或这个步骤失败。监督者通过上下文传递（`core.WithLoops`），测试用它的 `Fault` 钩子给每个循环注入 panic。
- **内存里的表都有上限**（A4）：随客户端输入增长的表（登录的按地址令牌桶 10000、登录成功过的地址 1024、登录失败记录 10000、通用限速 10000、演练的计划号 10000）用 `internal/bounded` 的有界表，超过上限丢掉最久没用的条目，日志按表汇总；其余内存表的大小由服务数、规则数或其它上限决定（长连接名额 64、未认证请求名额、按语句预算记账的策略账本）。启动时按 `memory_limit_mib`（默认 256）设 Go 的软内存上限，环境变量 `GOMEMLIMIT` 优先。
- **本机伪造来源地址不做进程识别**（B8，评估后不实现）：可以通过 `/proc/net/tcp` 和各进程的 `/proc/<pid>/fd` 找到本机 TCP 连接的对端进程（这台机器上一次扫描约 18 毫秒、367 个进程里 251 个无权读取），再判断它是不是托管服务，忽略它带来的 `X-Forwarded-For`。不做的原因：被托管的服务和面板是同一个系统用户，它本来就能连本机套接字成为本机管理员、直接改数据库，伪造来源地址不会多给它什么（见部署指南"安全须知"）；Docker 容器里的进程属于 root，无法识别；面板前面的代理本身常常就是托管的接入通道单元（例如 frpc），按规格原样实现会把所有访问者都当成 `127.0.0.1`。这一残余风险写在部署指南的"安全须知"里，留给托管进程沙箱化的后续规格。
- **磁盘满了先丢可丢的，写失败不退出**（A5）：磁盘守卫（`internal/diskguard`，`core.StorageGuard`）每分钟测一次 `data/` 所在磁盘的可用空间。低于 1 GiB 或 5% 时不再写资源历史（`host_minutes`），并由告警规则 `data_disk_low` 发 `critical` 告警；低于 256 MiB 时审计也不再记成功的演练（拒绝、失败和真正的变更照记）。事件没有调试级，照常写。任何写库失败都只记日志：事件落库失败按分钟汇总丢了多少条，任务记录写不进去时这个任务被拒绝，开机会话、清空上次开机的意图、标记被中断的任务、迁移的审计写不进去时启动照常进行；只有打不开数据库或结构迁移失败时面板才不启动。
- **面板自己提供 HTTPS**（C1，`internal/tlscert`）：`tls.cert_file`/`key_file` 的证书在握手时至多每秒检查一次文件（修改时间、大小、inode），变了就重读，读不了就继续用旧的；`tls.acme` 用 `golang.org/x/crypto/acme` 向 CA（默认 Let's Encrypt）申请，验证方式是 TLS-ALPN-01，由面板自己的监听应答（CA 连域名的 443 端口），证书和账号密钥存在 `acme/`（0700，文件 0600），到期前 30 天（至多寿命的三分之一）续期，失败按 5 分钟起、最长 1 小时的间隔重试；续期循环受监督（A6）。TLS 1.2 起，只用 HTTP/1.1（A2 的上限按连接计）。握手失败不逐条记日志：第一条记下，之后每分钟至多一条汇总。安全响应头由 API 的最外层中间件加在每个响应上（网页文件另有自己的 CSP）；启用 TLS 或 `http.secure_cookies` 时 Cookie 带 `Secure`、响应带 HSTS。
- **明文不对外**（C2）：`config.Validate` 在 `listen` 不是回环地址、没有 `tls`、也没有 `http.allow_plain_public: true` 时报错，面板不启动；环境变量 `ELYSIAN_LISTEN` 给的地址同样检查。
- **来源地址只有一种算法**（C3）：`api.Server.clientIP`：没有 `http.trusted_proxies` 时是 TCP 对端；对端是列出的代理时，从右往左取 `X-Forwarded-For` 里第一个不是可信代理的地址（有不合法的一跳就退回对端）。限速、锁定、令牌的来源地址条件和白名单都用它。
- **来源地址白名单**（C5）：`http.allowlist` 非空时，API 最外层的一段中间件（在安全响应头、请求号、日志之前）检查来源地址，不在名单里就回一个空的 403、关闭连接，只计数，由每分钟一次的准入汇总写一条日志。本机套接字的请求带着本机通道的标记，不检查。名单只在配置文件里，启动时读入，没有接口能改。

---

## 14. 前端

### 14.1 技术栈

Vue 3 + TypeScript + Vite + Pinia + Vue Router + Naive UI。构建产物内嵌进后端二进制，部署只有一个文件。vue-i18n（默认简体中文）。等宽字体 JetBrains Mono 随前端打包（[ADR-0012](../adr/0012-charts-and-fonts.md)），正文用系统字体。视觉规范见[界面设计规范](ui-design.md)。

### 14.2 页面

| 页面 | 内容 |
|---|---|
| **总览** | 标题区的摘要是开机信息（开机时间、已运行时长、开机结论三种形态：开机中：已就绪 N / 共 M；全部就绪及用时；有未就绪时醒目、可点开），开发实例上可模拟开机；**状态卡**用一句话给出结论（`OPS · NOMINAL` / `ATTENTION` / `DEGRADED`，某个来源连不上时为 DEGRADED 并写明原因）和四个读数（运行正常、需要处理、手动暂停、状态未知；有进行中的服务时加第五格），每个读数链接到筛选后的服务列表；**需要处理卡**按严重程度列出服务，每行只给一个主操作（由 `status/primary-action.ts` 决定，同一个函数用于列表和详情），"全部启动"先预览，没有需要处理的服务时整张卡不显示；**接入通道板块**（`ACCESS · 接入通道`，带锁标记，有这类单元时才出现）把 frpc 等接入通道单元单独列出，主操作是"重启"（带看门狗），关闭类操作按后端返回的 `access.closable` 显示，批量与整组操作跳过它们；**来源板块**按 `/providers` 的 `display` 自动生成（Docker 容器、程序与脚本，M3 之后自动出现系统服务），每行有近一小时 CPU 迷你曲线，板块头有"整组操作"菜单（启动、停止、重启本来源的全部服务，先预览）。不再有"按分组"视图，分组留在服务列表里作筛选和批量范围 |
| **服务列表** | 筛选栏（状态——与总览读数一致的五组，来源、分组、搜索；地址里的 `?sync=` 等参数就是筛选，点总览读数或前进后退都会应用）；表格放在卡片里（行高 56，状态、名称与服务名两行、来源代码、分组、开机自启、说明、固定在右侧的操作列：一个主操作加"更多"菜单，正常的服务没有主操作）；表格视图多选后批量启动、停止、重启；"开机设置不一致"与状态说明（例如"容器不存在"）直接显示在行内；手机上改为与总览板块行相同结构的卡片列表（带迷你曲线） |
| **批量预览与结果**（对话框） | 预览是服务器演练出的计划：分批的执行顺序、被跳过的服务及原因、受保护服务逐个输入名称；执行后实时显示每一步，结束时给出成功、失败、跳过的数量，失败的可点进详情 |
| **服务详情** | 标题区（来源 / 服务标题、等宽的服务 ID、状态摘要、`links` 快捷入口）与操作（主操作实心、其余描边、停止用危险色描边，"更多"里是编辑、复制、删除——docker 上叫"取消纳管"；启停时可顺带改开机自启）；五格读数条（状态、已运行、PID 或容器 ID 短号、重启次数、开机自启开关）；"需重启才生效"提示与立即重启；**资源卡**（`METRICS · 资源`）：CPU 占用和内存两张 uPlot 图并排（窄屏上下排），范围 15 分钟 / 1 小时 / 6 小时 / 24 小时（记在浏览器里，默认 1 小时；15 分钟和 1 小时每 10 秒刷新、6 小时和 24 小时每分钟刷新，页面隐藏时暂停），悬停显示十字准星和提示框，缺样本处断开，没有数据或来源不报告资源时给出说明，"数据表"切换列出当前范围的点；**日志卡**：日志（深色终端面板，带时间列、"FOLLOW"指示和暂停）、事件、只读配置三个标签，从总览"查看日志"进来（`#logs`）时滚动到并聚焦这张卡；来源专属卡（面板注册表，如 docker 的镜像、容器 ID、端口、网络、日志驱动，"开机行为与容器重启策略不一致"的横幅及"以面板为准 / 以容器为准"两个按钮，开关开机自启会修改外部设置时先确认并写明旧值和新值）；能力不可用时说明原因（例如日志驱动不可读）；技术细节默认折叠 |
| **新建 / 编辑 / 复制服务** | 先选 Provider 模板（新建），再在表单与 YAML 之间切换编辑（互相转换，表单不认识的字段原样保留）；保存前先演练，弹出预检结果（字段错误标在字段下、警告、影响），确认后"保存"或"保存并重启" |
| **未纳管** | 导航上有数量角标（随 `discovered.changed` 实时更新）；表格列为名称、来源和按 `attributes` 渲染的各列（镜像、状态、端口、重启策略……，不按来源写死），可多选批量纳管或忽略；纳管对话框有名称、标题、分组、开机自启（已按对象当前设置预选，注明"不会修改容器"）、受保护，名称不合法或重名时在字段下报错；底部折叠的"已忽略"区可取消忽略；空、加载中、出错、来源不可用（说明原因）四种状态；新建服务页对 docker 提供"纳管已有容器"入口 |
| **任务** | 进行中和历史 Job（每个页面都实时更新）；任务详情显示每一步的状态、层次和错误 |
| **开机记录** | 历次开机列表（结论、是否模拟）；单次开机页列出每个服务的拉起和就绪时间（相对开机时刻）与时间条，未就绪的排在最前并写明原因 |
| **告警**（M4） | 导航 `07 告警`，角标是 `firing` 且未确认的数量（随 `alert.*` 事件实时更新，手机上在"更多"面板里）；列表按严重程度和状态分组，每行有严重程度、服务、规则、开始时间、持续时长、状态，被抑制或静默的注明原因；渠道连续失败时顶部提示；详情是时间线（待定、触发、通知了哪些渠道及结果、确认、恢复）和操作：确认、静默（1 小时 / 4 小时 / 1 天 / 自定义）、**建议操作**（沿用 `primary-action.ts` 的主操作，由人点击后走普通的确认和策略流程，不自动执行）。总览的状态卡在有 `firing` 告警时显示数量并链接到告警中心，有活动告警的服务行带小标记 |
| **资源**（SPEC-0008） | 导航 `10 资源`：CPU、内存、GPU（按状态显示）、磁盘、网络、温度与电源、托管服务的占用排行，范围 1 小时 / 6 小时 / 24 小时 / 7 天，打开期间随 `host.sample` 实时追加；总览顶部一行资源小卡片，点进对应区块。详见界面设计 6.5、7.3 |
| **设置** | 分组管理（新建、改标题和说明、拖动或上下按钮排序、删除；列出被引用但未定义的分组名）、令牌、修改口令；"告警规则"（启用、阈值、时长、严重程度）与"通知渠道与路由"（凭证已配置 / 未配置、最近一次发送结果、发送测试、路由表、夜间时段、`critical` 只有一个可用渠道时的警告、哨兵说明）（M4）；Provider 开关在后续阶段 |

### 14.3 外壳、主题与状态呈现

- **外壳**：氛围层（网格、两团缓慢漂移的光晕、指针光斑；遵守"减少动效"）在最底层，上面是玻璃顶栏（标志与节点名取自 `/nodes`、时钟、"实时"胶囊、主题切换、账号）和带编号的玻璃侧栏（01 总览 … 06 设置、07 告警）。768–1199px 侧栏收起为编号，小于 768px 换成悬浮的底部标签栏（总览 / 服务 / 任务 / 更多）。
- **令牌与主题**：所有颜色、字号、间距、圆角是 `styles/tokens.css` 里的 CSS 变量，夜间和白天各一套，`styles/theme.ts` 由同一组值生成 Naive UI 的主题覆盖；测试保证两处一致，并保证其它 `.vue` / `.ts` 里没有颜色字面量。首次访问跟随系统，点击切换后记在浏览器里（`<html data-theme>`）；`index.html` 内联一小段脚本在应用加载前设置它，没有闪烁，服务器用该脚本的 SHA-256 哈希把它写进内容安全策略（脚本从不允许 `unsafe-inline`）。
- **状态呈现**：界面上每一种状态的颜色、标签、是否"需要处理"都由 `status/present.ts` 一个函数从后端的 `sync`、`drift`、`flapping`、`phase`、`health`、`reason_code`、`provider_unavailable` 推出；主操作由 `status/primary-action.ts` 推出。两者都有覆盖设计规范每一行的单元测试，页面不自己判断状态。
- **来源展示**：总览的板块、列表的来源列只读 Provider 的 `display`，前端不写死来源种类。
- **页面写法**：每个页面都是 `PageHead` 加 `Card`（表单按小节分成带小标题的卡片，保存栏桌面上贴窗口底部、手机上贴顶部；登录页没有导航，是氛围层上居中的玻璃卡片）。没有全局的旧样式表，组件只使用令牌。

### 14.4 可扩展性做法

- **能力驱动**：按钮和标签页根据 Unit 的 Capability 渲染。
- **Schema 驱动表单**：新建/编辑表单由后端给出的 JSON Schema（通用字段 `/schemas/unit` + Provider 的 `spec.<kind>` Schema）生成，后端加字段前端不用改。界面提示（顺序、控件、高级项、生效方式、明文警告、条件显示等）以 `x-ops-*` 注解写在 Schema 里，前端不按 Provider 类型写分支；词表见开发指南。
- **详情面板注册表**：某个 Provider 需要专属展示时（如 Docker 的端口映射），注册一个组件即可，不动通用页面。
- **状态单一来源**：Pinia 里的 Unit 仓库由首次拉取 + SSE 增量更新维护，所有页面读同一份。

---

## 15. 多节点（预留）

现在只实现 `local`，但以下几点从第一版就定下来，避免以后返工：

- Unit 标识带节点前缀；API 的筛选和批量操作都有节点维度。
- 节点代理与主程序是**同一个二进制**的不同运行模式（`elysian serve` / `elysian agent`）。
- 代理**主动向外**连接中心（长连接），所以在内网、NAT 后面的机器不需要开端口——这台机器自己就是经 frp 才能被访问的，这个方向是必须的。
- 中心通过 `remote` Provider 把代理上的 Unit 映射进来，对上层透明。

---

## 16. 扩展点一览

| 扩展点 | 接口 | 首批实现 | 预留 |
|---|---|---|---|
| 服务来源 | `Provider` | process、docker、systemd | probe、remote、exec-plugin、compose |
| 进程运行方式 | `Runner` | native | systemd-run |
| 运行环境预设 | `Runtime` | python-venv、shell-login | node-nvm、conda、uv |
| 健康检查 | `Probe` | tcp、http、cmd | log、script、grpc |
| 日志来源 | `LogSource` | file、docker、journald | 远程节点 |
| 通知渠道 | `NotifierFactory` / `Notifier` | qq（OneBot）、bark、serverchan、webhook | 邮件、Telegram |
| 认证方式 | `AuthProvider` | 本地账号 + 令牌 | TOTP、OIDC |
| 存储 | `SpecStore` / `StateStore` | 文件 + SQLite | 中心化存储 |
| 授权策略 | `Policy` | 基于风险等级的规则 | 外部策略引擎 |
| 告警规则 | `AlertEvaluator` | 十五条内置规则（应开未开、不健康、反复重启、对象不存在、来源不可用、开机未就绪、管理器异常重启、磁盘使用率、数据盘空间不足、接入通道断开，以及主机的内存不足、CPU 满载、GPU 过热、断电等） | 日志模式、外部告警接入 |
| GPU 采集 | `GPUCollector` | NVIDIA（`nvidia-smi`）、AMD（sysfs）、其它（只列名字） | Intel 的指标 |
| 进程归属 | `ProcessOwner`（Provider 可选） | systemd（control group）、docker（容器 cgroup） | 其它 Provider |
| 自动处置 | `Responder` | 无（M4 只通知，建议操作由人点击） | 预设动作、AI 代理（M5） |
| AI 接入协议 | — | REST | MCP 服务（`elysian mcp`） |
| 前端详情面板 | 组件注册表 | 通用面板 | 各 Provider 专属面板 |

---

## 17. 工程结构与部署

### 17.1 后端语言：Go

| 考量 | 说明 |
|---|---|
| 部署 | 编译成单个静态二进制，前端内嵌，运行时不依赖任何解释器 |
| 并发 | 托管进程、事件流、探活、SSE 都是并发场景，goroutine 很合适 |
| 生态 | Docker 官方 SDK、systemd 的 D-Bus 库都是 Go 一等公民 |
| 构建 | 开发、构建、测试都在服务器上进行（Go 1.27 + nvm 下的 Node 24），进程托管相关的 Linux 专属代码可以直接实测 |

### 17.2 仓库结构

源码仓库在服务器的 `~/workspace/elysian`，与运行目录 `~/Elysian` 分开：清理仓库不会碰到运行数据，开发中的实例也不会碰到线上实例。Go 模块路径为 `github.com/Aimang2002/elysian`。

```text
elysian/
├── cmd/elysian/                 # 唯一入口：serve / agent / status / start ...
├── internal/
│   ├── core/                # 领域模型：Unit、Spec、Status、Capability、Event、Job；全部扩展点接口与泛型注册表
│   ├── app/                 # 组装层：创建注册表、存储、总线、调和器、Job 引擎并启动它们
│   ├── config/              # config.yaml 与环境变量
│   ├── registry/            # Unit 表（Spec + Status + 能力）、Spec 校验
│   ├── reconcile/           # 调和器
│   ├── jobs/                # Job 引擎、依赖编排
│   ├── provider/
│   │   ├── process/         # 含 runner/、runtime/
│   │   ├── docker/
│   │   └── systemd/
│   ├── probe/
│   ├── logs/
│   ├── events/              # 事件总线
│   ├── notify/
│   ├── boot/                # 开机会话
│   ├── auth/                # 主体、会话、令牌
│   ├── policy/              # 策略层、审批
│   ├── alert/               # 告警规则、告警生命周期、路由
│   ├── store/               # 文件存储、SQLite、迁移
│   ├── tlscert/             # 面板自己的 HTTPS 证书：证书文件（变化时重读）或 ACME（TLS-ALPN-01）
│   └── api/                 # 路由、处理器、SSE、中间件
├── api/openapi.yaml         # API 的唯一事实来源
├── web/                     # Vue 3 前端
├── deploy/                  # systemd 用户单元、frp 与哨兵的配置样例、部署脚本
├── docs/                    # 见 docs/README.md
├── CLAUDE.md                # 给 AI 实现者的规则
└── Makefile
```

### 17.3 运行目录（服务器）

```text
~/Elysian/                    # 0700（SPEC-0013 B7）
├── elysian                   # 二进制
├── config.yaml
├── secrets.yaml             # 600，通知渠道等的密钥
├── notify.yaml              # 通知渠道、路由、夜间时段（不含密钥）
├── alerts.d/                # 告警规则对默认值的覆盖
├── units.d/
├── data/ops.db
├── logs/
├── run/
└── frp/                     # 保持不动
```

### 17.4 管理器自身的守护

改用 systemd 用户级单元 `elysian.service`（`Restart=always`，本机已开启 Linger，开机即启），取代现在每 2 分钟一次的 cron 看门狗。cron 方式保留为备选。

---

## 18. 迁移方案

原则：**新旧并行，逐个切换，随时可回退**；全程不动 frp 的运行，避免 SSH 中断。

1. 新系统部署到 `127.0.0.1:7778`，与旧管理器（7777）并存，初期所有 Unit 只读观测。
2. 提供导入命令，把旧的 `services.d/*.json` 转成 `units.d/*.yaml`。
3. 先登记新服务（KleinBot、Shigure-Kira、GPT-SoVITS），验证托管能力。Shigure-Kira 改为直接运行 `serve_dist.py`，去掉 tmux 和对应的 `@reboot`。
4. 纳管 Docker 容器和 `bticket-monitor`；忽略 ddns-go、redis、tomcat9。
5. frp 最后切：新系统用"接管现有进程"的方式接手正在运行的 frpc，旧管理器先摘掉 frp 的配置再退出，全程 frpc 不重启。
6. 新系统切到 7777，移除旧的 cron 条目和 `manager.py`（保留备份）。

---

## 19. 里程碑

| 阶段 | 内容 | 完成标志 |
|---|---|---|
| **M0 骨架** | 仓库、领域模型、全部扩展点接口、process Provider（native Runner、重启后接管）、Spec 文件存储、调和器、Job 引擎、主体与策略层（默认全部允许）、REST + SSE、登录与令牌、前端框架（总览 / 列表 / 详情 / 日志）、旧配置导入 | 新系统在开发端口上托管一个测试服务，管理器重启后服务不中断 |
| **M1 可用** | 网页增删改（Schema 表单）、分组与批量操作、受保护服务、开机会话与总览摘要 | KleinBot、Shigure-Kira、GPT-SoVITS 全部在面板里一键启停 |
| **M2 Docker** | docker Provider、发现与纳管收件箱 | napcat、xunlei 等出现在同一页面 |
| **M3 systemd** | systemd Provider（用户级 + 系统级只读降级）、依赖编排 | bticket-monitor 纳管；完成 frp 切换，下线旧管理器 |
| **M4 告警** | 告警规则与生命周期、通知渠道（webhook、QQ）、告警中心、审计界面、资源小图 | 服务异常时 QQ 收到提醒，恢复后收到恢复通知 |
| **M5 AI 接入** | 条件与审批流、一键暂停自动化、`agent` 主体与会话凭证、诊断接口与脱敏、MCP 服务、告警自动处置（[SPEC-0007](../specs/0007-m5-ai.md) 第一至四批已完成，B 部分待所有者执行） | AI 能独立完成"发现异常 → 诊断 → 重启"，高风险操作等待人工批准 |
| **资源** | 主机资源的采集、曲线与告警（[SPEC-0008](../specs/0008-host-resources.md)，第一、二批已完成） | 资源页能看到这台服务器的 CPU、内存、GPU、磁盘、网络、电源，停电时 QQ 先收到通知 |
| **M6 扩展** | 节点代理、exec-plugin、TOTP / OIDC、告警自动处置 | VPS 作为第二个节点接入 |

M0 就把第 16 节的接口全部定好并留出注册位置，即使当时只有一个实现；后续阶段只是往里填实现。各阶段的进度在 [路线图](../roadmap.md) 里跟踪。

---

## 20. 已确认的决策与风险

### 已确认

| # | 决策 | 记录 |
|---|---|---|
| 1 | 后端用 Go | [ADR-0001](../adr/0001-backend-go.md) |
| 2 | 前端用 Vue 3 + TypeScript + Naive UI | [ADR-0002](../adr/0002-frontend-vue3.md) |
| 3 | 源码和 Git 仓库都在服务器上（`~/workspace/elysian`），本机不存任何文件；将来可能推到 GitHub | [ADR-0009](../adr/0009-docs-first-and-repo.md) |
| 4 | 登录去掉图形验证码，改为限流 + 锁定，后续加 TOTP | 13.1 |
| 5 | 沿用 `Elysian` 名字和 7777 端口 | 第 18 节 |

### 风险

| 风险 | 应对 |
|---|---|
| 切换过程中误停 frp，导致 SSH 和面板同时失联 | frp 最后迁移、用接管方式、标记为受保护；迁移步骤在服务器本地以脚本原子执行 |
| 接管的进程无法被 `wait` | 用 pidfd 监听；pidfd 不可用时退化为轮询 `/proc` |
| 本系统与 Docker / systemd 各自的重启机制互相打架 | 对接类 Unit 默认不自动修复，只展示漂移 |
| 网页可执行任意命令 | 仅本地监听 + TLS 反代、管理员权限、CSRF、审计、限流 |
| 磁盘已用 86% | 日志轮转有上限；事件和 Job 记录有保留期 |
