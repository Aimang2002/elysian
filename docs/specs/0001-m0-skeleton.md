# SPEC-0001 M0 骨架

| 项 | 内容 |
|---|---|
| 状态 | 已完成 |
| 日期 | 2026-11-24 |
| 里程碑 | M0 |
| 依据 | [总体设计](../architecture/overview.md)、[AI 接入与安全](../architecture/ai-access.md)、[告警](../architecture/alerting.md)、ADR-0001 至 0009 |

---

## 1. 目标

搭好整个系统的骨架：所有扩展点的接口和注册位置就位，一条完整的主线能跑通——**登记一个进程类服务 → 启动 → 在网页上看到状态和实时日志 → 管理器重启后服务不中断并被重新接管**。

之后的每个阶段都只是往骨架里填实现，不再调整分层和调用路径。

## 2. 范围

### 包含

- 工程结构、构建脚本、检查脚本。
- 领域模型和全部扩展点接口。
- process Provider（native Runner）。
- Spec 文件存储、SQLite 状态存储。
- 事件总线、调和器、Job 引擎、健康检查。
- 主体模型、策略层调用点、审计记录。
- REST API、SSE、登录、令牌、CLI。
- 前端框架和主线页面。
- 旧配置导入命令。

### 不包含（接口要有，实现留到后续阶段）

| 内容 | 阶段 |
|---|---|
| 网页上新建/编辑服务的表单、分组管理、批量操作界面、开机摘要界面 | M1 |
| docker Provider、发现与纳管 | M2 |
| systemd Provider | M3 |
| 告警规则、通知渠道的实现 | M4 |
| 权限档位、审批流、预算、MCP | M5 |
| 多节点、插件 | M6 |

**在线上运行目录部署、切换旧管理器不属于 M0。** M0 只在开发实例上验证。

---

## 3. 工作包

按顺序交付。每个工作包结束时 `make check` 必须通过。

### WP1 工程与领域核心

**工程**

- Go 模块 `github.com/Aimang2002/operations`，目录结构按总体设计 17.2。
- `Makefile` 目标：`build`、`test`、`lint`、`web`、`check`（包含前面全部）、`dev`（启动开发实例）、`clean`。
- 唯一入口 `cmd/ops`。

**领域模型（`internal/core`）**

- `UnitID`（`<node>/<provider>/<name>`）的解析、校验、格式化。
- `Unit`、`Metadata`、`Spec`、`Status`；`Phase`、`Health`、`Intent`、`Sync` 四个枚举及 `Sync` 的计算函数。
- `Capability` 集合；`Event`（类型名按总体设计 9.1）；`Job`；`Principal`（`user` / `token` / `agent`）。
- 统一的错误类型，带稳定的错误码。

**扩展点接口**（总体设计第 16 节列出的全部）

| 接口 | M0 的实现 |
|---|---|
| `Provider` 及可选接口 | `process` |
| `Runner` | `native` |
| `Runtime` | `python-venv`、`shell-login` |
| `Probe` | `tcp`、`http`、`cmd` |
| `LogSource` | `file` |
| `SpecStore` / `StateStore` | 文件 / SQLite |
| `AuthProvider` | 本地账号 |
| `Policy` | 内置：管理员全部允许，其余按令牌作用域 |
| `Notifier`、`AlertEvaluator`、`Responder` | 只有接口和注册表，无实现 |

每个接口都要有注册表和文档注释，说明实现者需要遵守的约定。没有实现的接口不写空壳实现，但调用路径上必须已经留好位置。

**基础设施**

- 事件总线：进程内发布订阅，订阅者慢不能阻塞发布者。
- Spec 存储：读取 `units.d/*.yaml`、校验、原子写入、监听文件变化；校验错误定位到文件和字段。
  - 实现中的澄清：一个文件可以包含多个以 `---` 分隔的 Unit；Unit 名称在节点内唯一；`depends_on` 既可写 `[db]` 也可写 `[{unit: db, condition: healthy}]`；依赖的 Unit 必须存在，被依赖的 Unit 不能直接删除；文件校验失败时该文件此前的有效内容继续生效，错误以 `spec.invalid` 事件和 `Problems()` 暴露。
- 状态存储：SQLite，结构带版本号并自动迁移；表至少包含事件、Job、审计、会话、令牌、用户、开机记录。
- 配置：`config.yaml` 加环境变量覆盖；运行目录由 `OPS_HOME` 决定。
- 时间通过可注入的时钟获取，便于测试。

**process Provider（native Runner）**

