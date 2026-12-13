# 部署指南

本页讲怎么把 Elysian 装到一台 Linux 服务器上，以及升级、回退、备份、远程访问、告警和外部哨兵。下文假设运行目录是 `~/Elysian`，面板监听 `127.0.0.1:7778`；换成别的目录或端口时，相应改掉命令里的路径。

## 目录里有什么

| 目录或文件 | 内容 |
|---|---|
| `~/Elysian/elysian` | 二进制（前端内嵌其中，运行时不需要 Node） |
| `~/Elysian/elysian.prev` | 上一个版本，`make install` 自动保留，用于回退 |
| `~/Elysian/config.yaml` | 监听地址等配置 |
| `~/Elysian/units.d/`、`groups.d/` | 服务与分组定义（可以手改） |
| `~/Elysian/alerts.d/`、`notify.yaml`、`secrets.yaml` | 告警规则、通知渠道与路由、渠道密钥 |
| `~/Elysian/data/ops.db` | 事件、任务、审计、会话、开机记录、资源历史 |
| `~/Elysian/run/` | 运行态：本机套接字 `elysian.sock`，被托管进程的 pid（面板重启后接管用） |
| `~/Elysian/logs/` | 被托管服务的日志 |
| `~/Elysian/acme/` | 面板自动申请的 HTTPS 证书和账号密钥（只在启用 `tls.acme` 时出现） |

运行目录只给面板自己的系统用户：目录 0700，文件 0600。面板每次启动时检查自己的文件和目录（上表里除二进制以外的各项），发现更宽的权限就自动收紧，并在日志里逐条记下（`file permissions tightened`）。只动属于面板用户的文件，不跟随符号链接；放在运行目录里的其它东西（例如自己的备份、`frp/`）不动，运行目录本身是 0700，其他用户已经进不来。

## 首次安装

需要：Linux（带 systemd 用户会话）；编译时需要 Go 1.27.5+、Node 24+ 和 pnpm。

```bash
git clone https://github.com/Aimang2002/elysian.git && cd elysian
make build
mkdir -m 700 -p ~/Elysian
make install DEST=$HOME/Elysian            # 没有默认目录，必须显式指定
cat > ~/Elysian/config.yaml <<'EOF'
listen: 127.0.0.1:7778
EOF
ELYSIAN_HOME=$HOME/Elysian ~/Elysian/elysian admin init   # 设置管理员口令
```

`make install` 只复制文件：不启动、不停止任何进程，也不碰 systemd 和 crontab。

本机的命令行走运行目录里的套接字，不需要令牌，所以 `admin init` 默认不生成任何令牌。需要从别处经 HTTP 调用命令行时，加 `--cli-token`：它另生成 `cli-token`（0600，"运维"模板，没有管理权限，90 天后过期）。以前版本生成的永不过期的令牌不受影响，不用时可以在网页上吊销。

## 作为 systemd 用户服务运行

```bash
mkdir -p ~/.config/systemd/user
cp deploy/elysian.service ~/.config/systemd/user/elysian.service   # 运行目录不是 ~/Elysian 时，改其中的路径
systemctl --user daemon-reload
systemctl --user enable --now elysian
systemctl --user status elysian
```

- **`KillMode=process` 必须保留。** 被托管的服务仍在面板的 cgroup 里；systemd 默认的 `control-group` 会在停止或重启面板时把所有服务一起杀掉。有了这一行，面板重启、升级时服务都不受影响。
- 监听地址写在 `config.yaml`（`listen: 127.0.0.1:7778`），也可以在单元里取消 `ELYSIAN_LISTEN` 那一行的注释。建议只监听本机，远程访问见下文。
- "频繁重启"的判定默认是 10 分钟内重启 3 次，可以在 `config.yaml` 里调：`flapping: {restarts: 3, window: 10m}`。
- 单元里**不要加 `--dev`**，它会打开开发用的接口。
- 用户服务默认在用户登录时才启动。要随开机启动、不必登录，执行 `sudo loginctl enable-linger <用户>`。

