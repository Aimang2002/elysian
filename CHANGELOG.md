# 变更日志

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/)，版本号遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## 未发布

### 变更

- 资源页的曲线图底下不再写时间标签，时间看悬停提示；窗口右端是最新的点，每来一个点往左跳一格（中间试过刻度固定、右侧留空的走法，已撤回）。服务详情的图不变。
- 演示面板的假主机每 0.25 秒更新一次计数（原来 5 秒），「实时」范围在演示面板上不再断成小点。

### 变更（SPEC-0024：温度仪表盘）

- 资源页的温度从文字表改成一排仪表盘：CPU、主板、固态盘、显卡等各一个，外圈标出硬件自带的偏高线和危险线（显卡用 `gpu_overheat` 的线），到线变黄、变红；弧上刻痕是近 24 小时最高。滚到这里时和磁盘柱一样从 0 跳到当前值。电源挪到卡片底部一行。
- 接口：`GET /host` 的 `temperatures` 每个 hwmon 设备一条，新增 `id`、`device`、`model`、`warning_celsius`、`critical_celsius`；同名多设备（例如两块 nvme）拆开，曲线键变成 `temp{nvme/nvme0}`，旧的 `temp{nvme}` 不再更新。显卡的 hwmon 不再进温度列表。
- 演示：`fake-host ctl temp <传感器> <温度>|auto` 把一个传感器固定在某个温度；没固定的温度会小幅波动。

### 变更（SPEC-0022 补充：占用排行改用条形）

- 资源页占用排行的内存、显存不再用环，三列都改成名称下面一根按第一名比例画的细条；列标题右边写托管服务占的比例；CPU 不到 1 核时写两位小数。

### 变更（SPEC-0023：磁盘立体柱）

- 资源页的磁盘容量从横条改成立体柱：透明柱是总容量，实心柱是已用，虚线是警告阈值。滚到磁盘卡时百分比从 0 跳到当前值，柱子同步升起，滚走再回来会重播；减少动态效果时直接显示最终值。

### 变更（SPEC-0022：三处环形图，一条命令起演示面板）

- 总览状态卡左边加一个细环，各段是读数格的数量；资源页内存卡加一个构成环（已用、缓存、其余可用）；占用排行的内存、显存各加一个环，列表每行前有同色小方块，第五项起归入灰色「其它」。CPU 排行不加环。
- 新增 `make demo`、`make demo-status`、`make demo-stop`（`scripts/demo.sh`）：一条命令起伪造组件、开发实例和演示服务，停止时只按记录的 pid 结束自己起的进程。

### 变更（SPEC-0021：四种轻动效）

- 黄色、红色的状态点缓慢呼吸，正常的不动；进入页面时卡片依次浮现，翻页和筛选不播；资源页的容量条平滑伸缩；顶栏圆印的三个点在实时连接正常时依次轻亮，断开时变暗停下。系统开启「减少动态效果」时全部停用。

### 变更（SPEC-0019：资源数据落库，保留 30 天）

- **重启不再丢资源曲线**：每个服务的 CPU、内存每分钟写进数据库（新表 `unit_minutes`），启动时把最近 24 小时和最近一小时垫回内存。资源页的「1 小时」、服务详情的「15 分钟」「1 小时」、总览和列表的迷你曲线重启后不再是空的：前半段每分钟一个点，之后变密。
- **资源数据保留 30 天**：主机分钟数据从 7 天改为 30 天，新配置项 `retention.metrics`（默认 `30d`，1d 到 400d）。资源页新增「30 天」，服务详情新增「7 天」「30 天」。
- **7 天、30 天更快**：主机每满 10 分钟、1 小时写一条汇总（新表 `host_rollups`），常驻内存，响应预先编码并带 ETag，没变化时回 304；数值按显示精度取整。前端每个范围看过的曲线留在页面里，切回去立即显示；资源页打开时就把 7 天一起加载，温度历史不再单独请求；7 天每 10 分钟、30 天每小时刷新。
- 接口：`GET /host/series` 新增 `range=30d`；`GET /units/{id}/stats` 新增 `range=7d|30d`，`15m`、`1h` 在重启后返回 `minutes_until`。数据库自动迁移，旧配置不用改。

### 变更（SPEC-0016：改名为 Elysian）

- **项目改名为 Elysian**：命令 `hearth` 改为 `elysian`，Go 模块改为 `github.com/Aimang2002/elysian`，环境变量改为 `ELYSIAN_*`，本机套接字改为 `run/elysian.sock`，systemd 服务模板改为 `elysian.service`，哨兵改为 `elysian-sentinel`，界面品牌和 MCP 服务名改为 Elysian / `elysian`。旧名字仍然兼容：`HEARTH_*` 和 `OPS_*` 环境变量照样生效（新名字优先），`run/hearth.sock` 照样能连，`~/.config/hearth-sentinel/` 照样能找到。凭证前缀、数据库文件和服务定义格式不变。升级做法见部署指南。

### 安全

- **Go 工具链升到 1.27.5**：修复 Go 1.27.4 标准库的 4 个已知漏洞（含 GO-2026-7038，`encoding/json` 解码时内存占用过多）。编译需要 Go 1.27.5 及以上。

### 变更（SPEC-0015：系统级服务按面板运行账户的系统权限操作）

- **系统级 systemd 服务不再写死只读**（ADR-0018，修订 ADR-0015 第 3 条）：面板能不能启动、停止、重启系统级服务、改它的开机自启，等于运行面板的账户能不能做。面板以 root 运行时全部能管；以普通账户运行时问 polkit（`org.freedesktop.systemd1.manage-units`，带单元名和操作；开机自启另问 `manage-unit-files` 和 `reload-daemon`），回答缓存约 1 分钟，polkit 问不到按不允许。不允许的操作不显示按钮，能力说明由 `system_scope_read_only` 改为 `system_scope_not_permitted`（参数 `user`），页面写"面板以 <账户> 运行，系统不允许它操作这个服务"。系统总线的方法白名单加上控制方法和 polkit 的 `CheckAuthorization`，仍不调 `Subscribe`。强行请求时由 systemd 拒绝，任务失败，错误是 `forbidden` 并写明账户、操作和单元名。表单里作用域的"系统级（只读）"改为"系统级"。不放 polkit 规则、以普通账户运行的部署行为不变：系统级服务照旧只能看。部署指南新增"管理系统级服务"。

### 安全（SPEC-0014：三处小修）

- **哨兵的地址必填**（I-02）：`elysian sentinel` 不再内置默认的健康地址，`config.yaml` 没有 `url` 时（包括 `--check`）拒绝启动并说明原因；`url` 只接受 `http`/`https` 的绝对地址。样例配置改用占位地址 `https://panel.example.com/api/v1/healthz`。已经写了 `url` 的哨兵不受影响。
- **审批按申请人现在的权限放行**（I-04）：批准审批单时重新读取申请人。申请之后人被删除或停用、令牌被吊销或过期、AI 代理被删除或它的凭证被吊销，单子作废（`invalidated`，原因 `requester_gone`）；申请人的语句被收窄、不再覆盖这次变更需要的权限或目标，作废（`requester_narrowed`）。两种情况都返回 409，任务记为 `rejected`，什么也不执行，审计照其它作废原因记录。AI 会话自己到期不算：会话会续期换新，审批单活得更久。放行的任务以申请人现在的身份执行。升级前已经在等待的审批单同样按这条规则判。
- **组合请求要齐各部分的权限**（I-04）：启动并设为开机自启（`start` + `enable_boot`）除了 `units:control` 还要 `units:stop`，和单独的"设为开机自启"一样；保存定义并重启（`PUT` + `restart=true`）除了 `units:edit` 还要 `units:control`，和单独的重启一样。缺任何一个就整体拒绝（`403 policy_denied`，理由写明缺的权限）；额外的权限要求批准时，整个请求等待批准。人（管理员、操作员）和按"运维""管理员"模板建的令牌都持有这些权限，不受影响；只给了其中一个权限的自定义令牌和代理会被拒绝。
- **带来另一个动作效果的请求同样要齐权限**（SPEC-0014 补充）：新建 `enabled: true` 的服务、`PUT` 改了 `enabled`，另需 `units:stop`（同"设为/取消开机自启"）；新建后会被立即拉起（开机自启且自动修复开，预检 `create_and_start`）、`PUT` 打开自动修复让"该运行却停着"的服务被拉起，另需 `units:control`（同启动）；删除一个活动中、删除前要先停掉的服务，另需 `units:stop`（同停止）。效果按提交时服务的状态算；纳管不算。缺一个就整体拒绝（`403 policy_denied`），要批准就整体等待批准，预算和冷却照单独的动作扣。人和"运维""管理员"模板不受影响；"AI 运维"模板新建会被拉起的服务时，还要占用 `units:control` 那条语句的预算和冷却。

### 安全（SPEC-0013：自身加固，第三批）