- 启动：独立会话；输出直接写日志文件；支持 `cwd`、`env`、`env_file`、`runtime`。
- 停止：向进程组发 `TERM`，超时后 `KILL`；确认进程树清理干净。
- 重启策略：`always` / `on-failure` / `never`，退避翻倍到上限，稳定运行后重置。
- `daemon` 与 `oneshot` 两种类型。
- 重新接管：运行态记录 pid 与进程启动时间；管理器启动时接管仍在运行的进程；pid 被复用时按已退出处理。
- 退出监听：pidfd，不可用时轮询 `/proc`。
  - 实现中的澄清：崩溃后的退避重启属于 process Provider 自身的监督行为（与 Docker、systemd 自带的重启策略同类），不生成 Job（[ADR-0010](../adr/0010-crash-restart-is-provider-supervision.md)，已采纳），但每次阶段变化都发布事件，重启次数和下次重启时间在状态里可见。手动启动会把重启计数和退避延迟清零。
  - 管理器重启后，若运行记录里的进程在管理器停机期间已退出（同一次开机），按重启策略处理（退出码未知）；若记录来自上一次开机，视为未运行（`stopped`），由开机会话和调和器负责按 `enabled` 拉起。
- 日志：按大小轮转；取尾部 N 行；实时跟随。
- 资源统计：从 `/proc` 读取 CPU 和内存（实现 `Statser`）。

**应用层**

- 调和器：事件驱动加定时全量核对；计算 `sync`；对允许自动修复的 Unit 提交启动 Job。
- Job 引擎：同一 Unit 同时只有一个 Job；批量操作按 `depends_on` 的拓扑顺序分层执行；支持 `dry_run` 返回执行计划；支持幂等键；Job 落库；执行前调用策略层。
- 健康检查调度器：带抖动；连续失败达到阈值才判为不健康；`on_unhealthy` 支持 `none` 和 `restart`。
- 开机会话：用内核的 boot id 识别新的一次开机，记录各 Unit 就绪的时间点。

### WP2 API、认证、CLI

**先写 `api/openapi.yaml`，再写实现。** M0 的接口：

| 分类 | 接口 |
|---|---|
| 基础 | `GET /healthz` |
| 认证 | `POST /auth/login`、`POST /auth/logout`、`GET /auth/me`、`POST /auth/password`（WP3 设置页"修改密码"需要，实现中补充） |
| 令牌 | `GET/POST /tokens`、`DELETE /tokens/{id}` |
| 总览 | `GET /overview` |
| 服务 | `GET/POST /units`、`GET/PUT/DELETE /units/{id}` |
| 操作 | `POST /units/{id}/actions/{start,stop,restart}`、`POST /actions/batch` |
| 日志 | `GET /units/{id}/logs`（`follow=1` 时为 SSE） |
| 事件 | `GET /units/{id}/events`、`GET /events/stream`（SSE） |
| 统计 | `GET /units/{id}/stats` |
| 任务 | `GET /jobs`、`GET /jobs/{id}` |
| 元数据 | `GET /groups`、`GET /providers`、`GET /nodes` |
| 记录 | `GET /boots`、`GET /audit` |

要求：

- 每个操作标注 `x-ops-risk`（等级定义见 AI 接入文档第 4 节）。
- 变更类接口统一支持 `dry_run`、`Idempotency-Key`、`reason`，返回 `202` 加 Job。
- 统一错误结构；错误码是稳定的枚举，带 `hint`。
- 中间件顺序：请求 ID → 日志 → 异常恢复 → 认证 → 主体 → 限流 → 策略 → 审计。
- 实现中的澄清（接口细节以 `api/openapi.yaml` 和 [API 约定](../api/README.md) 为准）：
  - 所有接口在 `/api/v1` 下，包括 `GET /api/v1/healthz`；Unit 标识在路径里展开成三段 `/units/{node}/{provider}/{name}`。
  - 单个操作拆成三个接口 `.../actions/start|stop|restart`，各自标注风险等级。
  - 新建、修改、删除 Unit 也是 Job（动作 `unit.apply`、`unit.delete`）；删除 Job 先停止 Unit（整个进程树）再删除 Spec。
  - 登录、退出、令牌管理不是对 Unit 的变更，同步返回，不生成 Job，但记入审计。
  - 受保护服务的确认字段是 `confirm`，缺少时返回 `428 confirmation_required`；批量操作里为所含受保护 Unit 名称的逗号分隔列表。删除受保护 Unit 也需要确认。
  - 新增错误码 `csrf_token_invalid`、`login_locked`、`rate_limited`、`payload_too_large`。
  - SSE 客户端跟不上时服务端发 `stream.reset` 并断开，客户端用 `Last-Event-ID` 重连补齐。
  - Spec 加载错误通过 `GET /overview` 的 `spec_problems` 和 `spec.invalid` 事件暴露。

