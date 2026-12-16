# 开发指南

| 项 | 内容 |
|---|---|
| 状态 | 草案（后端部分随 SPEC-0001 WP1 补全；前端部分待 WP3） |

## 环境

开发、构建、测试都在服务器上进行，仓库位于 `~/workspace/elysian`。

| 工具 | 版本 | 说明 |
|---|---|---|
| Go | 1.27.5 及以上 | `go.mod` 要求 1.27.5；本机的 `go` 较旧时按 `GOTOOLCHAIN=auto` 自动取用新的工具链。安装在 `/usr/local/go`；非交互式 shell 里用绝对路径 `/usr/local/go/bin/go` 或先导出 `PATH` |
| Node | 24（nvm） | 使用前先 `source ~/.nvm/nvm.sh`；系统自带的 v12 不可用 |
| pnpm | 通过 corepack 启用 | `corepack enable pnpm` |
| Go 模块代理 | `https://goproxy.cn,direct` | |
| govulncheck | 最新 | `go install golang.org/x/vuln/cmd/govulncheck@latest`，装在 `$(go env GOPATH)/bin`；`make vulncheck` 需要访问漏洞库 `vuln.go.dev` |
| dbus-daemon | 系统自带（`/usr/bin/dbus-daemon`） | systemd Provider 的测试和 `fake-systemd` 在临时目录里起私有总线；没有它时这些测试失败 |

## 常用命令

非交互式 shell 先 `export PATH=$PATH:/usr/local/go/bin`。

| 命令 | 作用 |
|---|---|
| `make build` | 先构建前端（`make web`），再编译 `bin/elysian`（`CGO_ENABLED=0`，版本号取自 `git describe`，前端构建内嵌其中） |
| `make build-go` | 只编译 Go 部分，内嵌 `internal/webui/dist` 里现有的内容（只改后端时用） |
| `make test` | 全部 Go 测试（单元 + Linux 集成测试），默认带 `-race` |
| `make lint` | `gofmt` 检查 + `go vet` |
| `make vulncheck` | `govulncheck ./...`：代码实际调用到的依赖或标准库有已知漏洞就失败（升级依赖或工具链后再跑） |
| `make depcheck` | 依赖方向检查（`internal/archtest`）：`core` 不导入仓库内其它包；Provider 之间互不导入；扩展点实现不导入应用层 |
| `make web` | 安装前端依赖（`pnpm install --frozen-lockfile`）并构建到 `internal/webui/dist` |
| `make web-gen` | 从 `api/openapi.yaml` 重新生成 `web/src/api/schema.d.ts` |
| `make web-check` | 生成的类型是否最新、`vue-tsc` 类型检查、eslint + prettier、像素检查（`pnpm check:px`）、vitest |
| `make web-fixtures` | 重新生成 `web/src/test/fixtures/schemas.json`（后端实际返回的通用 Schema 与 Provider 信息，前端测试用）；改了 Schema 或模板后运行，`TestFrontendSchemaFixture` 会在它过期时失败 |
| `make names` | 旧名字检查（`scripts/check-names.sh`，SPEC-0011）：历史文档和保留项之外出现 `Operations`、`ops serve` 之类的命令、`OPS_HOME` 等就失败；例外写在脚本的白名单里 |
| `make check` | 提交前必须通过：lint、names、build（含前端）、depcheck、vulncheck、test、web-check。需要不走缓存时用 `make check TESTFLAGS="-race -count=1"` |
| `make mcp-gen` | 从 `api/openapi.yaml` 重新生成 MCP 工具表 `internal/mcp/tools.json`；改了接口后运行，`TestCatalog` 会在它过期时失败 |
| `make release` | 构建 `dist/elysian-linux-amd64`、`dist/elysian-darwin-arm64`（macOS 版只做客户端：`elysian mcp --url`、CLI）和 `SHA256SUMS` |
| `make dev` | 编译并以 `ELYSIAN_HOME=.dev` 在 `127.0.0.1:7790` 前台运行开发实例，带 `--dev`（Ctrl-C 退出，被托管的进程不会随之退出） |
| `make install DEST=<目录>` | 把 `bin/elysian` 装进运行目录：没有默认目录，拒绝含 `manager.py` 的目录，保留 `elysian.prev`，不启停任何东西（见部署指南） |
| `make clean` | 目前只打印构建产物位置；需要手动删除 `bin/elysian`（删除命令待所有者补上） |

只跑一部分测试：`go test -race ./internal/provider/process/`；跳过端到端测试：`go test -short ./...`。

## 开发实例

### 一条命令起演示面板（SPEC-0022）

只想用假数据看看界面、试试新功能时，不用一步步按下面的做：

```bash
make demo          # 编译，起四个伪造组件和开发实例，纳管演示服务
make demo-status   # 各部分在不在跑
make demo-stop     # 先停演示服务自己的进程，再按记录的 pid 停掉五个进程
```

- `make demo` 调用 `scripts/demo.sh up`：编译 `bin/elysian` 和四个伪造组件（`fake-docker`、`fake-systemd`、`fake-host`，默认夹具 `owner`，可用 `SET=cloud make demo` 换、`fake-notify`），在后台运行，pid 记在 `.dev/*.pid`；`.dev/config.yaml` 不存在时按下面各节的写法生成；第一次运行时生成一个管理员 `admin`，口令写在 `.dev/admin-password`（0600），不打印到屏幕；纳管 `testdata/demo/` 的三组演示服务，暂停 `demo-paused`；让伪造的 `nvidia-smi` 列出一个属于 `demo-sysd-web` 的进程，显存排行就不是空的。重复运行没问题：在跑的部分跳过，演示服务重新 apply。
- `make demo-stop` 只结束 `.dev/*.pid` 里记录的进程，并且先核对这个 pid 运行的确实是本仓库的那个程序，对不上就跳过并提示；不用 `pkill`。被托管的演示进程会比管理器活得久，所以先通过面板把它们停掉（受保护的 `demo-guarded` 带 `--confirm`）。
- 只重启开发实例（重新编译后）：`scripts/demo.sh restart`。
- 从自己的电脑看：`ssh -L 7790:127.0.0.1:7790 <服务器>`，再打开 `http://127.0.0.1:7790`，用 `admin` 和 `.dev/admin-password` 登录。改前端时另起 `pnpm dev`（5173，已代理到 7790），改动即时生效。
- 已有 `.dev/config.yaml` 时脚本不改它。要换回脚本生成的配置，先把旧文件挪开。

| 项 | 值 |
|---|---|
| 运行目录（`ELYSIAN_HOME`） | 仓库内的 `.dev/`（已被 Git 忽略） |
| 后端监听 | `127.0.0.1:7790` |
| 前端开发服务器 | `127.0.0.1:5173` |

从自己的电脑访问开发实例，用 SSH 端口转发，不要改监听地址。

第一次使用开发实例：

```bash
make build
ELYSIAN_HOME=$PWD/.dev ./bin/elysian admin init --cli-token   # 交互输入口令；--cli-token 另生成 .dev/cli-token（备用，"运维"模板，90 天过期）
make dev                                       # 另开一个终端，或后台运行并记下 pid
ELYSIAN_HOME=$PWD/.dev ./bin/elysian apply -f some-unit.yaml
ELYSIAN_HOME=$PWD/.dev ./bin/elysian start some-unit
ELYSIAN_HOME=$PWD/.dev ./bin/elysian status
ELYSIAN_HOME=$PWD/.dev ./bin/elysian logs -f some-unit
```

**CLI 默认走本机 unix 套接字**（SPEC-0005 3.3）：管理器在 `.dev/run/elysian.sock`（权限 0600）上提供同一套 API，同一 uid 的进程连上来就是本机管理员会话（`channel: local`），所以 `./bin/elysian status` 之类不需要任何令牌。`.dev/cli-token` 只是备份（只有 `admin init --cli-token` 才生成）：设了 `ELYSIAN_SERVER` 或 `ELYSIAN_TOKEN` 时 CLI 走 HTTP 加令牌（跨机器调试端口转发时用这种方式）。环境变量的旧名字 `OPS_*` 仍然生效（SPEC-0011，见部署指南"从 Operations 改名为 Elysian"）；`run/elysian.sock` 不存在时 CLI 改连旧名字 `run/ops.sock`。