## 升级

```bash
cd elysian && git pull && make build
make install DEST=$HOME/Elysian      # 旧二进制保留为 elysian.prev，新二进制原子替换
systemctl --user restart elysian     # 只重启面板，被托管的服务不中断
ELYSIAN_HOME=$HOME/Elysian ~/Elysian/elysian status   # 各服务的 pid 应与升级前相同
```

数据库结构在启动时自动升级（只增加，不删除）。

## 回退

```bash
cd ~/Elysian
cp -p elysian.prev .elysian.rollback && mv -f .elysian.rollback elysian    # 原子替换回上一个版本
systemctl --user restart elysian
```

旧版本能打开新版本升级过的数据库。如果某次升级的说明里写了不兼容的变化，回退前先按下面的方法恢复升级前的备份。

## 备份与恢复

要备份的是：`config.yaml`、`units.d/`、`groups.d/`、`alerts.d/`、`notify.yaml`、`secrets.yaml`（如有）、`data/`。`run/` 和 `logs/` 不必备份。

```bash
systemctl --user stop elysian        # 只停面板，服务继续运行；保证数据库不在写入中
tar -C ~/Elysian -czf ~/elysian-backup-$(date +%F).tar.gz config.yaml units.d groups.d data $(cd ~/Elysian && ls -d alerts.d notify.yaml secrets.yaml 2>/dev/null)
systemctl --user start elysian
```

恢复：停面板 → 解包覆盖上述文件 → 启动面板。各服务会被重新接管，不会被重启。

**保留期限。** 数据库里的事件和审计记录不会一直留着：面板每小时清理一次过期的，分批删除，每批最多 5000 条，删了多少写在面板日志里。默认事件留 90 天、审计留 400 天。资源数据（主机和每个服务的分钟数据，以及主机的 10 分钟、1 小时汇总）默认留 30 天，同样每小时清理。可以在 `config.yaml` 里改（改完重启面板）：

```yaml
retention:
  events: 90d     # 至少 7d
  audit: 400d     # 至少 30d
  metrics: 30d    # 1d 到 400d
```

资源数据 30 天大约占 150–200 MB（随服务数增减）；磁盘紧张时可以调小 `metrics`。清理只看时间。告警、待审批的单子、任务记录不在这两张表里，不受影响。要长期保存审计，在清理之前把 `data/` 备份出去。

## 远程访问

面板默认只监听本机（`127.0.0.1`）。从别的电脑访问有三种形态，按自己的情况选一种：

| 形态 | 适合 | 需要设置的配置项 |
|---|---|---|
| 直接对外，面板自带 HTTPS | 服务器有公网地址，前面什么都没有 | `listen`、`tls` |
| 经自己的反向代理 | 已经有代理或隧道（在本机，或经 frp 之类的隧道转到别的机器） | `http.secure_cookies`、`http.trusted_proxies`；代理在另一台机器上时再加 `http.allow_plain_public` |
| SSH 隧道 | 只有自己用，不想对外开端口 | 不用改 |

无论哪种形态，登录限速、请求上限这些防护都在面板内部完成，效果一样（见下文"面板自己的防护"）。

### 直接对外：面板自带 HTTPS

**用证书文件**（已经有证书，或者用别的工具申请）：

```yaml
listen: 0.0.0.0:8443
tls:
  cert_file: /home/<用户>/certs/panel/fullchain.pem   # PEM，证书链
  key_file: /home/<用户>/certs/panel/privkey.pem      # PEM，私钥
```

- 路径写绝对路径。私钥只给面板的系统用户读（0600），别人也能读时启动日志里有一条警告。
- 证书续期后直接替换这两个文件：面板在之后第一次有人连上来时（至多每秒检查一次）发现文件变了，换用新证书，**不用重启**，日志里记一行 `tls certificate reloaded`。新文件读不出来（例如只换了证书、还没换私钥）时继续用旧证书，记一条警告，文件再变时再试。
- 启动时证书文件读不出来，面板不启动。