**认证**

- 本地账号，密码用 argon2id 哈希。
- 首次运行通过 `ops admin init` 创建管理员；不存在默认口令。
- 会话 Cookie：HttpOnly、SameSite=Strict；写操作校验 CSRF。
- 登录失败按来源限流，5 次失败锁定 5 分钟。
- 令牌带作用域（只读 / 操作 / 管理）和可选过期时间，库里只存哈希。
- 受保护服务的停止和重启要求请求里带确认字段（值为 Unit 名称）。

**SSE**

- 单个事件流端点，支持按 Unit 和事件类型筛选。
- 支持 `Last-Event-ID` 断线续传；有心跳。

**CLI**（同一个二进制的子命令）

`serve`、`status`、`start`、`stop`、`restart`、`logs [-f]`、`apply -f`、`delete`、`import-legacy`、`admin init`、`admin passwd`、`token create`、`version`。

- 除 `serve`、`admin`、`import-legacy` 外，其余都是 API 客户端。
- `import-legacy` 把旧的 `services.d/*.json` 转成 `units.d/*.yaml`，只读取输入，不修改原文件。

### WP3 前端

- `web/` 下的 Vite + Vue 3 + TypeScript（严格模式）工程，包管理器用 pnpm（通过 corepack）。
- 接口类型由 `api/openapi.yaml` 生成，提交生成结果，并在 `make check` 里验证它是最新的。
- 构建产物内嵌进后端二进制。

**页面**

| 页面 | M0 的内容 |
|---|---|
| 登录 | 账号密码登录，失败和锁定提示 |
| 总览 | 四类计数（正常 / 应开未开 / 手动暂停 / 进行中）；按分组的卡片，异常置顶 |
| 服务列表 | 表格，按状态和分组筛选、搜索 |
| 服务详情 | 状态与操作按钮；实时日志（暂停、搜索、ANSI 颜色、虚拟滚动）；事件时间线；配置以只读 YAML 展示 |
| 任务 | 进行中与历史 Job |
| 设置 | 令牌管理、修改密码 |

**要求**

- 操作按钮完全由 Unit 的能力集合决定，不按 Provider 类型判断。
- 全局只有一份 Unit 状态：首次拉取加 SSE 增量更新；断线自动重连并重新同步。
- 受保护服务的停止和重启弹出确认框，要求输入名称。
- 详情页的专属面板通过组件注册表接入，M0 只有通用面板。
- 所有界面文字走 i18n，默认简体中文。
- 每个页面都有加载中、空、出错三种状态。
- 支持明暗两种主题。

---

## 4. 验收标准

全部通过才算完成。

**构建与检查**

- [x] `make check` 通过：后端构建、`go vet`、测试、前端类型检查、lint、构建、生成文件为最新。
- [x] 依赖方向检查通过：`internal/core` 不导入任何 Provider 包；Provider 之间互不导入。

**主线**

- [x] 用 `ops apply -f` 登记一个测试服务，启动后网页上显示为运行中。
- [x] 强制杀掉管理器再启动：测试服务的 pid 不变，状态显示为运行中且已被接管。
- [x] 测试服务自己崩溃后按退避策略被重新拉起，重启次数和下次重启时间可见。
- [x] `oneshot` 服务执行完显示为已退出，不被重启。
- [x] 健康检查连续失败后显示为不健康；配置了 `restart` 时会被重启。
- [x] 手动停止一个 `enabled` 的服务，显示为"手动暂停"而不是"应开未开"。
- [x] 网页上能看到实时日志，日志轮转后仍能继续跟随。
- [x] 停止会清理整个进程树，不留孤儿进程。

**接口与安全**

- [x] 未登录访问受保护接口返回 401；只读令牌执行变更返回 403。
- [x] 登录连续失败 5 次后被锁定。
- [x] 变更接口带 `dry_run` 时只返回计划，不执行。
- [x] 同一个幂等键重复提交只执行一次。
- [x] 每次变更都能在审计记录里查到主体和理由。
- [x] 批量启动按依赖顺序执行；存在循环依赖的 Spec 保存时被拒绝。

**其它**

- [x] `import-legacy` 能把旧格式的 frp 配置（用仓库里的测试样本，不读线上文件）转换成合法的 Spec。
- [x] 手改 `units.d/` 下的文件，网页上不刷新即可看到变化；写入非法内容时原有服务不受影响，错误在界面上可见。

---

## 5. 约束

开发和线上在同一台服务器上，下面几条是硬性要求，详见 [开发指南](../guides/development.md)。

