# 部署指南

| 项 | 内容 |
|---|---|
| 状态 | 草案（M0 不包含线上部署；本页在 M1 之前补全） |

## 运行目录

线上运行目录是 `~/Operations`，与源码仓库分开。布局见 [总体设计](../architecture/overview.md) 17.3。

## 端口

| 端口 | 用途 |
|---|---|
| 7777 | 线上面板（经 frp 和 VPS 的 nginx 对外） |
| 7778 | 迁移期间新旧并行时的新实例 |
| 7790 | 开发实例 |

## 迁移

从旧管理器切换到新系统的步骤见 [总体设计](../architecture/overview.md) 第 18 节。**frp 最后迁移，且全程不重启 frpc。**

## 待补

- [ ] 构建与安装步骤
- [ ] systemd 用户单元 `ops.service`。注意（WP1 实现时确认）：单元必须设置 `KillMode=process`，否则 systemd 停止或重启 `ops.service` 时会按 cgroup 结束所有子进程，也就是全部被托管的服务（违反 ADR-0006）。被托管的进程虽然在独立会话里，但仍在管理器的 cgroup 中
- [ ] 首次初始化（创建管理员）
- [ ] 升级与回退
- [ ] 备份与恢复（`units.d/`、`config.yaml`、`secrets.yaml`、`data/ops.db`）
- [ ] nginx 与 frp 侧的配置
