# SPEC-0013 自身加固：不靠外部设施，打不垮，也不成为入侵宿主机的跳板

| 项 | 内容 |
|---|---|
| 状态 | 已完成（2026-12-04 批准；三批均于 2026-12-04 上线） |
| 日期 | 2026-12-04 |
| 依据 | 2026-12-04 安全审核报告（不在仓库里）的中、低危项；SPEC-0012；所有者 2026-12-04："尽可能在项目里解决这些问题，而不是靠外力……不能被随意地杀死，或者攻击者通过我们入侵宿主机" |

## 1. 目标

Hearth 的安全和稳定只靠它自己。前面有没有反向代理，代理怎么配置，都不影响下面两条：

1. **打不垮。** 公网上的任何人，或者一个被盗的令牌，都不能让面板耗尽 CPU、内存、磁盘或连接，从而停止工作。
2. **不是跳板。** 拿到面板的部分权限（只读令牌、AI 代理、被注入的 AI），不能借面板读到密钥，不能探测内网，也不能在宿主机上执行自己的代码。

## 2. 原则

- **防护写在面板里。** 限速、大小上限、资源上限、出站地址检查都由 Go 服务自己做。反向代理只负责传输，可有可无。
- **兼容各种部署形态。** 别人的部署可能和作者不同：直接跑在有公网 IP 的 VPS 上、前面没有任何代理，或者用别的代理。每一项防护在这些形态下都必须同样生效，不能假设前面有 nginx 或 frp。
- **默认安全。** 新装的实例不用调任何配置就处于受保护状态；配置项只用来放宽，放宽要写明代价。
- **有上限的东西都要有上限。** 每个内存中的表、每种长连接、每张会增长的数据表，都要有明确的上限或清理规则，并有测试。

## 3. 设计

### 3.1 打不垮

| # | 项 | 做法 |
|---|---|---|
| A1 | 登录限速（替代原先的 nginx 方案） | 1. **按来源**：每个地址每秒 2 次，突发 10 次，超出返回 429。<br>2. **全局**：所有来源合计每秒至多 10 次密码校验；同时进行的 argon2 校验不超过 CPU 核数的一半（至少 1）；超出返回 429，不排队。这样大量地址同时撞库，也不能把 CPU 拖满。<br>3. 不存在的用户名也做一次同样成本的校验，不泄露用户是否存在（确认现状，没有则补上）。 |
| A2 | 未登录请求的总量 | 没有带有效凭证的请求，全局并发不超过 32 个，超出直接返回 503。已登录的请求不受这个上限影响，所以管理员在受攻击时仍能登录和操作。 |
| A3 | 长连接 | 事件流、日志跟随、主机实时采样：每个主体至多 8 条，全局至多 64 条，超出返回 429（报告 L-06）。 |
| A4 | 内存中的表 | 限速表、锁定表、计划缓存等按来源或主体增长的表都要有上限：超过上限时淘汰最旧的条目，并记一条警告日志（不按条记）。面板启动时设置 Go 的软内存上限（默认 256 MiB，可配置）。 |
| A5 | 磁盘 | 每分钟检查数据目录所在磁盘的剩余空间。<br>1. 低于 1 GiB 或 5% 时，停止写可丢的数据（资源历史、调试级事件），发一条 `critical` 告警。<br>2. 低于 256 MiB 时，审计也只写拒绝和失败，不写成功的读。<br>3. 任何写库失败都不能让面板退出。 |
| A6 | 后台任务的崩溃 | 每个后台循环（调和、采样、告警、清理、通知发送）都要 recover：一个循环 panic 时记日志、按退避重启这个循环，面板本身不退出。用测试证明。 |
| A7 | 依赖漏洞 | Go 工具链升到 1.27.4 以上（报告 M-03）。`make check` 里加 `govulncheck`，有已知漏洞即失败。 |

### 3.2 不是跳板

| # | 项 | 做法 |
|---|---|---|
| B1 | 服务定义里的敏感值（M-01） | 1. `env` 的值、`env_file` 的内容、`command` 里形似密钥的参数（复用 `internal/redact` 的规则），只对持有 `units:exec` 的主体（也就是人）原样返回。<br>2. 其他主体看到的 `env` 是 `{"KEY": "<redacted>"}`，`command` 里的密钥参数同样替换掉。<br>3. MCP、导出、审计详情、事件、诊断都走同一个函数。 |
| B2 | 出站地址（M-02、I-03、L-01） | 1. 通知渠道、路由和"面板地址"（`public_url`）改为只有人能修改，新权限 `notify:manage` 放进禁区。`alerts:rules` 只管告警规则本身。<br>2. 通知渠道的地址只接受 `http`/`https`（SMTP 另算）。<br>3. 健康检查和接入通道检查（`access_check`）只返回"通/不通"和状态码，不把响应内容返回给调用者，避免被当成读取内网的手段。<br>4. 服务链接（`links[].url`）只接受 `http`/`https`。 |
| B3 | 接入通道锁定的绕过（L-02） | `locked` 档下，任何主体（包括人）通过接口把接入通道单元改成不再是接入通道、改掉它的 `systemd.unit`、或者用修改定义的方式让它停下，都拒绝。和停止一样，只能在本机终端里用 `systemctl` 操作。 |
| B4 | 资源范围（L-04） | 资源范围受限的令牌和代理，查不到范围外的任务（`GET /jobs/{id}`），事件流里也收不到范围外服务的事件，以及不属于任何服务的事件。 |
| B5 | 静默（L-05） | `alerts:ack` 只能静默一个告警或一个服务，最长 24 小时。全局静默和更长的静默需要 `alerts:rules`，并且只有人能做。 |
| B6 | 默认令牌（L-08） | `hearth admin init` 生成的命令行令牌默认 90 天过期。不再默认生成管理员模板令牌：本机命令行走套接字，不需要令牌。 |
| B7 | 文件权限（I-01） | 运行目录 0700。数据库、定义文件、`notify.yaml`、`secrets.yaml`、日志一律 0600，目录 0700。启动时检查：发现更宽的权限就自动收紧，并记一条日志。 |
| B8 | 本机伪造来源地址（L-07） | `trusted_proxies` 只信任来自配置的代理地址、且**不是**面板自己托管的进程的连接。面板拿对端进程号（本机 TCP 连接可以通过 `/proc/net/tcp` 和 inode 查到），如果它属于托管服务，就忽略它带来的 `X-Forwarded-For`。实现者先评估可行性和开销；不可行时，在文档里写明这一残余风险，不强行实现。 |

