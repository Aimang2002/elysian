# SPEC-0006 实现交接：M4 告警（A1 引擎、A2 界面与哨兵）

| 项 | 内容 |
|---|---|
| 写给 | 接手实现的编码代理（在服务器上直接运行） |
| 日期 | 2026-11-30 |
| 分支 | `spec/0006-m4-alerting`（已切出，规格已批准） |
| 验收 | 架构师会话在你完成后审阅报告并做浏览器验收；你不需要等它 |

你在服务器上的仓库 `~/workspace/operations` 里工作，不需要 SSH。**请完整读完本文再动手。**

---

## 0. 先读

1. `CLAUDE.md`：仓库规则，全部遵守。
2. `docs/specs/0006-m4-alerting.md`：**已批准的规格，是本次工作的唯一依据。**A1 对应 §3.1–§3.6，A2 对应 §3.7–§3.8；第 4、6 节对应的验收项和测试要求都要满足。
3. `docs/architecture/alerting.md`：原有的告警设计。规格与它冲突时，以规格为准；完成后把它更新成与规格一致。
4. `docs/adr/0014-fine-grained-permissions.md`：权限词表与判定顺序。`alerts:read`、`alerts:ack`、`alerts:rules` 可能已在词表里，没有就按"只追加"规则加上，并在 `web/src/api/permissions.ts` 同步更新（有测试比对两边）。
5. `docs/architecture/ui-design.md`：界面规范。告警中心和设置页按它做。
6. `docs/guides/development.md`：构建、测试、开发实例、伪造的 Docker 与 systemd。
7. 现有代码：
   - `internal/core/alert.go`、`internal/core/notify.go`：M0 已定义的 `AlertRule`、`Alert`、`AlertEvaluator`、`Notifier`、`Responder`；
   - 事件总线 `internal/events`；
   - 开机会话 `internal/boot`；
   - 采样器 `internal/stats`；
   - 接入通道相关的 `internal/*/accesspath.go`。

**环境**：

```bash
export PATH=$PATH:/usr/local/go/bin
source ~/.nvm/nvm.sh
```

---

## 1. 工作顺序

**A1：告警引擎**（规格 §3.1–§3.6）

1. **OpenAPI 先行**：
   - 加入 §3.6 的接口、schema 和事件，每个操作都标注 `x-ops-risk` 与 `x-ops-permission`；
   - 然后运行 `pnpm gen`；
   - `TestRoutesMatchOpenAPI` 必须继续通过。
2. **存储**：
   - 告警、时间线、静默放进 SQLite，用新的迁移，只增不删；
   - 规则、渠道、路由放在 `$OPS_HOME/alerts.d/*.yaml` 和 `$OPS_HOME/notify.yaml`；
   - 内置规则在代码里给出默认值，文件只保存覆盖的部分；
   - 凭证从 `$OPS_HOME/secrets.yaml` 读取，配置里用 `secret_ref` 引用。
3. **规则**：§3.2 表中的 10 条规则，每条一个 `AlertEvaluator`。
   - 订阅事件总线，不轮询；
   - `disk_usage` 由采样器每分钟提供数据，用 `statfs`；
   - `access_path_degraded` 复用接入通道的探测，并支持 `ignore_proxies`。
4. **生命周期与指纹**（§3.1）：管理器重启后按当前状态恢复，不重复通知。
5. **抑制与静默**（§3.3），以及 10 秒合并。
6. **路由、渠道、渠道依赖、重试、夜间免打扰与汇总**（§3.4）：
   - 渠道类型：`qq`（OneBot 11 HTTP）、`bark`、`serverchan`、`webhook`（HMAC-SHA256 签名）；
   - 所有和时间有关的逻辑都要用可注入的时钟。
7. **开机报告**（§3.5）：开机会话结束时触发；模拟开机要标注"模拟"。
8. **测试**（规格第 6 节）：
   - 表驱动加可注入时钟；
   - 渠道用本地伪造的 HTTP 接收端；
   - 管理器重启场景；
   - 遍历所有接口的响应，断言其中不出现假凭证的原文。
9. **开发实例**：
   - 在 `.dev/` 下准备假凭证和指向本地伪造接收端的渠道配置；
   - 可以写一个小的伪造接收端（例如 `cmd/fake-notify`），把收到的消息存成文件，或者在开发实例的界面上显示，方便查看；
   - 在开发指南里写明用法。

**A1 完成后先提交，再开始 A2。**

**A2：界面与哨兵**（规格 §3.7–§3.8）

1. **告警中心**：
   - 导航新增 `07 告警`，带角标；手机上放进"更多"面板；
   - 页面包括列表、详情时间线、确认、静默和建议操作；
   - 建议操作沿用 `primary-action.ts`，由人点击，走普通的确认和策略流程，**不自动执行**。