- **面板可以自己提供 HTTPS**（C1）：`config.yaml` 新增 `tls.cert_file`、`tls.key_file`（绝对路径的 PEM 文件）：证书文件被替换后，面板在下一次握手时（至多每秒检查一次）换用新证书，不用重启；新文件读不了时继续用旧证书并记一条警告。或者用 `tls.acme: {domains, email}` 向 Let's Encrypt 自动申请和续期（TLS-ALPN-01 验证，CA 会连域名的 443 端口；启用即同意 CA 的服务条款），证书和账号密钥存在运行目录的 `acme/`（0700，文件 0600），到期前 30 天续期；`tls.acme.directory_url` 可以换成别的 CA。TLS 1.2 起，只用 HTTP/1.1。握手失败（扫描器、明文请求打到 HTTPS 端口）不逐条记日志，每分钟至多一条汇总。证书文件有问题时面板不启动。
- **安全响应头总是由面板自己加**（C1）：每个响应（接口和网页文件）都带 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin`、`Cross-Origin-Opener-Policy: same-origin`、`Cross-Origin-Resource-Policy: same-origin`；接口的响应另带 `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'` 和 `Cache-Control: no-store`（网页文件保留原来的 CSP）。启用 TLS 或配置了 `http.secure_cookies` 时，登录 Cookie 带 `Secure`，响应带 `Strict-Transport-Security: max-age=31536000`（浏览器在明文 HTTP 下忽略它）。
- **明文对外监听要明说**（C2）：`listen` 不是回环地址（`127.0.0.0/8`、`::1`、`localhost`）、又没有启用面板自己的 TLS 时，面板拒绝启动，报错说明原因和两种做法。前面确实有自己的 TLS 代理、代理在另一台机器上时，写 `http.allow_plain_public: true`。只监听本机的部署（包括经本机代理或隧道对外的）不受影响。
- **来源地址白名单**（C5，可选，默认关闭）：`config.yaml` 新增 `http.allowlist: [单个地址或 CIDR, ...]`。写了之后，来源地址不在名单里的请求（接口、网页文件、事件流、登录，带不带凭证都一样）在一切处理之前得到一个不带内容的 403 并断开连接：不校验凭证、不限速、不读请求体、不写数据库、不逐条记日志，日志里每分钟一条汇总（次数和至多 5 个地址）。来源地址与限速相同：没有 `http.trusted_proxies` 时是 TCP 对端，有时是可信代理转来的客户端地址。本机套接字不受限制，名单写错时在宿主机上用命令行照常可用。启动日志以 INFO 记下生效的名单；面板只监听本机又没有配置可信代理时，另记一条警告（这时所有访问者看起来都是本机代理的地址）。不提供网页上的编辑入口，改名单后重启面板生效。名单里有不合法的条目时面板不启动。

### 安全（SPEC-0013：自身加固，第二批）

- **内存里的表都有上限**（A4）：按地址的登录限速、登录失败记录、登录成功过的地址、通用限速和演练的计划号，满了丢掉最久没用的条目，日志里每张表一条汇总警告；以前登录失败记录和通用限速表在一分钟内涌入大量地址时会一直增长。新增配置 `memory_limit_mib`（默认 256，至少 64）：面板启动时据此设置 Go 的软内存上限，环境变量 `GOMEMLIMIT` 优先。
- **部署指南新增"安全须知"**：被托管的服务和面板是同一个系统用户（被攻破时能连本机套接字、改数据库，也能伪造本机代理带来的来源地址，B8 评估后不在面板里识别本机进程）、面板访问 Docker 等于 root，以及相应的建议。
- **初始化不再留下管理员令牌**（B6，L-08）：`elysian admin init` 默认不生成任何令牌（本机命令行走套接字，不需要令牌）；加 `--cli-token` 时生成的 `cli-token` 是"运维"模板、90 天后过期，不再是永不过期的管理员令牌。`--no-cli-token` 仍然接受，不再有作用。已经存在的令牌不受影响。
- **静默有边界**（B5，L-05）：只凭 `alerts:ack` 只能静默一个服务或一条告警，最长 24 小时；全局静默、整条按服务的规则、按严重程度或来源的静默、超过 24 小时的静默需要持有 `alerts:rules` 的人，令牌和 AI 即使持有 `alerts:rules` 也不行（403，`details.permission: alerts:rules`）。网页上从告警详情静默（1、4、24 小时）不受影响；操作员角色只能静默到 24 小时。
- **资源范围不漏**（B4，L-04）：只覆盖部分服务的令牌和 AI 代理查范围外服务的任务（`GET /jobs/{id}`）返回 404；事件流里（包括用 `Last-Event-ID` 补发的部分，以前补发时完全不按范围过滤）只收到范围内服务的事件和它们的任务事件，不再收到不属于任何服务的事件（开机、告警、未纳管、审批、登录、自动化开关）。范围覆盖全部服务的令牌不受影响。
- **接入通道锁定不能再从定义绕过**（B3，L-02）：接入通道单元的修改如果去掉标记、改开机自启（`enabled`）、改来源或来源自己的一节（例如 `systemd.unit`），按关闭处理：`locked` 档下对管理员、令牌和 AI 都返回 `403 forbidden`（`access_path_locked`），`details.fields` 列出涉及的字段；`confirm` 档下和停止一样需要管理员或 `access_path:close`。以前改 `systemd.unit` 得到的是 400 `immutable_field`，改 `enabled` 能直接生效。标题、分组、标签、链接、健康检查、依赖、通知和 `access_check` 照常可改。另建一个普通单元管理接入通道的同一个 systemd 单元或容器会被校验拒绝（`duplicate`）。
- **文件权限只给自己**（B7，I-01）：运行目录和面板的目录 0700，数据库、服务与分组定义、告警规则、`config.yaml`、`notify.yaml`、`secrets.yaml`、`cli-token`、被托管服务的日志和运行记录一律 0600（新建时就是；以前是 0640 和 0750）。面板每次启动时检查，发现更宽的权限就自动收紧并逐条记日志；只动属于面板用户的文件，不跟随符号链接，运行目录里不是面板的东西（例如 `frp/`、备份文件）不动。
- **磁盘快满时先丢可丢的数据**（A5）：面板每分钟检查数据目录所在磁盘。可用空间低于 1 GiB 或 5% 时停止写资源历史（主机资源的分钟数据），并发出新的内置告警 `data_disk_low`（数据盘空间不足，`critical`）；低于 256 MiB 时审计不再记成功的演练，拒绝、失败和真正的变更照记。写库失败（包括启动时写开机会话、标记被中断的任务）只记日志，面板不再因此退出或起不来；事件写不进去时每分钟汇总一条丢失条数。
- **后台循环崩溃不再带走面板**（A6）：调和、健康检查、采样、告警、发现、定义目录监听、开机会话、事件落库、清理等每个后台循环 panic 时记一条带调用栈的错误日志，按 1 秒到 1 分钟的退避重新运行，面板不退出；发送一条通知或执行任务的一个步骤时 panic，只丢这条通知、这个步骤记为失败（`internal error while running the step`）。

### 安全（SPEC-0013：自身加固，第一批）

- **登录限速写在面板里**（A1）：口令校验（登录、改自己的口令）每个地址每秒 2 次、突发 10 次；所有地址合计每秒 10 次，登录成功过的地址不占这个名额，所以大量地址撞库时主人仍能登录；同时进行的校验不超过 CPU 核数的一半。超出直接返回 `429 rate_limited`（带 `Retry-After`），不排队、不算失败次数、不写审计和事件，日志每 30 秒记一条被拒次数。不存在的用户名照旧做一次同样成本的校验。
- **未认证请求有总量上限**（A2）：没有有效凭证的接口请求每个地址同时最多 4 个（超出 429）、全局最多 32 个（超出 503）；登录成功过的地址不占全局名额，所以单个攻击者既占不满名额，占满了主人也仍能登录。这类请求的请求体要在 5 秒内发完，请求头的时限从 10 秒改为 5 秒（`http.read_header_timeout`）。带有效会话或令牌的请求、本机套接字和网页文件（`/api` 以外的 GET/HEAD）不受影响，受攻击时已登录的人照常操作，浏览器首次打开页面时并行加载的文件也不会被拒。
- **长连接有上限**（A3）：事件流（含主机实时采样）和日志跟随每个主体最多 8 条、全局最多 64 条，超出返回 429，断开后名额立即释放。
- 上面的上限都在 `config.yaml` 的 `http.limits` 里（`login_rate`、`login_burst`、`login_global_rate`、`login_concurrency`、`unauthenticated`、`unauthenticated_per_address`、`unauthenticated_read_timeout`、`streams_per_principal`、`streams_total`），默认值即受保护，只用来放宽。
- **依赖漏洞**（A7）：Go 工具链升到 1.27.4；`make check` 加上 `govulncheck`，有已知漏洞即失败。
- **定义里的密钥只给人看**（B1，M-01）：令牌、AI 代理和只读的人看到的服务定义里，`env` 的值是 `<redacted>`，命令里形似密钥的参数（`--token X`、`--password=X`、网址里的口令、`secrets.yaml` 里的值等）也换成 `<redacted>`；服务、任务、审批单、审计详情、诊断、收件箱、事件流和 MCP 工具都一样。持有 `units:exec` 的人看到原值。令牌把读到的定义改了别的字段再提交照样可以，`<redacted>` 代表原值。
- **通知发往哪里由人决定**（B2，M-02、I-03、L-01）：新增禁区权限 `notify:manage`（词表版本 6）。修改通知渠道、路由、面板地址 `public_url` 和测试渠道都需要它，令牌和 AI 得到 `forbidden_zone`；`alerts:rules` 只管告警规则本身。以前持有 `alerts:rules` 的令牌（包括按"管理员"模板建的）不能再改通知设置。渠道地址只接受 `http`/`https`；服务链接 `links[].url` 也只接受 `http`/`https`。健康检查和接入通道检查只报告通/不通、状态码和失败种类，不再把对方返回的内容（例如非 HTTP 服务的欢迎语）带进状态消息。

### 安全（SPEC-0012：修复两项高危）

- **执行定义只归人**（H-01）：新增禁区权限 `units:exec`（词表版本 5），令牌、AI 代理和系统主体拿不到，审批也放行不了。新建带执行字段的单元（自有进程的 `command`、`cwd`、`env`、`env_file`、`runtime`、`runner`，`cmd` 健康检查的 `command`、`cwd`），或者修改时这些字段的值变了，都需要它；令牌和 AI 的演练和执行都返回 `403 forbidden_zone`、`reason_code: exec_human_only`，`details.fields` 列出字段，不生成审批单。以前持有 `units:edit` 的令牌可以新建一个命令去调本机套接字的服务，借此成为本机管理员。只改标题、分组、重启策略、tcp/http 健康检查，以及原样纳管 Docker 容器和 systemd 单元，不受影响。库里已有的涉及执行字段的审批单，批准时作废、任务记为 `rejected`，审批页整块标红。令牌创建页加了说明；MCP 工具说明写明改命令、环境、工作目录只能由人在网页上做。决策记录见 ADR-0017。
- **登录不能写满磁盘**（H-02）：`/auth/login` 的请求体最多 8 KiB，超出返回 413，不写审计和事件；审计主体名和 `auth.failed` 事件里的用户名只有合法时才原样写，否则写 `<invalid len=N>`；来源被锁定后的尝试只在内存里计数，锁定结束（或这个来源登录成功）时补写一条带 `suppressed: N` 的 `auth.failed` 事件和一条审计。以前每次失败（包括已被锁定的）都把用户名原样写进审计和事件，用户名不限长度。
- **事件和审计有保留期限**：`config.yaml` 新增 `retention.events`（默认 90d，至少 7d）和 `retention.audit`（默认 400d，至少 30d）。面板启动时和之后每小时清理一次过期的行，每批最多 5000 行，清理条数写进日志。以前这两张表从不清理。

