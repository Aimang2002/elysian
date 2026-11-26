# SPEC-0003 M2 Docker 接入与纳管

| 项 | 内容 |
|---|---|
| 状态 | 实现中 |
| 日期 | 2026-11-26 |
| 里程碑 | M2 |
| 依据 | [总体设计](../architecture/overview.md) 第 3.2、5.2、6.3、7.1、9.1、11、12、14 节；[AI 接入与安全](../architecture/ai-access.md)；[SPEC-0002](0002-m1-usable.md)；ADR-0004、0006、0010、0011 |

---

## 1. 目标

M1 之后，面板只能管自己启动的进程。服务器上还有一批 Docker 容器（napcat、if_napcat、xunlei……），重启后它们是否起来，仍要另外 `docker ps` 才知道。M2 完成后：

1. **容器和进程出现在同一个页面**，用同一套状态、同一套按钮：启动、停止、重启、看日志、看资源。
2. **"未纳管"收件箱**：自动发现服务器上的容器，逐个或批量选择"纳管"或"忽略"。
3. **面板的开机自启与容器自己的重启策略不会悄悄打架**：不一致时明确提示，由你选择以谁为准。
4. **Docker 守护进程出问题不会拖垮别的服务**：只有容器类服务显示为"未知"，进程类服务不受影响。

## 2. 范围

本规格分成两部分，执行者不同，做法与 SPEC-0002 相同。

| 部分 | 内容 | 执行者 |
|---|---|---|
| **A 产品功能** | 第 3 节，在开发实例上验收 | 实现者 |
| **B 部署与接入** | 第 4 节：升级并行实例、纳管真实容器 | 架构师会话，每一步先取得所有者确认；实现者不参与 |

### 包含

- docker Provider：发现、观测、启停、重启、日志、资源统计、事件监听、与容器重启策略同步开机自启。
- 未纳管收件箱（后端接口、事件、前端页面），设计成与 Provider 无关，M3 的 systemd 直接复用。
- 容器详情面板，纳管后的删除语义（取消纳管，不动容器）。
- M1 遗留的小问题：服务停止后清除"健康"状态。

### 不包含

| 内容 | 阶段 |
|---|---|
| 创建、删除容器，拉取镜像，进入容器执行命令，修改容器的镜像、端口、挂载 | 不做。面板只管已有容器的生命周期 |
| 暂停与恢复容器（pause / unpause） | 不做；暂停中的容器只显示状态，可停止和重启 |
| Compose 项目聚合成一个服务 | 预留。服务器上目前没有 Compose 项目，也没有 `docker compose` 命令 |
| 远程 Docker 主机（TCP、SSH） | M6 的多节点 |
| systemd 单元的接入 | M3 |
| 新容器出现时的通知 | M4。M2 只在导航上显示数量 |
| 根据已发布端口自动建议健康检查 | 后续。纳管后可用编辑表单添加 |

---

## 3. 设计：A 产品功能

### A1 docker Provider：连接与边界

- 连接 Docker 守护进程的 unix socket，路径来自 `providers.docker.socket`（默认 `/var/run/docker.sock`）。只支持 unix socket。
- **不引入 Docker 官方 SDK**，用标准库的 HTTP 客户端经 unix socket 调 Engine API（理由与取舍见 ADR-0011，批准本规格即采纳该 ADR）。
- **接口白名单**：Provider 只调用下面这些 Engine API 端点，没有任何别的路径：列出容器、查看容器、启动、停止、重启、更新重启策略、读日志、读资源、监听事件、查询版本。创建、删除、执行命令、拉取镜像、挂载、网络、卷相关的端点一律不调用，代码里也不留。这条用测试强制：测试里的伪造 Docker 服务拒绝白名单之外的任何请求。
- **API 版本**：连接时查询守护进程的版本，用不低于其最低支持版本的固定版本号作为请求前缀（预计为 v1.44 左右，以守护进程返回的版本范围为准）。守护进程的版本范围不包含实现所用的版本时，Provider 报告不可用并写明原因，不使用不确定的接口。
- **敏感信息**：查看容器的返回里有环境变量（`Config.Env`），其中常有密钥。Provider 只取白名单字段（见 A3 与 A9 的 `attributes`），**环境变量、挂载的源路径、命令行参数不读取、不记录、不入库、不出 API**。测试里用一个带假密钥的伪造容器，断言密钥不出现在任何 API 响应、日志与事件里。
- 每次调用有超时；守护进程不可用时按 A5 处理。

### A2 Spec 形态

纳管后的服务是一份普通的 Unit Spec，容器的生命周期归 Docker 所有，Spec 只是一层覆盖：

