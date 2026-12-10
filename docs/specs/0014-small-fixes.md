# SPEC-0014 三处小修：仓库里不带真实域名；审批按申请人现在的权限放行；组合请求要齐各部分的权限

| 项 | 内容 |
|---|---|
| 状态 | 已完成（2026-12-05 上线） |
| 日期 | 2026-12-04 |
| 依据 | 2026-12-04 安全审核报告（不在仓库里）的 I-02、I-04；所有者 2026-12-04："修小改的三处" |

## 1. 目标

1. **公开仓库里不出现所有者的真实面板域名**（I-02）。哨兵不再内置默认地址，样例和文档用占位地址。
2. **审批单按申请人现在的身份和权限放行**（I-04）。申请之后，代理被删除、凭证被吊销、权限被收窄，旧单子批准后不能再按旧权限执行。
3. **组合请求要齐各部分的权限**（I-04）。一个请求同时做几件事时，需要每件事单独做时所需权限的并集。

## 2. 设计

### 2.1 哨兵的地址必填

- 去掉内置的默认健康地址。`config.yaml` 没有 `url` 时，`hearth sentinel`（包括 `--check`）拒绝启动，报错说明要填面板的健康地址。`url` 只接受 `http`/`https` 的绝对地址。
- 样例和文档里的地址换成 `https://panel.example.com/api/v1/healthz`。
- 已完成的规格和变更日志里的历史记录不改。

### 2.2 批准时重新认定申请人

批准一张单子时（批准后任务立即入队执行，中间没有等待），先按申请人的种类从库里取它**现在**的身份和权限：

| 申请人 | 仍然有效的条件 |
|---|---|
| 人 | 账户还在、没有停用；权限按现在的角色 |
| 令牌 | 没有吊销、没有过期；权限按现在的语句 |
| AI 代理的会话 | 会话没有被吊销；代理还在；来自长期凭证的会话，凭证仍是代理当前有效的那一个；委派的会话，委派人还在、没有停用。权限按代理现在的语句，再与委派人现在的权限和会话自己的收窄取交集 |
| 系统主体（告警处置） | 不变 |

会话自己到期不算失效：会话只活 1 到 8 小时，客户端续期时换新会话，而夜间的单子能活 8 小时以上。

1. 取不到：单子作废（`invalidated`），原因码 `requester_gone`，任务记为 `rejected`，审计照其它作废原因记一条。
2. 取到了：用现在的身份重新做计划，计划哈希照旧比对（`plan_stale`）；接入通道档位和自动化开关照旧检查；再按现在的语句检查这次请求需要的每个权限（禁区、拒绝、覆盖范围、委派与会话的交集）。不通过：作废，原因码 `requester_narrowed`。
3. 时间窗口、预算、冷却等条件在申请时已经判过、预算已经扣过，批准时不再判。
4. 通过后，任务以申请人现在的身份执行。

### 2.3 组合请求的权限是并集

一个请求同时做几件事，就要有每件事单独做时需要的权限。每个权限各判一次：任何一个拒绝，整个请求拒绝，原因里写明缺哪个权限；任何一个需要批准，整个请求需要批准。

| 请求 | 原来需要 | 现在需要 |
|---|---|---|
| 启动并设为开机自启（`start` + `enable_boot`） | `units:control` | `units:control`、`units:stop`（同单独的 `enable`） |
| 保存定义并重启（`PUT` + `restart=true`） | `units:edit` | `units:edit`、`units:control`（同单独的 `restart`） |

- 策略解释（`/policy/explain`、MCP 的 `explain_policy`）仍按单个权限或动作解释；组合请求可以分别解释它的两个动作。MCP 工具仍按工具的主权限显示，工具说明写明额外需要的权限。
- 实现者检查其它组合请求有没有同类缺口，只修明确同类的，其余写进验收记录。

### 2.4 文档

接口说明（`api/openapi.yaml`，随之重新生成 MCP 工具表）、架构文档里的审批与权限一节、部署指南的哨兵一节、`CHANGELOG.md`。

## 3. 验收标准