### 3.3 部署形态兼容

| # | 项 | 做法 |
|---|---|---|
| C1 | 面板自己提供 HTTPS | `config.yaml` 新增 `tls: {cert_file, key_file}`。证书文件变化时自动重新加载，不用重启。可选 `tls.acme: {domains: [...], email: ...}`：用 Let's Encrypt 自动申请和续期，证书缓存在运行目录下，权限 0600。启用 TLS 后，安全 Cookie 自动打开，并加上 HSTS 等安全响应头（现在依赖 nginx 加的那几个，面板自己也要加，这一条与 TLS 无关、总是生效）。 |
| C2 | 不安全的监听要明说 | 监听地址不是回环地址、又没有启用 TLS 时拒绝启动，报错说明原因。确实要这样用（例如前面有自己的 TLS 代理），需要显式写 `http.allow_plain_public: true`。 |
| C3 | 来源地址 | 没配 `trusted_proxies` 时，来源地址就是 TCP 对端地址，所有按来源的限速和锁定都以它为准。配了时只信任列出的代理。两种情况都有测试。 |
| C4 | 文档 | 部署指南的"远程访问"改成三种形态并列：直接对外（面板自带 HTTPS）、经自己的反向代理、SSH 隧道。每种形态写明需要设置的配置项。项目外设施（代理、防火墙、frp）只写"它需要做什么"，不给具体的维护脚本。 |
| C5 | 来源地址白名单（所有者 2026-12-04："可以不用，但必须得有"） | 1. `config.yaml` 新增 `http.allowlist: [CIDR 或单个地址, ...]`。不写或为空就是关闭，行为与现在完全相同；有不合法的条目时拒绝启动，报错指出是哪一条。<br>2. 对 TCP 监听上的每个请求生效（接口、网页文件、事件流、登录），在一切处理之前检查：先于认证、限速和读请求体。不在名单里的请求得到一个最简单的 403，不带任何说明；不写数据库，被拒次数在日志里定时汇总一条（和锁定、限速的汇总一样），洪水写不满日志和事件表。<br>3. 检查的是 C3 的来源地址：没配 `trusted_proxies` 时是 TCP 对端，配了时是经可信代理得到的客户端地址。文档写清楚：面板前面有代理或隧道（例如 frp）时，代理必须写进 `trusted_proxies` 并带上真实的客户端地址，否则所有访问者看起来都是代理的地址。<br>4. 本机套接字（`run/hearth.sock`）永远不受白名单约束：名单写错把自己挡在外面时，所有者总能在宿主机上用命令行恢复。<br>5. 防止把自己锁在外面：名单非空时，启动日志以 INFO 记一行生效的名单。不提供网页上的编辑入口，只能改配置文件。改名单后重启面板生效（配置文件目前没有热加载）。<br>6. 部署指南加一小节说明。 |

### 3.4 不在本次范围，但要写清楚的残余风险

| 风险 | 说明 | 后续 |
|---|---|---|
| 被托管的服务和面板是同一个系统用户 | 托管的服务本身如果有漏洞被攻破（例如 QQ 机器人被远程执行代码），攻击者就拥有这个系统用户：能改面板数据库，也能用 `docker` 组的权限做到等同 root。这不是面板的权限能挡住的 | 下一份规格：让托管进程跑在独立的沙箱里（systemd 临时服务 + `NoNewPrivileges`、`ProtectHome`、`InaccessiblePaths=<运行目录>` 等），面板仍能接管和监督它们。需要先做原型，验证面板重启后仍能接管 |
| 面板需要访问 `docker.sock` | 能访问它就等同 root。面板只用了一小组只读和启停接口，但这个能力在运行面板的系统用户手里 | 文档写明；沙箱规格里一并考虑通过受限代理访问 Docker |

这两条写进部署指南的"安全须知"一节：只写事实和建议（例如"不要让面板的系统用户加入 sudo 组"），不涉及项目外设施的操作步骤。

## 4. 验收标准