```yaml
apiVersion: ops/v1
kind: Unit
metadata:
  name: napcat
  title: NapCat QQ
  group: bot
spec:
  provider: docker
  enabled: true
  docker:
    container: napcat       # 容器名；创建后不可修改
  health: { type: tcp, host: 127.0.0.1, port: 6100 }   # 可选
```

- **按容器名引用，不按 ID**：容器被重建（`docker rm` 后用同一名字重新创建）时，服务保持有效。
- 总体设计 5.2 节原来把引用写成 `ref: { container: ... }`；与 process 的 `spec.process` 保持一致，改为 `spec.docker.container`，由本规格同步修正总体设计。
- `Validate` 只检查名字格式，不访问 Docker（Provider 约定）。容器是否存在作为预检**警告**（`container_missing`），与 M1 的"可执行文件不存在"同样放在授权之后。
- 新建服务页对 docker 没有起步模板，改为提示"纳管已有容器"并链接到收件箱。手写 YAML 登记 docker 服务仍然可用。
- docker 没有"改了要重启才生效"的字段（容器名不可改），因此不产生 `restart_required`。

### A3 状态映射

| Docker 容器状态 | Phase | 说明 |
|---|---|---|
| `created` | `stopped` | 创建了但从未启动 |
| `running` | `running` | `PID` 取容器主进程在宿主机上的 pid，`StartedAt` 取启动时间 |
| `restarting` | `backoff` | 由 Docker 的重启策略驱动；`Restarts` 取容器的 `RestartCount` |
| `removing` | `stopping` | |
| `exited`，退出码 0 | `exited` | |
| `exited`，退出码非 0 | `failed` | 退出信息带退出码；被 OOM 终止时带原因码 `oom_killed` |
| `dead` | `failed` | |
| `paused` | `unknown` | 原因码 `container_paused`；只能停止、重启 |
| 容器不存在 | `unknown` | 原因码 `container_missing`；启动、停止、重启不可用，可删除（取消纳管） |
| 守护进程不可用 | `unknown` | 原因码 `docker_unavailable` |

- **健康**：容器自己定义了 `HEALTHCHECK` 时，它的状态（starting / healthy / unhealthy）作为健康值；Spec 里配了 `health` 时以 Spec 为准（显式配置优先）。两者都没有时为"未启用"。
- docker 服务从不设置 `Completed` 和 `RunsToCompletion`：面板无法知道一个容器是否本该跑完就退出，退出码 0 且应运行时按"应开未开"展示，由所有者决定怎么处理。
- 状态消息使用稳定的原因码，界面通过 i18n 显示，沿用 M1 对错误与任务理由的做法；Observation 增加原因码字段，实现者按 M1 的 `reason_code` / `reason_params` 落地。

### A4 控制语义

- **启动、停止、重启**都是幂等的：启动已在运行的容器、停止已停止的容器都成功且无副作用。
- 停止的宽限期取 `StopOptions.Timeout`，没有就用容器自己配置的停止超时（Docker 默认 10 秒）。重启使用 Docker 原生的重启（实现 `Restarter`）。
- 面板停止容器后，Docker 不会因为重启策略把它拉起来（`unless-stopped` 与 `always` 的行为见 Docker 文档）；该容器显示为"手动暂停"，与进程类一致。
- 能力集合：启动、停止、重启、编辑、删除（取消纳管）、开机自启开关；日志与资源统计按 A7、A8 的条件提供。通过 `CapabilityLimiter` 按容器当前状态收窄（A3 中不可用的操作）。
- **自动修复**：docker 的默认值为关闭（`Defaulter`），沿用总体设计 7.1：Docker 自己有重启策略，不再叠加第二套重启机制。出了问题只展示"应开未开"。
- 所有控制仍然只经 Job 和策略层，不新增调用路径。

### A5 事件监听与守护进程不可用

- 实现 `Watcher`：订阅 Docker 的容器事件，状态变化即时反映，不靠轮询。
- **先全量、后增量**：每次（重新）连接成功后，先全量观测一遍所有已纳管容器，再处理事件，避免断线期间漏事件。
- 守护进程不可用（连接被拒、socket 不存在、版本不支持）时：
  - 所有 docker 服务显示为"未知"，原因码 `docker_unavailable`；进程类服务完全不受影响。
  - Provider 以退避方式重连，恢复后自动全量同步。
  - 总览与收件箱页面显示"无法连接 Docker"及原因，而不是空列表。
- 开机时 Docker 可能比面板晚就绪：这段时间 docker 服务是"未知"，不算失败；开机会话里到结算时仍不可用的，原因码为 `provider_unavailable`。

### A6 开机自启与容器重启策略

