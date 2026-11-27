# SPEC-0005 实现交接：A3（权限地基）与 A4（接入通道）

| 项 | 内容 |
|---|---|
| 写给 | 接手实现的编码代理（在服务器上直接运行） |
| 日期 | 2026-11-27 |
| 分支 | `spec/0005-m3-systemd` |
| 验收 | 架构师会话在额度恢复后做 review 与浏览器验收；你不需要等它 |

你在服务器上的仓库 `~/workspace/operations` 里工作，不需要 SSH。请完整读完本文再动手。

---

## 0. 先读

1. `CLAUDE.md`：仓库规则，全部遵守。
2. `docs/specs/0005-m3-systemd.md`：已批准的规格。你要做 **A3（§3.3）和 A4（§3.4）**，以及第 4 节对应的验收项、第 6 节对应的测试要求。A1、A2 已经完成并验收，不要改动它们的行为。
3. `docs/adr/0014-fine-grained-permissions.md`（第 1–4、6 节）和 `docs/adr/0013-access-path-and-nginx.md`（第一部分）。
4. `docs/architecture/ui-design.md`：界面规范，令牌页和"接入通道"板块都按它做。
5. `docs/guides/development.md`：构建、测试、开发实例、伪造的 systemd 和 Docker。

环境：

```bash
export PATH=$PATH:/usr/local/go/bin
source ~/.nvm/nvm.sh
```

---

## 1. 现状：A3 做了一半，没有提交

上一位实现者在提交前被中断。工作区里有大约 18 个未提交的文件，**这些是你的起点，不要丢弃**。先运行 `git status` 和 `git diff --stat` 看清楚。

**已经写好的**：
- `internal/core/permissions.go`：
  - 权限词表第 1 版，包括禁区和 `PermNone`（不需要权限的公开或自助接口）；
  - `ActionPermission`；
  - `Resources`、`Statement` 及其校验：`require_approval` 和 `conditions` 会被拒绝，提示"M5 提供"；
  - 只读、运维、管理员三个模板，管理员不含禁区；
  - 旧范围到模板的映射；
  - `CheckStatements`：先看显式拒绝，再看覆盖，未覆盖时写明是哪个目标。
- `Principal` 增加了 statements、template、channel；`PolicyRequest` 增加了 `Permission`。
- `internal/policy/builtin.go` 改成 M3 的判定顺序：禁区 → 显式拒绝 → 覆盖与资源范围 → 接入通道钩子（A4，目前为空）→ 允许。风险等级仍然计算并写入审计。
- 任务引擎的每个策略请求都带上 `ActionPermission`。
- API 层：
  - 每个路由都带权限；
  - 路由检查包含路径里的单元或发现对象；拒绝时返回 `forbidden` 和所需权限；
  - 读接口按资源范围过滤：units、overview、groups、sparklines、事件流、jobs、inbox。
- 令牌：
  - `ops_pat_` 前缀加 CRC32 校验位；旧格式 `opst_` 继续可用；
  - 过期默认 30 天、最长 1 年；"永不过期"只有管理员会话或本机通道显式确认才行；
  - 令牌不能创建令牌，用户只能授予自己拥有的权限；
  - 记录最近使用的 IP；
  - SQLite 迁移 4 增加 statements、template、format、last-used IP；
  - 启动时把旧范围转换为模板，每个令牌写一条审计；
  - `/auth/me` 返回 `effective_permissions`；
  - `ops admin create` 仍然写出永不过期的 `cli-token`，使用管理员模板。

**已定下的取舍**（架构师已同意）：
- 路由层的拒绝返回 `forbidden`；任务引擎层的拒绝（例如批量里有未覆盖的目标）仍返回 `policy_denied`，并写明是哪个单元。
- `dev/simulate-boot` 归入 `units:edit`。

**已知还没好**：工作区目前可能编译不过，测试辅助函数还在用 `AuthenticateToken`、`TouchToken` 的旧签名；`internal/policy/builtin_test.go` 还是旧的按风险放行的预期，需要重写。

---

## 2. A3 剩余工作