- [ ] A1：单个地址每秒 50 次登录，超出部分返回 429。模拟 200 个地址同时登录，CPU 占用不超过设定的并发上限所对应的核数；期间管理员用正确口令登录成功。
- [ ] A2：600 个未认证请求同时进行时，已登录的请求仍然正常返回。
- [ ] A3：同一主体开第 9 条事件流返回 429；全局第 65 条返回 429；断开后名额释放。
- [ ] A4：用 10 万个不同来源地址打登录接口，限速和锁定表的条目数不超过上限，进程内存不超过软上限。
- [ ] A5：用测试夹具模拟磁盘空间不足：资源历史停止写入，发出 `critical` 告警；写库失败时面板不退出。
- [ ] A6：每个后台循环注入一次 panic：面板不退出，该循环恢复运行，日志里有记录。
- [ ] A7：`go version` ≥ 1.27.4；`make check` 包含 govulncheck 并通过。
- [ ] B1：只读令牌和 AI 代理读到的服务定义、诊断、导出、审计、事件中，`env` 的值和命令里的密钥参数都是 `<redacted>`；人看到原值。
- [ ] B2：令牌和 AI 修改通知渠道、路由或 `public_url`，返回 `forbidden_zone`。健康检查的响应内容不会出现在任何接口里。
- [ ] B3：`locked` 档下，用修改定义的方式解除接入通道标记、修改 `systemd.unit`，对令牌、AI 和人都返回 403。
- [ ] B4：资源范围受限的令牌查范围外的任务返回 404，事件流里收不到范围外的事件。
- [ ] B5：`alerts:ack` 的主体创建全局静默或超过 24 小时的静默，被拒绝。
- [ ] B6：`hearth admin init` 不再生成管理员模板令牌；生成的命令行令牌 90 天后过期。
- [ ] B7：把运行目录改成 0755、数据库改成 0644 后重启，权限被自动收紧，并有日志。
- [ ] B8：给出可行性结论；如果实现了，本机托管进程伪造的 `X-Forwarded-For` 被忽略。
- [ ] C1：只配证书文件即可用 HTTPS 访问；替换证书文件后，无需重启即生效。ACME 用测试 CA（如 pebble）或模拟器验证申请与续期流程。安全响应头在没有代理时也存在。
- [ ] C2：监听 `0.0.0.0` 且没有 TLS 时拒绝启动；写了 `allow_plain_public: true` 才能启动。
- [ ] C3：没有 `trusted_proxies` 时，伪造的 `X-Forwarded-For` 被忽略，限速按对端地址生效。
- [ ] C5：不写 `http.allowlist` 时行为不变。写了之后，名单外的地址访问接口、网页文件、事件流和登录都得到不带说明的 403，名单内的照常；经可信代理时按 `X-Forwarded-For` 里的客户端地址判断，伪造的 `X-Forwarded-For` 在没有可信代理时不起作用；本机套接字不受影响；不合法的条目拒绝启动；被拒的请求不写数据库，日志里只有定时汇总；启动日志里有生效的名单。
- [ ] 文档：部署指南新增"安全须知"，AI 接入指南说明敏感值会被脱敏；都不提项目外设施的操作。
- [ ] `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

## 5. 实施顺序

1. **第一批**：A1、A2、A3、A7、B1、B2。这几项是公网可达或直接泄露数据的。
2. **第二批**：A4、A5、A6、B3–B8。
3. **第三批**：C1–C5（部署形态兼容）。

每批单独部署。

## 6. 未决问题

| # | 问题 | 建议 |
|---|---|---|
| 1 | 通知渠道和面板地址改为只有人能改（B2），AI 运维以后不能再调整通知路由 | 同意。通知去哪里，等于数据流向哪里，应该由人决定 |
| 2 | 托管进程沙箱化（3.3）是否紧接着做 | 本规格完成后立刻立项，先做原型 |

## 验收记录

### 第一批（A1、A2、A3、A7、B1、B2）

**实现与验收**（实现者：Claude 子代理，2026-12-04；上线由架构师安排。状态保持"已批准"，全部批次完成后再改）：

| 项 | 提交 | 验收 |
|---|---|---|
| A7 | 967bcd9 | `go.mod` 要求 1.27.4，`go version` 为 go1.27.4（`GOTOOLCHAIN=auto` 取得）；`make check` 新增 `vulncheck`，结果 "No vulnerabilities found" |
| A1–A3 | 638f3fc、b68687c、66a7690、5f7ffa9 | `internal/auth`：`TestLoginGatePerSource`、`TestLoginGateBurstThenRate`、`TestLoginGateGlobal`、`TestLoginGateConcurrency`、`TestLoginGateUnknownUser`、`TestLoginGateBounded`；`internal/api`：`TestLoginLimitsPerSource`、`TestLoginLimitsFlood`、`TestUnauthenticatedBound`、`TestUnauthenticatedBodyDeadline`、`TestStaticNotCounted`、`TestStreamLimits`；`internal/config`：默认值和非法值 |
| B1 | 85accd0 | `TestDefinitionSecrets`（只读令牌、AI 观察员会话、只读角色的人，读服务、列表、任务、审计、诊断、概览、事件流；人看原值；令牌改标题后原样提交成功、密钥不变；改 `env` 返回 `forbidden_zone`），`redact.TestArgs` |
| B2 | 6726277 | `TestNotifyIsHumanOnly`、`TestAlertEndpointsPermissions`、`probe.TestChecksDoNotReturnContent`、`registry.TestValidator`（链接） |

临时实例（`bin/hearth`，`HEARTH_HOME=/tmp/hearth-0013-*`，随机回环端口，Docker 和 systemd 来源关闭，不托管任何服务，`trusted_proxies: [127.0.0.1/32]` 以便用 `X-Forwarded-For` 模拟多个地址；生产 argon2 参数；4 核机器，口令校验并发上限 2）：

- A1 单个地址 1 秒内 50 次登录：错误口令 4 次被校验（401），第 5 次锁定，其余 46 次 429；正确口令 12 次成功（突发 10 加 1.2 秒内补充的 2 次），38 次 429。
- A1 200 个地址同时撞库 5.9 秒（每个地址约每秒 5 次，共 5711 个请求，约 970 次/秒）：口令校验 40 次（6.8 次/秒），其余 5671 次 429；面板 CPU 平均 0.42 核（上限 2 核），RSS 约 90 MiB。期间主人从登录过的地址登录 5 次全部成功，每次约 33 ms。
- A2 同时打开 600 个未认证请求（登录请求，请求体不发完）：32 个占着名额，其余 568 个和随后的一个探测请求被拒（日志汇总 `count=569 limit=32`）；期间已登录会话 40 次请求全部 200（`GET /units` 中位数 0.26 ms，最大 0.53 ms）；关闭后未认证请求恢复 200。面板 CPU 0.04 核。
- A2 补充（每地址上限、读超时，见下方出入）：同一地址开 40 个慢速连接，只有 4 个占到名额，36 个立即 429；期间另一个地址登录成功。50 个地址开 100 个慢速连接，32 个占满全局名额，68 个立即 503，新地址登录 503；登录成功过的地址同时登录成功（31–52 ms）。占着名额的慢连接约 5 秒后被断开（400），之后新地址登录 200。日志汇总两行：`too many in progress count=69 limit=32`、`too many from one address count=36 limit=4`；没有 ERROR 行。
- 网页文件不计入未认证上限（协调者第二次补充）：某地址的 4 个接口名额全被慢速请求占着时，从同一地址并行 20 个网页文件 GET（`index.html`、它引用的资源文件、SPA 路由）全部 200；同时 20 个接口请求全部 429；同一地址再发 30 个慢速接口请求，4 个占到名额，26 个 429。
- A3 同一令牌第 9 条事件流 429，关掉一条后再开 200；8 个令牌共 64 条后，第 9 个令牌的第 1 条（全局第 65 条）429；全部关闭后新开 200。日志跟随和事件流共用名额（测试验证）。
- `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过（补上每地址上限之后、网页文件豁免之后又各依次运行了三次，都通过）。

