# 告警

| 项 | 内容 |
|---|---|
| 状态 | 已评审 v0.2（2026-12-01，按 [SPEC-0006](../specs/0006-m4-alerting.md) 更新） |
| 上级文档 | [总体设计](overview.md) 第 9 节 |
| 落地阶段 | 事件基础在 M0，告警本体与通知在 M4，自动处置在 M5（见第 9 节） |

---

## 1. 目标

1. 服务出问题时主动告诉人，而不是等人打开面板才发现。
2. 不刷屏：同一个问题只提醒一次，恢复时再说一次。
3. 告警是一等对象：有状态、可确认、可查询、可被 AI 和自动化消费。
4. 整台服务器失联时也能知道：由服务器之外的哨兵兜底（第 8 节）。

---

## 2. 模型

| 对象 | 说明 |
|---|---|
| **AlertRule** | 规则：条件、持续多久算告警（`for`）、严重程度、参数、是否启用 |
| **Alert** | 一条具体的告警实例，有生命周期和时间线 |
| **Route** | 路由：哪些通知发到哪些渠道 |
| **Silence** | 静默：某段时间内匹配的告警只记录、不通知 |

### 2.1 生命周期

```text
pending ──(持续满 for 时长)──▶ firing ──(人确认)──▶ acknowledged
   │                             │                      │
   └──(条件消失)──▶ 丢弃          └──(条件消失)──────────┴──▶ resolved
```

- `pending` 阶段不通知，用来过滤瞬时抖动；它只在内存里，条件消失就丢弃，不留记录。
- 从 `firing` 起写入 SQLite（迁移 5：`alerts`、`alert_timeline`、`silences`、`alert_meta`）。
- **指纹** = 规则 + 目标（服务 id、来源、路径、开机 id 或 `manager`），同一指纹同时只有一条活动告警。
- `resolved` 时发恢复通知，只对已经发过通知的告警。
- **一次性告警**（`manager_restarted`）没有会消失的条件：确认即转为 `resolved`，不发恢复通知。
- **管理器重启**：启动时载入 `firing` 和 `acknowledged` 的告警，延迟 15 秒（等各来源观测到位）后按当前状态全量重新评估：条件还在就保持原状态，不重新通知（上次通知时间也保留，重复提醒照常按间隔）；条件消失就转为 `resolved` 并发恢复通知。重启后健康检查要重新跑、反复重启的计数也从零开始，所以载入的告警在重启后 2 分钟内（`unit_flapping` 是反复重启的统计窗口，默认 10 分钟内）不因"条件消失"而恢复，避免重启造成一次假恢复和随后的重复通知。

### 2.2 严重程度

`info`、`warning`、`critical`。受保护服务和接入通道的服务类告警默认升一级（`critical` 不变）。

---

## 3. 内置规则

规则由 `AlertEvaluator` 实现，订阅事件总线，不轮询。每条内置规则也实现 `Resync`（按当前状态全量评估）：管理器重启后和每分钟一次作为事件丢失时的兜底，就像调和器的定时全量核对。