用 curl 调试：
- 经 TCP 加令牌：`curl -H "Authorization: Bearer $(cat .dev/cli-token)" http://127.0.0.1:7790/api/v1/units`；
- 经套接字不用令牌：`curl --unix-socket .dev/run/elysian.sock http://elysian.local/api/v1/units`（`elysian.local` 只是占位的主机名）。
- 事件流：`curl -N -H "Authorization: Bearer ..." http://127.0.0.1:7790/api/v1/events/stream`。

注意：**经 TCP 来的请求永远不算本机**，即使来源是 127.0.0.1 或带了 `X-Forwarded-For`；本机身份只由套接字上的 `SO_PEERCRED` uid 决定。

### 模拟一次开机

开机拉起（`boot.start`）和开机记录不需要真的重启服务器来验证：

- **测试里**：`app.Options.BootID` 注入开机标识，换一个值就是新的一次开机（见 `internal/app/boot_test.go`）。
- **开发实例上**：管理器以 `elysian serve --dev` 启动（`make dev` 已带）时，总览页标题区右侧有"模拟一次开机"，等价于 `POST /api/v1/dev/simulate-boot`。它先用一个停止任务停掉所有正在运行的服务，再开一个新的开机会话（`simulated: true`），提交 `boot.start` 按依赖顺序拉起所有开机自启的服务；之后在"开机记录"页看每个服务的拉起与就绪时间。
- `--dev` 只是命令行开关，没有对应的配置项或环境变量；没有它时接口返回 `unsupported`，按钮也不显示。生产实例的 systemd 单元不带它。
- 开发实例的 `.dev/config.yaml` 可以把 `boot.settle_timeout` 调短（例如 `60s`），这样有服务起不来时不必等默认的 5 分钟才看到结论。

### 伪造的 Docker 守护进程

开发和测试都**不碰服务器上的真实 Docker**。`internal/provider/docker/dockertest` 是一个伪造守护进程，只实现 docker Provider 用到的端点，其余请求一律拒绝并记为违规（测试里直接失败），这就是接口白名单的证明。

- **Go 测试**：`d := dockertest.Start(t)` 在 `t.TempDir()` 的 socket 上起一个，`d.Add(...)` 放容器，`d.Exit` / `d.SetHealth` / `d.SetPolicy` / `d.Remove` / `d.CutLogs` / `d.DropEvents` / `d.Close` + `d.Listen`（守护进程消失与恢复）改状态。Provider 的 `hook` 在 `subscribed`、`resynced`、`event`、`disconnected`、`logs-reconnect` 这些点回调，用它精确安排事件与断线的先后，而不是靠等待时间。
- **开发实例**：`make fake-docker` 编译 `bin/fake-docker` 并在前台运行（守护进程 `.dev/docker.sock`，控制 `.dev/fake-docker.ctl`，带一组 `demo-docker-*` 演示容器）。后台运行并记下 pid：

  ```bash
  go build -o bin/fake-docker ./cmd/fake-docker
  setsid nohup ./bin/fake-docker serve -socket $PWD/.dev/docker.sock -control $PWD/.dev/fake-docker.ctl > .dev/fake-docker.log 2>&1 < /dev/null &
  echo $! > .dev/fake-docker.pid
  ```

  开发实例的 `.dev/config.yaml` 里写 `providers: {docker: {socket: /绝对路径/.dev/docker.sock}}`。演示服务用 `testdata/demo/docker-units.yaml.in`（同样经 `sed` 替换 `@REPO@` 后 `elysian apply -f`）。
- **控制命令**：`./bin/fake-docker ctl -control .dev/fake-docker.ctl <命令>`，命令有 `list`、`health 名字 healthy|unhealthy|starting|none`、`exit 名字 退出码`、`oom 名字`、`start 名字`、`stop 名字`、`pause` / `unpause 名字`、`policy 名字 no|always|unless-stopped|on-failure`（模拟外部 `docker update`）、`remove 名字` / `restore 名字`、`crashloop 名字 on|off`、`log 名字 文字`、`cut-logs`、`drop-events`、`version 最高 最低`，以及 `create 名字 [--policy 策略] [--state running|exited|created] [--image 镜像]`（出现一个新容器，发出 create 事件）、`rename 旧名 新名`（发出 rename 事件）、`down` / `up`（守护进程拒绝连接 / 恢复，容器状态保留）。`down` 就是"Docker 不可用"，不需要结束进程；按 `.dev/fake-docker.pid` 结束它会丢掉运行时的改动。
- **演示容器**里除了 `demo-docker-*`（由 `.dev/docker-units.yaml` 纳管），还有两个不纳管的：`inbox-cache`（运行中，重启策略 `unless-stopped`）和 `Inbox-Backup`（已退出，策略 `no`，名字带大写字母，纳管时默认名转小写），首次打开"未纳管"页就不是空的。
- 演示容器：`demo-docker-web`（运行、`unless-stopped`、发布端口）、`demo-docker-worker`（运行、`no`）、`demo-docker-health`（带健康检查）、`demo-docker-crashy`（反复重启，次数上升）、`demo-docker-done`（退出 0）、`demo-docker-killed`（退出 137）、`demo-docker-oom`（OOM）、`demo-docker-paused`（暂停）、`demo-docker-nolog`（日志驱动 `none`）、`demo-docker-tty`（TTY）；`demo-docker-gone` 故意不存在。每个容器的环境变量、命令行和挂载里都有假密钥 `fake-secret-7f3a9c41-not-a-real-key`，用来证明它不会出现在任何接口、日志、事件或数据库里。

### 伪造的 systemd

开发和测试都**不碰服务器上的真实 systemd**：不启停、不启用或禁用任何真实单元，不连真实的会话总线或系统总线做控制，不读真实单元的日志。`internal/provider/systemd/systemdtest` 是伪造的 systemd：在私有的 `dbus-daemon`（配置只允许同一用户，监听临时目录里的 socket）上实现 Provider 用到的 Manager、Unit、Service 接口，记录收到的每个方法调用；白名单之外的调用（以及系统级管理器上的任何控制方法）一律拒绝并记为违规，测试里直接失败，这就是 ADR-0015 方法白名单的证明。它同时提供假的 `journalctl` 和 cgroup 文件。

- **Go 测试**：`f := systemdtest.Start(t)` 起用户级和系统级两套总线与管理器（`f.User`、`f.System`），并在同一目录放一个指向测试二进制的 `journalctl` 符号链接，所以测试包的 `TestMain` 要先调 `systemdtest.MaybeJournalctl()`。`f.User.Add(...)` 放单元，`SetState`、`Fail`、`Remove`、`SetBoot`、`Flap` / `FlapStep`、`Log`、`SetLogsFail`、`Down` / `Up`（总线消失与恢复）改状态；`SetJobDelay`、`SetSignalBeforeReply`（job 结束信号先于方法回复）、`SetGC`（像 systemd 一样卸载没人引用的不活动单元）用来制造乱序和循环；`Calls()` / `Violations()` 用来断言。需要组装好的管理器时用 `systemdtest.StartIn(t, 用户单元目录)`。测试进程拨号默认总线会直接 panic，端到端测试再带 `ELYSIAN_TEST_FORBID_DEFAULT_SYSTEMD=1`。
- **开发实例**：`make fake-systemd` 编译 `bin/fake-systemd` 并在前台运行；后台运行并记下 pid：

  ```bash
  go build -o bin/fake-systemd ./cmd/fake-systemd
  setsid nohup ./bin/fake-systemd serve -dir $PWD/.dev/fake-systemd > .dev/fake-systemd.log 2>&1 < /dev/null &
  echo $! > .dev/fake-systemd.pid
  ```

  它在 `.dev/fake-systemd/` 下建 `user.sock`、`system.sock`（两条私有总线，`dbus-daemon` 是它的子进程，随它退出）、`fake-systemd.ctl`（控制）、`journalctl`（指向 `fake-systemd` 的符号链接，按这个名字运行时就是假的 journalctl）、`cgroup/`（运行中单元的假 cgroup 文件）和 `fake-systemctl`（一个只把调用写进 `restore.calls` 的 shell 脚本：自动恢复定时器用它代替 `systemctl` / `systemd-run`，所以开发实例也**不会执行真实的 systemctl 或 systemd-run**）。开发实例的 `.dev/config.yaml` 里写：

  ```yaml
  providers:
    systemd:
      user_bus: unix:path=/绝对路径/.dev/fake-systemd/user.sock
      system_bus: unix:path=/绝对路径/.dev/fake-systemd/system.sock
      journalctl: /绝对路径/.dev/fake-systemd/journalctl
      cgroup_root: /绝对路径/.dev/fake-systemd/cgroup
      # 自动恢复定时器（ADR-0013）用这两个可执行文件；填伪造的，绝不碰真实 systemd
      systemctl: /绝对路径/.dev/fake-systemd/fake-systemctl
      systemd_run: /绝对路径/.dev/fake-systemd/fake-systemctl
  ```

  演示服务用 `testdata/demo/systemd-units.yaml.in`（经 `sed` 替换 `@REPO@` 后 `elysian apply -f`）。**先改配置、再启动开发实例**：没有这几行时开发实例会去连真实的会话总线（只读，但不应该）。