容器在开机时由 Docker 自己按重启策略拉起，与面板的"开机自启"是两套机制。规则：

1. **纳管不改容器**。纳管时 `enabled` 由容器当前的重启策略推出：`no` 为关，`always`、`unless-stopped`、`on-failure` 为开。纳管后两者一致，没有冲突，容器配置不变。
2. **面板里切换"开机自启"开关时，同步修改容器的重启策略**（实现 `BootToggler`）：打开 → `unless-stopped`（本来就是非 `no` 的策略则保持不变）；关闭 → `no`。因为对容器来说，重启策略就是它的开机设置，不同步这个开关就没有意义。
   - 这是修改容器配置，界面必须先确认，确认框写明旧值和新值，例如"将把容器 napcat 的重启策略从 unless-stopped 改为 no"。
   - 风险等级 R2，与 M1 的开机自启开关一致。
3. **检测不一致**：容器的重启策略被外部改过（例如有人手动 `docker update`），使 `enabled` 与策略不符时：
   - 服务的状态里增加标记 `boot_mismatch`，详情页和列表显示"开机行为与容器重启策略不一致"；
   - 提供两个按钮："以面板为准（修改容器的重启策略）"和"以容器为准（修改面板里的开机自启）"，各自说明会改什么；
   - 不自动修复。
4. 既有规则已经覆盖后果：开机时 `intent` 重置为 `enabled`，若 `enabled` 为关而容器被 Docker 拉起了，会显示"应开未开"外的另一类漂移（"不该开却开着"），`boot_mismatch` 提示说明原因。

### A7 日志

- 实现 `Logger`：用 Docker 的日志接口，支持取尾部 N 行和实时跟随，带时间戳。
- 同时处理两种流格式：没有 TTY 的容器返回带 8 字节头的多路复用流，有 TTY 的返回原始流。
- 跟随中连接断开后，用最后一行的时间戳续接，并去掉与它相同的重复行，不重复也不遗漏。
- 容器的日志驱动不支持读取（例如 `none`、`syslog`）时，该服务不提供"日志"能力，详情页说明原因，而不是显示空日志。
- 日志里可能有隐私内容（例如聊天消息）。读日志属于 R0，脱敏在 M5；M2 在详情页的日志标签上不加额外处理，但文档里写明这一点。

### A8 资源统计

实现 `Statser`：用 Docker 的单次统计接口，CPU 百分比按 Docker 的公式由相邻两次采样计算，内存取使用量减去缓存部分，进程数取 pids 当前值。接入 M1 已有的统计采样器和接口，不新增接口。

### A9 发现与"未纳管"收件箱

**发现**

- docker Provider 实现 `Discoverer`：列出所有容器（包括已退出的），排除已经纳管的（以 Provider 与容器名匹配）和已忽略的。
- 时机：启动时、每次收到容器的创建 / 销毁 / 重命名事件时、以及每 `providers.docker.discover_interval`（默认 60 秒）兜底一次。
- `Discovered` 增加两个字段（Provider 无关，M3 复用）：
  - `suggested`：Provider 建议的 Spec 片段，docker 给出容器名引用与按 A6 推出的 `enabled`；
  - `attributes`：只用于显示的键值，docker 的键包括镜像、状态、已发布端口、重启策略、日志驱动。界面没有专门翻译的键，按键名原样显示。
- 集合变化时发布事件 `discovered.changed`（带当前数量），前端据此刷新导航上的数量，不靠轮询。

**忽略列表**

存入 SQLite（总体设计第 11 节已经列出）：Provider、对象名、时间、操作人。容器被删除后又用同一名字重建，仍然忽略。可以取消忽略。

**接口**（M0 起总体设计 12.2 已列出 `/discovered`，这里定细节，仍以 `api/openapi.yaml` 为准）

| 方法 | 路径 | 说明 | 风险 |
|---|---|---|---|
| GET | `/discovered` | 收件箱；可按 Provider 筛选，可带 `include_ignored` | R0 |
| POST | `/discovered/{provider}/{name}/adopt` | 纳管一个；请求体可覆盖名称、标题、分组、开机自启、受保护 | R3 |
| POST | `/discovered/{provider}/{name}/ignore` | 忽略一个 | R3 |
| POST | `/discovered/{provider}/{name}/unignore` | 取消忽略 | R3 |
| POST | `/discovered/adopt`、`/discovered/ignore` | 批量版本：一个 Job，每个对象一步；部分失败不影响其余，结束给出汇总 | R3 |