### 修改（SPEC-0011：改名为 Elysian）

- 项目从 Operations / `ops` 改名为 **Elysian / `elysian`**：Go 模块 `github.com/Aimang2002/elysian`，命令 `cmd/elysian`、二进制 `elysian`（`make install` 保留 `elysian.prev`；`make release` 产出 `elysian-linux-amd64`、`elysian-darwin-arm64`），本机套接字 `run/elysian.sock`，systemd 模板 `deploy/elysian.service`（`ELYSIAN_HOME=%h/Elysian`，`KillMode=process` 不变），哨兵 `deploy/sentinel/elysian-sentinel.service` 与 `~/.config/elysian-sentinel/`。界面的品牌字、页面标题、OpenAPI `info.title` 和 MCP 服务名（`elysian`，工具名不变）一起改。
- 环境变量改为 `ELYSIAN_*`。只设了旧的 `OPS_*` 时照样生效，并在日志里记一行改名提示；两个都设时以 `ELYSIAN_*` 为准，兼容到下一个大版本。被托管的进程拿不到两种前缀的变量。
- 迁移期间的兼容：`run/elysian.sock` 不存在时命令行和 `elysian mcp --agent` 改连 `run/ops.sock`；`~/.config/elysian-sentinel/` 不存在时哨兵用 `~/.config/ops-sentinel/`。
- 不改：凭证前缀 `ops_pat_` / `ops_agt_` / `ops_ses_`、`x-ops-*`、浏览器设置的键、域名与 frp 名字、数据库文件 `data/ops.db`、服务定义的 `apiVersion: ops/v1`。
- 新增 `scripts/check-names.sh`（接进 `make check`）：仓库里除了保留项和历史文档，出现旧名字就失败。

### 新增（SPEC-0010 第二批：数据多的列表分页）

- 接口：所有分页的列表增加 `offset`，响应增加 `total`（按筛选条件计算）；`offset` 和 `cursor` 不能同时用（400）；`limit` 默认 50、最大 200（以前是 100、500）。服务列表、未纳管、告警详情的时间线新增 `limit`、`offset`、`cursor`、`total`，不带参数时仍返回全部。`cursor` 的用法不变。
- 界面：任务、审计、告警历史、待审批、开机记录、服务详情的事件、告警详情的时间线、服务列表、未纳管都改为分页（"共 N 条 · 第 x / y 页"、页码、跳页、每页 20 / 50 / 100），"加载更多"全部去掉。页码和每页条数在地址栏，刷新和后退都停在同一页；每页条数按列表记住。不在第 1 页时，新记录不打乱当前页，只提示"有 N 条新记录，回到第 1 页查看"。

### 修改（SPEC-0010 第一批：界面尺寸改用相对单位）

- 字号、间距、圆角、控件高度改为 `rem` 令牌，所有组件里写死的像素尺寸换成令牌或相对写法（`rem`、`%`、`fr`、`min()`、`clamp()`），Naive UI 的主题变量同样用 `rem`；断点改用 `em`。浏览器字号调大时整页等比放大，手机布局按比例更早出现。默认字号下的效果与以前相同（按 16px = 1rem 精确换算）。
- 资源页和服务详情的图表高度改为 `clamp(rem, vh, rem)`：窗口高度不超过 1000px 时与以前相同，更高的窗口图更高，最多 1.6 倍。
- 背景光晕改用 `vmax`，随窗口缩放。
- Naive UI 的按钮、输入框、下拉框、标签、开关、复选框、单选按钮和表格的内边距与尺寸也改为 `rem`（通过主题变量），字号调大时一起放大。
- 新增像素检查 `web/scripts/check-px.mjs`（`pnpm check:px`），接进 `make check`：`web/src` 里新写的像素尺寸会被拦下，允许的例外写在脚本里。

### 修改（SPEC-0009 修订）

- 资源页的刷新间隔改为手动输入秒数（0.1–60 秒，步长 0.1 秒），代替原来的 9 档下拉框；界面上的间隔一律用秒表示。

### 新增（SPEC-0009：资源的实时刷新率，100 毫秒到 1 分钟可调，记录频率不变）

- **按需启动的实时采样器**（`internal/host`）：和 5 秒的记录采样器完全分开，有连接要求快于 5 秒时才运行，按最快的间隔采样，最后一个连接断开 10 秒后停止；只读便宜的来源（CPU 与每核、负载、内存、交换区、磁盘吞吐、网络），磁盘容量、温度、电源沿用最近的 5 秒样本并标注采样时间。GPU 最快每 500 毫秒：NVIDIA 只在需要时另起一个 `nvidia-smi -lms <间隔>`，记录用的那个不受影响；AMD 的 sysfs 同样不快于 500 毫秒。实时样本不进内存环形缓冲、不写库、不进事件总线：记录（每 5 秒一个样本、每分钟一行）和告警都不变（有对比测试）。
- **事件流 `host_interval`**：订阅 `host.sample` 时每条连接自选间隔（`100ms`、`250ms`、`1s`、`1m`……，限制在 100 毫秒到 60 秒，解析不了的值 400）；实时样本带 `live: true`、`interval`、`sampled_at`。快于 5 秒的由实时采样器提供，慢于 5 秒的收到每第 n 个记录样本，不带时和以前一样。
- **`GET /host` 的 `live`**：实时采样器是否运行、当前间隔、订阅连接数、额外 `nvidia-smi` 的周期、最近一次耗时、样本数。
- **资源页的刷新率**：标题行时间范围左边的下拉框，100 毫秒到 1 分钟共 9 档，默认 5 秒，每个浏览器记住自己的选择；切换后立即生效，当前值（CPU 与每核、负载、内存、交换区、网卡收发、GPU、温度）按所选间隔刷新，总览顶部的资源卡片跟随同一设置。100、250 毫秒时旁边显示带宽估算（按实际样本大小）。页面在后台时自动降到 5 秒，切回来恢复。读数和图表最多每秒更新 10 次。
- **时间范围"实时"**：最近 2 分钟，按所选间隔描点，只在浏览器内存里；1 小时及更长的范围仍是记录下来的数据。
- 网络区每个网卡标题旁显示当前收发速率。

### 变更（SPEC-0009）

- 事件流订阅 `host.sample` 现在要求 `host:read`（以前只要求事件流本身的 `units:read`），没有时 403。界面只在 `GET /host` 成功后才订阅，不受影响。

### 修复（SPEC-0008 第二批验收）

- 装了 NVIDIA 驱动但没有卡时（`nvidia-smi` 说 `No devices were found`，退出码 6）不再显示一块"驱动出错"的 GPU；伪造的 `nvidia-smi` 增加 `none` 模式，`fake-host ctl set` 按夹具切换（云主机、AMD、Intel 夹具不再显示 GTX 1050）。
- 资源页所有区块用同一种左对齐卡片头；交换区改为容量条（按用量填满，90% 起变黄）；温度取整；排行里过长的服务名用省略号截断，数值不换行。
- 总览的资源小卡片按告警规则里设置的阈值变黄。

### 新增（SPEC-0008 第二批：资源页与总览摘要）

- **`10 资源`**（`/resources`）：时间范围 1 小时 / 6 小时 / 24 小时 / 7 天；CPU（用户、系统、等待 IO 堆叠，负载，每核迷你曲线）、内存（已用、缓存、可用堆叠，总量虚线，交换区，内存压力）、GPU（按状态：曲线与读数、按服务的显存；`no_metrics` 一行灰字；`driver_error`、`stale` 黄色提示带错误首行；没有 GPU 时"未检测到 GPU"）、磁盘（容量条按告警阈值变色、读写速率）、网络（收发）、温度与电源（24 小时最高温度、电池、最近一次断电）、托管服务按 CPU、内存、显存的排行加"其它（未托管）"。速率类第一次采样前显示"采集中"，曲线在空档处断开；非 Linux 整页提示。打开期间订阅 `host.sample` 实时追加。
- **总览顶部**一行资源小卡片：CPU、内存、GPU（检测到时）、磁盘、电源（有电池时），点进资源页对应区块。
- **设置 → 告警规则**：四条主机规则的中文名和阈值可改，硬件不存在时显示"不适用（原因）"。
- 新图表组件 `HostChart`（多序列、堆叠、虚线参考线、图例）和序列色令牌 3、4。
- `host:read` 加进 `read`、`operate` 令牌模板（因此 viewer、operator 角色也能看资源页）；按模板创建、没改过的旧令牌和 AI 代理在启动时自动补上，记审计 `grants.migrate`。

### 新增（SPEC-0008 第一批：主机资源的采集、存储、接口与告警）