- **控制命令**：`./bin/fake-systemd ctl -dir .dev/fake-systemd <命令>`。单元名默认指用户级单元，`system:名字` 指系统级单元。命令有 `list`、`create 名字 [--state active|inactive|failed] [--boot enabled|disabled] [--restart 策略] [--exec "命令 参数"] [--fragment 路径]`（出现一个新单元，发出 `UnitNew`）、`remove 名字`（单元文件被删除，之后是"单元不存在"）、`state 名字 active|inactive|failed|activating|deactivating`（模拟在面板外 `systemctl` 操作）、`fail 名字 [退出码]`、`fail-start 名字`（下一次启动的 job 失败）、`flap 名字 on|off`（反复重启，`NRestarts` 上升）、`boot 名字 enabled|disabled`（在面板外启用或禁用）、`bus user|system down|up`（总线消失 / 恢复，单元状态保留）、`log 名字 [优先级] 文字`、`logs-fail user|system off|error|permission|hint`（假 journalctl 失败、无权限，或像没有 adm 组的用户读系统日志那样只给提示）、`calls`（收到的调用次数和违规）、`fail-starts 名字 on|off`（每次启动的 job 都失败，用来看门狗的"再启动一次"仍然失败）。看门狗和自动恢复定时器在伪造的 systemd 上的演示步骤见 `docs/specs/0005-m3-systemd.md` 第 4 节；`cat .dev/fake-systemd/restore.calls` 可以看到面板请求过哪些定时器。
- **演示单元**：用户级 `demo-sysd-web`（运行、已启用、`Restart=always`、有错误日志）、`demo-sysd-worker`（停止、未启用）、`demo-sysd-failed`（失败，退出码 2）、`demo-sysd-flappy`（反复重启）、`demo-sysd-gone`（单元文件不存在，Spec 指向 `demo-sysd-missing.service`）；系统级 `cron.service`、`demo-system-nginx.service`（伪造的系统管理器像对没有授权的账户那样拒绝控制，总线上也没有 polkit，所以不能启停；日志没有权限）。另有跨 Provider 依赖的示例 `demo-dep-api`（process 服务，依赖 `local/systemd/demo-sysd-worker`，自动修复打开）：后台任务停着时它显示"等待依赖"，启动后台任务后它被自动拉起；启动它时勾"带上依赖"会先启动后台任务。不纳管的 `inbox-notes.service`、`Inbox-Backup.service`、模板 `inbox-tunnel@.service` 的实例 `inbox-tunnel@home.service` 出现在收件箱；`dbus.service`、`gnome-keyring-daemon.service` 的单元文件在 `/usr/lib/systemd/user/`，不出现。每个单元的环境变量里有假密钥 `fake-secret-5d2e8b17-not-a-real-key`，伪造的 systemd 从不把它返回给 Provider。
- 需要在真实 systemd 上核对时，只能用临时的 `opstest-*.service`（内容为 sleep 循环），每次先经所有者批准，用完删除（SPEC-0005 第 5 节）。

### 伪造的通知接收端与开发实例的告警

伪造接收端 `cmd/fake-notify` 还在 `127.0.0.1:7792` 监听明文 SMTP（`-smtp` 可改，空值关闭），收到的邮件同样记到 `messages.jsonl`，`service` 为 `email`。开发用的哨兵配置 `.dev/sentinel/config.yaml` 用 `security: none` 指向它（只有回环地址允许明文）。

开发和测试**从不向真实的通知服务发请求**（NapCat、`api.day.app`、`sctapi.ftqq.com`、任何外部 webhook）。代码里的默认服务器地址是真实的，所以开发实例的每个渠道都必须显式指向本地的伪造接收端；默认的 `qq` 渠道没有地址和 QQ 号，在填好之前不可用。

- **Go 测试**：`internal/alert` 和 `internal/notify` 的测试用 `httptest` 起本地接收端，断言请求的方法、路径、请求体、令牌和 webhook 签名；`internal/api/alerts_test.go` 遍历所有读接口，断言响应里不出现假凭证。告警逻辑用手动推进的时钟（`testClock`）表驱动测试，不 sleep 等待。
- **伪造接收端** `cmd/fake-notify`：`make fake-notify` 前台运行；后台运行并记下 pid：

  ```bash
  go build -o bin/fake-notify ./cmd/fake-notify
  setsid nohup ./bin/fake-notify -listen 127.0.0.1:7791 -dir .dev/fake-notify -webhook-key dev-fake-hmac-key > .dev/fake-notify.log 2>&1 < /dev/null &
  echo $! > .dev/fake-notify.pid
  ```

  它像真实服务一样应答（OneBot 的 `retcode`、Bark 的 `code: 200`、Server酱的 `code: 0`），把每条消息追加到 `.dev/fake-notify/messages.jsonl`，路径里的密钥只记长度。查看收到的消息：`curl -s http://127.0.0.1:7791/`（纯文本，最新的在前）或 `curl -s http://127.0.0.1:7791/messages`（JSON）；`curl -X POST 'http://127.0.0.1:7791/control/fail?n=4'` 让接下来 4 个请求返回 500（看重试和 `notify.failed`），`POST /control/clear` 清空记录。`-webhook-key` 给出时校验 webhook 签名，结果记在每条消息的 `auth`。
- **开发实例的配置**：`.dev/secrets.yaml`（权限 0600）只放假凭证，例如 `onebot_token: dev-fake-onebot-token`、`bark_key: dev-fake-bark-key`、`serverchan_key: dev-fake-sendkey`、`webhook_key: dev-fake-hmac-key`；`.dev/notify.yaml` 把渠道指向接收端：

  ```yaml
  public_url: http://127.0.0.1:7790
  channels:
    - {name: qq, type: qq, url: http://127.0.0.1:7791/qq, secret_ref: onebot_token, group_id: "20002"}
    - {name: bark, type: bark, url: http://127.0.0.1:7791/bark, secret_ref: bark_key}
    - {name: serverchan, type: serverchan, url: http://127.0.0.1:7791/serverchan, secret_ref: serverchan_key}
    - {name: webhook, type: webhook, url: http://127.0.0.1:7791/webhook, secret_ref: webhook_key}
  routes:
    - {name: critical, match: {severities: [critical]}, channels: [qq, bark, serverchan, webhook]}
    - {name: warning, match: {severities: [warning]}, channels: [qq]}
    - {name: boot-report, match: {rules: [boot_report]}, channels: [qq]}
  quiet_hours: {enabled: true, start: "23:00", end: "08:00"}
  ```

  在设置页改渠道时同样只能填 `127.0.0.1:7791` 的地址。夜间时段内 `warning` 不推送（时间线记 `held`），早上 8 点后在接收端能看到"夜间汇总"。
- **演示告警**：开发实例的演示服务自然会产生告警：`demo-broken`（应开未开）、`demo-crashy` 与 `demo-sysd-flappy`（反复重启，`critical`）、依赖 `demo-broken` 的 `demo-needs-broken`（被依赖抑制）、`demo-docker-gone` 与 `demo-sysd-gone`（对象不存在）。让一条告警恢复：`./bin/fake-docker ctl -control .dev/fake-docker.ctl stop demo-docker-web` 等两分钟出现"应开未开"，再在面板上启动它；或者把 `disk_usage` 的 `warning_percent` 临时调到比当前使用率低，再调回去。模拟开机（总览上的按钮或 `POST /dev/simulate-boot`）会在结束时发出标注"模拟"的开机报告。

### 主机资源的夹具（SPEC-0008）