- 纳管本质是创建一个 Unit，走现有的 `unit.apply` 任务，支持 `dry_run`、`Idempotency-Key`、`reason`，审计里记录完整配置。
- 服务名默认取容器名转小写；有不合法字符或与现有服务重名时，对话框里在名称字段下给出错误，不静默改名。
- 容器被删除后，已纳管的服务保留，状态为"未知（容器不存在）"，由所有者决定是否删除服务。容器被重命名等同于"原容器消失 + 出现一个新容器"。

### A10 删除语义：取消纳管

M1 的删除是"先停止服务，再删除配置"，对进程类合理，对容器不合理：从面板里移除一个容器，不应该顺带把它停掉。

- Provider 声明删除时是否先停止（新增可选接口，默认"先停止"保持 process 行为不变）；docker 声明"不停止"。
- docker 服务的"删除"在界面上叫"取消纳管"，确认框写明"只移除面板里的配置，容器保持现状，不会被停止或删除"；受保护服务仍要输入名称。
- 取消纳管后，该容器重新出现在收件箱里。

### A11 前端

- **导航**增加"未纳管"，数量大于 0 时显示角标。
- **未纳管页**：
  - 表格列：名称、来源、镜像、状态、已发布端口、重启策略，按 `attributes` 渲染，不按来源写死；
  - 行操作"纳管…""忽略"，可多选后批量；
  - 页面底部折叠的"已忽略"区，可取消忽略；
  - 纳管对话框：名称、标题、分组、开机自启（已按容器当前的重启策略设好，旁边说明"不会修改容器"）、受保护；
  - 空状态、加载中、出错三种状态；Docker 不可用时显示原因。
- **容器详情面板**：通过现有的 `registerPanel('docker', …)` 登记，展示镜像、容器 ID（短）、创建时间、运行时长、重启策略、网络模式、已发布端口、日志驱动；`boot_mismatch` 的横幅与两个按钮在这里；面板底部注明"取消纳管不会停止或删除容器"。
- **服务列表**增加"来源"列与筛选（process / docker）。
- **新建服务页**对 docker 显示"纳管已有容器"入口。
- 开关"开机自启"在 docker 服务上点击时弹出 A6 的确认框；按钮与标签页仍然只看 `capabilities`，不按 Provider 类型写分支。
- 所有新文字走 i18n；`discovered.changed` 加入前端订阅的事件集合（已有测试保证前端订阅了后端的每一种事件）。

### A12 M1 遗留的小问题

服务停止后，状态里的"健康"一栏仍显示上一次的结果。停止后应清除为"未启用 / 未知"，重新启动后重新开始计算。适用于所有 Provider。

### 实现中的澄清（第一批，2026-11-26）

- **接口形态**：Observation 增加 `reason_code` / `reason_params`、`boot_setting`（`kind`、`value`、`enabled`、`on_value`、`off_value`，Provider 无关，systemd 复用）、`attributes`、`capability_notes`；状态增加 `boot_mismatch`（由核心比较 `spec.enabled` 与 `boot_setting.enabled` 得出）；服务视图增加 `delete_stops`。
- **两个同步操作**是 `unit.boot_push`（`POST .../actions/boot-push`，改外部设置，面板为准）与 `unit.boot_pull`（`POST .../actions/boot-pull`，改 `spec.enabled`，外部为准），都是 R2。`enable` / `disable` 对实现了 `BootToggler` 的 Provider 同时改外部设置（A6.2）。
- **按状态收窄能力**：Observation 带不可用的能力（不出 API），核心在每次观测后重算能力集合；暂停与容器不存在时去掉启动（暂停时）或启动、停止、重启（不存在时）；日志驱动不可读时去掉日志并写入 `capability_notes`。
- **容器自己的健康检查**：Spec 没配 `health` 时，Observation 带的容器健康值作为健康；Spec 配了时以 Spec 为准。
- **删除语义**：新增可选接口，Provider 声明删除前是否先停止；默认先停止，docker 声明不停止。
- **预检的影响**：自动修复为关的 Provider（docker）新建服务时，影响写"创建后不启动也不停止"，不再是"创建并启动"。
- **固定的 API 版本**是 `v1.44`（服务器上的守护进程支持 1.40–1.54）。

### 实现中的澄清（第一批验收后，2026-11-26）

