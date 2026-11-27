# ADR-0015 systemd 经 D-Bus 对接（引入 godbus/dbus），日志用 journalctl，资源读 cgroup

| 项 | 内容 |
|---|---|
| 状态 | 已采纳 |
| 日期 | 2026-11-27 |
| 关联 | [总体设计](../architecture/overview.md) 6.4；ADR-0004、ADR-0011；SPEC-0005 |

## 背景

M3 要接入 systemd 服务（SPEC-0005 A1）。需要的能力：

- 读取单元状态；
- 状态变化的推送；
- 用户级单元的启动、停止、重启、开机自启；
- 读日志；
- 读资源。

总体设计 6.4 已经定下"经 D-Bus 对接，订阅 `PropertiesChanged`，日志走 journald"，但当时没有决定具体的库。`CLAUDE.md` 的依赖白名单里没有 D-Bus 库，引入新依赖需要 ADR。

这台服务器的 systemd 是 249 版，使用 cgroup v2，用户级 journal 可以读。

## 决策

1. **状态、控制、推送经 D-Bus，使用 `github.com/godbus/dbus/v5`**：
   - 它是纯 Go 实现，不需要 cgo，没有其它第三方依赖，BSD-2-Clause 许可；
   - 它是 systemd 生态里事实上的标准 Go 库，`coreos/go-systemd` 也建立在它之上；
   - 不引入 `go-systemd`：我们只需要很少几个方法，自己封装更容易限定能力边界，同 ADR-0011 的思路。
2. **方法白名单**：Provider 只封装下面这些方法，测试证明不会调用白名单之外的成员。

   | 对象 | 方法 / 信号 |
   |---|---|
   | `org.freedesktop.systemd1.Manager` | `GetUnit`、`LoadUnit`、`ListUnitsByPatterns`、`ListUnitFilesByPatterns`、`StartUnit`、`StopUnit`、`RestartUnit`、`EnableUnitFiles`、`DisableUnitFiles`、`Reload`、`Subscribe`；信号 `JobRemoved`、`UnitNew`、`UnitRemoved` |
   | `org.freedesktop.DBus.Properties` | `Get`、`GetAll`；信号 `PropertiesChanged` |

   - 系统总线只调用读取类方法：`GetUnit`、`LoadUnit`、`ListUnitsByPatterns`、`Get`、`GetAll`。
   - 控制类方法只在用户总线上调用，代码结构上就分开。
3. **日志用 `journalctl` 子进程**，参数是 `-u <单元> -o json`，用户级加 `--user`，跟随时加 `-f`。
   - journald 没有稳定的 D-Bus 读日志接口，`sd-journal` 需要 cgo。
   - JSON 输出格式稳定，解析很小。
   - 子进程的参数由代码固定拼装，单元名经过校验，不经过 shell。
4. **资源读 cgroup v2 文件**：用单元的 `ControlGroup` 属性定位目录，读 `cpu.stat`、`memory.current`、`cgroup.procs`。不调用 `systemd-cgtop` 之类的工具。
5. **自动恢复定时器用 `systemd-run --user --on-active=… --unit=ops-restore-<名称>`**（ADR-0013 第 4 条）。它是 A4 唯一会创建单元的地方：只创建临时定时器，名字有固定前缀，目标只能是已纳管的接入通道单元。
6. **测试用伪造的 systemd**（`cmd/fake-systemd`）：在私有总线上（`dbus-daemon --session --address=…`，或纯 Go 的进程内总线）导出我们用到的那部分接口，并提供一个可替换的 `journalctl` 假实现。不在真实 systemd 上跑自动化测试。

## 备选方案

| 方案 | 没选的原因 |
|---|---|
| 调用 `systemctl` 命令行 | 要解析文本；没有推送，只能轮询；每次都起子进程。`systemctl show` 虽然是键值格式，但拿不到状态变化 |
| `coreos/go-systemd/v22` | 功能多出很多，能力边界只能靠自觉；它的 `sdjournal` 需要 cgo；我们用到的部分很小 |
| 自己实现 D-Bus 协议 | 线路协议和认证（EXTERNAL / SO_PEERCRED）细节多，出错面大，不值得 |
| 日志经 journald 的 `Journal` D-Bus 接口或直接读 journal 文件 | 前者不存在稳定接口；后者格式复杂且依赖内部实现 |

## 后果

- 新增一个第三方依赖 `github.com/godbus/dbus/v5`：
  - 加入 `CLAUDE.md` 的白名单，并锁定版本；
  - 升级时对照白名单里的方法重新测试。
- Provider 的能力边界一目了然：系统总线只读，用户总线只能做白名单里的事。
- 日志依赖服务器上有 `journalctl`。不可用时，日志功能返回 `logs_unavailable` 并写明原因，其它功能不受影响。
- 伪造的 systemd 需要维护，并跟着白名单的变化更新，和 `fake-docker` 一样。
- 将来如果要控制系统级单元（需要 polkit 规则或 root），必须先修改本 ADR 并写新的规格。