- [x] 仓库（不含变更日志和已完成的规格）里搜不到所有者的真实面板域名；哨兵没有 `url` 时拒绝启动，样例配置仍能通过校验。
- [x] 审批：代理被删除、凭证被吊销后批准，单子作废（`requester_gone`），什么也没执行，审计有记录；代理的语句被收窄后批准，作废（`requester_narrowed`）；什么都没变时批准照常执行。
- [x] 只有 `units:control` 的令牌启动并设开机自启被拒，单独启动照常；只有 `units:edit` 的令牌保存并重启被拒，单独保存照常；两个权限都有时都成功；额外的权限要求批准时，整个请求等待批准。
- [x] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

## 4. 不包含

| 项 | 处理 |
|---|---|
| 线上哨兵的配置 | 已经显式写了 `url`，不用改 |
| 执行中的任务再次认定申请人 | 批准后立即执行，没有等待；直接提交的任务本来就按提交时的身份执行 |

## 验收记录

**实现与验收**（实现者：Claude 子代理，2026-12-04 至 12-05；上线由架构师安排。状态保持"已批准"）：

| 项 | 提交 | 验收 |
|---|---|---|
| 2.1 哨兵地址必填（I-02） | e9204cf | `sentinel.TestSentinelNeedsURL`（不写、没有协议、`ftp://`、没有主机都拒绝，报错含 `url`；`Load` 一份没有 `url` 的文件报 `url is required`）、`TestConfigExampleLoads`（样例仍能通过校验）；`git grep example.com` 只剩变更日志之外的历史规格（见出入） |
| 2.3 组合请求（I-04b） | c5d57dc | `core.TestRequestPermissions`；`api.TestCombinedRequestsNeedEveryPart`：只有 `units:control` 的令牌启动并设开机自启 403 `policy_denied`、理由含 `units:stop`、`enabled` 不变，单独启动成功；两者都有时成功；只有 `units:edit` 的令牌保存并重启 403、理由含 `units:control`，单独保存成功；`units:edit` 加 `units:control` 时成功；`units:control` 被显式拒绝时 403；`units:stop` 为 `require_approval` 时启动并设开机自启等待审批，人批准后执行成功。原有的 `TestExplainMatchesExecution` 不变 |
| 2.2 批准时重新认定申请人（I-04a） | 66f6b0a | `api.TestApprovalJudgesTheRequesterAsItIsNow`：代理会话申请停止，什么都没变时批准执行成功；会话在申请后到期（1 秒），批准仍执行成功；代理被删除、凭证被吊销、令牌被吊销后批准：409 `requester_gone`；代理的语句去掉 `units:stop`、或范围改成别的服务后批准：409 `requester_narrowed`。作废的每一张：单子 `invalidated`、`result_code` 同原因码，任务 `rejected`（`details.reason_code` 同），服务仍在运行，审计里有这个任务的作废记录。原有的 `TestApprovalFlowOverHTTP`、`jobs` 包的审批测试不变 |