- **状态未知**：来源暂时无法观测时（`provider_unavailable`，例如 `docker_unavailable`），`sync` 是新增的 `unknown`，不再是 `drifted`。它单独计数，总览只在非零时显示一个"状态未知"的数字，每个不可用的来源一条横幅（写明原因和受影响的数量），受影响的服务折叠在横幅下，不进"需要处理"，也不自动修复。`container_missing`、`container_paused` 是已知的真实问题，不属于这一类。
- **"不该运行却在运行"**：`sync` 为 `drifted` 时状态里带 `drift`：`should_run`（应开未开）或 `should_stop`（不该运行却在运行）。两者文字和计数分开；计数里 `drifted` 仍是全部漂移，另有 `should_stop`。适用于所有 Provider。
- **频繁重启**：与 Provider 无关的标记 `flapping`：在 `flapping.window`（默认 10 分钟）内观测到至少 `flapping.restarts`（默认 3）次重启即为真，状态里同时给出 `recent_restarts` 与 `restart_window_seconds`；界面显示"频繁重启：10 分钟内 N 次"，并列入"需要处理"。管理器启动时已有的重启次数不算"最近"。
- **原因码的参数**：`docker_unavailable` 带 `cause`（`socket_missing`、`permission_denied`、`connection_refused`、`api_version_unsupported`、`timeout`、`other`），界面据此说明原因；`detail` 只放在详情页折叠的"技术细节"里。有原因码时，界面只显示翻译后的文字，不显示服务器的英文 `message`。

### 实现中的澄清（第二批，2026-11-26）

第一批复验留下的四个小问题：

- **频繁重启不戴"正常"**：界面上一个服务的状态标记按优先级取：状态未知 → 漂移（应开未开 / 不该运行却在运行）→ 频繁重启 → 进行中 / 手动暂停 → 正常。`sync` 为 `ok` 但 `flapping` 的服务显示警告色的"频繁重启"，不显示绿色的"正常"；总览的"正常"数字不含它，另有"频繁重启"数字（非零时显示）。接口的 `counts.ok` 仍按 `sync` 计数（包含频繁重启的），`counts.flapping` 单独给出；界面上的数字由客户端按上面的优先级从服务列表算出。
- **来源不可用时不算频繁重启**：`provider_unavailable` 时 `flapping` 为假、`recent_restarts` 为 0（重启记录保留，来源恢复后重新计算）；这类服务只在横幅下，不论其它标记，都不进"需要处理"。
- **进程启动失败的原因码**：进程类服务启动（或自动重启）失败时，状态带 `reason_code: start_failed`，参数 `cause`：`executable_missing`、`not_executable`、`workdir_missing`、`permission_denied`、`other`，另有 `path`（已知时）与 `detail`（原始错误，只在"技术细节"里显示）。
- **时间线**：详情页时间线里每一种事件类型都有中文说明（有测试保证后端的每种事件类型都有文案）；`from` 与 `to` 相同的条目不显示。后端的健康、状态事件本来只在值变化时发布；阶段事件在阶段不变而 pid、重启次数或说明变化时仍会发布（开机记录与前端的服务表依赖它），只是时间线不显示这类条目。

第二批（A9、A11）的接口细节：

- **何时连接**：docker Provider 启用即连接并订阅事件（不再等第一个服务出现），发现不依赖已纳管的服务。测试一律给出临时 socket 路径；测试二进制里若要连接默认的 `/var/run/docker.sock`，立即失败。
- **发现结果**（`Discovered`）：`provider`、`name`（容器名）、`ref`（`{container}`）、`phase`、`suggested`（Spec 片段：`enabled` 与 `docker.container`）、`suggested_name`（容器名转小写；不合法时照样给出，由纳管时报字段错误）、`attributes`（与详情面板同一份白名单：`image`、`state`、`ports`、`restart_policy`、`log_driver`、`container_id`）。
- **`GET /discovered`**：返回 `items`（未纳管、未忽略的对象，按名称排序）、`providers`（每个支持发现的来源是否可用；不可用时带 `reason_code` / `reason_params`，与服务状态的原因码相同）、`count`；`include_ignored=true` 时另返回 `ignored`（忽略列表的每一条：`provider`、`name`、`ignored_at`、`ignored_by`，对象仍存在时带 `present: true` 与 `attributes`）。`provider` 参数只看某个来源。
- **纳管一个**（`POST /discovered/{provider}/{name}/adopt`）：请求体可带 `name`、`title`、`group`、`enabled`、`protected`、`reason`，缺省取 `suggested_name` 与 `suggested`。服务器据此生成完整 Spec，提交现有的 `unit.apply` 任务（同样支持 `dry_run`、`Idempotency-Key`，审计记录完整 Spec）。名称不合法返回 `validation_failed`，字段 `metadata.name`、代码 `invalid_name`；与现有服务重名返回 `validation_failed`，字段 `metadata.name`、代码 `duplicate`。对象不在收件箱里返回 `not_found`；已忽略的对象返回 `conflict`（先取消忽略）。纳管不向 Docker 发任何写请求。
- **忽略 / 取消忽略一个**：各是一个任务（`discovered.ignore`、`discovered.unignore`），一步，R3。
- **批量**（`POST /discovered/adopt`、`POST /discovered/ignore`）：请求体 `items`（每项 `object`：`provider`、`name`；纳管时可带与单个纳管相同的覆盖字段，其中 `name` 是服务名）、`reason`、`dry_run`。一个任务（`discovered.adopt` / `discovered.ignore`），每个对象一步；步骤用 `object`（`provider`、`name`）标识，纳管的步骤另带它要写入的 `spec`。某一步失败（名称不合法、重名、对象已消失、已纳管、已忽略）不影响其余，失败的步骤带 `error_code`（`invalid_name`、`duplicate`、`not_found`、`already_adopted`、`ignored`、`failed`）与 `error_params`，结束时 `summary` 汇总。任务的 `objects` 列出全部对象，`targets` 列出成功创建的服务。
- **忽略列表**存 SQLite 表 `discovered_ignored`（`provider`、`name`、`ignored_at`、`actor`），按 Provider 与对象名匹配，所以删除后同名重建仍被忽略。
- **事件 `discovered.changed`**：收件箱内容（对象集合、它们的属性与状态、来源是否可用）变化时发布，载荷 `count`（未纳管且未忽略的总数）、`providers`（每个来源的数量）。界面据此刷新导航角标和收件箱，不轮询。