开发实例和测试**从不读这台机器的 `/proc`、`/sys`，也从不运行真实的 `nvidia-smi`**：

- `testdata/host/<套>/`：`proc/`、`sys/` 和 `statfs`（各挂载点的大小，代替 `statfs(2)`）。`owner` 是所有者服务器的结构（4 核、15 GiB、Intel 集成显卡 + GTX 1050、`AC` 与 `BAT0`、coretemp/nvme/acpitz），MAC、序列号、UUID、主机名、ZeroTier 与网桥的编号、带用户名的挂载路径都换成了占位值；`cloud` 是没有 GPU、没有电池、没有压力指标的云主机；`nvidia2` 两块 NVIDIA 卡；`amd` 一块带 `gpu_busy_percent` 的 AMD 卡；`intel` 只有 Intel 集成显卡。
- `testdata/host/fake-nvidia-smi`：伪造的 `nvidia-smi`，模式 `ok`（GTX 1050）、`two`（再加一块 RTX 3090）、`driver_error`（和真的一样打印驱动错误并以 9 退出）、`stuck`（不输出、挂住）、`none`（装了驱动但没有卡：打印 `No devices were found`、以 6 退出，和真的一样；面板把它当作没有 GPU，不是驱动出错）。模式取 `$FAKE_NVIDIA_SMI_MODE`，否则读与它同路径的 `.mode` 文件，每输出一行前重读，运行中可以切换；`.temp` 改第一块卡的温度，`.apps` 是 `--query-compute-apps` 的输出。
- **Go 测试**：`internal/host` 直接用夹具和复制出来的伪造脚本；起整个面板的测试（`internal/api`、`internal/app`、`internal/mcp`、`cmd/elysian` 端到端）都把 `host` 指向 `cloud` 夹具和一个不存在的 `nvidia-smi`。测试二进制里（`testing.Testing()`）或设了 `ELYSIAN_TEST_FORBID_DEFAULT_NVIDIA_SMI=1` 时，要用 PATH 上的 `nvidia-smi` 会直接 panic。
- **开发实例**：`cmd/fake-host` 把一套夹具复制到 `.dev/fake-host/root` 并每 5 秒推动计数器（CPU、磁盘、网络有变化的速率，否则 CPU 永远是"采集中"），同时放一份伪造的 `nvidia-smi`。`make fake-host SET=owner` 前台运行；后台运行并记下 pid：

  ```bash
  go build -o bin/fake-host ./cmd/fake-host
  setsid nohup ./bin/fake-host serve -dir .dev/fake-host -set owner > .dev/fake-host.log 2>&1 < /dev/null &
  echo $! > .dev/fake-host.pid
  ```

  `.dev/config.yaml`：

  ```yaml
  host:
    proc_root: /home/you/workspace/elysian/.dev/fake-host/root/proc
    sys_root: /home/you/workspace/elysian/.dev/fake-host/root/sys
    statfs_file: /home/you/workspace/elysian/.dev/fake-host/root/statfs
    nvidia_smi: /home/you/workspace/elysian/.dev/fake-host/nvidia-smi
  ```

  浏览器验收时逐个切换（每条命令后刷新资源页；换套夹具后先 `scripts/demo.sh restart`）：

  | 要看的状态 | 命令 |
  |---|---|
  | 所有者的机器（GTX 1050 正常 + Intel 没有指标，有电池） | `ctl set owner`，重启开发实例 |
  | 云主机：没有 GPU、没有电池、没有压力指标 | `ctl set cloud`，重启（伪造的 `nvidia-smi` 随之切到 `none`：装了驱动但没有卡） |
  | 两块 NVIDIA | `ctl set nvidia2`，重启（模式自动为 `two`） |
  | AMD | `ctl set amd`，重启 |
  | 只有 Intel 集成显卡 | `ctl set intel`，重启 |
  | 驱动出错 | `ctl gpu driver_error`（几秒内变黄色提示），`ctl gpu ok` 恢复（等下一次重启 nvidia-smi，退避 5 秒起、每次翻倍，最长 5 分钟） |
  | 卡住（stale） | `ctl gpu stuck`（15 秒后变 stale），`ctl gpu ok` 恢复（同样等退避后的重启） |
  | 断电、电量低 | `ctl power battery`、`ctl power low`，`ctl power ac` 恢复 |
  | 内存不足、CPU 满载、GPU 过热 | `ctl mem 4`、`ctl cpu 99`、`ctl gpu-temp 90`，`auto` / `gpu-temp 52` 恢复 |

  看实时刷新率（SPEC-0009）时，让夹具动得和最快档位一样快：`serve` 加 `-interval 100ms`（默认 5 秒时，100 毫秒档位的 CPU、网络速率大多是 0，每 5 秒跳一次）。实时采样器的状态在 `GET /api/v1/host` 的 `live` 里；额外的伪造 `nvidia-smi` 进程用 `ps -o pid,args --ppid <面板 pid>` 查看（只看自己起的进程）。

  切换状态（`./bin/fake-host ctl -dir .dev/fake-host <命令>`）：`set owner|cloud|nvidia2|amd|intel` 换一套夹具（GPU 在面板启动时探测，换套后重启开发实例）；`gpu ok|two|driver_error|stuck|none`（`set` 会按夹具自动选：`owner` 为 `ok`、`nvidia2` 为 `two`、其余为 `none`）、`gpu-temp 90`（`gpu_overheat`）；`power battery|low|ac`（`power_on_battery`、电量低）；`mem 4`（可用内存 4%，`host_memory_low`）、`cpu 99`（`host_cpu_saturated`），`auto` 恢复随机。也可以不用 `fake-host`，把 `host` 直接指向 `testdata/host/<套>` 的静态夹具（数值不动，速率为 0、CPU 一直"采集中"）。

### 外部哨兵（`elysian sentinel`）

- **演示 AI 代理与审批**（SPEC-0007）：`testdata/demo/approvals-demo.sh` 经开发实例自己的套接字和 HTTP 地址工作。`agent [名字] [模板]` 以本机管理员身份建一个代理（默认 `demo-ai`、"AI 运维"档位），长期凭证存到 `.dev/<名字>.credential`（0600）；`session [名字]` 用它换一个会话凭证；`delegate [名字]` 以本机管理员身份委托出一个会话（主体链 `user → agent → session`）；`ask <服务 ID> [理由] [名字]` 以代理的身份先 `dry_run` 再带 `plan_id` 申请停止，得到一张待审批单；`reject <审批单 ID> <理由>` 以本机管理员身份拒绝。审批提醒发到 `fake-notify`（开发实例的 `notify.yaml` 没有 `approval` 路由，按默认发 `qq`），`curl -s http://127.0.0.1:7791/` 能看到"🛂 待审批"和审批页链接。审批单的过期时间在 `.dev/config.yaml` 的 `approvals.expiry` 里调（最短 5 分钟），要演示"已过期"就先调成 `5m` 申请一张、等它过期，再调回去。顶栏的"自动化"状态灯可以暂停和恢复；用 `demo-ai` 暂停：`curl -H "Authorization: Bearer $(testdata/demo/approvals-demo.sh session)" -X POST http://127.0.0.1:7790/api/v1/automation/pause`。诊断：`curl -H "Authorization: Bearer $(testdata/demo/approvals-demo.sh session)" http://127.0.0.1:7790/api/v1/units/local/process/demo-web/diagnosis`。

- **演示自动处置**（SPEC-0007 第四批）：开发实例的 `.dev/notify.yaml` 里有三条开启的演示手册：`demo-docker-web-restart`（`unit_down` → 重启 `local/docker/demo-docker-web`，先等 30 秒）、`demo-unhealthy-restart`（`unit_unhealthy` → 重启 `demo-unhealthy` 一次，它重启后仍不健康，演示"用完次数仍未恢复"）、`demo-broken-restart`（`unit_down` → 重启 `demo-broken`，启动失败，演示"动作失败"）。让 Docker 演示服务"挂掉"：`./bin/fake-docker ctl -control .dev/fake-docker.ctl stop demo-docker-web`，约 2 分钟后告警触发，再 30 秒自动重启，告警恢复；告警详情的时间线和 `curl -s http://127.0.0.1:7791/` 里都能看到。
- **在开发实例上试 `elysian mcp`**：本机模式 `ELYSIAN_HOME=$PWD/.dev ./bin/elysian mcp --agent demo-ai`（需要先用演示脚本建好代理），远程模式 `./bin/elysian mcp --url http://127.0.0.1:7790 --credential-file .dev/demo-ai.credential`（开发地址是本机，允许 `http://`）。在终端里手写一行 JSON-RPC 就能看到回答，例如 `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`。配置给 AI 用时见 [接入 AI](ai.md)。**开发和测试从不连真实的大模型。**