**自动申请证书**（Let's Encrypt）：

```yaml
listen: 0.0.0.0:443
tls:
  acme:
    domains: [panel.example.com]   # 一个或多个域名，不支持通配符
    email: you@example.com         # 可选：证书相关的通知
```

- 验证方式是 TLS-ALPN-01：Let's Encrypt 会连每个域名的 **443 端口**。所以域名要解析到这台服务器，外面连 443 时要直接到达面板：面板自己监听 443，或者服务器把 443 的连接原样转给面板监听的端口；中间不能有解开 TLS 的代理。监听 1024 以下的端口需要相应的权限。
- 写了 `tls.acme` 即表示同意 CA 的服务条款。
- 证书、私钥和账号密钥存在运行目录的 `acme/` 里（目录 0700，文件 0600），重启后直接使用，不重新申请。到期前 30 天自动续期；失败时 5 分钟后重试，之后间隔加倍，最长每小时一次，日志里有 `acme:` 开头的记录。拿到第一张证书之前，HTTPS 连接会失败。
- 先想用测试环境试一下：加 `directory_url: https://acme-staging-v02.api.letsencrypt.org/directory`（浏览器不信任测试证书）。也可以换成别的 ACME CA。

两种方式都是 TLS 1.2 起，登录 Cookie 自动带 `Secure`，响应带 `Strict-Transport-Security`（一年），不用另写 `http.secure_cookies`。打到 HTTPS 端口的明文请求、扫描器失败的握手不逐条记日志，第一条记下，之后每分钟至多一条汇总（`tls handshakes failed`）。

直接对外时**不要写** `http.trusted_proxies`：来源地址就是连上来的地址，按地址的限速和锁定直接生效。

**面板不会明文对外监听。** `listen` 不是本机地址（`127.0.0.1`、`::1`、`localhost`）又没有 `tls` 时，面板拒绝启动，报错说明原因。确实要这样（例如形态二里代理在另一台机器上），需要显式写 `http.allow_plain_public: true`。

### 经自己的反向代理

由代理（或"代理 + 隧道"）对浏览器提供 HTTPS，再把请求转给面板。面板这边：

```yaml
listen: 127.0.0.1:7778               # 代理在本机，或者隧道的本机一端（例如 frpc）连到这里
http:
  secure_cookies: true               # 浏览器只经 HTTPS 访问：Cookie 带 Secure，响应带 HSTS
  trusted_proxies: ["127.0.0.1/32"]  # 把请求交给面板的那一跳的地址
```

代理需要做到：

- 对浏览器提供 HTTPS，把请求原样转给面板，保留 `Host` 和请求体。
- 把真实的客户端地址追加到 `X-Forwarded-For` 的末尾。面板只采信 `trusted_proxies` 里的地址发来的这个头，从右往左取第一个不是可信代理的地址；别处发来的 `X-Forwarded-For` 一律忽略。
- 事件流（`/api/v1/events/stream`）和日志跟随是长连接：不要缓冲响应，读超时比 15 秒长（面板每 15 秒发一次心跳）。
- 面板监听的端口只让代理连到：面板和代理之间是明文。

`trusted_proxies` 写的是**最后一跳**——直接连到面板的那个程序——的地址，只写这一个地址，不写整个网段。经隧道时（例如 VPS 上的代理 → frp → 本机的 frpc → 面板），连到面板的是本机的 frpc，所以写 `127.0.0.1/32`；隧道只要原样传递请求，前面代理写进 `X-Forwarded-For` 的客户端地址就能到达面板。

没写 `trusted_proxies` 时，面板看到的来源地址都是代理的地址：所有人共用一份按地址的限速（合起来每秒 2 次口令校验，未登录的接口请求同时只能有 4 个），白名单也只能看到代理。

代理在另一台机器上、面板要监听内网地址时：

```yaml
listen: 10.0.0.5:7778
http:
  allow_plain_public: true           # 明知是明文：只在面板和代理之间的可信网络里这样用
  secure_cookies: true
  trusted_proxies: ["10.0.0.1/32"]   # 代理的内网地址
```