### 实现中的澄清（第二批验收后，2026-11-26）

- **纳管时的意图**：`enabled`（开机自启）按 A6 由重启策略推出；"现在该不该运行"（意图）按纳管那一刻容器的状态：运行中（含重启中）→ 应运行，其它 → 应停止。纳管本身因此不会产生漂移。单个纳管与批量纳管相同；意图在写入配置之前设好。
- **幂等键先于预检**：带 `Idempotency-Key` 的请求先查这个键：同一主体、同一键、同一请求 → 返回第一次的任务（不再做"已纳管""已存在"之类的预检，不再新建任务）；同一键、不同请求 → `idempotency_key_reused`。`POST /units`、纳管一个对象都如此。
- **开机记录的启动失败**：与服务状态相同，`reason_code: start_failed`，参数 `cause`（`executable_missing`、`not_executable`、`workdir_missing`、`permission_denied`、`other`）、`path`（已知时）、`detail`（原始错误，只在"技术细节"里显示）。任务步骤失败时若错误带原因码，步骤上同样记 `error_code` / `error_params`。
- **收件箱里来源的原因码**：除与服务状态相同的原因码外，还有 `not_asked_yet`（管理器刚启动，还没有问过这个来源；界面不当作不可用）和 `provider_unavailable`（来源返回了没有原因码的错误，`detail`）。
- 收件箱表格与纳管对话框沿用服务列表的版式规则：不在词中断行、按钮文字完整、放不下的列隐藏或缩短（完整值在悬浮提示里），手机宽度显示为卡片；分组用与服务表单相同的分组选择器（列出已有分组，也可输入新名并标明"将新建"）。


---

## 4. 设计：B 部署与接入

**B 部分每一步都在所有者当次确认后由架构师会话执行。** A 部分验收通过后才开始。

### B1 真实 Docker 的验证

守护进程不可用的场景只能用伪造 Docker 服务验证（真的停 Docker 会让所有容器一起停）。其余行为在**一个专门创建的测试容器**上验证：

- 容器名以 `opstest-` 开头，带标签 `ops.test=1`，使用服务器上已有的小镜像（例如 `nginx:alpine` 或 `debian:trixie-slim`），不拉取任何镜像，不映射到宿主机端口，验收结束后删除。
- 在开发实例（7790）上纳管它，走完：发现 → 纳管 → 启动 → 停止 → 重启 → 日志（含跟随）→ 资源 → 开机自启开关同步重启策略 → 外部改策略后出现 `boot_mismatch` → 取消纳管后容器仍在 → 容器被外部删除后显示"容器不存在"。
- 每次创建和删除测试容器前先向所有者确认。

### B2 升级并行实例

用 `make install` 把 `~/Operations.v2` 升级到 M2 版本，重启 `ops.service`。升级前后已纳管的 `gpt-sovits`、`shigure-fe` 的 pid 不变。

### B3 纳管真实容器

当前服务器上的容器：

| 容器 | 状态 | 重启策略 | 对外端口 |
|---|---|---|---|
| napcat | 运行中 | unless-stopped | 5200、5201、5203、5204、6100 |
| if_napcat | 运行中 | unless-stopped | 6200、6201、6203、6204、7100 |
| xunlei | 运行中 | unless-stopped | 2345 |
| napcat-webui-backup | 已退出（137） | no | 无 |
| napcat-port-backup | 已退出（137） | no | 无 |