- `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过（三个提交之后）。之前的一轮里，第二次在 `api.TestUnauthenticatedBound`（SPEC-0013 A2）失败过一次：第 5 个未认证请求在 5 秒内没有等到 503。这个测试和本次改动无关，看来是机器负载下的偶发失败；之后重新依次运行三次都通过。

**和规格的出入：**

- 2.1 已完成的规格里，三处在操作说明里写着真实地址的地方改成了占位（0007 交接文档的 ssh 命令、0007 远程模式的用法示例、0011 的核对步骤）；其余作为历史记录保留：0005 的两处验收记录、0006 当时的默认值、0007 的两处上线记录、0011 的取舍表。仓库的提交历史里仍然有这个域名，这只能靠改写历史去掉，不在本次范围。`.dev/notify.yaml` 也写着它，但 `.dev/` 不进仓库，没有改。
- 2.2 两种作废都返回 409 `conflict`（和 `plan_stale` 一样：单子的状态变了，申请人要重新申请），不是 403。没有凭证可言的长期凭证主体（它只能开会话，不会有审批单）按 `requester_gone` 处理。用户的检查在"本机通道"上同样成立：本机管理员就是最早的管理员账户。
- 2.2 "执行时再次认定"没有单独实现：批准后任务立即入队执行，中间没有等待；停止时 `restore_in` 安排的恢复由 systemd 的计时器执行，不经过申请人。
- 2.3 其它组合请求逐个看过：停止并取消开机自启（`stop` + `disable_boot`）两部分都是 `units:stop`，本来一致，`RequestPermissions` 也覆盖了它；`with_dependencies`、`with_dependents` 带进来的服务按同一个权限逐个判，本来就一致；纳管时的 `initial_intent` 只是沿用对象已有的状态。下面三处是"一种权限包含了另一种动作的效果"，不是请求上的组合开关，没有改，留给所有者决定：
  - `PUT` 改 `spec.enabled` 等于设或取消开机自启，只要 `units:edit`（单独的 `enable`、`disable` 要 `units:stop`）；
  - `DELETE` 一个正在运行的服务会先停掉它（预检 `stop_then_delete`），只要 `units:delete`；
  - `POST /units` 新建一个 `enabled: true` 的服务会把它启动（预检 `create_and_start`），只要 `units:edit`。
  内置的模板里，持有 `units:edit` 或 `units:delete` 的（管理员模板、"AI 运维"）也都持有或要审批 `units:control` 和 `units:stop`，所以只影响自定义授权。
- 2.3 策略解释和 MCP 工具表没有改代码：`/policy/explain` 本来按单个权限或动作解释；工具按主权限显示，`start_unit` 的 `enable_boot` 和 `update_unit` 的 `restart` 说明里写了额外的权限（随 OpenAPI 重新生成）。拒绝理由的格式是"`unit.start combined with this request also needs units:stop: …`"。

**上线时要做的：**

- 不需要配置改动和数据迁移。线上哨兵已经写了 `url`。
- 所有者和 `claude-local` 会注意到的变化：
  - "AI 运维"模板里 `units:stop` 是"先计划、再审批"。所以 AI **启动并设为开机自启**以前直接执行，现在要先演练、再带 `plan_id` 提交，然后等人批准。单独启动不变。
  - AI **保存定义并重启**本来就要审批，现在还要占用 `units:control` 那条语句的预算（每小时 10 次）和冷却（同一服务 10 分钟）：刚重启过的服务，10 分钟内再保存并重启会被拒（`cooldown`）。
  - 升级时已经在等的审批单，批准时按新规则判：申请后轮换或吊销过 `claude-local` 的凭证、删除过它、或收窄过它的语句，这些单子会作废（`requester_gone` / `requester_narrowed`），要让 AI 重新申请。会话到期、续期不影响。
  - 只给了其中一个权限的自定义令牌和代理，组合请求会被拒（403），可以拆成两个请求，或者补上权限。

## 补充：三处副作用权限（2026-12-05）

依据：上面 2.3 验收记录"和规格的出入"里留下的三处；所有者 2026-12-05："统一"。

规则同 2.3：请求要有它每个效果单独做时需要的权限（并集）；每个权限各判一次，任何一个拒绝，整个请求拒绝，理由写明缺的权限；任何一个需要批准，整个请求等待批准；预算和冷却照单独的动作扣。效果按提交时服务的状态算（批准时重新计划，按批准时的状态再算一次）。

| 请求 | 什么时候算 | 另需（同单独的） |
|---|---|---|
| `PUT` 改了 `spec.enabled` | 和现有定义不同 | `units:stop`（`enable` / `disable`） |
| `POST /units` 新建 `enabled: true` 的服务 | 新服务原来算"不开机自启" | `units:stop`（`enable`） |
| `POST /units` 新建的服务会被立即拉起 | `enabled: true` 且自动修复开（预检 `create_and_start`） | `units:control`（`start`） |
| `PUT` 打开自动修复，让"该运行却停着"的服务被立即拉起 | 原来自动修复关，意图为运行，状态为已停止 | `units:control`（`start`） |
| `DELETE` 一个活动中的服务 | Provider 删除前先停止，状态为启动中、运行、停止中或退避 | `units:stop`（`stop`） |

- 第四行与第三行同类：不加它，可以先建一个自动修复关的服务，再用 `PUT` 打开自动修复让它被拉起。
- 纳管不算：新服务的意图沿用对象现在的状态（`initial_intent`），不会被拉起，开机自启默认取对象自己的设置。
- 策略解释不变，仍按单个权限或动作解释；这类请求分别解释它的各个动作。MCP 工具仍按主权限显示，说明里写明额外的权限。
- 文档：接口说明（创建、修改、删除；随之重新生成 MCP 工具表和前端类型）、架构文档里 2.3 那一段、`CHANGELOG.md`。

### 补充的验收

- [x] 三处各有允许和拒绝的测试：只有 `units:edit` 的令牌新建 `enabled: true` 的服务被拒、新建不自启的照常；会被立即拉起的新服务缺 `units:control` 被拒、三个权限都有时照常；`PUT` 改 `enabled` 缺 `units:stop` 被拒且 `enabled` 不变、有时照常、不改 `enabled` 照常；打开自动修复让停着的服务被拉起缺 `units:control` 被拒、有时照常；删除运行中的服务只有 `units:delete` 被拒且没有停止，`units:stop` 要批准时等待批准，有 `units:stop` 时照常，删除已停止的服务只要 `units:delete`。
- [x] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

**补充的验收记录**（实现者：Claude 子代理，2026-12-05；上线由架构师安排）：

| 项 | 验收 |
|---|---|
| 三处副作用 | `jobs.TestSideEffectsNeedTheirPermissions`（上面每一条，拒绝的理由都写明缺的权限）；`core.TestRequestPermissions` 加了效果带来的权限。原有的 `api.TestCombinedRequestsNeedEveryPart`、审批的测试不变 |

- 实现：引擎在计划时按服务当时的状态算出请求还有哪些动作的效果（`sideEffects`），`core.RequestPermissions` 把这些动作的权限加进去；提交时和批准时都用它。拒绝理由沿用 2.3 的格式（"`unit.delete combined with this request also needs units:stop: …`"）。
- 查过的其它同类，没有改，留给所有者决定：
  - 停止带 `restore_in`（接入通道的停止）会在到时后由 systemd 计时器重新启动，只要 `units:stop`（另有 `access_path:close`）；这是关掉接入通道时的保险，加 `units:control` 反而可能让人不用它。
  - 纳管时把 `enabled` 改成和对象自己的设置不同，等于设或取消开机自启，只要 `inbox:manage` 和 `units:edit`。
  - `PUT` 把 `health.on_unhealthy` 改成 `restart`：对一个已经不健康的运行中服务，调和器随后会重启它，只要 `units:edit`。
  - `POST /dev/simulate-boot` 只要 `units:edit`，以系统主体停止并启动全部服务；只在 `--dev` 实例上可用。
  - 告警处置手册启用后由系统主体执行动作，按 `alerts:rules` 授权；这是事先授权的自动化，不是同一类。
- 上线：不需要配置改动和数据迁移。人和"运维""管理员"模板不受影响。"AI 运维"模板里 `units:edit`、`units:delete`、`units:stop` 在同一条要审批的语句里，所以改开机自启和删除运行中的服务看起来没有变化；新建会被立即拉起的服务时，除了照旧等审批，还要占用 `units:control` 那条语句的预算（每小时 10 次）和冷却（同一服务 10 分钟）。只给了部分权限的自定义令牌和代理会被拒（403），可以拆开做或补上权限。

## 补充：审批页两处体验（2026-12-10）

所有者提出：

1. 拒绝审批单不必写理由。后端不再要求 `comment`，接口文档里它改为可选；任务的错误信息有理由时写成"`rejected by <人>: <理由>`"，没有理由时只写"`rejected by <人>`"。网页上拒绝的确认按钮不再要求先填理由，输入框提示改为"可选"。
2. 在详情页批准或拒绝之后，直接回到待审批列表，结果由提示消息告知；计划已变化（`plan_stale`）、审批单作废时同样回到列表。

验收：`jobs.TestRejectAndExpire` 增加了不写理由拒绝的情形；网页冒烟测试检查拒绝按钮不填理由也可点击、批准后回到列表。