更好的做法是面板自己也开 TLS（上一节的 `tls.cert_file`），代理用 HTTPS 转给面板，这样就不需要 `allow_plain_public`。

改成 `secure_cookies: true` 之后，`http://<内网 IP>:7778` 这样的明文地址不再能登录（浏览器不会在明文 HTTP 下发送安全 Cookie）。要退回，把这几项改回去再重启面板。

### SSH 隧道

```bash
ssh -L 7778:127.0.0.1:7778 <用户>@<服务器>      # 然后在本机打开 http://127.0.0.1:7778
```

不用改任何配置。来源地址都是 `127.0.0.1`。

### 来源地址白名单（可选）

只允许固定的几个地址访问面板时：

```yaml
http:
  allowlist: ["203.0.113.7", "198.51.100.0/24", "2001:db8::/32"]   # 单个地址或网段
```

- 默认不开：不写或写成空列表，行为与没有这一项完全相同。
- 写了之后，来源地址不在名单里的请求（接口、网页、事件流、登录，带不带凭证都一样）在一切处理之前得到一个空的 403，连接随即断开。面板不校验凭证、不读请求体、不写数据库，也不逐条记日志：日志里每分钟一条汇总 `requests refused: client address not in http.allowlist`，带次数和至多 5 个地址。
- 检查的来源地址与限速用的相同：没写 `trusted_proxies` 时是连上来的地址，写了时是可信代理转来的客户端地址。**经代理或隧道（包括 frp）访问时，必须按上一节把代理写进 `trusted_proxies`，并让它带上真实的客户端地址**，否则所有访问者看起来都是代理的地址：名单里没有代理的地址就全部被拒，有就等于没开。面板只监听本机又没写 `trusted_proxies` 时，启动日志里会有一条警告提醒这件事。
- 本机套接字（`run/elysian.sock`）不受白名单限制。名单写错、把自己挡在外面时，在服务器上改 `config.yaml` 再重启面板即可，这期间本机的 `elysian` 命令行照常可用。
- 名单只能在配置文件里改，网页上没有入口；改完 `systemctl --user restart elysian` 生效（被托管的服务不受影响）。启动日志以一行 `http.allowlist is on` 列出生效的名单，改完看一眼。
- 名单里有不合法的条目时面板拒绝启动，报错指出是哪一条。
- 面板自带 HTTPS 时，名单外的地址仍然能完成 TLS 握手，然后才收到 403。

### 面板自己的防护

登录防护和请求上限都在面板内部完成，不依赖前面有没有别的设施，三种形态下一样生效：

- 登录请求体超过 8 KiB 直接返回 413，不留记录；不合法的用户名在审计里只记长度（`<invalid len=N>`）；同一地址失败 5 次后锁定 5 分钟，锁定期间的尝试不逐条记录，锁定结束时补一条汇总（`suppressed: N`）。
- 口令校验限速：每个地址每秒 2 次、突发 10 次；所有地址合计每秒 10 次（登录成功过的地址不占这个名额，所以别人大量撞库时你仍能登录）；同时进行的校验不超过 CPU 核数的一半。超出的尝试直接返回 429，不做校验、不留记录，日志里每 30 秒一条汇总。
- 没带有效凭证的接口请求（包括登录）每个地址同时最多 4 个（超出返回 429），全局最多 32 个（超出返回 503）；登录成功过的地址不占全局名额，所以有人占满名额时你仍能打开登录页并登录。这类请求要在 5 秒内发完请求体，请求头也要在 5 秒内发完，慢的会被断开。打开网页时加载的页面文件不受这两个上限限制。已登录的会话和令牌不受影响：受攻击时，已经登录的页面照常可用。
- 事件流和日志跟随每个登录主体最多 8 条、全局最多 64 条，超出返回 429。

这些上限的默认值就是受保护的状态，不用配置。确实需要放宽时写在 `config.yaml` 里（放宽的代价写在每一项后面）：

