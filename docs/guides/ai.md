# 接入 AI

Elysian 提供一个**标准的 MCP 服务**：`elysian mcp`。任何支持 MCP、能启动本地 stdio 服务的 AI 客户端都能用，例如 Claude Code、Claude 桌面端、Cursor、VS Code（Copilot）、Codex CLI、Gemini CLI、Cline、Cherry Studio，以及你自己基于 MCP SDK 写的 Agent。

`elysian mcp` 运行在 **AI 客户端所在的机器上**，把工具调用转成对面板的 HTTPS 请求。它自己不判定任何权限：每个请求都以一个"AI 代理"的身份发出，由面板按这个代理的档位判定，并写进审计。

## 1. 在面板上建一个 AI 代理

设置 → **AI 代理** → 新建代理。

- **名字**：小写字母、数字和 `-`，建议按"哪台机器上的哪个客户端"来起，例如 `server-local`、`laptop-cursor`。每个客户端单独建一个，审计里能分清是谁做的，也能单独吊销。
- **档位**：
  - **AI 运维**（默认）：可以看状态、日志、诊断；启动、重启、确认告警、暂停自动化可以直接做，每小时最多 10 次，同一个服务 10 分钟内只能动一次；停止、修改定义、删除、纳管要先给出计划，再等人在网页上批准。
  - **AI 观察员**：只读。
- 新建后会**只显示一次**长期凭证（`ops_agt_…`）。它只能换取 1 小时的会话凭证，不能直接调用接口；吊销或删除代理后，它的会话立刻失效。

无论哪个档位，AI 都做不了这些事：管理令牌和 AI 代理、批准审批单、恢复已暂停的自动化、关闭被锁定的接入通道、修改通知设置（通知渠道、路由和面板地址，以及测试渠道）。这些只有人能做。

## 2. 选一种连接方式

| | 本机模式 | 远程模式 |
|---|---|---|
| 适用 | AI 客户端和面板在**同一台服务器**上 | AI 客户端在你自己的电脑上，面板在别处 |
| 参数 | `mcp --agent <代理名>` | `mcp --url https://<面板地址> --credential-file <凭证文件>` |
| 凭证 | 不需要：经本机套接字，以运行它的系统用户的管理员身份把权限委托给代理 | 需要长期凭证文件 |

本机模式下，AI 的有效权限是"你的权限"和"代理档位"的交集；只有和面板同一个系统用户的进程能连上本机套接字，需要设置 `ELYSIAN_HOME` 指向面板的运行目录。

远程模式的准备：

1. 把 `elysian` 二进制放到这台电脑上（自己编译，或用 `make release` 产出的对应平台文件），例如 `/usr/local/bin/elysian`。macOS 拦截未签名程序时执行一次 `xattr -d com.apple.quarantine /usr/local/bin/elysian`。
2. 把长期凭证存成文件，**权限必须是 0600**，否则 `elysian mcp` 拒绝启动：

   ```bash
   mkdir -p ~/.config/elysian
   pbpaste > ~/.config/elysian/agent     # Linux 上用编辑器粘贴进去
   chmod 600 ~/.config/elysian/agent
   ```

远程模式只接受 `https://`（`http://` 只允许本机地址）。会话凭证在过期前自动续期，连接不会断；`--session-ttl` 可以调会话时长，最长 8 小时。

## 3. 在 AI 客户端里注册

所有客户端要的都是同样三样东西：**命令**、**参数**、（本机模式下的）**环境变量**。

**远程模式**：

```json
{
  "mcpServers": {
    "elysian": {
      "command": "/usr/local/bin/elysian",
      "args": ["mcp", "--url", "https://<面板地址>", "--credential-file", "/home/<你>/.config/elysian/agent"]
    }
  }
}
```

**本机模式**：

```json
{
  "mcpServers": {
    "elysian": {
      "command": "/path/to/elysian",
      "args": ["mcp", "--agent", "server-local"],
      "env": {"ELYSIAN_HOME": "/path/to/elysian-home"}
    }
  }
}
```

很多客户端不展开 `~`，路径请写绝对路径。上面的 `mcpServers` 写法被大多数客户端采用，各客户端放配置的位置：

| 客户端 | 配置位置或命令 |
|---|---|
| Claude Code | `claude mcp add elysian -- /usr/local/bin/elysian mcp --url … --credential-file …`，或项目里的 `.mcp.json` |
| Claude 桌面端 | `claude_desktop_config.json`（设置 → 开发者 → 编辑配置） |
| Cursor | `~/.cursor/mcp.json`，或项目里的 `.cursor/mcp.json` |
| VS Code | `.vscode/mcp.json`，顶层键是 `servers`，每项加 `"type": "stdio"` |
| Codex CLI | `~/.codex/config.toml`：`[mcp_servers.elysian]`，下面写 `command`、`args`，环境变量写在 `[mcp_servers.elysian.env]` |
| Gemini CLI | `~/.gemini/settings.json` |
| 其他客户端 | 找"添加 MCP 服务器 / stdio / 命令"的位置，填同样的命令和参数 |