- **`internal/host`**：每 5 秒读 `/proc`、`/sys`（根目录可配置）：CPU 总使用率与 user/system/iowait/steal、每核、负载；内存、交换区、内存压力；真实文件系统的容量；物理盘的读写速率与繁忙度；网卡收发速率（默认排除 `lo`、`veth*`、`br-*`，`host.net_exclude` 可改）；每个传感器名的最高温度；交流电与电池（电量、状态、剩余时间）。速率第一次只做基线，计数器回退或网卡重新出现时不出负数。
- **GPU**：`GPUCollector` 按 NVIDIA、AMD、其它探测。NVIDIA 用一个常驻的 `nvidia-smi -lms`（15 秒无输出判 `stale` 并退避重启，最长 5 分钟），每 30 秒查一次占用显存的进程并归到托管服务（主进程的子孙、systemd 的 control group、容器的 cgroup：新的可选接口 `ProcessOwner`）；状态 `ok`、`no_metrics`、`driver_error`、`stale`。
- **存储**：5 秒样本在内存里保留 1 小时；每分钟的平均值和最大值写进 SQLite（迁移 8，表 `host_minutes`），保留 7 天，每小时清理。
- **接口**：`GET /host`、`GET /host/series?range=1h|6h|24h|7d&metrics=…`（空档插 `null`，不插值）、`GET /host/top?by=cpu|mem|gpu_mem`（加"其它（未托管）"）；新权限 `host:read`（词表版本 4），两个 AI 代理模板都有它；MCP 多出 `get_host`、`get_host_series`、`get_host_top`。
- **临时事件 `host.sample`**：只发给 `type` 里点名要它的 SSE 连接，没有编号、不落库。
- **告警**：内置规则 `host_memory_low`（可用低于 10% 持续 5 分钟，低于 5% 升为 critical）、`host_cpu_saturated`（1 分钟平均高于 95% 持续 10 分钟）、`gpu_overheat`（每块卡单独，85 / 92 °C，2 分钟）、`power_on_battery`（断电 30 秒，critical；电量低于 20% 时再通知一次）；硬件不存在时 `not_applicable`。通知附资源页链接和占用最多的三个托管服务加"其它"。
- **夹具**：`testdata/host/` 的 `owner`（所有者服务器的结构，已脱敏）、`cloud`、`nvidia2`、`amd`、`intel`，伪造的 `nvidia-smi`（正常、两块卡、驱动出错、卡住）；`cmd/fake-host`（`make fake-host`）让开发实例的夹具动起来并切换各种状态。测试和开发实例从不读真实硬件，也不运行真实的 `nvidia-smi`。

### 修复（SPEC-0007 上线中发现）

- `ops mcp` 在客户端关闭 stdin 后不退出：等待权限监视协程时没有先取消它（f246f2c）。

### 新增（SPEC-0007 第四批：告警自动处置）

- **运行手册**：`notify.yaml` 的 `runbooks` 把告警规则绑定到服务（`units` / `providers` / `all`）和动作（`restart` / `start`，`max_attempts`、`wait_before`），另有 `cooldown`（默认 10 分钟）；默认全部关闭，新装带一条关闭、未指定服务的 `restart-once`。
- 告警进入 `firing` 后，面板以 `system:alert/<规则名>` 的**即时授权**（只覆盖这条告警的服务和 `units:control`，带手册冷却）经 `Responder` 提交 Job，照样经过策略层、自动化总开关、接入通道档位和冷却；接入通道服务永远不自动处置；告警被确认或恢复后授权失效。每次动作写进告警时间线并通知；Job 失败或用完次数仍未恢复时按 `critical` 通知"自动处置未能恢复"；次数按服务在一小时内累计（固定一小时，不可配置），动作让告警暂时恢复后再告警不会重新计数。开启手册时正在触发的告警也会被处置，设置页的开关旁写明了这一点。时间线里失败、被拒、用完次数的条目也写明 `system:alert/<规则名>`。手册之外的动作仍只作为建议操作。
- 接口 `GET /runbooks`、`PUT /runbooks/{name}`；设置页新增"自动处置"一节（逐条开关、作用范围、动作、最近一次执行）；告警详情的时间线显示自动处置的每一步。
- 行内确认框（删除代理、吊销令牌、删除渠道）改为自带的确认弹层：真正的按钮、打开时焦点移进去、Esc 取消、关闭后焦点回到原按钮、不透明底色。

### 新增（SPEC-0007 第三批：MCP）

- **`ops mcp`**（`internal/mcp`）：stdio 形式的 MCP 服务，跑在 AI 所在的机器上。本机 `ops mcp --agent <名字>` 经本机套接字委托给代理（`user → agent → session`）；远程 `ops mcp --url https://… --credential-file <文件>` 用代理的长期凭证换会话并在过期前续期，凭证文件必须是 0600。协议子集自己实现（不引入 SDK）：`initialize`、`ping`、`tools/list`、`tools/call`、`notifications/tools/list_changed`。
- 工具构建时从 `api/openapi.yaml` 生成到 `internal/mcp/tools.json`（`make mcp-gen`），测试保证与接口一致、每个接口要么是工具要么被明确排除（禁区、登录与会话、事件流、`/dev/*`、`/healthz`）。连接时按 `/auth/me` 过滤，标出需要人批准的工具，权限变化后通知。变更类工具必须带 `reason`，默认先演练、再带 `plan_id` 执行；需要审批时返回审批单编号和链接。结果里来自被管理服务的数据都放在 `<untrusted_data>` 块里。
- **`make release`**：`dist/ops-linux-amd64`、`dist/ops-darwin-arm64` 和 `SHA256SUMS`；macOS 版只做客户端（`serve` 只在 Linux 上）。
- 新文档 [接入 AI](docs/guides/ai.md)：服务器上的 Claude Code、Mac 上的 Claude 桌面端。

### 变更（SPEC-0007 第二批验收）

- 不能再新建 `kind: agent` 的令牌（提示改用 AI 代理）；已有的在过期或吊销前照常可用，令牌列表标为"旧式 AI 令牌"，创建令牌的表单去掉了"类型"。
- 诊断里"能做的动作"按演练判定，带 `require_plan` 的显示"需要审批"并标 `needs_plan`。
- 审计页的主体链显示用户名和代理名（`GET /audit` 返回 `chain_names`），悬停看 ID。
- AI 代理的配置示例用通知设置里的面板地址（`public_url`，没设时用浏览器地址）；Claude 桌面端的示例用绝对路径（它不展开 `~`）。
- 所有弹出确认框、提示框改为不透明底色。

### 新增（SPEC-0007 第二批：AI 代理、会话凭证、委托、诊断与脱敏）

- **AI 代理**：`/agents` 增删改查（禁区 `agents:manage`，只有人能做），模板"AI 运维"（读；启动、重启、确认告警、暂停自动化每小时 10 次、同服务冷却 10 分钟；停止、改定义、删除、纳管先预览再审批；不能关闭接入通道）和"AI 观察员"（只读）。长期凭证 `ops_agt_`（默认 90 天，最长 1 年）只能 `POST /agents/session` 换会话凭证 `ops_ses_`（默认 1 小时，最长 8 小时，可收窄），其它接口 401 `agent_credential_needs_session`；可重新签发、吊销；吊销或删除时它换出的会话立刻失效（每次使用都查库）。迁移 7。
- **委托**：人（本机套接字或浏览器会话）可以开一个委托给代理的会话，主体链 `user → agent → session`，有效权限是两者（及收窄语句）的交集；主体类型仍是 `agent`，永远拿不到禁区。本机套接字上带凭证的请求按凭证的主体处理。
- **审计**：记录主体链，`GET /audit?chain=` 按链上任一成员筛选；新增导航 `09 审计`，显示主体链、命中的语句、计划哈希、审批人，可以按代理筛选。
- **诊断**：`GET /units/{id}/diagnosis` 一次返回状态与意图、最近一次阶段变化、最近 5 次健康变化、最近 20 条事件、日志尾部 100 行（需要 `logs:read`，否则写明原因）、依赖与被依赖的状态、活动告警、最近的资源样本、调用者能做的动作。
- **脱敏**（`internal/redact`）：日志、单元事件、事件流和诊断输出前替换本项目的凭证、`secrets.yaml` 的值、`Bearer`、`sk-`、`ghp_`、AWS Key、JWT 和 `password=`/`token=`/`secret=` 的值为 `[REDACTED:<类型>]`；`config.yaml` 的 `redact.patterns` 可追加。
- 设置页新增"AI 代理"：列表（档位、凭证过期时间、最近一次会话、本小时用掉的预算），新建时只显示一次长期凭证并给出 `ops mcp` 配置示例（命令行、Claude 桌面端、本机委托）。词表升到版本 3。

### 修复（SPEC-0007 第一批验收）

- "待审批"的状态筛选改为可以用键盘操作的按钮（`aria-pressed`），手机宽度下换行不再溢出；顶栏"自动化"面板改为不透明底色。

### 安全影响（SPEC-0007 第二批）

- 新禁区 `agents:manage`；代理的会话无论谁委托，主体类型都是 `agent`，禁区检查不看主体链的起点（有测试覆盖管理员委托的情况）。
- 长期凭证只能换会话；会话、凭证、代理、委托人每次请求都从库里校验，吊销立即生效。

### 新增（SPEC-0007 第一批：条件、审批流、自动化总开关）

- **授权语句的 `require_approval` 效果与六种条件**：`max_per_hour`（预算，按主体 × 语句的滑动一小时）、`cooldown_per_unit`、`max_units_per_job`、`time_window`（可跨午夜）、`source_ips`（`local` 指本机套接字）、`require_plan`（先 `dry_run` 拿 `plan.id`，10 分钟内带 `plan_id` 执行，计划内容变了是 `plan_stale`）。多条语句同时命中时 `deny` > `require_approval` > `allow`；条件不满足的拒绝写明原因码。预算和冷却持久化在 SQLite（迁移 6）。词表升到版本 2，追加 `approvals:decide`（禁区）和 `automation:pause`。
- **审批流**：需要审批的变更生成 `pending_approval` 的 Job 和审批单（计划及哈希、主体链、理由、命中的语句，默认 30 分钟过期，`config.yaml` 的 `approvals.expiry` 可配 5 分钟到 24 小时）；`approval` 路由类别默认发 QQ，带 `public_url` 拼出的审批页链接；夜间免打扰时段内创建的审批单默认 8 小时过期（至少到早上汇总之后），早上推送一条"夜间待审批汇总"。只有人能批准或拒绝（令牌和 AI 得到 `403 forbidden_zone`）；批准时重新计算计划，变了就作废（`invalidated`，`plan_stale`）；拒绝要写理由；结果写进审计和 Job。接口 `GET /approvals`、`GET /approvals/{id}`、`POST /approvals/{id}/approve`、`POST /approvals/{id}/reject`，事件 `approval.created`、`approval.updated`。
- **自动化总开关**：`GET /automation`、`POST /automation/pause`（任何持有 `automation:pause` 的主体）、`POST /automation/resume`（禁区）。暂停期间 `agent`、`token` 和告警处置主体的变更一律被拒绝（`automation_paused`），审批单不能批准、可以拒绝；状态持久化，面板重启后仍然暂停。事件 `automation.changed`。
- **`POST /policy/explain`**：对一个假设的请求给出判定顺序每一步的结论、命中的语句和预算余量，与实际判定用同一段代码，不执行、不写审计。`GET /auth/me` 的 `effective_permissions` 增加 `usage`（预算余量、冷却中的服务）和 `automation_paused`。
- **界面**：导航新增 `08 待审批`（角标是待审批数量，手机上在"更多"里），列表按状态筛选，详情页显示计划、主体链、理由、命中的语句，可以批准或带理由拒绝；顶栏新增"自动化"状态灯，点开可以暂停或恢复；暂停时整站显示横幅。