**和规格的出入：**

- A1 全局限速：登录成功过的地址（内存里，最多 1024 个）不占全局的"每秒 10 次"，只受按地址限速和并发上限约束。否则 200 个地址撞库时主人登录成功的概率约 2.5%，做不到验收项"期间管理员用正确口令登录成功"。面板重启后这份名单清空。
- A1 被限速的尝试不写审计和事件（和锁定期间一样），只在日志里每 30 秒记一条次数；也不算登录失败次数。全局限速是令牌桶，突发与速率相同（10）。
- A2 每地址上限和读超时（第一批验收后协调者要求补上，规格未写）：只有全局 32 个名额时，一个攻击者用 32 个慢速连接就能让所有新登录收到 503。现在每个地址最多占 4 个（`http.limits.unauthenticated_per_address`，超出立即 429）；登录成功过的地址（A1 的同一份名单）不占全局名额，只受每地址上限约束；未认证请求的请求体要在 5 秒内发完（`http.limits.unauthenticated_read_timeout`），请求头时限默认从 10 秒改为 5 秒（`http.read_header_timeout`）；被拒的请求立即应答并关闭连接，不再等请求体。不带请求体的网页文件请求（`/api` 以外路径的 GET/HEAD，包括 `index.html` 和 SPA 回退）两个上限都不计：浏览器首次打开页面时并行加载多个文件，按地址 4 个的上限会让其中一些收到 429、页面不完整；这些文件从内存直接返回，慢速发送请求头由 5 秒的请求头时限约束。被截断或超时的请求体返回 400 `invalid_argument`，不再记成 500 内部错误（以前每个这样的请求写一条 ERROR 日志）。
- A2 判断"带有效凭证"需要先校验凭证：凭证校验移到了最外层，对所有路径（接口和网页文件）做一次，无效的凭证按未认证计。被拒的未认证请求写一条 503 后立即释放名额；Go 的服务端在回 503 前会尝试读完对方没发完的请求体，所以慢速客户端要等读超时才看到 503，名额不受影响。
- B1 范围按"持有 `units:exec`"判断，所以网页上只读角色的人也看到 `<redacted>`。清理函数作用于这类主体的每个 JSON 响应和事件流，而不是逐个接口改；systemd 单元的 `exec_start` 属性（观察到的命令行）一并清理。没有"导出"接口，`env_file` 只有路径，内容不经任何接口返回。为了不破坏"读出来、改一个字段、整份提交"，提交里的 `<redacted>` 和清理后不变的命令代表当前值。
- B2 测试渠道（`POST /notify/channels/{name}/test`）也归 `notify:manage`：它属于通知设置，`alerts:rules` 只管告警规则（和手册开关）。`notify:manage` 是禁区，MCP 工具表里不再生成这三个工具。渠道地址只接受 http/https 原来就有校验，本批补了测试。接入通道检查返回的代理名只接受像代理名的字符串（其余记为 `?`），最多列 20 个。

**上线时要做的：**

- 不需要配置改动：`http.limits` 不写就是规格里的默认值。需要放宽时见部署指南。
- 所有者会注意到的变化：请求头的时限默认 5 秒（原 10 秒）；按"管理员"模板或带 `alerts:rules` 建的令牌不能再改通知渠道、路由和面板地址，也不能测试渠道（`forbidden_zone`），只能在网页上改；令牌、AI 和只读角色读到的环境变量值和命令里的密钥参数是 `<redacted>`；同一地址 1 秒内连续登录超过 10 次会收到 429。
- 按地址的限速和锁定以面板看到的来源地址为准。面板前面有代理却没配 `http.trusted_proxies` 时，所有人共用代理的地址：大家合起来每秒 2 次口令校验，主人登录成功过一次后全局限速对这个地址不再生效（并发上限仍在）。这一点在第三批（C3、C4）的文档里写清楚。
- 未认证请求：单个地址最多占 4 个名额；要占满全局 32 个需要至少 8 个地址，而且每个连接 5 秒后就被断开。占满时，没登录成功过的新地址会收到 503，登录成功过的地址和已经登录的会话不受影响。面板前面有代理却没配 `http.trusted_proxies` 时，所有人共用一个地址，未登录的接口请求（包括登录）合起来同时只能有 4 个；网页文件不受影响。

### 第二批（A4、A5、A6、B3–B8）

**实现与验收**（实现者：Claude 子代理，2026-12-04；上线由架构师安排。状态保持"已批准"，第三批完成后再改）：