```yaml
http:
  limits:
    login_rate: 2              # 每个地址每秒的口令校验次数；调高后单个地址猜得更快
    login_burst: 10            # 每个地址的突发次数
    login_global_rate: 10      # 所有地址合计每秒的口令校验次数；调高后大量地址一起能占用更多 CPU
    login_concurrency: 0       # 同时进行的口令校验，0 表示 CPU 核数的一半；每次约 19 MiB 内存
    unauthenticated: 32        # 同时进行的未认证请求；调高后未登录的人能占用更多连接和内存
    unauthenticated_per_address: 4    # 其中单个地址最多占几个；调高后一个地址能占更多全局名额
    unauthenticated_read_timeout: 5s  # 未认证请求发完请求体的时限；调长后慢速客户端占名额更久
    streams_per_principal: 8   # 每个主体的事件流和日志跟随
    streams_total: 64          # 全局的事件流和日志跟随；每条占一个连接和一块缓冲
```

按地址的限速、锁定和白名单都以面板看到的来源地址为准：没有配置 `http.trusted_proxies` 时就是 TCP 对端地址，伪造的 `X-Forwarded-For` 不起作用；配置了时只采信列出的代理转来的客户端地址。

**内存。** 随来源地址或主体增长的内存表（各地址的限速和锁定、登录成功过的地址、演练生成的计划号）都有上限，满了丢掉最久没用的条目，日志里每张表一条汇总警告（`in-memory table full`），不逐条记录。面板启动时把 Go 的软内存上限设为 256 MiB：接近它时垃圾回收更勤，堆不再随意增长；它不是硬上限，不会让面板因此退出。需要时在 `config.yaml` 里改（至少 64）；启动面板的环境里设了 `GOMEMLIMIT` 时以它为准：

```yaml
memory_limit_mib: 256
```

**磁盘。** 面板每分钟检查一次 `data/` 所在磁盘的可用空间。低于 1 GiB 或 5% 时停止写资源历史（资源页的历史曲线从这时起留空），并发出 `critical` 告警"数据盘空间不足"（`data_disk_low`）；低于 256 MiB 时审计不再记录成功的演练。腾出空间后一分钟内恢复，日志里各有一行。写库失败时面板只记日志，不会退出。

## 安全须知

面板自己挡得住的，都已经在面板里做了（上文的限速和上限、文件权限、只有人能改的设置）。下面几条是面板管不到、需要部署者知道的事实，以及相应的建议。

**被托管的服务和面板是同一个系统用户。** 面板以哪个用户运行，它启动的服务就以哪个用户运行。所以一个被托管的服务一旦被攻破（例如机器人程序有远程执行漏洞），攻击者就拥有这个用户能做的一切：

- 读写运行目录：数据库、服务定义、`secrets.yaml`；
- 连上运行目录里的本机套接字，等于本机管理员；
- 如果 `http.trusted_proxies` 里有本机地址，还能在请求里自称任意来源地址，按地址的限速和令牌的来源地址条件对它不起作用。

这不是面板的权限设置能挡住的。建议：

- 不要让面板的系统用户加入 `sudo` 组，也不要给它免密码的 `sudo`。
- 只托管你信任的程序；对外提供服务的程序（机器人、网页服务）保持更新。
- `http.trusted_proxies` 只写实际转发请求的代理的地址，不写整个网段。

**面板访问 Docker 等于 root。** 能访问 `/var/run/docker.sock` 的用户可以启动特权容器，等同 root。面板只用其中一小组只读和启停接口，但这个能力属于运行面板的系统用户，被攻破的托管服务同样能用。建议：只有确实要用面板管理容器时才把这个用户加入 `docker` 组，并把这当作给了它 root；不需要时在 `config.yaml` 里关掉 Docker 来源（`providers: {docker: {enabled: false}}`）。

**令牌和 AI 代理。** 令牌和代理的权限在网页上随时可查；不再使用的及时吊销。按服务限定范围的令牌和代理只看得到范围内的服务、任务和事件。