### 安全影响（SPEC-0007 第一批）

- 新增的禁区 `approvals:decide` 与已有的禁区一样写死在代码里：任何语句、模板、配置都不能把它给令牌或 AI；批准和拒绝接口在策略层之外还在 Job 引擎里再次检查主体是 `user`。
- 路由层对会生成 Job 的接口只做"关卡"判定（禁区、显式拒绝、覆盖），条件、审批效果和总开关由 Job 引擎判定；不生成 Job 的变更接口命中 `require_approval` 时拒绝，不会被当作允许执行。

### 新增（SPEC-0006 修订，2026-12-01）

- 哨兵新增**邮件渠道**（`type: email`，SMTP）：`security` 为 `tls`（默认 465）或 `starttls`（587），始终校验证书；`none` 只允许本机回环地址。密码（或授权码）用 `secret_ref` 引用。实现在 `internal/notify/email.go`，测试用 `internal/notify/smtptest` 假服务器；`cmd/fake-notify` 增加 `-smtp 127.0.0.1:7792`。
- QQ 渠道的文档改为通用的 OneBot 11（NapCat、LLOneBot 都可以），默认凭证名 `napcat_token` 改为 `onebot_token`。

### 新增（SPEC-0006 A2：告警中心、设置页与外部哨兵）

- **告警中心**：导航新增 `07 告警`（与总览同组，角标是告警中且未确认的数量，随 `alert.*` 事件实时更新；手机上在"更多"面板里，"更多"标签的角标包含它）。列表按严重程度分组、组内告警中 → 已确认 → 待定，每行有严重程度、目标、规则、开始时间、持续时长、状态，被抑制或静默的注明原因；"历史"列出已恢复的告警；"静默"卡片列出生效中的静默并可解除；渠道连续失败时顶部提示并链接到设置。
- **告警详情**（`/alerts/{id}`，也是通知里非服务告警的链接）：概况、确认、静默（1 小时 / 4 小时 / 1 天 / 自定义）、**建议操作**（复用总览"需要处理"的行，按 `primary-action.ts` 给出主操作，由人点击并照常确认、经过策略，不自动执行）和时间线（待定、触发、通知了哪些渠道及结果、跳过的渠道及原因、确认、恢复）。
- 总览：状态卡在有告警中的告警时显示"N 条告警"并链接到告警中心；有活动告警的服务行带铃铛标记（多条时带数量）。
- 设置页新增"告警规则"（启用、严重程度、持续时长、磁盘阈值与挂载点、接入通道要忽略的代理）和"通知渠道与路由"（凭证已配置 / 未配置、是否可用及原因、最近一次发送结果、发送测试、增删改渠道、面板地址、哨兵说明、路由表、夜间时段，`critical` 路由可用渠道少于两个时警告）。
- **外部哨兵** `ops sentinel`：在 VPS 上作为 systemd 用户服务运行（模板 `deploy/sentinel/ops-sentinel.service`、配置样例 `deploy/sentinel/config.yaml.example`），每 60 秒检查健康地址（超时 10 秒），连续 3 次失败发"服务器失联"、失联期间每 30 分钟提醒、恢复后发"服务器已恢复"并附时长，启动时发"哨兵已启动"（可关闭）；只允许 Bark 与 Server酱，凭证在 `~/.config/ops-sentinel/secrets.yaml`（0600）；`--check` 校验配置、`--test` 发测试消息。部署见部署指南。

### 新增（SPEC-0006 A1：告警引擎）

- **告警**（`internal/alert`）：十条内置规则（`unit_down`、`unit_should_stop`、`unit_unhealthy`、`unit_flapping`、`unit_missing`、`provider_unavailable`、`boot_not_ready`、`manager_restarted`、新增的 `disk_usage` 与 `access_path_degraded`），订阅事件总线评估，另每分钟按当前状态全量评估一次作为兜底；生命周期 `pending` → `firing` → `acknowledged` → `resolved`，指纹 = 规则 + 目标，`pending` 只在内存、条件消失不留记录。SQLite 迁移 5 增加 `alerts`、`alert_timeline`、`silences`、`alert_meta`。管理器重启后活动告警按当前状态恢复，不重复通知。
- 规则默认值在代码里，`$OPS_HOME/alerts.d/<规则>.yaml` 只存覆盖的字段；内置规则只能停用。受保护服务和接入通道的服务类告警升一级。`access_path_degraded` 复用看门狗的 `frp_all_running` 探测（移到 `internal/probe`），可用 `ignore_proxies` 忽略代理；`disk_usage` 由采样器用 `statfs` 每分钟采样。
- 抑制与静默：手动暂停不告警、开机宽限期（只记录，开机报告汇总）、依赖抑制（注明是哪个依赖）、按服务 / 来源 / 规则 / 严重程度的静默（到期自动解除）、重复提醒（critical 30 分钟、warning 2 小时）、同一渠道 10 秒合并。
- **通知**（`internal/notify`）：`qq`（OneBot 11 HTTP）、`bark`、`serverchan`、`webhook`（HMAC-SHA256 签名）四种渠道；配置在 `$OPS_HOME/notify.yaml`，密钥只在 `$OPS_HOME/secrets.yaml`（0600）并以 `secret_ref` 引用，任何接口都不返回原文（有测试遍历所有读接口）。渠道可声明 `depends_on_unit`（QQ 依赖 NapCat），该服务不在运行时自动只走其它渠道；发送失败指数退避重试 3 次，最终失败记时间线并发布 `notify.failed`。夜间免打扰默认 23:00–08:00 只发 `critical`，结束时发"夜间汇总"。消息格式 `🔴 critical · 迅雷 · 反复重启` + 原因 + 时间 + 面板链接（`public_url`）。
- **开机报告**：开机会话结束时，全部就绪发 `info` 报告（默认推送 QQ），有服务没就绪由 `boot_not_ready` 以 `critical` 推送；新开机且上次管理器没有正常退出时注明可能断电（`run/manager.state`）；模拟开机标注"模拟"。
- 接口（先改 `api/openapi.yaml`）：`GET /alerts`、`GET /alerts/{id}`、`POST /alerts/{id}/ack`、`GET /alert-rules`、`PUT /alert-rules/{name}`、`GET/POST/DELETE /silences`、`GET/PUT /notify/channels`、`GET/PUT /notify/routes`、`POST /notify/channels/{name}/test`，权限 `alerts:read` / `alerts:ack` / `alerts:rules`，只读接口按资源范围过滤。事件 `alert.pending`、`alert.fired`、`alert.acknowledged`、`alert.resolved`、`alert.suppressed`、`notify.failed`。
- 开发：`cmd/fake-notify`（`make fake-notify`）是本地伪造的通知接收端，开发实例的渠道全部指向它，见开发指南。

### 新增（SPEC-0005 A4：接入通道）

- 单元属性 `spec.access_path: true`（ADR-0013）：自动包含 `protected` 的全部行为，只有管理员会话或本机通道能设置（令牌得到 `403`）。实例配置 `policy.access_path`（`locked` / `confirm` / `off`，默认 `confirm`）与 `policy.access_path_recovery_timeout`（默认 30s），**只能改配置文件后重载或重启面板**；有测试遍历所有路由，证明没有任何接口能改这个档位，单元文档里写 `policy` 也是未知字段。
- 关闭类动作（停止、禁用、删除、取消纳管、把 `access_path` 改成 `false`）按档位判定：`locked` 拒绝任何主体，`confirm` 下管理员会话（含本机通道）输入名称后可关闭、令牌需要 `access_path:close`，`off` 与普通受保护服务相同。拒绝时 `403 forbidden`，`details.reason_code` 为 `access_path_locked` 或 `access_path_needs_permission`，演练给出同样结论。重启在任何档位都允许。
- `GET /units`、`GET /units/{id}` 的每一项带 `access: {path, level, closable, close_blocked_reason}`，界面按它显示动作，不自己判断档位。批量和整组操作跳过接入通道单元，步骤带 `skip_code: access_path`。
- **看门狗重启**：重启接入通道单元是服务端原子执行的任务（停止 → 启动 → 等待恢复）。新增可选接口 `RecoveryChecker`：systemd 的判定是单元回到 `active` 并连续运行满 10 秒（`providers.systemd.recovery_stable`）；单元可配 `spec.access_check: {http, expect}`，内置判定 `frp_all_running` 要求 frpc 管理接口报告所有代理都在运行。默认 30 秒内没恢复就再启动一次，仍失败时任务失败（步骤 `error_code: access_path_recovery_failed`）、单元保持"应运行"。
- **自动恢复定时器**：`stop` 可以带 `restore_in`（`confirm` 档下），systemd Provider 用 `systemd-run --user --on-active=<N>m --unit=ops-restore-<单元> systemctl --user start <单元>` 建临时定时器，任务的 `restore` 记录名字和触发时间；定时器由 systemd 持有，面板被停掉也照样触发，手动启动先取消它。只在伪造的 systemd 上测试（伪造的 systemctl / systemd-run 会记录每次调用）。
- 界面：总览最上方新增 `ACCESS · 接入通道` 板块（带锁标记），接入通道单元不再出现在来源板块；行内主操作是"重启"，确认框写明会短暂断开并给出看门狗的等待时间；`locked` 或权限不足时不显示关闭类入口并写明原因。服务详情页同样按后端返回的 `access` 隐藏停止与删除。
- `/auth/me` 的 `effective_permissions` 带上 `access_path_level`。

### 新增（SPEC-0005 A3：权限地基与本机通道）