| 规则 | 条件 | 默认 |
|---|---|---|
| `unit_down` 应开未开 | `sync=drifted` 且 `drift=should_run`；对象不存在、运行但不健康的不算（各有规则） | 2 分钟，`warning` |
| `unit_should_stop` 不该运行却在运行 | `drift=should_stop` | 5 分钟，`info` |
| `unit_unhealthy` 不健康 | `health=unhealthy` | 1 分钟，`warning` |
| `unit_flapping` 反复重启 | `flapping=true`（窗口与次数见 `flapping` 配置） | 立即，`critical` |
| `unit_missing` 对象不存在 | 原因码 `container_missing` 或 `unit_not_found` | 1 分钟，`warning` |
| `provider_unavailable` 来源不可用 | 发现服务问不到这个来源，或它的服务报告来源不可用 | 2 分钟，`warning` |
| `boot_not_ready` 开机未就绪 | 最近一次开机会话结束时有服务没就绪，且其中仍有没起来的 | 会话结束时，`critical` |
| `manager_restarted` 管理器异常重启 | 同一次开机内，上次管理器没有正常退出（`run/manager.state` 仍是 `running`） | 启动时，`warning` |
| `disk_usage` 磁盘使用率 | `mounts`（默认 `/` 和 `$ELYSIAN_HOME`，同一分区只算一次）用 `statfs` 每分钟采样，超过 `warning_percent` / `critical_percent` | 90% / 95% |
| `data_disk_low` 数据盘空间不足 | 面板数据目录（`data/`）所在磁盘的可用空间低于 1 GiB 或 5%（面板自己的磁盘守卫每分钟测一次，SPEC-0013 A5）：面板此时已停止写资源历史；低于 256 MiB 时审计也只记拒绝和失败。没有参数，阈值固定 | 立即，`critical` |
| `access_path_degraded` 接入通道断开 | 有 `access_check` 的接入通道单元：每 30 秒探测一次（复用看门狗的 `frp_all_running` 判定），有代理不在运行（`ignore_proxies` 里的除外，例如 `samba`）或探测失败；没有 `access_check` 的：单元不在运行 | 2 分钟，`critical` |
| `host_memory_low` 内存不足 | 可用内存（`MemAvailable`）占比低于 `warning_available_percent`；低于 `critical_available_percent` 时升为 `critical` | 10% / 5%，5 分钟 |
| `host_cpu_saturated` CPU 持续满载 | CPU 总使用率（最近 1 分钟平均，避免一次空闲采样打断计时）高于 `percent` | 95%，10 分钟，`warning` |
| `gpu_overheat` GPU 过热 | 任意一块状态 `ok` 的 GPU 温度高于 `warning_celsius`，高于 `critical_celsius` 时升为 `critical`；每块卡单独一条告警（目标是卡的 ID） | 85 / 92 °C，2 分钟 |
| `power_on_battery` 断电（电池供电） | 有电池且交流电断开（没有交流电条目时：有电池在放电）；电量低于 `battery_low_percent` 时摘要加"电量低"、原因码变为 `battery_low` 并**再通知一次**（标题加"（加重）"），之后按 `critical` 每 30 分钟提醒 | 20%，30 秒，`critical` |

主机规则（SPEC-0008）在每次主机采样（`host.sample`，5 秒）时评估，也参与每分钟的全量评估。硬件不存在时规则"不适用"：`GET /alert-rules` 的 `not_applicable` 写明原因（`no_gpu`、`no_gpu_metrics` 只有读不到指标的集成显卡、`no_battery`、`unsupported_platform` 非 Linux），不产生告警。它们的通知附资源页链接（`public_url` + `/resources`），并列出占用最多的三个托管服务和"其它（未托管）"：内存规则按内存、GPU 规则按显存、CPU 和断电规则按 CPU；断电时另写每块电池预计还能用多久。

- 规则存放在 `$ELYSIAN_HOME/alerts.d/<规则名>.yaml`，**只保存与默认不同的字段**（`enabled`、`severity`、`for`、`params`）；默认值在代码里。手改文件后，下一次全量评估（一分钟内）生效。
- 内置规则不能删除，只能停用；停用后它的告警立即转为 `resolved`。
- 预留：日志关键字匹配、外部系统推入的告警。主机的 CPU、内存、GPU 和电源由上面四条规则覆盖（SPEC-0008）；单个服务的 CPU、内存阈值不做。

---

## 4. 抑制与静默

| 机制 | 做法 |
|---|---|
| 手动暂停不告警 | `held` 的服务 `sync` 不是 `drifted`，不触发 `unit_down` |
| 开机宽限期 | 开机会话进行中（含模拟开机），`unit_*` 告警照常进入 `firing`，但标为"被抑制：开机中"、不通知；会话结束后仍在的照常通知，开机报告统一汇总 |
| 依赖抑制 | 服务 A 的某个依赖已有 `firing` 或 `acknowledged` 的 `unit_*` 告警时，A 的 `unit_*` 告警标为"被抑制"，注明是哪个依赖；依赖恢复后 A 仍在告警就单独通知 |
| 静默 | 按服务、来源、规则、严重程度匹配（至少一项），带到期时间（最长 90 天）；期间告警照常记录，只是不发通知；到期自动解除，仍在告警且从未通知过的随即通知。只凭 `alerts:ack` 只能静默一个服务（`units` 只有一个，可再加 `rules` 收窄）或一条告警（一条不按服务的规则，可带一个来源），最长 24 小时；全局的、更宽的或更长的静默需要持有 `alerts:rules` 的人（SPEC-0013 B5，`alert.NarrowSilence`），令牌和 AI 一律不行 |
| 重复提醒 | `firing` 未确认的告警：`critical` 每 30 分钟，`warning` 每 2 小时，`info` 不重复 |
| 合并 | 同一渠道 10 秒内排队的多条通知合并成一条（"N 条通知"） |

抑制和静默只影响通知，告警中心照常显示并注明原因（`suppressed`、`silenced_by`），时间线和事件 `alert.suppressed` 记录变化。

---

## 5. 路由与通知

### 5.1 路由

