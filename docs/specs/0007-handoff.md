# SPEC-0007 实现交接：M5 AI 接入

| 项 | 内容 |
|---|---|
| 写给 | 接手实现的编码代理 |
| 日期 | 2026-12-01 |
| 分支 | `spec/0007-m5-ai`（已切出，规格已批准） |
| 验收 | 每一批完成后，架构师会话审阅报告、审阅代码，并做浏览器验收 |

**请完整读完本文再动手。**本次派单只做其中**一批**，派单消息里会写明是哪一批。

---

## 0. 先读

1. `CLAUDE.md`：仓库规则，全部遵守。
2. `docs/specs/0007-m5-ai.md`：**已批准的规格，是本次工作的唯一依据。**未决问题表里的建议已经全部按建议批准。
3. `docs/adr/0016-mcp-and-agent-credentials.md`、`docs/adr/0014-fine-grained-permissions.md`。
4. `docs/architecture/ai-access.md`：原有设计。规格与它冲突时，以规格为准；完成后把它更新成与规格一致。
5. `docs/architecture/ui-design.md`：界面规范；`docs/guides/development.md`：构建、测试、开发实例、伪造的 Docker、systemd 和通知接收端。
6. 现有代码：
   - `internal/core/policy.go`（`Effect` 里已有 `EffectRequireApproval`）、`internal/core/permissions.go`（词表）、`internal/core/principal.go`；
   - `internal/policy/`；
   - `internal/jobs/engine.go`（`JobPendingApproval` 状态已经定义，但还没用）；
   - `internal/auth/`（令牌）；
   - `internal/alert/`（M4 告警，`Responder` 扩展点）；
   - `api/openapi.yaml`（`approval_required` 错误码和 `requires_approval` 字段已经预留）。

**环境**：

```bash
export PATH=$PATH:/usr/local/go/bin
source ~/.nvm/nvm.sh
```

---

## 1. 分批

| 批 | 规格章节 | 内容 |
|---|---|---|
| 第一批 | §3.1、§3.2、§3.7 中相关部分 | A1 策略（条件、`require_approval`、总开关、`/policy/explain`）；A2 审批流；"待审批"页、顶栏的自动化状态灯与暂停横幅 |
| 第二批 | §3.3、§3.4 | A3 代理与会话凭证、委托、模板、"AI 代理"页、审计按主体链筛选；A4 诊断接口与脱敏 |
| 第三批 | §3.5 | A5 `ops mcp`、`make release`、`docs/guides/ai.md` |
| 第四批 | §3.6 | A6 运行手册与即时授权、设置页的"自动处置"一节、告警时间线 |

每一批都遵循同样的步骤：

1. **OpenAPI 先行**：每个新操作都标注 `x-ops-risk` 和 `x-ops-permission`；然后运行 `pnpm gen`，`TestRoutesMatchOpenAPI` 必须继续通过。
2. **词表只追加**：新增的权限是 `approvals:decide`（禁区）、`automation:pause`（R1），以及第二批需要的 `agents:manage`（禁区）。追加后同步更新 `web/src/api/permissions.ts`，有测试比对两边。
3. **存储**：SQLite 用新的迁移，只增不删。
4. **时间**：所有和时间有关的逻辑（预算窗口、冷却、时段、审批过期、会话过期）都用可注入的时钟。
5. **测试**：按规格第 4、6 节写。
6. **开发实例**：在 `.dev/` 里准备演示数据，方便架构师验收。比如第一批至少要有：一张待批准的审批单、一张已拒绝的、一张已过期的，以及一个使用"需审批"语句的演示令牌。
7. **文档**：本批涉及的规格 §3.8 中的文档，CHANGELOG 记一条。

**每批完成后提交，写报告，然后停下。**不要接着做下一批。

---

## 2. 硬性规则（违反任何一条都是严重错误）

- **SSH**：你在架构师的 Mac 上运行，通过 SSH 操作服务器。服务器有 fail2ban。
  - 一律使用架构师已经建立的共享连接：
    ```bash
    lan(){ ssh -o ControlMaster=auto -o ControlPath=~/.ssh/cm-%C -o ControlPersist=2h vps.example.com "$@"; }
    ```
  - 主连接掉线时，等 30 秒再重试，每小时最多重新建立 4 次。连不上就停下来，写进报告。
  - 仓库在服务器上的 `~/workspace/operations`。**不在 Mac 本地存放项目文件。**
- **不读取、不创建、不修改** `~/Operations.v2` 下的任何东西，包括 `secrets.yaml`。不登录 VPS。
- **不碰真实服务**：
  - 不运行 `systemctl`（包括只读命令）、`systemd-run`、`docker`；
  - 不碰 frpc、crontab、`~/Operations`、LLBot（`~/LLBot-CLI-linux`）；
  - 只用伪造的 systemd、Docker 和通知接收端。
- **不调用任何真实的大模型 API**，也不向真实的通知服务发请求。
- **端口**：不使用 7777、7778、4000、3080。开发实例用 `127.0.0.1:7790`，运行目录是 `.dev/`。
- **资源**：同时只能跑一个 `make check`，不要并行；运行时间可能超过 2 分钟的命令放到后台跑。
- **进程**：不用 sudo，不用 `pkill`、`killall`，也不按名字结束进程。结束 pid 文件里的进程前，先核对 `/proc/<pid>/cmdline`。
- **Git**：
  - 只在 `spec/0007-m5-ai` 分支上提交，不 merge、不 push、不改写已有提交；
  - 提交信息末尾加两行：`Implemented-By: <你的模型名>` 和 `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`。
- **禁区写死在代码里**：`approvals:decide`、`automation:resume`、`tokens:manage`、`policy:manage`、`agents:manage` 不能授予任何非 `user` 主体，也不能通过任何配置改变。每一条都要有测试。
- **拿不准就停**：规格没写清、或可能碰到真实服务的地方，停下来，写进报告，不要猜。

---

## 3. 每批的完成标准

- `make check TESTFLAGS="-race -count=1"` **依次**运行三次，全部通过。日志写到 `.dev/m5-b<批号>-check-{1,2,3}.log`，每个日志的最后一行是 `exit=N`。
- 在 `web/` 目录下，`pnpm gen:check`、`pnpm typecheck`、`pnpm lint` 都没有报错。
- 开发实例运行本批最终提交的构建（版本号不带 `-dirty`），演示数据已经准备好。
- **浏览器检查**由架构师做；你只需要列出需要看的页面和状态。

---

## 4. 报告

写到 `.dev/m5-b<批号>-report.md`（中文），包含：

1. 提交列表（哈希和标题）。
2. 做了什么。
3. 与规格或本文不一致的地方，以及原因。
4. 测试结果：三次 `make check` 的退出码，以及新增测试的范围。
5. 开发实例里的演示数据，以及如何查看。
6. 需要浏览器验收的页面和状态。
7. 未完成的部分、遇到的问题、需要架构师决定的事。

**不要声称做过你没做的验证。**