1. 开发实例的运行目录是仓库内的 `.dev/`，端口是 `127.0.0.1:7790`。不得使用 7777 和 7778。
2. 不得读写 `~/Operations`，不得修改 crontab、systemd 单元、Docker 容器。
3. 不得按名字杀进程（`pkill`、`killall`）；只能结束自己启动的、记录了 pid 的进程。
4. 测试用的被托管进程只能是仓库里的测试夹具（例如循环输出的脚本），不得拿真实服务做测试。
5. 测试使用临时目录，结束后清理干净，包括残留进程。

---

## 6. 测试要求

- 领域模型、`sync` 计算、退避策略、拓扑排序、Spec 校验：表驱动单元测试。
- process Provider：在 Linux 上的集成测试，覆盖启动、停止、崩溃重启、进程树清理、重新接管、pid 复用判定。
- 存储：原子写入、迁移、并发读写。
- API：对每个接口的成功和主要失败路径做处理器级测试；认证、作用域、限流、幂等、演练各有测试。
- 前端：状态仓库与 SSE 同步逻辑有单元测试；页面不要求测试。

---

## 7. 交付方式

- 按工作包顺序提交，每个提交是一个可以独立通过检查的逻辑单元，遵循 [CONTRIBUTING.md](../../CONTRIBUTING.md) 的提交规范。
- 实现中发现规格有遗漏或与设计冲突时，**先停下来改文档**：小的澄清直接改本规格并在提交里说明；涉及架构的取舍写 ADR。
- 完成后更新 `docs/roadmap.md`、`CHANGELOG.md`，补全 `docs/guides/development.md` 和 `docs/guides/deployment.md` 中标注"待补"的部分，把本规格状态改为"已完成"。

---

## 8. 未决问题

| # | 问题 | 处理 |
|---|---|---|
| 1 | Spec 校验用手写代码还是 JSON Schema 库 | **已决定：手写校验**，不引入新依赖，因此不需要 ADR。通用字段由 Spec 存储和 Unit 表校验，Provider 段落由各 Provider 的 `Validate` 校验，健康检查段落由 Probe 工厂校验；错误带字段路径，Spec 存储再根据 yaml.v3 的节点位置补上文件名和行号。Provider 的 `Schema()` 只用来驱动前端表单，不参与服务端校验 |
| 2 | 接管的进程拿不到退出码时界面如何表达 | **已决定**：状态里的退出信息是 `exit: {reason, code, signal, at}`。`reason` 取 `exited`（正常退出，`code` 为退出码）、`signaled`（被信号结束，`signal` 为信号名如 `TERM`）或 `unknown`（拿不到退出状态，`code` 为 `null`）。接管的进程不是管理器的子进程，退出后一律是 `unknown`；管理器停机期间就已退出的进程也是 `unknown`，并在 `message` 里写明“管理器未运行期间退出”。界面显示为“已退出（退出码未知）”，不显示猜测的数字。重启策略 `on-failure` 把 `unknown` 当作失败处理 |

---

## 9. 验收记录

验收日期：2026-11-24。在开发实例（`OPS_HOME=.dev`，`127.0.0.1:7790`）上进行，线上运行目录与线上进程全程未触碰。

| 方式 | 覆盖的内容 |
|---|---|
| `make check TESTFLAGS="-race -count=1"` | 全部自动化检查：格式、vet、构建、依赖方向、后端测试（含真实进程的集成测试和真实二进制的端到端测试）、前端类型检查、lint、单元测试与冒烟测试、生成文件为最新 |
| 真实浏览器逐项操作 | 登录；总览四类计数与"需要处理"置顶；一键启动应开未开的服务并实时更新；服务列表与详情；实时日志；事件时间线；只读配置；任务；设置；受保护服务的输入名称确认；明暗主题；手机宽度布局；管理器被强杀后的断线提示与自动重连；手改 Spec 文件即时生效；非法 Spec 文件的错误在界面可见且原有服务不受影响 |
| 真实进程 | 强杀管理器后重新启动，被托管进程的 pid 不变并被重新接管 |

只由自动化测试覆盖、未在浏览器中单独观察的行为：日志轮转后的继续跟随、健康检查触发的自动重启、登录锁定、幂等键、演练模式、循环依赖的拒绝。

验收中发现并已修复的缺陷：事件流在生产构建中无法打开；导航高亮错误；"全部启动"按钮缺失；开机摘要在未跟踪任何服务时显示误导性的计数；主题切换方式不直观；配置文件修好或被删除后，总览上的加载错误提示不会消失（后端只在出错时发事件，现在问题集合有任何变化都发布 `spec.problems_changed`，前端据此更新）。