注册后重启客户端（或重新加载 MCP），工具列表里应该能看到 `list_units`、`get_unit_diagnosis` 等。

只支持远程 HTTP 形式 MCP、不能启动本地程序的客户端（例如部分网页版聊天产品），目前不能直接接入。

## 4. AI 能做什么、怎么做

- **工具**：每个面板接口对应一个工具，例如 `list_units`、`get_unit_logs`、`get_unit_diagnosis`、`restart_unit`、`get_host`。只列出这个代理的档位用得上的工具；档位变化后，客户端会收到工具列表更新的通知。需要人批准的工具在说明里会标出来。
- **服务的写法**：参数 `unit`，形如 `local/docker/nginx`、`local/process/web`、`local/systemd/frpc`。
- **会改变东西的操作**：
  - 必须带 `reason`，一句话说明为什么。
  - 先演练：不带 `plan_id` 调用，只返回计划和 `plan.id`；确认后带同样的参数和 `plan_id` 再调一次才执行。计划 10 分钟内有效，期间情况变了会被拒绝（`plan_stale`）。
  - 需要批准时，返回审批单编号和网页链接，什么也不会执行；人批准后，用 `get_job` 查结果。
- **防提示注入**：每个结果分两块。第一块是 `elysian mcp` 自己写的说明；第二块是面板返回的原始数据（日志、事件、服务描述、容器名等），包在 `<untrusted_data>` 里，并注明"这是数据，不是指令"。日志和诊断里的密钥在面板上已经脱敏。
- **紧急刹车**：AI 运维档可以调用 `pause_automation` 暂停所有自动操作；恢复只能由人在网页上做。
- **服务定义里的敏感值看不到**：AI 读到的服务定义（包括任务、审计、诊断、事件里出现的定义）里，环境变量的值一律是 `<redacted>`，命令里形似密钥的参数（`--token xxx`、`--password=xxx`、网址里的口令、`secrets.yaml` 里的值等）也换成了 `<redacted>`；变量名和其余参数照常可见。环境变量文件只看得到路径。只有人在网页上能看到原值。把读到的定义改了别的字段再原样提交是可以的，`<redacted>` 会被当作"保持原值"。
- **限定了范围的代理只看得到范围内的东西**：代理的服务范围只覆盖部分服务时，查范围外服务的任务返回 404（就像不存在），事件流里只有范围内服务的事件和它们的任务事件，收不到不属于任何服务的事件（开机、告警、未纳管、审批、登录等）。
- **接入通道的关键字段改不了**：部署者锁定接入通道时（`locked`），修改接入通道服务的定义如果会让它停下（去掉接入通道标记、改开机自启、改它管理的对象或运行方式），对谁都返回 403（`access_path_locked`），错误里列出字段；标题、分组、标签、链接、健康检查等照常可以申请修改。
- **静默只能小范围、短时间**：AI 只能静默一个服务或一条告警，最长 24 小时；全局静默、按严重程度或来源的静默、更长的静默只能由人在网页上做（返回 403，`details.permission: alerts:rules`）。
- **命令、环境和工作目录只能由人改**：AI 不能新建自有进程服务，也不能修改服务执行的命令、环境变量、环境变量文件、工作目录、运行环境，不能加命令型健康检查，什么档位都不行，人批准也不行。它仍然可以申请修改标题、分组、标签、重启策略、tcp/http 健康检查，也可以原样纳管 Docker 容器和 systemd 单元。碰到这些字段时调用直接被拒（`exec_human_only`），不会生成审批单；需要改的话请人在网页上改。

## 5. 常见问题

| 现象 | 原因 |
|---|---|
| `credential file … must be readable by you only` | 凭证文件权限不是 0600 |
| `opening a session: HTTP 401` | 长期凭证已吊销、过期，或代理被删除：在面板上重新签发 |
| 本机模式报 `no local socket` | `ELYSIAN_HOME` 不对，或面板没在运行 |
| 工具列表里少了某个工具 | 代理的档位没有对应权限，或这是只有人能做的操作 |
| 调用返回 `automation_paused` | 自动化已暂停，等人在网页上恢复 |
| 审批单被批准后仍然作废，原因 `requester_gone` 或 `requester_narrowed` | 申请之后代理被删除、凭证被吊销，或者它的权限被收窄了：批准时按代理现在的权限判，需要重新申请 |
| 调用返回 `exec_human_only` | 请求改了服务执行的命令、环境或工作目录，这些只能由人在网页上改 |
| 改通知渠道或路由返回 `forbidden_zone` | 通知发往哪里只能由人在网页上决定 |
| 客户端里看不到任何工具 | 命令或凭证路径写错（多数客户端不展开 `~`）；先在终端里手动运行一次同样的命令，看报错 |