| 项 | 提交 | 验收 |
|---|---|---|
| A6 | 3c9b62f | `app.TestLoopsSurvivePanics`：用监督者的 `Fault` 钩子给每个循环的第一次运行注入 panic（事件落库、磁盘守卫、资源采样、准入与登录汇总日志、保留期清理、主机采样、实时采样、审批过期、告警、接入通道检查、发现及各来源、定义目录监听、调和器及各来源的监听、systemd 两条总线的监听与信号分发、开机会话、健康检查、进程日志轮转，测试列出的 23 个，另外 Docker 来源的监听和发现等运行过的循环也都被注入并要求重跑），面板不退出，每个循环都再次运行、日志里各有一条带调用栈的记录，之后进程服务照常运行和报告健康、systemd 单元的状态变化照常收到、新写的定义文件被接管、任务的事件照常落库、实时采样照常发出；`core.TestRunLoopRecovers`（真实的运行时 panic，退避加倍、封顶）、`TestRunLoopFault`、`TestGuard` |
| A4 | b8c02bf | `auth.TestLoginTablesBounded100k`（10 万个地址：按地址令牌桶 10000、登录成功过的地址 1024、失败记录 10000，最近的条目还在，丢弃数按表报告一次）、`api.TestRateLimiterBounded`、`jobs.TestPlansBounded`、`bounded.TestMapBound`、`TestMapMany`、`app.TestSetMemoryLimit`（默认 256 MiB、可配置、`GOMEMLIMIT` 优先）、`config.TestDefaults`、`TestInvalid` |
| A5 | e0aa473 | `diskguard.TestLevel`、`TestGuardTransitions`、`TestFixtureStatfs`；`app.TestDataDiskLow`（可用 600 MiB：资源历史不写、`data_disk_low` 以 `critical` 触发；可用 10 GiB：照写、不告警）；`api.TestCriticalDiskAudit`（可用 100 MiB：成功的演练不进审计，失败和真正的变更照记）；`app.TestWriteFailuresKeepPanelUp`（数据库拒绝一切写入 2.5 秒：面板不退出、服务照常运行、任务被拒；恢复后任务成功）；`boot.TestDetectSurvivesWriteFailures` |
| B7 | b6f30b0、c6e89f3 | `fsutil.TestTighten`（去掉组和其他人的权限，可执行的保留执行位，不跟随符号链接，不动别人的文件）；`app.TestRuntimePermissionsTightened`（运行目录 0755、数据库 0644、定义和日志放宽后重启：收紧为 0700 / 0600，日志逐条记录；`frp/` 和符号链接指向的外部文件不变；被托管的进程照常运行） |
| B3 | 91f9b89 | `api.TestAccessPathLockedSpecEdits`（`locked`：管理员会话、带 `access_path:close` 的令牌、AI 代理改 `systemd.unit`、`enabled`、去掉标记都返回 403 `access_path_locked`，`details.fields` 列出字段，演练给出同样的拒绝；网页的做法——读出单元、改标题、整份提交——成功，令牌改链接成功；另建一个管理 `frpc.service` 的普通单元返回 422 `duplicate`）、`core.TestAccessPathSpecChanges`；原有的 `TestAccessPathLocked`、`Confirm`、`Off` 不变 |
| B4 | 739dd59 | `api.TestScopedJobsAndEvents`（只覆盖一个服务的令牌：查另一个服务的任务 404、自己的 200；实时和用 `Last-Event-ID` 补发的事件流里没有另一个服务的事件、没有不属于任何服务的事件，有自己服务的事件和任务事件；只读全部的令牌照常看到这些） |
| B5 | 3d6d7bb、f0bb634 | `api.TestSilenceLimits`（带 `alerts:rules` 的令牌、AI 代理、操作员：一个服务、服务加规则 24 小时、一条主机告警、一个来源的不可用告警都 201；整条 `unit_down`、按严重程度、两个服务、按来源、25 小时都 403；管理员都可以，包括一周的全局静默）；`TestAlertEndpointsPermissions` 改为静默一个服务并验证整条规则被拒 |
| B6 | eafbfa4 | `cmd/hearth.TestCLIEndToEnd`：`admin init` 不生成 `cli-token`、库里没有任何令牌；`admin init --cli-token` 生成 0600 的令牌，模板 `operate`，89–90 天后过期；之后的命令行流程（经套接字、经令牌看事件流）照常 |
| B8 | 38a0c56 | 评估后不实现，结论见下方出入；部署指南新增"安全须知" |

临时实例（`bin/hearth`，`HEARTH_HOME=/tmp/hearth-0013b2-*`，随机回环端口，Docker 和 systemd 来源关闭，`policy.access_path: locked`，`trusted_proxies: [127.0.0.1/32]` 以便用 `X-Forwarded-For` 模拟多个地址，`host.statfs_file` 让数据盘只剩 600 MiB）：