## 接入通道：别把自己锁在门外

frpc、反向代理这类服务是**接入通道**：面板和 SSH 都要经过它们。一旦在远程把它停掉，你就再也连不进来，只能到机器前面去恢复。

所以面板提供一个只能在配置文件里改的开关，**没有任何接口能改它**（远程登录者、被盗的令牌或 AI 都无法先解锁再关闭）：

```yaml
policy:
  access_path: locked                # locked | confirm | off，默认 confirm
  access_path_recovery_timeout: 30s  # 重启接入通道后，等它恢复的时间
```

| 档位 | 管理员（网页、本机命令行） | 令牌、AI |
|---|---|---|
| `locked` | 拒绝一切关闭动作 | 拒绝 |
| `confirm`（默认） | 输入名称确认后可以关闭，可设"N 分钟后自动恢复" | 只有带 `access_path:close` 权限的令牌可以 |
| `off` | 与普通受保护服务相同 | 按普通权限 |

- "关闭"指停止、禁用、删除、取消纳管，以及通过修改定义让它不再可用：去掉接入通道标记、改掉开机自启（`enabled`）、改它的来源或来源设置（`provider`，以及 `systemd`、`docker`、`process` 这一节：管理的是哪个对象、怎么运行）。`locked` 档下这些修改对任何人都返回 403（`access_path_locked`），错误里列出涉及的字段。标题、分组、标签、链接、健康检查、依赖、通知和 `access_check` 照常可以在网页上改。**重启在任何档位都允许**。
- 另建一个普通服务去管理同一个 systemd 单元或容器（之后就能按普通服务停掉它）会被拒绝：接入通道的对象只能由它自己的单元管理。
- 批量操作和整组操作会跳过接入通道，计划里写"跳过：接入通道"。
- 改档位后要重启面板（`systemctl --user restart elysian`，被托管的服务不受影响）。
- `locked` 下确实要停掉它时，只能在这台机器的本机终端里执行 `systemctl --user stop <单元>`。

**把一个服务标成接入通道**：在它的定义里加字段，只有管理员能设置：

```yaml
spec:
  provider: systemd
  enabled: true
  access_path: true                                   # 同时具备"受保护"的全部行为
  access_check: {http: "http://127.0.0.1:7400/api/status", expect: frp_all_running}
  systemd: {scope: user, unit: frpc.service}
```

`access_check` 可选：重启后除了服务回到运行，还要这个本机地址报告正常，才算恢复。

- **重启时有看门狗**：停止 → 启动 → 等待恢复在服务器上一次完成；规定时间内没恢复就再启动一次。
- **自动恢复**：`confirm` 档下停止时可以选"N 分钟后自动恢复"。它由 systemd 的临时定时器执行，这期间面板被关掉也照样会恢复。

## 管理系统级服务

面板对 systemd 系统级服务（`scope: system`）能做什么，和运行面板的账户在这台机器上能做什么一样，由系统自己判断，面板不另设规则（SPEC-0015）。面板观测系统级服务时事先问系统，不允许的操作不显示按钮，服务详情里写明"面板以 <账户> 运行，系统不允许它操作这个服务"。万一事先的判断和实际不一致（例如规则刚改），操作在 systemd 拒绝时失败，错误写明账户、操作和单元名。用户级服务不受这些影响；面板自己所在的单元任何时候都不能管。

**默认：普通账户运行时只能看。** 按上文作为用户服务运行时，系统级服务可以纳管、看状态、日志（读系统日志要 `adm` 组）和资源，不能启动、停止、重启，也不能改开机自启。

**推荐：用 polkit 只给面板运行账户放行需要的几个服务。** 规则由管理员自己放在 `/etc/polkit-1/rules.d/`（需要 root，面板不替你写），例如 `/etc/polkit-1/rules.d/50-elysian.rules`：