2. **总览**：状态卡显示 `firing` 的告警数并链接到告警中心；有活动告警的服务行加一个标记。
3. **设置页**新增两节：
   - "告警规则"；
   - "通知渠道与路由"：显示凭证"已配置 / 未配置"、最近一次发送结果、"发送测试"按钮、路由表、夜间时段；
   - `critical` 路由只有一个可用渠道时给出警告。
4. **`ops sentinel` 子命令**（§3.8）：
   - 配置文件路径默认 `~/.config/ops-sentinel/config.yaml`，凭证文件 `~/.config/ops-sentinel/secrets.yaml`（0600）；
   - 支持 Bark、Server酱；
   - 每 60 秒检查一次，超时 10 秒；连续 3 次失败发"失联"，恢复后发"已恢复"（附时长），失联期间每 30 分钟重复；
   - 启动时发自检通知，可以关闭；
   - 不需要数据库，也不需要面板的任何权限；
   - 再提供一个 systemd 用户服务模板 `deploy/sentinel/ops-sentinel.service` 和配置样例。
5. **文档**：
   - `docs/architecture/alerting.md`（与规格一致；第 9 节写明自动处置在 M5）；
   - 总体设计第 9 节和第 14 节；
   - `docs/api/README.md`；
   - 部署指南：如何填写 `secrets.yaml`、如何在 VPS 上部署哨兵；
   - 开发指南；
   - CHANGELOG。

---

## 2. 硬性规则（违反任何一条都是严重错误）

- **不向任何真实的通知服务发请求**：真实的 NapCat、`api.day.app`、`sctapi.ftqq.com` 或任何外部 webhook 都不行，测试一律用本地伪造的接收端。代码里的默认服务器地址可以写真实地址，但测试和开发实例都必须改成指向本地。
- **不读取、不创建、不修改** `~/Operations.v2/secrets.yaml`，也不碰 `~/Operations.v2` 下的任何东西。
- **不登录 VPS，不在 VPS 上做任何事**；哨兵只在开发环境里测试。
- **不碰真实服务**：
  - 不运行 `systemctl`（包括只读命令）、`systemd-run`、`docker`；
  - 不碰 `ops.service`、`frpc.service`、`frpc-panel.service`、`bticket-monitor.service`、任何 frpc 进程或配置、crontab、`~/Operations`；
  - 只用伪造的 systemd 和 Docker。
- **端口**：不使用 7777、7778。开发实例用 `127.0.0.1:7790`，运行目录是 `.dev/`，凭证也在 `.dev/`。
- **资源**：服务器上跑着真实服务，同时只能跑一个 `make check`，不要并行。
- **进程**：不用 sudo，不用 `pkill`、`killall`，也不按名字结束进程；结束 pid 文件里的进程前，先核对 `/proc/<pid>/cmdline`。
- **Git**：
  - 只在 `spec/0006-m4-alerting` 分支上提交，不 merge、不 push、不改写已有提交；
  - 提交信息末尾加一行 `Implemented-By: <你的模型名>`。
- **拿不准就停**：规格没写清、或可能碰到真实服务的地方，停下来，写进报告，不要猜。

---

## 3. 完成标准

- `make check TESTFLAGS="-race -count=1"` **依次**运行三次，全部通过。日志写到 `.dev/m4-check-{1,2,3}.log`，每个日志的最后一行是 `exit=N`。
- 在 `web/` 目录下，`pnpm gen:check`、`pnpm typecheck`、`pnpm lint` 都没有报错。
- 开发实例运行最终提交的构建（版本号不带 `-dirty`），伪造的 systemd、Docker 和通知接收端都在运行。开发实例里要能看到几条告警，方便验收：至少一条 `firing`、一条 `resolved`、一条被抑制。
- 文档已更新，工作已全部提交。

**浏览器检查**：如果你能用浏览器，就检查告警中心、设置页的两节和总览的告警标记，宽度 1440 / 1024 / 390、两种主题都要看，并列出你实际看过的组合。如果不能用，就写"未做浏览器检查"，并列出需要看的页面。

---

## 4. 报告

完成或中止时，把报告写到 `.dev/m4-report.md`（中文、英文都可以），包含：

1. 提交列表（哈希和标题）。
2. 做了什么：A1、A2 分开写。
3. 与规格或本文不一致的地方，以及原因。
4. 测试结果：三次 `make check` 的退出码，以及前端测试的数量。
5. 浏览器检查：实际看过的组合；没做就写没做。
6. 开发实例里准备好的演示告警，以及如何查看伪造接收端收到的消息。
7. 未完成的部分、遇到的问题、需要架构师决定的事。

**不要声称做过你没做的验证。**