哨兵只在开发环境里测试，**不登录 VPS、不在 VPS 上做任何事**。`internal/sentinel` 的测试用本地的假健康接口和假 Bark / Server酱 / SMTP 接收端加手动时钟，覆盖"连续 3 次失败才通知、失联期间每 30 分钟提醒、恢复时附时长、启动自检"。需要手动看效果时，在 `.dev/sentinel/` 下写一份配置，健康地址指向开发实例、渠道指向 `fake-notify`：

```yaml
# .dev/sentinel/config.yaml
url: http://127.0.0.1:7790/api/v1/healthz
interval: 5s
channels:
  - {name: bark, type: bark, url: "http://127.0.0.1:7791/bark", secret_ref: bark_key}
```

`.dev/sentinel/secrets.yaml`（0600）写 `bark_key: dev-fake-bark-key`，然后 `./bin/elysian sentinel --config .dev/sentinel/config.yaml --secrets .dev/sentinel/secrets.yaml --check`；去掉 `--check` 就在前台运行，停掉开发实例几次检查后，`curl -s http://127.0.0.1:7791/` 里会出现"服务器失联"。

### 对真实 Docker 只做只读核对

服务器上的真实容器在跑机器人等服务。实现者对真实守护进程**只能**做列出容器、查看容器、单次资源、事件、版本这些只读调用来核对数据格式；**不读真实容器的日志**（可能有聊天内容），**不打印、不保存、不提交查看容器的返回**（里面有带密钥的环境变量，要看结构就只打印字段名），**不创建、修改、启动、停止、删除任何容器、镜像、卷或网络**。测试数据一律手写的假数据。

### 接口开发

- 接口的唯一事实来源是 `api/openapi.yaml`：先改它，再改 `internal/api` 的路由表和处理器。`internal/api` 的 `TestRoutesMatchOpenAPI` 会检查两者一一对应、`x-ops-risk` 一致、每个操作都有 `summary` 和 `description`。
- **文档先行而每个提交都是绿的**：新操作先写进 `api/openapi.yaml` 并标注 `x-ops-status: planned`（`TestRoutesMatchOpenAPI` 跳过它们）；实现它的提交去掉标注，测试随即要求路由存在、风险一致。路由已经存在而标注还在，测试会失败并提示去掉标注。`x-ops-status` 只接受 `planned`。
- 处理器不写业务逻辑：变更一律交给 `Jobs.Submit`，错误一律返回 `core.Error`，由 `writeError` 统一映射 HTTP 状态码（映射表只有 `internal/api/errors.go` 一处）。
- 测试用 `httptest`（见 `internal/api/helpers_test.go`），或监听 `127.0.0.1:0`；不要用固定端口。

## 这台服务器上的安全规则

开发环境和线上环境是同一台机器。下面每一条都对应一个真实的事故场景。

| 规则 | 原因 |
|---|---|
| 不读写 `~/Elysian`（原 `~/Operations.v2`）和 `~/Operations`（旧管理器） | 那是线上运行目录，里面有正在使用的配置和密钥 |
| 不使用端口 7777、7778 | 7777 是线上面板，7778 留给迁移时的并行实例 |
| 不用 `pkill`、`killall` 等按名字杀进程 | 线上的管理器和 frpc 会被一起杀掉 |
| 不碰 frpc 及其配置 | SSH 和面板都经 frp 对外，frp 一断就失联 |
| 不改 crontab、systemd 单元、Docker 容器 | 它们属于线上环境 |
| 测试只托管仓库里的测试夹具 | 不拿真实服务做实验 |
| 测试结束后清理临时目录和残留进程 | 避免孤儿进程越积越多 |
| 不频繁新建 SSH 连接 | 服务器装了 fail2ban；远程操作复用同一条连接 |

## 提交前

运行 `make check`，全部通过再提交。提交规范见 [CONTRIBUTING.md](../../CONTRIBUTING.md)。

## 目录结构与各包职责

依赖方向：`cmd/elysian` → `internal/app` → 应用层（`jobs`、`reconcile`、`boot`、`alert`、`policy`、`registry`）→ `core` ← 扩展点实现。`make depcheck` 强制检查。

| 包 | 职责 |
|---|---|
| `cmd/elysian` | 唯一入口：`serve`、`admin`、`import-legacy`、`sentinel`（外部哨兵）、`version`，以及 API 客户端命令 `status`、`start`、`stop`、`restart`、`logs`、`apply`、`delete`、`token` |
| `internal/core` | 领域模型（UnitID、Unit/Spec、Phase/Health/Intent/Sync 与 `ComputeSync`、Capability、Event、Job、Principal、错误码、时钟）、依赖图算法、全部扩展点接口和泛型注册表 `Registry[T]`。不导入仓库内任何其它包 |
| `internal/app` | 组装层：创建所有注册表和存储、检测开机会话、装配 Unit 表、Job 引擎、调和器、健康检查调度器、认证服务、资源采样和 HTTP 接口，`Run` 启动后台循环并在就绪后开始监听 |
| `internal/api` | HTTP 层：`/api/v1` 路由与中间件、统一错误、SSE、静态前端托管；与 `api/openapi.yaml` 一一对应 |
| `internal/auth` | 本地账号（argon2id）、会话与 CSRF、API 令牌（`ops_pat_`、过期、模板与语句、迁移）、按来源的登录锁定 |
| `internal/stats` | 资源统计环形缓冲；磁盘使用率采样（`statfs`） |
| `internal/alert` | 告警（SPEC-0006）：内置规则、生命周期与持久化、抑制与静默、路由、重试、10 秒合并、夜间免打扰与汇总、开机报告；单一循环处理事件、定时与 API 操作 |
| `internal/notify` | 通知渠道（`qq`、`bark`、`serverchan`、`webhook`）与 `secrets.yaml` 读取；错误里不出现密钥 |
| `internal/sentinel` | 外部哨兵（`elysian sentinel`）：健康检查、失联与恢复通知，只用邮件 / Bark / Server酱 |
| `cmd/fake-notify` | 开发用的伪造通知接收端（见上文） |
| `internal/client` | CLI 使用的 API 客户端（含 SSE 读取） |
| `internal/legacy` | 旧 `services.d/*.json` 到 Unit Spec 的转换 |
| `internal/webui` | 内嵌的前端构建（`internal/webui/dist`）与占位页 |
| `internal/config` | `config.yaml` + `OPS_*` 环境变量；所有路径由 `ELYSIAN_HOME` 推导 |
| `internal/registry` | Unit 表（Spec + Status + 能力，计算 `sync`，发布状态事件）和语义校验器 |
| `internal/reconcile` | 调和器：同步 Spec 与观测，定时全量核对，提交自动修复和健康重启的 Job |
| `internal/jobs` | Job 引擎：计划（拓扑分层）、策略、幂等、单 Unit 互斥、执行、落库、审计 |
| `internal/policy` | 策略注册表与内置策略（M3：禁区 → 显式拒绝 → 语句覆盖与资源范围 → 接入通道档位 → 允许） |
| `internal/boot` | 开机会话：按内核 boot id 识别新开机、重置意图、记录就绪时间 |
| `internal/events` | 进程内事件总线（发布不阻塞）和事件落库 |
| `internal/store/specfs` | `units.d/*.yaml` 的读取、校验、原子写入和目录监听 |
| `internal/store/sqlite` | SQLite 状态存储与迁移 |
| `internal/provider/process` | process Provider：Spec 解析、监督状态机、运行记录 `run/<name>.json`、日志、资源统计 |
| `internal/provider/process/runner` | Runner 扩展点；`runner/native` 是 fork/exec + setsid + pidfd 实现 |
| `internal/provider/process/runtime` | Runtime 扩展点与 `python-venv`、`shell-login` 预设 |
| `internal/provider/docker` | docker Provider：Engine API 白名单客户端、状态映射、事件、日志、资源、发现；`dockertest` 是伪造的守护进程 |
| `internal/provider/systemd` | systemd Provider（ADR-0015）：D-Bus 方法白名单、状态映射、信号与 job 等待、journalctl 日志、cgroup 资源、发现；`systemdtest` 是伪造的 systemd |
| `internal/probe` | tcp/http/cmd 健康检查和调度器 |
| `internal/logs` | 文件 LogSource（尾部、跟随、跨轮转）与按大小轮转 |
| `internal/procfs` | `/proc` 读取与带保护的信号发送（拒绝 pid/pgid ≤ 1 和管理器自身） |
| `internal/fsutil` | 原子写文件 |
| `internal/archtest` | 依赖方向测试 |
| `testdata/fixtures` | 测试唯一允许托管的夹具脚本 |