- 路由按严重程度、规则、来源、服务匹配，指向一个或多个渠道；一条通知发到所有匹配路由的渠道的并集。
- 默认路由：`critical` → QQ + Bark + Server酱；`warning` → QQ；`info` 只在界面显示；开机报告（规则名 `boot_report`）→ QQ；审批提醒（规则名 `approval`，SPEC-0007 3.2）→ QQ。
- **审批提醒**：新审批单发一条"🛂 待审批"，写明动作、目标、发起方、理由、风险、过期时间和 `public_url` 拼出的审批页链接。只有 `match.rules` 含 `approval` 的路由才匹配它；没有这样的路由时发到名为 `qq` 的渠道。夜间免打扰期间不发，时段结束后发一条"夜间待审批汇总"，只列仍在等待的审批单（记在 `alert_meta`，不漏发、不重发）。
- 配置在 `$ELYSIAN_HOME/notify.yaml`（`channels`、`routes`、`quiet_hours`、`public_url`、`sentinel_note`），文件不存在时用默认值；设置页和 `PUT /notify/channels`、`PUT /notify/routes` 写这个文件。

### 5.2 渠道

渠道是 `NotifierFactory` 扩展点（`internal/notify`），每个渠道实例实现 `Notifier`：

| 类型 | 请求 |
|---|---|
| `qq` | OneBot 11 HTTP（NapCat、LLOneBot 等）：`POST <url>/send_private_msg` 或 `send_group_msg`，`{user_id|group_id, message, auto_escape}`，访问令牌放 `Authorization: Bearer`；`retcode` 非 0 算失败 |
| `bark` | `POST <server>/<key>`（默认 `https://api.day.app`），`{title, body, level, group, url}`；`critical` 用 `timeSensitive` |
| `serverchan` | `POST <server>/<sendkey>.send`（默认 `https://sctapi.ftqq.com`），`{title, desp}` |
| `webhook` | `POST <url>`，JSON `{title, body, text, severity, labels, links, time, timestamp}`；配了密钥时 `X-Ops-Signature-256: sha256=<HMAC-SHA256(body)>`，另带 `X-Ops-Timestamp` |

**凭证**只写在服务器上的 `$ELYSIAN_HOME/secrets.yaml`（`名字: 值`，权限必须是 0600，否则整个文件不用），渠道配置只写 `secret_ref`。每次发送时读取，改了不用重启。任何接口都不返回原文，只返回 `secret_configured`；渠道的错误在离开 `internal/notify` 之前把密钥（含 URL 转义后的形式）替换成 `***`。有测试遍历所有读接口、断言响应里不出现假凭证。

**渠道可用性**：停用、配置不完整、凭证文件有问题、缺凭证、`depends_on_unit` 指向的服务不存在或不在运行时，渠道不可用，通知自动只走其它渠道，时间线记 `channel_skipped`。`critical` 的通用路由可用渠道少于两个时，设置页给出警告（`critical_single_channel`）。

**发送失败**：每次发送最多 1 + 3 次（退避 2、4、8 秒），最终失败写时间线 `notify_failed` 并发布 `notify.failed`；每个渠道记录最近一次结果和连续失败次数，连续失败时告警中心顶部提示。

### 5.3 夜间免打扰

- 默认 23:00–08:00，按服务器时区，可配置或关闭。
- 时段内只推送 `critical`；其余通知不发，时间线记 `held`。
- 时段结束后发一条"夜间汇总"：时段内触发或恢复的非 `critical` 告警及其现在的状态，加上夜里攒下的开机报告。汇总是否已发记在 `alert_meta`，管理器重启不会漏发或重发。

### 5.4 消息格式

```text
🔴 critical · 迅雷 · 反复重启
600 秒内重启了 5 次
2026-12-01 03:12:40
https://ops.example.com/units/local/docker/xunlei
```

第一行是严重程度图标、严重程度、服务标题和规则名；然后是原因、时间和面板链接（`public_url` 为空时不带链接）。恢复是 `✅ 已恢复 · 迅雷 · 反复重启` 加持续时长；重复提醒在标题后加"（仍未恢复）"。

---

## 6. 开机报告

开机会话结束（全部就绪或到达 `settle_timeout`）时：

- 全部就绪：发一条 `info` 的开机报告，按 `boot_report` 路由默认推送到 QQ（夜间攒进汇总）。
- 有服务没就绪：由 `boot_not_ready` 以 `critical` 推送，消息就是报告。
- 内容：开机时间、耗时、就绪数量 / 总数、没就绪的服务及原因；新开机且上次管理器没有正常退出时写"可能是断电或强制关机"，判断不出就不写。
- 开发实例的模拟开机同样产生报告，标题和正文都标"模拟"。