- **细粒度权限**（ADR-0014 的 M3 部分）：`internal/core/permissions.go` 定义带版本的权限词表 `资源:动作`（`units:read`、`logs:read`、`units:control`、`units:stop`、`units:edit`、`units:delete`、`inbox:manage`、`groups:write`、`access_path:close`、`jobs:read`、`boots:read`、`alerts:*`、`audit:read`，以及禁区 `tokens:manage`、`policy:manage`、`automation:resume`）。`api/openapi.yaml` 的每个操作都带 `x-ops-permission`，`TestRoutesMatchOpenAPI` 保证没有遗漏、取值在词表内、路由与文档一一对应。内置策略换成语句判定：禁区 → 显式拒绝 → 语句覆盖与资源范围 → 接入通道档位 → 允许；风险等级仍然计算并写入审计，但不再决定放行。
- 授权语句：`{permissions, resources, effect}`，资源范围为全部 / 按来源（`providers`）/ 按服务（`units`），效果 M3 只有 `allow` 和 `deny`（`require_approval` 与 `conditions` 拒绝创建，提示"M5 提供"）。三个预设模板（只读、运维、管理员；管理员不含禁区）以及旧范围到模板的迁移（写入审计，幂等）。令牌不能创建令牌，也不能授予创建者自己没有的权限。
- 令牌：密钥改为 `ops_pat_` 加 30 位随机字符和一个 6 位 CRC32 校验位（旧 `opst_` 继续有效，列表标"旧格式"）；必须设过期时间（默认 30 天、最长 1 年，"永不过期"只有管理员会话或本机通道显式确认才行，`agent` 必须过期）；记录最近使用的时间和 IP（经可信代理的真实客户端地址）；SQLite 迁移 4 增加语句、模板、格式和最近使用的 IP。
- **本机通道**：管理器同时监听 `$OPS_HOME/run/ops.sock`（0600），用 `SO_PEERCRED` 取对端 uid，等于自身 uid 时按本机管理员会话处理（`channel: local`），其它 uid 拒绝；本地 CLI 默认走它、不再需要 `cli-token`。经 TCP 来的请求永不算本机，不论来源地址和 `X-Forwarded-For`（有测试）。套接字上的请求照常经过策略层和审计。
- `GET /auth/me` 返回 `effective_permissions`（词表版本、展开后的语句、渠道、接入通道档位）。只读接口（列表、总览、分组、迷你曲线、事件流、任务、收件箱）按资源范围过滤结果而不是报错。
- 设置 → API 令牌重做成 GitHub 细粒度令牌的样子：名称、类型、有效期（7 / 30 / 90 天 / 自定义，"永不过期"只给管理员）、模板、逐行选"无 / 允许"的权限表（禁区行锁定）、资源范围（全部 / 选来源 / 选服务）；创建后只显示一次密钥并可复制；列表显示名称、模板或"自定义"、范围摘要、过期时间（没有的标"建议设置过期时间"）、最近使用的时间与 IP、格式（新 / 旧）。
- `internal/api/permissions_test.go` 覆盖规格场景：只有 `units:read` + `units:control` 且限定 `providers: [docker]` 的令牌能重启 docker 服务、对 process 服务得到 `forbidden`、停止任何服务都是 `forbidden`、列表只返回 docker 服务；显式拒绝优先；`TestFrontendPermissions` 保证前端表单里的词表与模板和服务端一致。

### 修复（SPEC-0005 A2 遗留）

- 一键启动（以及其它启动操作）的提示条会写明因依赖加入的服务，例如"已提交启动：A（同时启动依赖：B）"，名字取自任务的返回计划而不是前端猜；任务详情页新增"执行计划"卡片，列出因依赖加入或因依赖方加入的服务。

### 新增（SPEC-0005 A2：跨范围依赖）

- 启动请求（单个、批量、整组）的 `with_dependencies`：没在运行的依赖（任何 Provider）按依赖顺序一起启动，计划里标"因依赖加入"；停止请求的 `with_dependents`：正在运行的依赖方先停止。不带时计划给出警告（`plan.warnings`：`dependency_not_running`、`dependency_not_startable`、`dependency_missing`、`dependent_running`）。加入的服务同样经过策略层，被拒绝时写明是哪一个。
- 调和器自动修复前检查直接依赖：没就绪就不修复，状态带 `waiting_for`，界面显示"等待依赖 X"（归"进行中"），依赖就绪后自动修复；依赖链按拓扑顺序恢复。`boot.start` 之后的修复同样遵守依赖。
- `depends_on` 用完整 ID 指向其它 Provider 的服务时，保存时核对目标存在且 Provider 一致。
- 界面：启动确认与批量 / 整组对话框有"带上依赖"（默认勾选），停止对话框有"同时停止依赖它的服务"（默认不勾），对话框显示演练计划里加入的服务和警告。

### 修复（SPEC-0005 A1 验收后）

- `unit.apply` 拒绝修改已有服务里 Schema 标为 `x-ops-immutable` 的字段（Provider、`docker.container`、`systemd.scope`、`systemd.unit`）：`invalid_argument`，`details.reason: immutable_field` 并写明字段；按 Schema 通用判断，不按 Provider 写。
- 手机上资源卡片的时间范围选择在窄屏（< 400px）里自身横向滚动，"数据表"按钮不再被截断，页面不出现横向滚动条。
- 未纳管列表在 1280px 以下名字最多换成两行显示，不再截断。

### 新增（SPEC-0005 A1：systemd Provider）

- systemd Provider（ADR-0015，新增依赖 `github.com/godbus/dbus/v5` v5.2.4）：经 D-Bus 观测与控制已有的 service 单元，`spec.systemd: {scope: user|system, unit: X.service}`。状态映射与原因码 `unit_not_found`、`systemd_unavailable`；订阅 `PropertiesChanged`、`UnitNew`、`UnitRemoved`，外部的状态变化在 1 秒内推到界面；总线断开时该总线上的单元为"状态未知"（每次断开只发一次、只记一次日志），重连后全量观测一次。用户级单元可以启动、停止、重启（等 systemd job 结束，以其结果为成败）和切换开机自启（`EnableUnitFiles` / `DisableUnitFiles` 后 `Reload`）；系统级单元只读（`CapabilityLimiter` 收回启停与开机自启，`capability_notes` 为 `system_scope_read_only`），系统总线只被调用读取方法。调用的 D-Bus 方法有白名单，测试证明伪造的 systemd 只收到白名单内的调用。
- 日志用 `journalctl -o json`（尾部、跟随、起始时间），`PRIORITY` ≤ 3 的行带 `error: true`，界面标红；读不到时返回新的错误码 `logs_unavailable`（503，`details.cause`：`journalctl_missing`、`journalctl_failed`、`permission_denied`），日志卡片写明原因，不再显示"正在重连"。
- 资源统计读 cgroup v2（`cpu.stat`、`memory.current`、`cgroup.procs`），接入现有采样器。
- 发现只列出 `~/.config/systemd/user/` 下的用户单元（不含模板与面板自己所在的单元，后者由 `/proc/self/cgroup` 得出，手写 Spec 指向它时校验失败，字段错误代码 `self_unit`；模板单元为 `template_unit`）；纳管按 `UnitFileState` 预选开机自启，不改动单元。自动修复对 systemd 默认关闭。
- `/providers` 的 systemd 显示为 `SYSD` / `系统服务`，总览自动出现"系统服务"板块；"新建服务"里增加"纳管已有 systemd 服务"模板（系统级单元从这里手动纳管）和"从收件箱纳管用户单元"入口；详情页的 systemd 来源卡片显示作用域、单元文件、`ExecStart`、`Restart=`、`NRestarts`、`UnitFileState`，系统级单元注明只读，不提供开机设置的同步按钮；收件箱增加作用域、开机自启、`Restart=`、执行命令四列。
- 配置 `providers.systemd`：`user_bus`、`system_bus`（D-Bus 地址）、`journalctl`、`cgroup_root`、`timeout`。测试进程（以及带 `OPS_TEST_FORBID_DEFAULT_SYSTEMD=1` 运行的端到端测试）拨号默认总线时直接失败，不会碰到真实的 systemd。
- 伪造的 systemd：`internal/provider/systemd/systemdtest`（在私有 `dbus-daemon` 上实现用到的 Manager / Unit / Service 接口，记录每个调用，白名单外的调用记为违规）与开发工具 `cmd/fake-systemd`（`make fake-systemd`，带演示单元、控制命令和假的 `journalctl`）。测试需要服务器上有 `dbus-daemon`。

### 变更（SPEC-0005 A1）

- 对单个服务请求它的 Provider 不提供的动作（能力里没有 `start`、`stop`、`restart`，或镜像开机设置的 Provider 没有 `set_boot`）时，提交即返回 `501 unsupported`（`details.capability`），不再生成一个注定失败的任务。批量与整组操作仍按"不支持"跳过。
- 开机自启开关：当开机设置由外部系统保存（有 `boot_setting`）而服务没有 `set_boot` 能力时，开关不可用。

### 新增（SPEC-0004 第一批：界面重做）

- `GET /providers` 每项增加 `display`（`code`、`title`、`icon`、`order`），由 Provider 自己声明（`core.Displayer`）：docker 为 `DOCKER` / `Docker 容器`，process 为 `PROC` / `程序与脚本`；没有声明的 Provider 取默认值。新增来源后总览自动出现对应板块。
- `GET /stats/sparklines`（R0）：所有服务近一小时的 CPU 迷你曲线，24 段、每段 150 秒平均，空段为 `null`。
- 前端换成"实验室风格"：设计令牌与夜间/白天两套主题（首次跟随系统，点击切换并记住，加载时不闪白）、氛围层（网格、光晕、指针光斑，遵守"减少动效"）、玻璃顶栏与带编号的侧栏（768–1199px 收起为编号）、手机上的悬浮底部标签栏与"更多"面板、等宽字体 JetBrains Mono 随前端打包（ADR-0012，新增依赖 `@fontsource/jetbrains-mono`）。
- 总览重做：状态卡（`OPS · NOMINAL` / `ATTENTION` / `DEGRADED` 与读数，读数链接到筛选后的服务列表）、需要处理卡（每行一个主操作，没有需要处理的服务时不显示）、按来源分板块（取自 `/providers` 的 `display`）并带近一小时 CPU 迷你曲线（页面可见时每 30 秒一次请求）、板块头的"整组操作"。
- 状态呈现（`status/present.ts`）和主操作选择（`status/primary-action.ts`）集中成两个共用函数，带覆盖设计规范每一行的单元测试；"需要处理"现在包含不该运行却在运行、频繁重启、不健康、容器不存在，"进行中"不再算需要处理。
- 面板的内容安全策略：`index.html` 的内联主题脚本通过它的 SHA-256 哈希放行（服务器从构建出的页面现算），脚本不允许 `unsafe-inline`；增加 `font-src 'self'`。