## 如何新增一个扩展实现

所有扩展点接口都在 `internal/core`，接口注释写明了实现者必须遵守的约定。新增实现不改 `core`：

1. **Provider**：新建 `internal/provider/<kind>/`，实现 `core.Provider`，按需要实现可选接口（`Watcher`、`Adopter`、`Logger`、`Statser`、`Restarter`、`Defaulter`、`CapabilityLimiter` 等）——能力集合由这些接口自动推导，不需要别处判断 Provider 类型。`Validate` 返回 `*core.ValidationError`，字段路径相对 `spec`。不得导入其它 Provider 的包。在 `internal/app/app.go` 的 `New` 里构造并 `Providers.Register`，用 `cfg.ProviderEnabled(kind)` 控制开关。
2. **Probe**：实现 `core.ProbeFactory`（`Type`、`Validate`、`New`），在 `probe.NewRegistry` 或 `app.New` 里注册。`Validate` 只检查类型专属的键，字段路径相对 `spec.health`。
3. **Runtime 预设**：实现 `runtime.Runtime`，只改写命令和环境变量，在 `runtime.NewRegistry` 里注册。
4. **Notifier / AlertEvaluator / Responder / AuthProvider**：M0 只有接口和 `app.New` 里的空注册表；实现时新建 `internal/notify`、`internal/alert`、`internal/auth` 下的包，在 `app.New` 里注册。Responder 只能通过 `core.JobSubmitter` 发起变更。
5. **模板与表单**：Provider 实现 `core.Templater` 返回新建时可选的模板（`Template.Unit` 是预填的文档，只能放有意义的值——结构、运行环境类型——不能放 `/path/to` 之类的假值；示例值放进 `Template.Placeholders`，按字段路径给出，列表项用下标，如 `spec.process.command.0`，界面显示为输入框的占位提示），实现 `core.Preflighter` 给出演练时的警告与影响（只在策略允许后才调用，不得为未授权的主体探测文件系统），实现 `core.ConfigFingerprinter` 让"需重启才生效"在管理器重启后依然正确（指纹在进程启动时写入运行记录）。哪些字段影响进程由 Provider 决定，在 Schema 上标 `x-ops-effect: restart`。
6. **删除语义**：Provider 实现 `core.DeletePolicy` 声明删除服务前是否先停止。不实现时默认先停止（process 的行为）；docker 声明不停止，删除只移除配置（界面上叫"取消纳管"，`UnitView.delete_stops` 为假）。
7. **随状态变化的能力与原因码**：Observation 里的 `Unavailable`（不出 API）列出当前状态不允许的能力，核心在每次观测后重算能力集合；`ReasonCode` / `ReasonParams` 用稳定的代码说明状态，`CapabilityNotes` 说明能力为何不可用，前端按代码翻译。外部系统自己的开机设置放在 `BootSetting`，实现 `BootToggler` 后核心自动检测 `boot_mismatch` 并提供 `boot-push` / `boot-pull` 两个同步操作。
8. **新的 Job 动作**（如 WP2 的 `unit.apply`）：`App.Jobs.RegisterExecutor(action, fn)`，并在 `core.ActionRisk` 里给出风险等级。

## 如何调试被托管的进程

| 想知道 | 看哪里 |
|---|---|
| 进程的 pid、启动时间、重启次数、上次退出 | `$ELYSIAN_HOME/run/<name>.json` |
| 进程输出 | `$ELYSIAN_HOME/logs/<name>.log`（轮转副本 `.1`、`.2`…） |
| 管理器在做什么 | `elysian serve` 的标准错误（`ELYSIAN_LOG_LEVEL=debug` 更详细）；状态变化都有 `unit phase`、`unit health`、`job started/finished` 日志 |
| 历史事件、Job、审计 | `$ELYSIAN_HOME/data/ops.db`：`sqlite3 .dev/data/ops.db 'select id,type,unit,data from events order by id desc limit 20'` |
| 进程树 | `ps -o pid,pgid,sid,stat,args -g <pgid>`（每个服务自成会话，pgid = sid = 主进程 pid） |

只结束自己启动、记录了 pid 的进程：按运行记录里的 pgid 结束整组，绝不按名字。管理器退出（包括 `kill -9`）不会结束服务，这是有意的；开发实例的服务要用 Job 停掉，或按运行记录里的 pgid 手动清理。

测试规则：被托管的进程只能是 `testdata/fixtures/` 下的脚本；测试用临时目录，结束时按记录的 pgid 结束进程组。跑完测试后可以用 `ps -eo pid,args | grep "[t]estdata/fixtures"` 确认没有残留（只用来查看，不用来杀进程）。

## 前端

`web/` 是 Vite + Vue 3（`<script setup lang="ts">`）+ TypeScript 严格模式 + Pinia + Vue Router + Naive UI + vue-i18n 的工程，包管理器 pnpm（corepack，版本写在 `package.json` 的 `packageManager`）。

### 环境

```bash
source ~/.nvm/nvm.sh          # Node 24
corepack enable pnpm          # 一次即可；corepack 下载 pnpm 慢时设 COREPACK_NPM_REGISTRY
cd web && pnpm install
```

npm 镜像配置在用户级 `~/.npmrc`，仓库里不提交 `.npmrc`。

### 开发流程

1. 后端开发实例跑在 `127.0.0.1:7790`（见上文）。
2. `cd web && pnpm dev`：Vite 开发服务器在 `127.0.0.1:5173`，把 `/api` 代理到 7790，Cookie 同源可用。从自己电脑访问用 SSH 转发 5173。
3. 提交前 `make web-check`（或 `make check`）。

### 接口类型

`web/src/api/schema.d.ts` 由 openapi-typescript 从 `api/openapi.yaml` 生成，**不手改**，生成结果提交到仓库。改了接口后 `make web-gen`；`make web-check` 会在它过期时失败。业务代码通过 `src/api/types.ts` 里的别名使用这些类型，通过 `src/api/client.ts` 调接口。

`src/api/http.ts` 是唯一的请求入口：写请求自动带 `X-CSRF-Token` 和 `Idempotency-Key`；错误统一成 `ApiError`，界面只按 `code` 分支；401 跳转登录页；428 `confirmation_required` 弹出"输入名称确认"的对话框后带 `confirm` 重发。

### 状态与实时更新

- 服务器状态只放在 Pinia 仓库里（`src/stores/`），组件不自己缓存。
- `units` 仓库是 Unit 状态的唯一来源：首次拉取 `/units`，之后由 `src/sse/eventStream.ts` 订阅 `/events/stream` 增量更新（先按事件载荷立即修正，再合并重新拉取该 Unit）。断线后按退避重连并用 `last_event_id` 补发；收到 `stream.reset` 或重连成功时整体重新同步。连接不是"实时"时页头显示断开，页面变暗并提示数据可能过期。
- `jobs`、`timeline`、`logs`、`tokens`、`session` 各管一类数据；`meta` 存 `/providers`（含每个来源的 `display`）、`/nodes` 和版本，登录后加载一次；`sparklines` 存 `/stats/sparklines` 的迷你曲线，页面用 `watch()` 开始轮询（每 30 秒，只在页面可见时；页面隐藏时暂停，重新可见时立刻拉取），离开页面时调用返回的函数停止。本机偏好（主题）不放仓库：见下面"令牌与主题"。

### 测试

`pnpm test`（vitest）：API 封装、事件流、Unit 仓库、表单（`src/form/`）、工具函数的单元测试，加上：