```javascript
// 允许面板运行账户启动、停止、重启这几个系统服务
polkit.addRule(function (action, subject) {
    var units = ["example.service", "example-worker.service"];
    if (action.id == "org.freedesktop.systemd1.manage-units" &&
        subject.user == "<面板运行账户>" &&
        units.indexOf(action.lookup("unit")) >= 0) {
        var verb = action.lookup("verb");
        if (verb == "start" || verb == "stop" || verb == "restart") {
            return polkit.Result.YES;
        }
    }
});
```

- polkit 自动读取新规则，不用重启面板。面板把系统的回答缓存约 1 分钟，之后按钮出现或消失。
- 要在面板里改这些服务的开机自启，还要放行 `org.freedesktop.systemd1.manage-unit-files` 和随后的重新加载 `org.freedesktop.systemd1.reload-daemon`。这两项不区分单元：放行后这个账户能启用、禁用任何单元文件，并让 systemd 重新加载配置。确实需要时再加：

```javascript
polkit.addRule(function (action, subject) {
    if ((action.id == "org.freedesktop.systemd1.manage-unit-files" ||
         action.id == "org.freedesktop.systemd1.reload-daemon") &&
        subject.user == "<面板运行账户>") {
        return polkit.Result.YES;
    }
});
```

**以 root 运行面板：** 能管所有系统服务，不需要 polkit 规则。代价是面板和它启动的所有服务都以 root 运行（见"安全须知"：被托管的服务和面板是同一个系统用户），面板或任何一个被托管的服务一旦被攻破，就等于整台主机被攻破。只在能接受这个代价时这样做。

**提醒：** 运行账户在 `docker` 组里时，它本身就接近 root 权限（见"安全须知"）。给它放行系统服务之前，先想清楚它现在已经能做什么。

## Docker

面板通过 unix socket 直接调用 Docker Engine API，要求运行面板的用户能访问 `docker.sock`（通常是在 `docker` 组里）。面板只会列出、查看、启停、重启、改重启策略、读日志和资源，没有创建、删除容器或在容器里执行命令的功能。

```yaml
providers:
  docker:
    enabled: true                    # 没有 Docker 的机器上设为 false
    socket: /var/run/docker.sock
    timeout: 10s
    discover_interval: 60s           # 定期重新发现未纳管的容器（容器事件会立即触发）
```

需要 Docker Engine API `v1.44` 以上。不满足时 Docker 服务显示"Docker 不可用"和原因，其他服务不受影响。

## 告警通知

渠道、路由和夜间时段在 `~/Elysian/notify.yaml`，也可以在"设置 → 通知渠道与路由"里改；规则的覆盖在 `alerts.d/`。**渠道密钥只写在服务器上的 `~/Elysian/secrets.yaml`**，面板和接口永远只显示"已配置 / 未配置"。

1. 建文件并收紧权限（不是 0600 时整个文件不会被使用，设置页会提示）：

   ```bash
   install -m 600 /dev/null ~/Elysian/secrets.yaml
   ```

2. 用编辑器填写，名字与渠道的 `secret_ref` 对应，用不到的删掉：

   ```yaml
   onebot_token: <OneBot HTTP 的 access token，没设就不填>
   bark_key: <Bark App 里的设备 key>
   serverchan_key: <Server酱 的 SendKey>
   # webhook_key: <自定义 webhook 的签名密钥>
   # smtp_password: <邮箱的 SMTP 密码或授权码>
   ```

   改完立即生效，不用重启面板。

3. 在"设置 → 通知渠道与路由"里补全渠道：
   - QQ：填 OneBot 11 HTTP 地址（LLOneBot、NapCat 等，例如 `http://127.0.0.1:3000`）和接收通知的群号或 QQ 号；"依赖的服务"填这个 QQ 客户端在面板里的服务 ID，它挂了时面板会知道 QQ 渠道不可用。
   - Bark、Server酱：地址留空即用官方服务器。
   - "面板地址"填你访问面板用的地址，通知里的链接用它。
4. 每个渠道点"发送测试"，确认收到。`critical` 级别建议至少配两个渠道。