1. **修好编译和测试**：先让 `go build ./...` 和 `go test ./...` 跑通，再继续。
2. **本机通道**：
   - 面板同时监听 `$OPS_HOME/run/ops.sock`，权限 0600；
   - 用 `SO_PEERCRED` 取对端 uid，等于面板自身 uid 时，主体为 `user:<管理员>`，渠道为 `local`；
   - CLI 默认走这个套接字；`cli-token` 继续可用；
   - 其它 uid 拒绝。
   - TCP 上来的请求，无论是否来自 127.0.0.1、是否带 `X-Forwarded-For`，**永远不算本机**。
   - 套接字上的请求照常经过策略层和审计。
3. **OpenAPI 先行**：
   - 每个操作加 `x-ops-permission`；
   - 更新令牌、`/auth/me` 和错误相关的 schema，然后 `pnpm gen`；
   - 扩展 `TestRoutesMatchOpenAPI`：每个路由都有权限标注，取值在词表内，路由与 OpenAPI 一一对应。
4. **测试**：
   - 判定链的表驱动测试：语句 × 资源范围 × 主体类型（会话、令牌、本机通道）× 动作；
   - 迁移等价测试：只读、运维、管理员三个模板，对一组固定请求，迁移前后判定一致。唯一允许的差异是管理员不再有禁区；
   - "TCP 永不算本机"测试；
   - 规格里的场景：只有 `units:read` + `units:control`、并限定 `providers: [docker]` 的令牌：
     - 能重启 docker 单元；
     - 对 process 单元得到 `forbidden`；
     - 停止任何单元都是 `forbidden`；
     - 列表只返回 docker 单元。
5. **令牌界面**（设置 → API 令牌），参照 GitHub 细粒度令牌：
   - 字段：名称；过期时间（7 / 30 / 90 天 / 自定义）；模板（只读 / 运维 / 管理员 / 自定义）；每个权限一行，选"无 / 允许"；资源范围（全部 / 选来源 / 选服务）；
   - 创建后只显示一次密钥，带复制按钮；
   - 列表列：名称、模板或"自定义"、范围摘要、过期时间、最近使用的时间和 IP、格式（新 / 旧格式）。
6. **依赖提示**（A2 遗留的小修）：
   - 一键启动（开机自启的单元不弹对话框）会带上依赖，但提示条只写了单元本身；
   - 任务里有"因依赖加入"的单元时，提示条和任务页要写明，例如"已提交启动：demo-dep-api（同时启动依赖：demo-sysd-worker）"；
   - 名字取自任务的返回结果，不在前端猜。
7. **文档**：
   - `docs/architecture/ai-access.md` 第 3–5 节按 ADR-0014 改写，M5 的部分标为"待 M5"；
   - 总体设计 13.4；
   - `docs/api/README.md`；
   - 开发指南（CLI 走套接字）；
   - CHANGELOG。

A3 完成后提交，再开始 A4。

---

## 3. A4：接入通道（规格 §3.4）

1. **单元属性** `access_path: true`：只能由管理员会话或本机通道设置，自动包含 `protected` 的全部行为。
2. **实例配置** `policy.access_path: locked | confirm | off`，默认 `confirm`。只能改配置文件后重载或重启面板。**不得有任何 API 能修改它**，并有测试遍历所有路由加以证明。
3. **"关闭"动作**：停止、禁用、删除、取消纳管，以及把 `access_path` 改为 `false`。按 ADR-0013 第 2 条的表格判定：
   - `locked`：所有人都被拒绝；
   - `confirm`：管理员会话在输入名称确认后可以关闭；令牌必须有 `access_path:close` 权限；
   - `off`：与普通受保护服务相同。
   - 拒绝时返回 `forbidden`，原因码 `access_path_locked`，写明当前档位；演练（`dry_run`）给出同样的结论。
   - 把它接进 A3 留下的接入通道钩子。
4. **批量与整组**：默认跳过接入通道单元，计划里写"跳过：接入通道"。
5. **看门狗重启**：
   - 服务端原子执行：停止 → 启动 → 等待恢复；
   - 新增可选接口 `RecoveryChecker`。systemd Provider 的实现：回到 `active` 并连续运行满 10 秒；
   - 单元可配置 `access_check: {http: "http://127.0.0.1:7400/api/status", expect: frp_all_running}`。`frp_all_running` 是内置判定：frpc 管理接口返回的所有代理都是 `running`；
   - 默认 30 秒内未恢复，就再启动一次；仍失败时，任务标为失败，单元保持"应运行"。