- `status/present.test.ts`、`status/primary-action.test.ts`：覆盖设计规范第 5 节和第 8 节的每一行；
- `styles/tokens.test.ts`：`tokens.css` 与 `theme.ts` 一致（夜间、白天、系统回退），规范里的每个颜色令牌都存在，其它 `.vue` / `.ts` 里没有颜色字面量；
- `theme/useTheme.test.ts`、`shell/Atmosphere.test.ts`、`ui/Sparkline.test.ts`、`stores/sparklines.test.ts`（含页面隐藏时停止轮询）、`pages/overview/verdict.test.ts`；
- `src/app.smoke.test.ts`：在 happy-dom 里挂载真实的应用外壳（真实的路由、仓库、i18n、Naive UI，只替换 `fetch` 和 `EventSource`），过程中出现任何错误即失败，并检查事件流确实打开、外壳（顶栏、编号侧栏与角标、手机标签栏与"更多"面板、"实时"胶囊在断线时变化）、主题切换（`<html data-theme>` 与记住的选择）、总览（状态卡的三种结论、读数链接、需要处理卡的主操作、来源板块与迷你曲线、开机摘要三种形态、整组操作），以及新建（模板 → 表单 → 预检 → 保存）、字段错误、编辑（YAML 往返保留未知字段、保存并重启）、详情页（需重启提示、链接、开机自启开关、停止时顺带取消自启）和任务详情。注入假依赖的单元测试测不到生产环境的组装方式，所以每个仓库至少要有一个不注入依赖、走生产组装路径的测试。

### 令牌与主题

- 所有颜色、字号、间距、圆角是 `src/styles/tokens.css` 里的 CSS 变量（夜间是默认，白天由 `<html data-theme="light">` 或系统设置选中）。`src/styles/theme.ts` 重复同一组颜色并生成 Naive UI 的 `themeOverrides`（Naive UI 要真实的颜色串，不能用 `var()`），`styles/tokens.test.ts` 在两处不一致时失败。**组件里不写颜色字面量**（十六进制、`rgb()`、`rgba()`），测试会拦住；要新颜色，先在设计规范里加令牌，再加到这两个文件。
- 主题：`src/theme/useTheme.ts`。首次访问跟随系统，点击切换后写入 `localStorage`（键 `ops.theme`，值 `dark` / `light`）并设置 `<html data-theme>`。`index.html` 里有一小段内联脚本在应用加载前做同样的事，所以没有闪烁；改了其中一处要同步另一处（`resolve()`）。这段脚本靠 CSP 里它的 SHA-256 哈希放行（`internal/webui` 从构建出的 `index.html` 现算，改脚本不需要手动更新哈希；不要放开 `unsafe-inline`）。
- **尺寸用相对单位**（SPEC-0010，设计规范 2.6）：字号、间距、圆角、控件高度用 `tokens.css` 里的 `rem` 令牌或直接写 `rem`（按 16px = 1rem 精确换算），布局宽度用 `%`、`fr`、`min()`、`clamp()`、`vw`，断点用 `em`（`767px` 写 `47.9375em`），图表高度用 `--chart-h` 令牌。只接受数字的接口用 `utils/rem.ts` 的 `remPx()`；它在页面加载时按根字号换算一次，所以运行中改了浏览器字号，表格列宽要刷新页面才跟上（CSS 部分立即生效）。Naive UI 组件的尺寸变量在 `styles/theme.ts` 用 `remSizes()` 换成 `rem`，新用到一个 Naive UI 组件时把它加进 `withRemSizes()`。
- **像素检查**：`cd web && pnpm check:px`（`make web-check` / `make check` 都会跑）扫描 `src` 下的 `.vue`、`.css`、`.ts`，发现用像素写的宽、高、字号、间距、位置、圆角或断点时列出文件和行号并失败。允许的例外写在 `scripts/check-px.mjs` 开头：0–2px 的值（边框、分隔线、一像素的微调）；边框（圆角除外）、`outline` 和 `outline-offset`、阴影（含 `--shadow-*` 令牌）、`filter` / `backdrop-filter` 的模糊半径、SVG 笔画、文字装饰；测试文件（`*.test.ts`，断言的是浏览器算出的像素）、`src/api/schema.d.ts`；注释。脚本拼出的像素（指针坐标 `${x}px`、提示框位置）不是字面量，不检查。脚本自己的测试是 `scripts/check-px.test.mjs`。
- 字体：`src/styles/fonts.css`（由 `fonts.ts` 导入）为 `@fontsource/jetbrains-mono` 的 400/500/600 拉丁子集写了 `@font-face`，只用 woff2 文件（包自带的样式表还会带上旧的 woff，体积翻倍）；正文用系统字体。
- Vite 压缩 CSS 时会重写 `-webkit-` 前缀：给 `backdrop-filter` 只写不带前缀的那一行，工具会按目标浏览器补前缀（两行都手写时，压缩后只剩带前缀的一行，Chrome 上玻璃模糊就丢了）。

### 基础组件与外壳

- `src/ui/`：`PageHead`、`Card`、`CardHead`、`Readout`、`StatusDot`、`Eyebrow`、`Colophon`、`Sparkline`。页面只组合这些，不自己写卡片、标题区或迷你曲线。
- `src/shell/`：`AppLayout`（路由里的布局）、`TopBar`、`SideNav`、`TabBar`、`MoreSheet`、`Atmosphere`（在 `App.vue` 里画一次，登录页也有）、`SealLogo`、`LivePill`、`ThemeToggle`、`AccountMenu`。导航的编号和分组在 `shell/nav.ts`，新页面接在后面，不重排。
- 总览专属的组件在 `src/pages/overview/`（`StatusCard`、`AttentionCard`、`AttentionRow`、`SourceBoard`、`verdict.ts`）。

### 图表与资源数据

- `src/ui/MetricChart.vue` 是页面使用的唯一图表组件（ADR-0012），uPlot 只在它里面出现。属性：`series`（`times` 秒数组和同长的 `values`，`null` 表示没有样本，线在那里断开）、`unit`（`%` 或 `MB`）、`label`（无障碍名称）、`range`（决定横轴标签间隔）。颜色从令牌读取（`--series-1` 等），主题切换时原地重绘、不重建；尺寸由 `ResizeObserver` 跟随；数据更新只 `setData`；没有数据时显示说明、不画空坐标。提示框是自己写的 HTML。比例、刻度、格式的纯函数在 `ui/chart.ts`。uPlot 需要 canvas，happy-dom 没有，所以 `MetricChart.test.ts` 用记录器替换它（创建、数据更新不重建、主题重绘、卸载后无残留监听、尺寸跟随），挂载真实页面的测试用 `test/uplot.ts`。
- 数据：`stores/metrics.ts` 按服务和范围存 `GET /units/{id}/stats?range=` 的结果；`composables/useMetrics.ts` 在页面里加载并按范围刷新（15 分钟、1 小时每 10 秒，6 小时、24 小时每分钟，页面隐藏时暂停）；`useMetricRange` 把所选范围记在 `localStorage`（`ops.metricRange`）。`utils/metrics.ts` 把样本变成序列：相邻样本相隔超过一个半粒度时插入一个 `null`，所以停止和重启在图上是断开，不是连线。
- 一个来源要有资源曲线，它的服务需要有 `stats` 能力；没有的服务，资源卡写明"这个来源不报告资源使用"。

### 服务页与服务列表的组件

- `pages/UnitDetailPage.vue` 只组合 `PageHead`、`pages/detail/` 下的 `HeadActions`、`ReadoutStrip`、`MetricsCard`、`LogsCard` 和面板注册表里的来源专属面板（放在 `Card` 里）。来源专属面板用 `ui/FactList.vue` 画"标签 / 值"行。
- 服务列表的表格行和手机上的行：`components/ListRowActions.vue`（一个主操作加"更多"）和 `components/UnitLine.vue`（与总览板块行是同一个组件）。
- 日志区是 `components/LogViewer.vue`（深色终端面板，`--terminal-bg`、`--terminal-text`、`--terminal-dim`），暂停和"FOLLOW"指示在 `LogsCard` 的卡片头里。

### 列表分页（SPEC-0010）