- 在 7778 上先让它们出现在收件箱里，然后按所有者对第 9 节问题的回答纳管或忽略。
- **纳管不改容器**：纳管前后用 `docker inspect` 的重启策略核对，必须完全一致。
- 之后对真实容器的任何启停，只在所有者明确点名某个容器时进行；架构师会话不主动停止、重启真实容器。

---

## 5. 验收标准

### A 部分（开发实例，在真实浏览器中验证）

**发现与收件箱**

- [ ] 未纳管页列出所有容器（含已退出的），显示镜像、状态、端口、重启策略；已纳管的和已忽略的不在其中。
- [ ] 在 Docker 上新建或删除容器后，导航角标与列表在不刷新页面的情况下更新。
- [ ] 逐个纳管、批量纳管、忽略、取消忽略都按设计工作；批量中部分失败时其余成功并给出汇总。
- [ ] 纳管前后容器的重启策略完全不变；纳管出的 `enabled` 与容器当时的策略一致。
- [ ] 服务名含大写字母时默认转小写；与现有服务重名时在名称字段下报错，不静默改名。
- [ ] Docker 不可用时，未纳管页与总览显示原因，而不是空列表。

**状态与控制**

- [ ] 容器的各种状态按 A3 的表映射；`restarting` 显示为"进行中"并带重启次数；`paused` 显示为未知且只能停止、重启。
- [ ] 启动、停止、重启可用且幂等；停止后显示"手动暂停"；Docker 不会因为重启策略把它拉回来。
- [ ] 容器不存在时，启动、停止、重启按钮不可用，可以取消纳管。
- [ ] 总览、分组卡片、批量操作、开机摘要对容器和进程一视同仁；一个依赖 docker 服务的进程类服务，批量启动时顺序正确。
- [ ] 守护进程不可用时，只有 docker 服务变为"未知"，进程类服务不受影响；恢复后自动同步。

**开机自启与重启策略**

- [ ] 切换 docker 服务的"开机自启"弹出确认框，写明旧值与新值；确认后容器的重启策略确实被修改。
- [ ] 外部修改容器的重启策略后，出现"开机行为与容器重启策略不一致"，两个按钮各自只改一边。
- [ ] 模拟开机时，已被 Docker 拉起的容器显示"已在运行"，不被重复处理。

**日志、统计、取消纳管**

- [ ] 日志：有 TTY 与无 TTY 的容器都能看到尾部和实时跟随；跟随断线后续接不重复；日志驱动不可读时说明原因。
- [ ] 资源：CPU、内存、进程数有值，曲线随时间变化。
- [ ] "取消纳管"不停止、不删除容器，确认框说明这一点；容器重新出现在收件箱。
- [ ] 详情页的容器面板显示镜像、重启策略、端口等，且没有环境变量。

**安全与其它**

- [ ] 伪造容器里的假密钥不出现在任何 API 响应、日志与事件里。
- [ ] 测试证明 Provider 只请求白名单里的端点。
- [ ] 服务停止后"健康"一栏被清除，所有 Provider 一致。
- [ ] `make check TESTFLAGS="-race -count=1"` 连续三次通过；`go test -race -count=5 ./...` 并行两路各两轮通过。
- [ ] 手机宽度下，未纳管页与纳管对话框可用。

### B 部分

- [ ] 在测试容器上走完 B1 的全部步骤，并确认测试容器已删除、没有残留。
- [ ] 并行实例升级后，`gpt-sovits`、`shigure-fe` 的 pid 不变。
- [ ] 真实容器出现在收件箱，纳管后的重启策略与纳管前一致，真实容器没有被停止或重启。
- [ ] 全程旧管理器与 frpc 的 pid 不变，7777 端口的旧面板正常；`KleinBot` 与手动运行的进程不受影响。

---

## 6. 约束与风险

沿用 [开发指南](../guides/development.md) 的全部规则。本规格另有：

| 风险 | 应对 |
|---|---|
| Docker 组等价于 root：能访问 socket 的程序可以通过创建带挂载的容器取得宿主机 root | 面板本来就以已在 `docker` 组的用户运行；Provider 用接口白名单限制自己，没有创建、执行、挂载的代码路径；在部署指南里写明 |
| 查看容器的返回含环境变量，可能带密钥 | 只取白名单字段，测试里用假密钥验证不外泄 |
| 日志里有隐私内容 | R0 可读；脱敏在 M5；文档写明 |
| 容器重启策略与面板的开机自启打架 | A6：纳管不改容器、切换要确认、不一致要提示、不自动修复 |
| 对真实容器误操作（停掉机器人） | 实现者不得创建、修改、停止、删除任何容器，也不读真实容器的日志（见第 7 节）；B 部分对真实容器只纳管，启停须所有者点名 |
| 容器被重命名后服务指向消失的名字 | 显示"容器不存在"，收件箱里出现新名字，由所有者处理，文档写明 |
| 守护进程不可用时误报 | 区分"容器不存在"与"守护进程不可用"，只影响 docker 服务 |