- A4 10 万个不同地址各登录一次（8 个并发连接，22.9 秒）：99770 次 429、230 次 401；面板 RSS 从 40 MiB 到 68 MiB（峰值 78 MiB），远低于 256 MiB 的软上限（日志 `soft memory limit set mib=256`）。停止时汇总三行：`login attempts refused ... count=99770`、`in-memory table full ... table=login_rate_sources dropped=90000 limit=10000`、`table=rate_limit dropped=90001 limit=10000`；没有 ERROR 行。之前 2 万个地址的一轮：4.4 秒，RSS 42 → 68 MiB，丢弃 10000 / 10001 条。
- A5 启动即记 `data disk low: resource history is no longer written ... available_mib=600 total_mib=20480`；8 秒后 `GET /alerts` 有 `data_disk_low`，`critical`、`firing`，摘要"数据目录 … 所在磁盘只剩 600.0 MiB（2.9%），面板已停止写入资源历史"。
- B7 停面板，把运行目录改成 0755、数据库和 `config.yaml` 改成 0644、`units.d`、`logs` 改成 0755，再放一个 0755 的 `frp/` 和 0644 的 `frp/frpc.toml`；重启后运行目录、`data`、`units.d`、`logs`、`run` 为 0700，数据库、`config.yaml`、套接字为 0600，`frp/` 和其中的文件不变；日志逐条记录（例如 `path=…/data/ops.db from=-rw-r--r-- to=-rw-------`）并汇总 `count=5`。同一用户的 `hearth status` 经套接字照常可用。
- B6 `hearth admin init` 输出"no CLI token created …"，运行目录里没有 `cli-token`。
- B3 本机通道（本机管理员）把接入通道单元的 `enabled` 从 false 改成 true：403 `access_path_locked`，`details.fields: ["spec.enabled"]`；只改标题：任务排队执行。
- `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

**和规格的出入：**

- A4 有上限的表：登录的按地址令牌桶（10000）、登录成功过的地址（1024）、登录失败记录（10000，以前在锁定窗口内不受限）、通用限速（10000，以前一分钟内涌入的地址不受限）、演练的计划号（10000，以前 10 分钟内不受限）。都按"最久没用"丢弃，日志每张表一条（登录和限速的表随 30 秒一次的登录汇总记，计划号每分钟至多一条）。其余随输入增长的表看过了，由别的上限约束，没有再加：长连接名额（64）、未认证请求的按地址计数（只记进行中的请求）、策略账本（只记带预算或冷却的语句，数量受预算限制）、告警、健康检查、采样等按服务、规则或渠道的表。软内存上限的配置项是 `memory_limit_mib`（整数 MiB，默认 256，至少 64），由 `hearth serve` 设置。
- A5 事件没有"调试级"，所以低于低水位时只停写资源历史（`host_minutes`），事件照写。审计平时只记变更类请求，没有"成功的读"；低于 256 MiB 时不记的是成功的演练（`dry_run`）。阈值按规格写死，不做配置。新告警规则叫 `data_disk_low`（数据盘空间不足，`critical`，没有参数），读面板自己的磁盘守卫；没有复用 `disk_usage`，因为那条按使用率、可被所有者调高或关掉，而这条表示面板已经在丢数据。"写库失败不退出"：运行中的写入原本都只记日志（事件落库失败改为每分钟汇总一条丢失条数）；启动时写开机会话、清空上次开机的意图（失败时新开机忽略库里的意图）、标记被中断的任务、迁移的审计，以前失败会让面板起不来，现在只记日志。打开数据库和结构迁移失败仍然起不来。
- A6 范围：长期运行的循环都经 `core.RunLoop`；一次性的工作不重启，只恢复：发送一条通知（`core.Guard`，丢这条通知）、任务的一个步骤（记为失败）。没有包的：进程服务每个实例的等待退出和接管后的轮询（一次性的，panic 时可能持着单元的锁，重跑没有意义）、事件流和 MCP 的每连接转发（HTTP 处理器原本就有恢复）。GPU 读取循环（`host.gpu`、`host.gpu.apps`）同样经 `GoLoop` 启动，但测试夹具里没有 GPU，它们不运行，没有被注入。注入点在每次运行的开头（由监督者调用），不是循环体中间；循环体中途 panic 的重跑安全靠代码保证：子任务用自己的 context 在退出时取消并等待，订阅只在正常结束时关闭，告警的初始化只做一次，调用方等待的操作在 panic 时也会放行。
- B3 规格写的是 `locked`。实现成"这类修改算关闭"，所以三个档位一致：`locked` 对所有人 403，`confirm` 和停止一样需要管理员或 `access_path:close`，`off` 按普通权限。冻结的字段：`spec.access_path`（不能改成 false）、`spec.enabled`、`spec.provider`，以及来源自己的一节（`spec.systemd`、`spec.docker`、`spec.process` 整节）。标题、分组、标签、`protected`、链接、健康检查、依赖、`notify`、`auto_repair`、`access_check` 都可以改。`systemd.unit`、`docker.container` 本来就"创建后不可改"（400 `immutable_field`），对接入通道单元改为先由档位回答（403），档位放行时仍是 400。另外加了规格没写的一条：接入通道单元管理的对象不能再被另一个单元管理（校验器 422 `duplicate`，只对能发现对象的来源），否则另建一个普通单元就能把同一个 frpc 停掉。
- B4 范围受限的主体除了收不到不属于任何服务的事件，仍能收到自己能看到的任务的 `job.*` 事件（这类事件没有 `unit` 字段，按事件里的 `targets` 判断），否则它自己提交的任务的进度也收不到。补发（`Last-Event-ID`）以前完全不按范围过滤，一并修正。判断"受限"：不是人或系统，且没有一条对全部资源授予 `units:read` 的语句（或有拒绝 `units:read` 的语句）。
- B5 "一个告警"按网页告警详情页的做法定义：一条不按服务的规则（主机、磁盘、管理器、开机类），可再带一个来源；`unit_*` 和 `access_path_degraded` 单独一条规则等于所有服务，算全局。"只有人能做"：令牌和 AI 即使持有 `alerts:rules` 也不能做全局或超过 24 小时的静默；人要持有 `alerts:rules`（管理员），操作员只能做小范围的。
- B6 默认不生成任何令牌；需要时 `--cli-token`，生成的是"运维"模板（`operate`）、90 天过期的令牌，不再是管理员模板。`--no-cli-token` 仍接受，不起作用。
- B7 只动面板自己的路径：运行目录本身（不递归），`config.yaml`、`secrets.yaml`、`notify.yaml`、`cli-token`，以及 `units.d`、`groups.d`、`alerts.d`、`data`、`logs`、`run`（递归）。`frp/`、`frp-panel/`、备份文件、二进制不在范围内，运行目录 0700 已经挡住其他用户。"收紧"是去掉组和其他人的权限位，所以可执行文件是 0700 而不是 0600。只动属于面板用户的文件，不跟随符号链接。
- B8 评估后不实现：在这台机器上，从 `/proc/net/tcp` 和各进程的 `/proc/<pid>/fd` 找到本机连接的对端进程一次约 18 毫秒（367 个进程，其中 251 个属于其他用户、无权读取）。不做的理由：被托管的服务和面板是同一个系统用户，被攻破时它本来就能经本机套接字成为本机管理员、直接改数据库，伪造来源地址不会多给它什么；Docker 容器的进程属于 root，识别不了；面板前面的代理本身常常是托管的接入通道单元（例如 frpc），按规格原样实现会把所有访问者都当成 `127.0.0.1`，按地址的限速就失效了。残余风险写进部署指南"安全须知"，留给托管进程沙箱化的后续规格。
- 过程：B5 的提交单独没有通过 `TestAlertEndpointsPermissions`（它用 `alerts:ack` 静默整条规则），由 f0bb634 改测试；B7 第一版在打开数据库之后才收紧，数据库自己的权限被打开数据库时悄悄改掉、没有日志，由 c6e89f3 改成先收紧。

**上线时要做的：**

- 不需要配置改动。新的配置项只有 `memory_limit_mib`（默认 256），不写即可。
- **首次启动会收紧 `~/Hearth` 的权限**：运行目录 0750 → 0700；`config.yaml`、`notify.yaml`、数据库（含 `-wal`、`-shm`）、`units.d`、`groups.d`、`alerts.d`、`logs`、`run` 里 0640 的文件 → 0600、0750 的目录 → 0700，每一项一行 `file permissions tightened` 日志，最后一行汇总。`frp/`、`frp-panel/`、`*.bak-*` 备份和二进制不动；frpc 以同一用户运行，读自己的配置不受影响；被托管服务已打开的日志文件不受影响；套接字照旧 0600、同一用户可用。
- 启动日志多一行 `soft memory limit set mib=256`。数据盘目前可用 39.9 GiB（17%），不会触发 `data_disk_low`；告警规则列表里多出这条规则（默认启用）。
- 所有者会注意到的变化：`frpc`、`frpc-panel` 在网页上改开机自启、改 systemd 设置或去掉接入通道标记会得到 403（`access_path_locked`），改标题等照常；AI 只能静默一个服务或一条告警、最长 24 小时，网页上的管理员不受影响；`hearth admin init` 不再生成令牌（不影响已有部署）；只覆盖部分服务的令牌和代理查不到范围外的任务、收不到不属于服务的事件（`claude-local` 是"AI 运维"模板，覆盖全部服务，不受影响）。

### 第三批（C1–C5）

**实现与验收**（实现者：Claude 子代理，2026-12-04；上线由架构师安排。C5 是所有者当天提出的新增项，先以 b2c2800 写进第 3.3 节和第 4 节再实现。状态保持"已批准"，由架构师决定何时改为"已完成"）：

| 项 | 提交 | 验收 |
|---|---|---|
| C1 | ae985f7、d777bca | `tlscert.TestFilesReload`（替换证书文件后不重启即换用新证书，有 `tls certificate reloaded` 日志；文件坏了继续用旧证书、只警告一次，修好后再换；只协商 HTTP/1.1，拒绝 TLS 1.1）、`TestLoadFilesRefusesBadFiles`、`TestACMEObtainRenewCache`（模拟 CA `tlscert/acmetest`：经面板自己的监听真正做 TLS-ALPN-01 验证；验证失败时退避重试、不出证书；签发后缓存 0700/0600；证书过了寿命的三分之二即续期，新证书生效；重启后用缓存、不再找 CA；换了域名不用旧缓存）；`app.TestOwnHTTPSFromFiles`（真实监听：HTTPS、HSTS、安全响应头、Cookie 带 `Secure`、网页的 CSP、明文请求 400、换证书不重启）、`TestOwnHTTPSFromACME`（`hearth` 的配置经模拟 CA 拿到证书，`acme/` 0700、三个文件 0600）、`TestBadCertificateRefusesStart`、`TestHandshakeErrorsSummarized`；`api.TestSecurityHeaders`；`config.TestInvalid` / `TestListenTLSAndAllowlist` |
| C2 | a466cf0 | `config.TestInvalid`（`0.0.0.0`、`:7778`、内网地址、主机名，无 TLS 都拒绝）、`TestListenTLSAndAllowlist`（回环、`localhost`、`[::1]`、有 TLS、写了 `allow_plain_public` 都能加载；`HEARTH_LISTEN` 同样检查，报错说明两种做法） |
| C3 | 7b52201 | `api.TestClientAddress`（12 种组合：没有可信代理时伪造的头无效；不在名单里的对端无效；从右往左取第一个非可信代理；多行头；不合法的一跳退回对端；IPv6、映射地址）、`TestLoginLimitsByPeer`（没有可信代理或对端不是可信代理时，每次换一个伪造的 `X-Forwarded-For` 也只有突发的 10 次被校验）；原有的 `TestClientIPAndTrustedProxies` |
| C4 | a8b1209 | 部署指南"远程访问"改为三种形态并列（表格列出每种形态的配置项），加"来源地址白名单"一小节和"面板自己的防护"；删去 nginx 样例和指向证书工具、代理配置的步骤；指南不链接规格和架构文档（`grep` 检查过） |
| C5 | 7deb47e | `api.TestAllowlist`（没有可信代理时：接口、网页文件、SPA 路由、登录、带令牌的请求，带不带伪造的头都是空的 403；200 次被拒的登录不增加审计和事件，也没有逐条的请求日志；本机套接字照常；启动日志有名单和"只监听本机又没有可信代理"的警告。有可信代理时：转来的允许地址（含 IPv6、多跳）照常，事件流 200；名单外、没有头、不合法的头 403）、`TestAllowlistSummary`（1000 次拒绝只在汇总时写一行，`count=1000`，列 5 个地址；没有拒绝时不写）；`config.TestInvalid`（`office`、带作用域的地址拒绝启动） |

临时实例（`bin/hearth`，`HEARTH_HOME=/tmp/hearth-0013b3-*`，回环端口 7841–7844，Docker 和 systemd 来源关闭，不托管服务；结束后按记录的 pid 停掉、删除目录）：

- **和线上相同的配置**（`listen: 127.0.0.1:7841`、`trusted_proxies: ["127.0.0.1/32"]`、`secure_cookies: true`，没有 `tls`）：照常启动，C2 不触发，没有 ERROR、没有和白名单或 TLS 有关的日志。网页文件和接口都带新的安全响应头和 HSTS；接口的 CSP 是 `default-src 'none'; frame-ancestors 'none'`，网页文件的 CSP 不变。带 `X-Forwarded-For: 198.51.100.7` 登录 200，Cookie 带 `Secure`，请求日志里 `client=198.51.100.7`；同一会话的事件流 200（`text/event-stream`）。`198.51.100.8` 错 5 次后被锁（429），`198.51.100.9` 照常登录。本机套接字的 `hearth status` 可用。经 SSH 端口转发在浏览器里打开：登录、总览、资源、审计页面正常，事件流 200，控制台没有 CSP 报错。
- **C2**：`listen: 0.0.0.0:7842` 没有 TLS：`hearth serve` 退出码 1，报错原文说明原因和 `tls.cert_file` / `http.allow_plain_public` 两种做法；加 `allow_plain_public: true` 后启动（`addr=[::]:7842`），几秒后停掉。
- **C1 证书文件**（openssl 生成的自签证书）：`http.addr` 写成 `https://127.0.0.1:7843`；`healthz` 200 带 HSTS；登录的两个 Cookie 带 `Secure`；`curl --http2` 协商到 HTTP/1.1；明文请求打到 HTTPS 端口得到 400；用 `mv` 换上序号不同的证书 1.2 秒后，`openssl s_client` 看到新序号（1001 → 1FFF），进程没有重启，日志 `tls certificate reloaded`。30 次 TLS 1.1 握手和明文请求只留下一行 `tls handshakes failed count=1`（之后的计入下一分钟的汇总）。
- **C5**：名单里有 `office` 时拒绝启动（`http.allowlist: "office" is neither an address nor a CIDR`）。`allowlist: [203.0.113.0/24]`、`trusted_proxies: [127.0.0.1/32]`：启动日志 `http.allowlist is on ... allowlist=203.0.113.0/24`；`X-Forwarded-For: 203.0.113.5` 访问 `/`、`healthz` 200，`/units` 401（放行后由认证回答）；`198.51.100.1` 和不带头的请求都是 0 字节的 403。300 次名单外的登录后，请求日志只有允许的 3 行；一分钟后一行汇总 `requests refused: client address not in http.allowlist count=306 addresses=198.51.100.1,127.0.0.1,198.51.100.77`。同一时间经套接字 `hearth status` 正常，经 TCP 的 `healthz` 403。
- ACME 没有在临时实例上联系任何 CA（不碰 Let's Encrypt 正式环境，也没有下载 pebble）；申请、续期、缓存和失败重试由上面的模拟 CA 测试验证，模拟 CA 真正连到面板的监听做 TLS-ALPN-01 检查，但不校验 JWS 签名。
- `make check TESTFLAGS="-race -count=1"` 依次运行三次都通过。