- 长列表用 `components/Pager.vue` 和 `composables/usePager.ts`：`const { page, size, offset, go, setSize, reset, clamp } = usePager('列表名')`，`watch([offset, size], …)` 时按 `offset` / `size` 向接口要一页（接口的 `offset`、`limit`、`total`），加载后 `clamp(total)`；筛选条件变化时 `reset(新的 query)` 回到第 1 页。不要再写"加载更多"。
- 有实时更新的列表：第 1 页时照常刷新，别的页只用 `offset=0&limit=1` 取一次 `total`，与当前页加载时的 `total` 相减得到新记录数，交给 `components/NewRecords.vue`。
- 冒烟测试（`app.smoke.test.ts` 的 `paging (SPEC-0010)`）通过 `paged` 钩子给每个列表喂一份长数据，覆盖翻页、跳页、地址栏、后退和实时提示。

### 页面写法与共用样式

- 没有全局的"旧样式"文件：颜色、字号、间距、圆角都是令牌（`styles/tokens.css`），基础样式在 `styles/base.css`（页面、焦点环、减少动效、`.mono`，以及按含义着色的 `.tone-ok` / `.tone-warn` / `.tone-danger` / `.tone-muted`），终端的 ANSI 调色板在 `styles/terminal.css`（颜色是 `--ansi-0` … `--ansi-15` 令牌，深色面板在两种主题下都用同一套）。组件自己的样式写在组件里，只用令牌。
- 一个页面是 `PageHead`（面包屑 = 导航分组 + 页面名，`shell/nav.ts` 的 `navCrumb`）加若干 `Card`，每张卡片用 `CardHead` 的等宽小标题（`GROUPS`、`TOKENS`、`STEPS` …）。表格放在卡片里；错误、警告用 `Card` 的 `tone` 或 `ui/Notice.vue`，不用 Naive UI 的 `NAlert`。
- 表单（`form/SchemaField.vue`）：顶层的每个小节是一张带小标题（`METADATA`、`SPEC` …）的卡片，小节里的字段仍由 Schema 生成；保存栏（`UnitEditPage`）桌面上贴在窗口底部，手机上贴在顶部栏下面。
- 登录页没有导航：氛围层上居中的一张玻璃卡片（标志、两个输入框、一个主按钮）。

### 状态呈现与主操作

- `src/status/present.ts` 的 `present(unit)` 是界面上状态的唯一来源：颜色（`ok` / `warn` / `danger` / `busy` / `muted` / `unknown`）、标签（i18n 键 `present.label.<key>`）、所属分组（`ok` / `attention` / `busy` / `held` / `unknown`，总览读数和列表筛选用它）、严重程度。**页面不自己判断状态**；新增一种状态：在 `present.ts` 和设计规范第 5 节的表里加一行，补测试。`phaseTone`、`healthLook`（阶段和健康的文字行）也在这个文件里。
- `src/status/primary-action.ts` 的 `primaryActions(unit)` 给出一个主操作和至多一个次要操作（`start` / `stop` / `restart` / `logs` / `detail`），只给能力允许的，缺能力时退到"查看详情"。按钮的确认流程（停止要确认、启动未开机自启的服务时问要不要顺带开启）在 `composables/useUnitActions.ts` 和 `components/UnitActionDialog.vue`，列表、详情、总览共用。
- `src/status/describe.ts`：一行说明（为什么需要处理）和板块行的元信息，只用本地化的原因码文案。

### 新增一个 Provider 的展示

后端在 Provider 上实现 `core.Displayer`（`Display() core.Display`：`code` 大写且不超过 6 个字符、`title`（中文）、`icon`、`order`），`GET /providers` 就带上它；没有声明的 Provider 得到默认值（种类名大写、`order` 1000）。总览的板块和标题、排序都取自这里，**前端不需要改**（`internal/api/display_test.go` 用一个假 Provider 证明了这一点）。需要专属详情卡片时再用面板注册表。

### 新增一个页面

1. 在 `src/pages/` 新建 `XxxPage.vue`，用 `StateView` 处理加载中、空、出错三种状态。
2. 在 `src/router.ts` 的子路由里登记；需要导航入口时在 `src/shell/nav.ts` 里加一项（编号接在最后，不重排）。页面以 `PageHead` 开头，内容放进 `Card`。
3. 所有文字放进 `src/i18n/zh-CN.ts`，模板里用 `t()`；eslint 的 `vue/no-bare-strings-in-template` 会拦住写死的文字。服务器返回的文字（字段错误、Job 原因、错误信息）不直接显示，按代码和参数翻译（`src/utils/messages.ts`、`src/utils/errors.ts`，代码表见 `docs/api/README.md`），服务器的英文 `message` 只作兜底。
4. 需要的服务器数据放进一个 Pinia 仓库。

### Schema 注解（`x-ops-*`）

表单完全由 Schema 生成（`src/form/`），界面差异只能通过以下注解表达，不得在前端按 Provider 类型分支。新增注解要先在这里登记。

| 注解 | 取值 | 作用 |
|---|---|---|
| `x-ops-order` | 数字 | 同级字段的排列顺序（小的在前，未标的排最后） |
| `x-ops-widget` | `args`、`kv`、`duration`、`unit-ref`、`group-ref`、`tags`、`tri-state` | 选用专门控件：命令参数列表、键值表、时长、引用其它 Unit / 分组、标签、"继承/是/否"三态 |
| `x-ops-immutable` | `true` | 新建时可填，编辑时只读（如名称） |
| `x-ops-hidden` | `true` | 表单不显示，YAML 里仍可编辑 |
| `x-ops-advanced` | `true` | 收进"高级"折叠区 |
| `x-ops-optional-section` | `true` | 可选的整段配置，默认不存在，点"添加"才出现，可整段移除 |
| `x-ops-effect` | `restart`、`immediate` | 修改后需重启进程才生效 / 立即生效；字段旁显示提示 |
| `x-ops-notice` | 如 `plaintext-secrets` | 字段旁的提醒（文字在 i18n 的 `form.notice.<值>`） |
| `x-ops-placeholder` | 字符串 | 输入框占位文字 |
| `x-ops-enum-labels` | `{值: 文字}` | 枚举选项的显示文字 |
| `x-ops-when` | `{同级字段: [取值...]}` | 只有同级字段取这些值时才显示 |
| `x-ops-probes` | `{类型: Schema}` | 健康检查各类型的专属字段（由 Probe 注册表提供，`type` 切换时换一组字段） |
| `x-ops-admin-only` | `true` | 只有管理员能设置的字段（`access_path`）：表单对非管理员只读显示，服务端另行拒绝 |

后端返回的 Schema 用 `make web-fixtures` 固化进前端测试夹具，前端测试因此测的是后端真实给出的注解。

### 新增一个详情面板

某个 Provider 需要专属展示时，新建组件（props 为 `unit: UnitView`），在启动时调用 `registerPanel('<provider kind>', Component)`（`src/panels/registry.ts`）。没有登记的 Provider 使用 `GenericPanel`。按钮和标签页只看 `capabilities`，不按 Provider 类型写分支。

### 演示数据（看齐所有状态）

```bash
make build
sed "s#@REPO@#$PWD#g" testdata/demo/units.yaml.in > .dev/demo-units.yaml
mkdir -p -m 700 .dev/groups.d && cp testdata/demo/groups.d/*.yaml .dev/groups.d/
touch .dev/demo-healthy
ELYSIAN_HOME=$PWD/.dev ELYSIAN_LISTEN=127.0.0.1:7790 ./bin/elysian serve --dev &   # 记下 $!
ELYSIAN_HOME=$PWD/.dev ./bin/elysian apply -f .dev/demo-units.yaml
sleep 5 && ELYSIAN_HOME=$PWD/.dev ./bin/elysian stop demo-paused --reason demo
```

演示数据还包括分组（`testdata/demo/groups.d/`，复制到 `.dev/groups.d/`）和用于批量、开机的服务：`demo-db` → `demo-api` → `demo-front` 依赖链、永远起不来的 `demo-broken` 及依赖它的 `demo-needs-broken`（`auto_repair: false`，所以开机记录和批量结果里看得到"已跳过"）、受保护的 `demo-guarded`。

得到：`demo-web` 正常（带两个 `links`）、`demo-slow` 约 20 秒后才就绪（`start_period: 40s`，期间显示"启动中"，重启可再看一次）、`demo-crashy` 反复崩溃（进行中/等待重试）、`demo-paused` 手动暂停、`demo-once` 一次性任务已完成、`demo-unhealthy` 健康检查失败（应开未开）、`demo-down` 应开未开（`auto_repair: false`，可用"全部启动"）。结束时用 `elysian delete` 删除这些 Unit（会先停止进程），再按记下的 pid 结束管理器。