---

## 7. API 与事件

| 接口 | 权限 |
|---|---|
| `GET /alerts`（按状态、严重程度、服务、规则筛选，分页，带计数） | `alerts:read` |
| `GET /alerts/{id}`（含时间线） | `alerts:read` |
| `POST /alerts/{id}/ack` | `alerts:ack` |
| `GET /alert-rules`、`PUT /alert-rules/{name}`（列表带 `not_applicable`） | `alerts:read`、`alerts:rules` |
| `GET/POST/DELETE /silences` | `alerts:read`、`alerts:ack` |
| `GET/PUT /notify/channels`、`GET/PUT /notify/routes` | `alerts:read`、`notify:manage`（禁区，只有人能改：通知发往哪里由人决定，SPEC-0013） |
| `POST /notify/channels/{name}/test` | `notify:manage`（禁区） |

只读接口按 `alerts:read` 的资源范围过滤：服务的告警要覆盖该服务，来源的告警要覆盖该来源，磁盘、开机、管理器的告警要不受限的 `alerts:read`。

事件：`alert.pending`、`alert.fired`、`alert.acknowledged`、`alert.resolved`、`alert.suppressed`、`notify.failed`，都进入事件流（SSE），载荷见 [API 约定](../api/README.md)。

---

## 8. 外部哨兵

服务器整台失联（断电、断网、frpc 全断）时它自己发不出任何通知，所以由服务器之外的机器来盯：`elysian sentinel` 是同一个程序的子命令，在 VPS 上作为 systemd 用户服务运行，不需要数据库，也不需要面板的任何权限。

- 每 60 秒请求一次配置的健康地址（`url`，必填，例如 `https://panel.example.com/api/v1/healthz`；没有内置默认值，不填时哨兵拒绝启动），超时 10 秒；连续 3 次失败发"服务器失联"（`critical`），失联期间每 30 分钟提醒一次，之后第一次成功发"服务器已恢复"并附失联时长。
- 只用不依赖这台服务器的渠道（邮件、Bark、Server酱，可以多个都配；邮件走 SMTP，强制 TLS，明文只允许本机回环地址）；配置在 VPS 上的 `~/.config/elysian-sentinel/config.yaml`，凭证在同目录的 `secrets.yaml`（0600）。
- 启动时发一条"哨兵已启动"（可关闭）。不受夜间免打扰限制。
- 哨兵状态不回写面板；设置页的"哨兵说明"只用于展示。部署见[部署指南](../guides/deployment.md)。

---

## 9. 扩展点与分阶段落地

| 扩展点 | 用途 |
|---|---|
| `AlertEvaluator` | 新的规则类型（内置规则另实现 `Resync`） |
| `NotifierFactory` / `Notifier` | 新的通知渠道 |
| `Responder` | 自动处置（M5）：手册里的一个动作；内置 `restart`、`start`，以即时授权主体提交 Job，返回 Job |
| 入站 webhook | 接收外部系统的告警（以后需要时再做） |

| 阶段 | 内容 |
|---|---|
| **M0** | 事件总线与事件落库；`AlertEvaluator`、`Notifier`、`Responder` 接口定义与注册位置 |
| **M4** | 规则、生命周期、抑制与静默、路由、QQ / Bark / Server酱 / webhook 渠道、夜间免打扰、开机报告、告警中心与设置页、**建议操作由人点击执行**、外部哨兵 |
| **M5** | 审批提醒（`approval` 路由类别与夜间汇总）；自动处置：运行手册、`system:alert` 即时授权（SPEC-0007 第一、四批已完成） |

M4 的"建议操作"沿用界面的主操作逻辑，由人点击后走普通的确认对话框和策略层，不自动执行。

**自动处置（M5，SPEC-0007 3.6）**：`notify.yaml` 的 `runbooks` 把告警规则绑定到服务和动作（`restart` / `start`，次数、等待、冷却），默认全部关闭。告警进入 `firing` 后，管理器按手册逐次动作：每次以 `system:alert/<规则名>` 的即时授权（只覆盖这条告警的服务和 `units:control`，带手册的冷却）经 `Responder` 提交 Job，照样经过策略层、总开关和接入通道档位；接入通道服务永远不自动处置。每次动作写进时间线并通知；动作失败或用完次数仍未恢复时按 `critical` 通知"自动处置未能恢复"。告警被确认或恢复后授权失效。手册之外的动作只作为"建议操作"给人点击。设置页"自动处置"一节逐条开关，并显示最近一次执行。