实现者的硬性约束与前几个阶段相同：不读写 `~/Operations` 和 `~/Operations.v2`，不碰 frpc，不使用 7777、7778，不按名字杀进程，不执行 `sudo`，不执行部署；**本阶段新增：不创建、修改、启动、停止、删除任何 Docker 容器。**

---

## 7. 测试要求

- **伪造的 Docker Engine API**：在 unix socket 上用 `httptest` 起一个伪造守护进程，实现 Provider 用到的全部端点，覆盖 A3 的每一种状态、有无 TTY 的日志流、事件流（含断线重连）、守护进程不可用与恢复、版本范围不符、日志驱动不可读、容器不存在、重启策略被外部修改。它拒绝白名单之外的任何请求。这是实现者验证 Provider 的主要手段。
- **对真实守护进程只读核对**：实现者可以对服务器上的真实 Docker 做只读调用来核对数据格式——列出容器、查看容器、读资源、监听事件，仅此。**不读真实容器的日志**（可能含聊天内容），**不打印也不保存查看容器返回里的环境变量**，不做任何写操作。
- 后端：发现与忽略（含重建同名容器）、纳管 / 取消纳管的 Job、批量部分失败、`boot_mismatch` 的检测与两种同步、`discovered.changed` 事件、停止后清除健康、删除语义由 Provider 声明。
- 前端：未纳管页与纳管对话框、批量、已忽略区、`boot_mismatch` 横幅、取消纳管确认框、"来源"筛选；冒烟测试覆盖新页面的启动；前端订阅集合包含 `discovered.changed`。
- **浏览器验收**：实现者没有浏览器。每个工作包完成后，由架构师会话在真实浏览器里逐项操作第 5 节的条目；真实 Docker 的行为用 B1 的测试容器验证；只靠自动化测试覆盖的条目在验收记录里单独列出。
- 与 M1 的教训一致：全量测试重复运行，并核对接口返回的原始数据，不只看界面。

---

## 8. 需要同步更新的文档

| 文档 | 更新内容 |
|---|---|
| `api/openapi.yaml`、`docs/api/README.md` | 收件箱各接口与风险等级、`Discovered` 的新字段、`boot_mismatch`、原因码（`container_missing`、`container_paused`、`docker_unavailable`、`oom_killed`）、`discovered.changed` 事件与载荷、取消纳管 |
| `docs/architecture/overview.md` | 3.2（收件箱）、5.2（`spec.docker.container`）、6.3（docker 的完整行为）、7.1、9.1（新事件）、11（忽略列表）、12.2、14.2 |
| `docs/adr/` | ADR-0011：Docker Engine API 的接入方式 |
| `docs/guides/deployment.md` | `docker` 组等价于 root；Provider 的配置项 `providers.docker.*` |
| `docs/guides/development.md` | 伪造 Docker 服务的用法；只读核对真实守护进程的规则；如何给 Provider 声明删除语义 |
| `docs/roadmap.md`、`docs/specs/README.md`、`CHANGELOG.md` | 进度与变更 |

---

## 9. 已决定的问题

所有者于 2026-11-26 批准本规格，以下问题均按当时的建议决定；批准同时采纳 ADR-0011。

| # | 问题 | 决定 |
|---|---|---|
| 1 | 纳管后怎么分组？ | napcat、if_napcat 放入已有的 `bot`；xunlei 新建分组 `tools`（工具） |
| 2 | 两个已退出的备份容器（napcat-webui-backup、napcat-port-backup）怎么处理？ | 忽略 |
| 3 | 面板里切换 docker 服务的"开机自启"时，同步修改容器的重启策略（先确认）？ | 接受。纳管本身永远不改容器 |
| 4 | docker 服务的"删除"改为"取消纳管"，只移除配置、不停止容器？ | 接受 |
| 5 | napcat、if_napcat 要不要设为"受保护"（停止、重启时需输入名称）？ | 不设。它们不像 frp 那样关系到面板自己的连接，以后可随时在编辑里打开 |
| 6 | 实现者对真实 Docker 只能做只读核对（不读日志、不碰环境变量、不写），测试用伪造守护进程？ | 接受 |
| 7 | 不引入 Docker 官方 SDK，直接用标准库调 Engine API（ADR-0011）？ | 接受 |