### 新增（SPEC-0004 第二批）

- `GET /units/{id}/stats` 增加 `range`（`15m`、`1h`、`6h`、`24h`），响应带 `range` 和实际粒度 `interval`：每个服务新增 1 分钟粒度、1440 点（24 小时）的内存环形缓冲，每个点由该分钟的样本聚合（CPU 取平均、内存取最大、累计 CPU 秒数和进程数取最后一个），整分钟没有样本就没有点。不传 `range` 时行为不变。

- 服务详情重做：标题区（含服务 ID、主操作和"更多"菜单）、五格读数条、资源卡（CPU 和内存两张 uPlot 图，范围 15 分钟 / 1 小时 / 6 小时 / 24 小时，缺样本处断开，悬停提示，数据表切换，每 10 秒或每分钟刷新）、深色终端的日志卡（带时间列、跟随指示和暂停）、来源专属卡；总览的"查看日志"（`#logs`）会滚动到并聚焦日志卡。新增依赖 `uplot`（ADR-0012）。
- 服务列表重做：表格放进卡片，行高 56，来源代码列，固定在右侧的一个主操作加"更多"；手机上是与总览板块行相同的卡片列表，带迷你曲线；筛选条件随地址变化。

### 新增（SPEC-0004 第三批）

- 新建与编辑表单、未纳管、任务、任务详情、开机记录、开机详情、设置、登录、404 全部换到新外壳和新组件：页面是 `PageHead` 加 `Card`，表单按小节分成带小标题的卡片，保存栏桌面上贴窗口底部、手机上贴顶部，登录页是氛围层上居中的一张玻璃卡片。
- 总览的"配置文件无法加载"提示改成 `Card` 的警告样式；错误和警告不再用 Naive UI 的 `NAlert`，改用 `ui/Notice.vue`。
- 删除旧的 `styles.css` 和 `--ops-*` 变量；终端的 ANSI 颜色变成 `--ansi-0` … `--ansi-15` 令牌（`styles/terminal.css`）；日志面板在两种主题下都用同一套深色调色板。

### 变更（SPEC-0004 第三批修正）

- 任务列表：1024px 宽度下不再需要横向滚动，发起者和理由并到"对象"下面的第二行；所有任务动作都走中文翻译（原始动作名只在悬停提示和任务详情页的"动作代码"里），`core.AllActions()` 列出全部动作，测试保证每个动作都有翻译。
- 未纳管行的按钮间距 8px，"纳管…"为描边主按钮、"忽略"为文字按钮；设置里的"新建分组"是描边按钮（只有"创建令牌"是实心）。

### 变更（SPEC-0004 第一批）

- 服务列表只有需要处理的行有实心主按钮，其它行的直接操作是描边按钮；"未启用"（已停止且没开开机自启）是正常状态，不再给直接的"启动"按钮，启动在"更多"菜单里。服务列表的面包屑改为"概览 / 服务"；手机上筛选收进一个带数量角标的"筛选"面板。资源图表的坐标刻度字号改为整数像素（之前被 uPlot 缩小），鼠标不在图上时不再显示准星，孤立的单个样本画成点，历史不足时说明从何时开始采集。

- 总览去掉"按分组"视图：分组仍在服务列表里作筛选和批量范围；原来每个分组卡片上的启动、停止、重启本组，换成每个来源板块的"整组操作"（先预览）。
- 服务列表的状态筛选改为与总览读数一致的五组：需要处理、运行正常、进行中、手动暂停、状态未知（URL 参数 `sync` 的取值随之改变）；列表不再有 PID 和重启次数两列（它们在服务详情里）。
- 主题只有"白天 / 夜间"一个切换按钮（跟随系统只在从没点过之前生效），原来的"跟随系统 / 浅色 / 深色"三选一菜单去掉。
- "启动全部应开未开的服务"只在有两个及以上这样的服务时出现；只有一个时，它自己那一行的"启动"就是它。

### 新增（M2 第一批）

- docker Provider（SPEC-0003 A1–A8、A10）：经 unix socket 直接调 Docker Engine API（ADR-0011，固定 `v1.44`，接口白名单由测试证明）；状态映射与原因码（`container_missing`、`container_paused`、`docker_unavailable`、`oom_killed`）；事件监听（先订阅、再全量、再增量，守护进程不可用时只影响 docker 服务）；幂等的启停与原生重启；开机自启与容器重启策略同步（切换先确认、外部改动显示 `boot_mismatch`，`boot-push` / `boot-pull` 两个同步操作）；日志尾部与跟随（有无 TTY、断线续接不重复、日志驱动不可读时说明原因）；资源统计；删除即"取消纳管"，不停止容器。环境变量、挂载源路径、命令行从不读取、记录或返回。
- 伪造的 Docker 守护进程（`internal/provider/docker/dockertest`）与开发工具 `make fake-docker`，带演示容器与运行时控制命令。
- 状态里的 `reason_code`、`boot_setting`、`boot_mismatch`、`attributes`、`capability_notes`，服务视图的 `delete_stops`；新事件 `unit.status_changed`。
- 开机记录的未就绪原因增加 `provider_unavailable`。

### 修复（M2 第一批）

- 日志跟随遇到改名轮转时，若轮转恰好发生在一次空读之后，旧文件里最后写入的几行会丢失：现在切换到新文件前先读完旧文件。
- 服务停止后"健康"仍显示上一次的结果（SPEC-0003 A12）：现在所有 Provider 停止后都清除健康，重新启动后重新计算。

### 修复（M2 第一批验收后）

- 在运行但不该运行的服务（例如关掉开机自启、已手动停止的容器又被启动）不再显示"应开未开"：状态里新增 `drift`（`should_run` / `should_stop`），界面单独显示"不该运行却在运行"并单独计数。
- Docker 守护进程不可用时，其下服务的 `sync` 为新的 `unknown`（"状态未知"，状态里 `provider_unavailable: true`），不再计入"应开未开"或"需要处理"；总览每个不可用的来源只显示一条横幅，列出受影响的服务数，服务名折叠在下面。
- 有原因码时界面只显示本地化文案，服务端原文只在详情页的"技术细节"里；`docker_unavailable` 增加 `cause` 参数（`socket_missing`、`permission_denied`、`connection_refused`、`api_version_unsupported`、`timeout`）。
- 反复崩溃重启的服务不再看起来正常：所有 Provider 统一的 `flapping` 标记（默认 10 分钟内重启 3 次，`config.yaml` 的 `flapping` 可调），列表与卡片显示"频繁重启：10 分钟内 N 次"，并列入"需要处理"。
- 取消纳管 docker 服务后提示"已取消纳管"，任务列表与详情里的名称同样改为"取消纳管"（之前是"已提交删除"/"删除"）。
- Docker 面板的"已运行"显示为时长（如"1 小时 3 分"），不再是相对时间。
- 日志按大小轮转（复制后截断）时，复制过程中新写入的内容也一并复制到副本，只剩最后一次检查与截断之间的极短窗口可能丢行（此前是整个复制期间）。

### 新增（M2 第二批）

- 发现与"未纳管"收件箱（SPEC-0003 A9）：docker Provider 启用即连接（不等第一个服务），列出全部容器（含已退出的），排除已纳管（同一 Provider、同一容器名）和已忽略的；容器事件立即触发、每 `providers.docker.discover_interval`（默认 60 秒）兜底；Docker 不可用时收件箱给出原因。`Discovered` 带 `suggested`、`suggested_name`、`attributes`（与详情面板同一份白名单）。
- 接口 `GET /discovered`（可按来源筛选、`include_ignored`）、纳管 / 忽略 / 取消忽略一个对象、批量纳管与批量忽略（一个任务、每个对象一步，部分失败不影响其余，步骤带 `error_code`）；纳管走 `unit.apply`，名称不合法或重名在 `metadata.name` 字段报错，不向 Docker 发写请求，`enabled` 由当前重启策略推出。忽略列表存 SQLite（数据库结构版本 3），同名重建仍忽略。新事件 `discovered.changed`。
- 前端"未纳管"（SPEC-0003 A11）：导航角标随 `discovered.changed` 实时更新；表格列按 `attributes` 渲染（不按来源写死），行内"纳管…""忽略"，多选后批量纳管 / 忽略（一个任务，逐个显示结果与失败原因，结束给出汇总）；纳管对话框（名称默认小写、重名或不合法时在名称下报错、开机自启按容器当前重启策略预选并注明不会修改容器、受保护）；底部折叠的"已忽略"区可取消忽略；空、加载中、出错、Docker 不可用（写明原因）四种状态。新建服务页提供"纳管已有容器"入口（按 Provider 是否 `discovers`，不写死 docker）。任务列表与详情显示对象步骤。
- 伪造守护进程的 `create`、`rename`、`down` / `up` 控制命令，以及两个不纳管的演示容器（`inbox-cache`、`Inbox-Backup`）。
- 测试里连接默认的 `/var/run/docker.sock` 会立即失败（测试二进制，以及端到端测试启动的真实二进制）。

### 修复（M2 第二批验收后）