**和规格的出入：**

- C1 没有用 `autocert`：它依赖 `golang.org/x/net`，属于新的第三方依赖（需要 ADR）。改为直接用 `golang.org/x/crypto/acme`（已允许）写了一个小的管理器 `internal/tlscert`，只支持 TLS-ALPN-01（不需要 80 端口，但 CA 要能连到域名的 443 端口并直接到达面板）。证书缓存在 `HEARTH_HOME/acme/`（B7 的收紧范围也加上了它）。新增配置项 `tls.acme.directory_url`（默认 Let's Encrypt；只接受 https，或指向回环地址的 http，供本机测试 CA 用）。`tls.cert_file` 和 `tls.acme` 不能同时写；证书路径必须是绝对路径。
- C1 证书文件的"变化时自动重新加载"是握手时按需检查（至多每秒一次，比较修改时间、大小、inode，跟随符号链接），不另开监听文件的循环；文件读不了时继续用旧证书。
- C1 只用 HTTP/1.1，不开 HTTP/2：A2 的未认证请求上限和读超时是按连接设计的，HTTP/2 一条连接上多路复用会改变它们的含义。代价是直接对外时浏览器对同一主机最多 6 条连接（和现在经 SSH 隧道一样）。
- C1 HSTS：除了面板自己启用 TLS，配置了 `http.secure_cookies`（即声明浏览器只经 HTTPS 访问）时也发 HSTS（`max-age=31536000`，不带 `includeSubDomains`），这样经代理时不再依赖代理加这个头；浏览器在明文 HTTP 下忽略它。安全响应头在原有的网页文件四项之外，加了 `Cross-Origin-Opener-Policy`、`Cross-Origin-Resource-Policy`，接口的响应另加只允许空内容的 CSP 和 `Cache-Control: no-store`（处理器自己设的值优先，例如事件流）。
- C1 握手失败（扫描器、明文请求打到 HTTPS 端口、TLS 版本太低）不逐条记日志：第一条记下，之后每分钟至多一条带次数的汇总；最后一分钟的次数在没有新的失败时不会补记。
- C2 回环地址指 `127.0.0.0/8`、`::1`（含映射形式）和 `localhost`；其它主机名一律按非回环处理，不做解析。
- C3 原来已经按规格实现（第一批），本批只补测试。
- C4 删除了 `deploy/nginx/ops-panel.conf.example`（项目外设施的维护样例），README 和架构文档的目录说明随之修改。`deploy/frp/` 的两个样例保留（接入通道的例子在用），部署指南不再引用它们；是否删除请架构师决定。
- 过程：第一轮 `make check` 的第二次运行里，第一批的 `api.TestUnauthenticatedBound` 失败（"5th request without credentials: 200"）。在本批开始前的 6580871 上单独跑 40 次也失败 4 次，是原有的不稳定：慢速请求经 `http.Client` 的管道发出，不能保证在测试的时间窗内占到名额，加上默认 5 秒的请求体时限在负载高时会把它们断开。b4405bf 改为在原始连接上写出请求行、请求头和半截请求体，这个测试的时限放宽到 1 分钟；修改后准入相关的三个测试各跑 40 次都通过，三次 `make check` 从头重新计。
- C5 被拒的请求连安全响应头也不加，响应只有状态行、`Content-Length: 0` 和 `Connection: close`。汇总并入原来每分钟一次的准入汇总（`api.admission_log` 循环），不新增循环。启动时除了以 INFO 记名单，面板只监听回环地址又没有可信代理时再记一条警告。白名单在 TLS 握手之后检查：直接对外时名单外的地址仍能完成握手。

**上线时要做的：**

- 不需要配置改动：线上 `listen: 127.0.0.1:7778` 是回环地址，C2 不触发；没有 `tls` 和 `allowlist` 时这两部分不生效；`trusted_proxies: ["127.0.0.1/32"]` 下来源地址的算法没变（临时实例已按线上配置验证）。
- 所有者会注意到的变化：每个响应多了几个安全响应头（`Cross-Origin-Opener-Policy`、`Cross-Origin-Resource-Policy`，接口另有 `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'` 和 `Cache-Control: no-store`）；线上如果写了 `secure_cookies: true`，面板自己也发 HSTS（和代理加的同值，浏览器只取一个）。启动日志的 `http listening` 多一个字段 `tls=false`。没有新的日志行、没有新的告警。
- 以后要直接对外时按部署指南"远程访问"的第一种形态写 `tls`；改用证书或白名单都要重启面板（被托管的服务不受影响）。