6. **自动恢复定时器**（只在 `confirm` 档、关闭时可选）：
   - systemd Provider 用 `systemd-run --user --on-active=<N>m --unit=ops-restore-<名称> systemctl --user start <单元>` 创建；
   - 关闭的任务记录定时器名和触发时间；
   - 手动启动时先取消定时器。
   - 只在伪造的 systemd 上实现和测试。真实环境下这条命令只会在 B 部分由所有者批准后使用。
7. **`/auth/me`** 的 `effective_permissions` 带上当前的接入通道档位。单元详情返回当前主体真正可用的动作和锁定原因，前端照此显示，自己不判断档位。
8. **界面**：
   - 总览最上方新增 `ACCESS · 接入通道` 板块（带锁标记），接入通道单元只出现在这里，不再出现在来源板块；
   - 行内主操作是"重启"，确认框写明会短暂断开，以及看门狗的超时时间；
   - 关闭类操作：`locked` 时不显示，并注明"已由部署者锁定"；`confirm` 时放在"更多"里，带名称确认和自动恢复选项。
9. **文档**：总体设计 13.3、`docs/api/README.md`、部署指南（`policy.access_path` 怎么配）、CHANGELOG。

---

## 4. 硬性规则（违反任何一条都是严重错误）

- **不碰真实服务**：
  - 不启动、停止、重启、启用、禁用、重载任何真实的 systemd 单元，不调用真实总线上的控制方法；
  - 不运行 `systemctl`（只读的 `systemctl --user status` 也不要），不运行 `systemd-run`；
  - 只用伪造的 systemd（`cmd/fake-systemd`）和伪造的 Docker（`cmd/fake-docker`）。
- **不碰真实的 Docker 容器**：不运行 `docker` 命令。
- **以下东西一律不碰**：
  - `~/Operations`、`~/Operations.v2`；
  - 用户单元 `ops.service`、`frpc-panel.service`、`bticket-monitor.service`；
  - 任何 frpc 进程或配置；
  - crontab。
- **端口**：不使用 7777、7778。开发实例在 `127.0.0.1:7790`，运行目录是 `.dev/`。
- **不要拖垮服务器**：服务器上跑着真实服务，同时只跑一个 `make check`，不要并行。
- **不用 sudo**。不用 `pkill`、`killall` 或按名字结束进程。结束 pid 文件里的进程前，先核对 `/proc/<pid>/cmdline`。
- **不输入任何真实密码**。开发实例的凭证在 `.dev/`。
- **Git**：
  - 只在 `spec/0005-m3-systemd` 分支上提交；
  - 不 merge、不 push、不改写已有提交；
  - 提交信息末尾加一行 `Implemented-By: <你的模型名>`。
- **拿不准就停**：遇到规格没写清、或可能碰到真实服务的情况，停下来，把问题写进报告，不要自己猜着做。

---

## 5. 完成标准

- `make check TESTFLAGS="-race -count=1"` **依次**运行三次，都通过。日志写到 `.dev/m3-a3a4-check-{1,2,3}.log`，每个日志的最后一行是 `exit=N`。
- `cd web && pnpm gen:check && pnpm typecheck && pnpm lint` 都干净。
- 开发实例运行最终提交的构建（版本号不带 `-dirty`），伪造的 systemd 也在运行。
- 文档按规格第 6 节和本文更新；工作全部提交。

如果你能用浏览器，就按 1440 / 1024 / 390 两种主题检查令牌页和"接入通道"板块，列出实际看过的组合。不能用就写"未做浏览器检查"，并列出需要看的页面。

---

## 6. 报告

完成或中止时，把报告写到 `.dev/m3-a3a4-report.md`（中文或英文都可以），内容：

1. 提交列表（哈希 + 标题）。
2. 做了什么：A3、A4 分开写。
3. 与规格、ADR 或本文不一致的地方，以及原因。
4. 测试结果：三次 `make check` 的退出码，前端测试数量。
5. 浏览器检查：实际看过的组合；没做就写没做。
6. 未完成的部分、遇到的问题、需要架构师决定的事。

不要声称做了你没做的验证。