## 主机资源

面板自己采样 CPU、内存、GPU、磁盘、网络、温度和电源，不需要额外安装。`config.yaml` 里可选：

```yaml
host:
  nvidia_smi: /usr/bin/nvidia-smi    # 默认从 PATH 里找；没有 NVIDIA 卡时不用填
  net_exclude: [lo, "veth*", "br-*"] # 不显示的网卡（支持通配），写了就替换这三项默认值
  # interval: 5s                     # 记录间隔，至少 1s
```

- NVIDIA 卡：面板常驻一个 `nvidia-smi` 采样进程，卡住时自动重启；驱动出错时资源页会显示错误原因。没有 GPU 时显示"无 GPU"。
- 历史数据每分钟一行，保留 7 天，约几 MB，存在数据库里，备份时一起备份。
- 资源页的刷新间隔可以在页面上改（0.1–60 秒），只影响显示，不影响记录间隔。
- 笔记本当服务器时，断开交流电 30 秒后会发 `critical` 告警，电量低于 20% 时再提醒一次。

## 外部哨兵

服务器整台断电、断网时，它自己发不出任何通知。所以可以在**另一台机器**（例如 VPS）上运行 `elysian sentinel`：每 60 秒请求一次面板的 `/api/v1/healthz`，连续 3 次失败发"服务器失联"，之后每 30 分钟提醒一次，恢复后发"服务器已恢复"并附失联时长。它只用邮件、Bark、Server酱（不依赖被监控的服务器），不需要数据库，也不需要面板的令牌。

在那台机器上：

```bash
# 二进制就是 elysian（同一个文件）
install -m 755 elysian ~/.local/bin/elysian
mkdir -p ~/.config/elysian-sentinel ~/.config/systemd/user
cp deploy/sentinel/config.yaml.example ~/.config/elysian-sentinel/config.yaml
install -m 600 /dev/null ~/.config/elysian-sentinel/secrets.yaml
# 编辑 secrets.yaml：smtp_password（用 Bark / Server酱 时另填 bark_key / serverchan_key）
# 编辑 config.yaml：url（面板的健康地址，必填），以及 channels 里的 smtp_host、username、to 等
~/.local/bin/elysian sentinel --check     # 校验配置和凭证
~/.local/bin/elysian sentinel --test      # 每个渠道发一条测试消息
cp deploy/sentinel/elysian-sentinel.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now elysian-sentinel
sudo loginctl enable-linger "$USER"      # 没有登录会话时也保持运行
```

启动后会收到一条"哨兵已启动"（`startup_notice: false` 可关闭）。想演练一次：在服务器上停掉通往面板的隧道或反向代理几分钟，约 3 分钟后应收到"服务器失联"，恢复后收到"服务器已恢复"。

## 从旧版本（曾用名 Hearth、Operations）升级

Elysian 曾用名 Hearth（命令 `hearth`）和更早的 Operations（命令 `ops`）。从旧版本升级时，这些旧名字仍然兼容：

| 旧名字 | 兼容方式 |
|---|---|
| 环境变量 `HEARTH_*` 和 `OPS_*`（`HOME`、`LISTEN`、`TOKEN`、`SERVER`、`LOG_LEVEL` 等） | 没设对应的 `ELYSIAN_*` 时照样生效，日志里提示改名；同时设了多个时新名字优先（`ELYSIAN_*`，其次 `HEARTH_*`） |
| 本机套接字 `run/hearth.sock`、`run/ops.sock` | 命令行在 `run/elysian.sock` 不存在时改连旧的 |
| 哨兵配置目录 `~/.config/hearth-sentinel/`、`~/.config/ops-sentinel/` | `~/.config/elysian-sentinel/` 不存在时用旧目录 |

以下名字没有改，也不需要改：数据库文件 `data/ops.db`、服务定义里的 `apiVersion: ops/v1`、凭证前缀 `ops_pat_` / `ops_agt_` / `ops_ses_`。