- 纳管一个正在运行、重启策略为 `no` 的容器后立即显示"不该运行却在运行"：纳管时意图按容器当时的状态设定（运行中→应运行，否则应停止），开机自启仍按重启策略；单个与批量纳管相同，纳管本身不再产生漂移。
- 幂等键先于预检：同一主体、同一 `Idempotency-Key`、同一请求重试时返回第一次的任务，不再因"已存在""已纳管""不存在"被拒（`POST /units`、`DELETE /units/...`、纳管、忽略、取消忽略）；同一键不同请求仍是 `idempotency_key_reused`。
- 开机记录的启动失败不再显示原始错误：与服务状态相同的 `start_failed` 与原因（任务步骤的 `error_code` / `error_params`），原始错误在"技术细节"里。
- 收件箱表格不再在词中断行、按钮文字完整；放不下的列在 1280px 以下隐藏、长值以"…"结尾并在悬浮提示里给出全文；手机宽度显示为卡片。纳管对话框与服务表单共用分组选择器，新分组名会标明"将新建"。
- 收件箱来源的原因码 `not_asked_yet`、`provider_unavailable` 写入接口文档。

### 变更（开发流程）

- 尚未实现的接口操作标注 `x-ops-status: planned`（取代 `x-ops-planned`），文档先行的提交也能通过 `make check`；实现时去掉标注，否则测试失败。

### 修复（M2 第二批前的复验遗留）

- 频繁重启的服务不再戴绿色的"正常"：服务行、分组卡片、详情页标题都显示警告色的"频繁重启"，总览的"正常"数字不含它，另有"频繁重启"数字。
- 来源不可用时不再显示"频繁重启"，这类服务只在横幅下，不进"需要处理"。
- 进程类服务启动失败时不再显示服务器的英文错误：状态带 `start_failed` 与原因（找不到可执行文件、不是可执行文件、工作目录不存在、没有权限、其它），原始错误只在"技术细节"里。
- 详情页时间线不再出现原始事件类型（如 `unit.status_changed`）和"未知 → 未知"这样没有变化的条目；每种事件类型都有中文说明，由测试保证。

### 变更

- 密码最短长度由 10 个字符改为 8 个字符（创建管理员、修改密码、接口定义与设置页的提示一致）。

### 新增

- 项目文档骨架：总体设计、AI 接入与安全、告警、ADR-0001 至 0009、SPEC-0001（M0 骨架）、开发与部署指南、文档规范。
- 给 AI 实现者的规则（`CLAUDE.md`）与参与流程（`CONTRIBUTING.md`）。
- 后端骨架（SPEC-0001 WP1）：Go 模块与 `Makefile`（`make check` 含格式、vet、构建、依赖方向检查和测试）；领域模型与全部扩展点接口；事件总线；`units.d/` Spec 文件存储（校验错误定位到文件、字段和行号，监听手改）；SQLite 状态存储与自动迁移；`config.yaml` 与 `OPS_*` 环境变量。
- process Provider（native Runner）：独立会话启动、输出直写日志文件、`always`/`on-failure`/`never` 重启策略与指数退避、`daemon`/`oneshot`、停止时清理整个进程树、管理器重启（包括被强杀）后按 pid + 启动时间重新接管、pidfd 监听退出（不可用时轮询 `/proc`）、日志按大小轮转与跨轮转跟随、`/proc` 资源统计；运行环境预设 `python-venv`、`shell-login`。
- 健康检查 tcp/http/cmd 与带抖动的调度器；调和器（事件驱动 + 定时全量核对、自动修复、不健康重启）；Job 引擎（单 Unit 互斥、依赖分层、演练、幂等键、策略层、落库与审计）；内置策略；开机会话。
- `ops serve` 与 `ops version`。
- REST API（SPEC-0001 WP2）：`api/openapi.yaml` 描述全部 M0 接口并标注风险等级；登录与会话（HttpOnly、SameSite=Strict Cookie，CSRF 令牌）、5 次失败锁定 5 分钟；带作用域和过期时间的 API 令牌；服务的增删改查、启停与批量操作（202 + Job，支持演练、幂等键、理由，受保护服务需确认，删除先停止）；日志（可 SSE 跟随）、事件时间线、资源统计；全局 SSE 事件流（断线续传、心跳）；Job、分组、Provider、节点、开机记录、审计查询。
- CLI：`status`、`start`/`stop`/`restart`（支持 `@group`）、`logs [-f]`、`apply -f`、`delete`、`token create`、`admin init`/`admin passwd`、`import-legacy`。
- 内嵌前端托管。
- `POST /auth/password`：登录用户修改自己的密码。
- 网页界面（SPEC-0001 WP3）：登录、总览（四类计数、应开未开置顶、一键全部启动、分组卡片、开机摘要、配置错误提示）、服务列表（按状态/分组筛选、搜索，手机上为卡片列表）、服务详情（状态与操作、实时日志的暂停/筛选/ANSI 颜色/虚拟滚动、事件时间线、只读配置）、任务、设置（令牌管理、修改密码）；状态由 SSE 实时更新，断线自动重连并显示连接状态；受保护服务操作需输入名称确认；明暗主题；全部文字走 i18n（简体中文）。

- 新建、编辑、复制、删除服务（SPEC-0002 A1）：按 Provider 模板新建；Schema 驱动的表单（界面提示来自后端的 `x-ops-*` 注解）与 YAML 双向切换，未知字段原样保留；保存前演练，返回字段错误、警告（如可执行文件不存在或不可执行、工作目录或虚拟环境不存在）与影响（如需重启、新建后保持停止）；拼错的字段名给出最接近的建议（API 和手改文件都有）；`restart_required` 在管理器重启后依然正确；"保存"与"保存并重启"；审计记录修改前后的 Spec。
- 开机自启开关与启停时顺带修改（A2）：`POST /units/{id}/actions/enable|disable`，`stop` 可带 `disable_boot`，`start` 可带 `enable_boot`。
- 健康检查宽限期 `start_period`（A6）：宽限期内失败不计数，状态显示"启动中"。
- 任务在每个页面实时更新、任务详情（每一步的状态与错误）、详情页 `links` 快捷入口、按 Job 归并的审计查询 `GET /audit/jobs`（A8）。

- 分组（SPEC-0002 A3）：`groups.d/*.yaml` 声明式分组（标题、说明、排序），`PUT/DELETE /groups/{name}`；设置页分组管理（拖动排序）；总览分组卡片按顺序排列、可折叠且不隐藏异常数、整组启停。
- 批量操作（A4）：预览即服务器演练的计划（顺序、跳过原因、受保护服务逐个确认）；部分失败时无关服务继续、依赖失败者的服务标为"已跳过"并写明原因、结束给出汇总；服务列表多选批量。
- 开机会话（A5）：新的一次开机由一个 `boot.start` 批量任务按依赖顺序拉起所有开机自启的服务；会话记录每个服务的拉起、就绪时间或未就绪原因，结论在结束时写定、管理器重启不重算；总览开机摘要三种形态；开机记录页；`ops serve --dev` 下可模拟开机。
- 部署（A7）：`make install DEST=...`（无默认目录、拒绝旧管理器目录、保留 `ops.prev`、不启停任何东西）；`deploy/ops.service` 模板；部署指南补全（首次安装、用户单元、升级、回退、备份与恢复、SSH 隧道）。

### 修复

- 开机记录里被开机任务拉起的服务偶尔显示"拉起 —"：会话只靠实时事件得知启动时间，在负载下会漏掉。现在引擎在宣布每一步变化之前先把任务落库，会话从任务的持久化记录补全启动时间，并在结束前与最终记录核对；没有被拉起的服务写明原因。
- 开机就绪判定：健康检查仍在宽限期内（甚至一次都没跑）的服务被算作就绪；一次性任务用上一轮的退出结果算作就绪；反复崩溃的服务恰好在运行时被算作就绪。现在只看本次拉起之后的状态，配置了健康检查的要求 `healthy`（新实例的健康状态从 `unknown` 开始），没有健康检查的要求连续运行满 `boot.stable_period`（默认 10 秒）；到时未就绪的原因区分 `still_starting`、`unstable`。
- 日志跟随在复制截断轮转与新写入交错时会输出半行并丢掉轮转前的行：读取可能拿到新旧拼接的内容，现在每次读取都按内容指纹核对两遍；从末尾开始跟随时从行首开始；补不回轮转前的内容时输出"此处可能缺少内容"的标记（`gap`）而不是悄悄丢弃。
- 并发压力下发现的问题：任务引擎查找步骤时的数据竞争；任务的最终审计记录晚于"已结束"状态可见；管理器在开机过程中重启后，续上的开机任务会重新拉起期间被手动停止的服务；日志跟随在复制截断轮转与新写入恰好交错时从一行中间继续读。
- 校验一次只报出一个阶段的错误（例如名称不合法时看不到未知字段和缺少的命令）；现在网页保存和手改文件都一次列出全部问题。
- YAML 模式下有两条重叠的红色提示，合并为一条；服务列表在 1024px 宽时操作按钮被截断（窄于 1200px 时让出 pid 和重启次数两列，操作列固定在右侧）；详情页的相关链接显示了两次。

- 前端事件流没有订阅 `job.updated`（以及新的 `boot.updated`、`groups.changed`），任务步骤只在任务开始和结束时刷新；现在全部订阅，并有测试保证前端订阅了后端的每一种事件。

- 浏览器验收发现的界面问题：表单/YAML 切换的选中状态与按钮错位（改为单选按钮组）；YAML 模式下校验失败只显示一句概括（现在列出每个错误的路径、行号与说明）；服务器的英文错误和系统任务原因直接显示（字段错误带稳定的 `code`/`params`，系统 Job 带 `reason_code`，界面按代码翻译）；模板把 `/path/to/program` 这类假值填进字段（改为占位提示）；长表单滚动后看不到保存按钮和模式切换（改为吸顶工具栏，不常用的字段收进"更多设置"）；开关与标签分离；服务列表在约 1024px 宽时"运行中""健康"被拆行；表格和任务详情里的链接是浏览器默认的蓝色下划线。
- 表单/YAML 切换按钮没有文字（无内容的 `NTabPane` 不渲染标签，改用 `NTab`）；从新建页直接进入编辑页时沿用上一页的草稿（同一页面实例不随路由重新初始化）。均在发布前由冒烟测试发现。

- 通过 API 新建的开机自启服务要等到下一次全量核对（默认 30 秒）才被拉起；现在在创建任务结束后立即拉起。
