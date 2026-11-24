# API

| 项 | 内容 |
|---|---|
| 状态 | 草案（M0 实现时补全） |

接口定义的唯一事实来源是仓库根目录的 [`api/openapi.yaml`](../../api/openapi.yaml)。本页只写约定，不重复接口列表。

## 约定

| 项 | 约定 |
|---|---|
| 前缀与版本 | `/api/v1`；破坏性变更才升大版本 |
| 格式 | JSON；时间用 RFC 3339；时长用带单位的字符串（如 `15s`） |
| 命名 | 路径用小写加连字符，字段用 `snake_case` |
| 错误 | `{ "error": { "code", "message", "hint", "details" } }`，`code` 是稳定的枚举 |
| 变更操作 | 返回 `202` 和 Job；支持 `dry_run`、`Idempotency-Key`、`reason` |
| 分页 | 游标分页：`limit` + `cursor`，响应带 `next_cursor` |
| 实时 | SSE；支持 `Last-Event-ID` |
| 认证 | 浏览器用会话 Cookie；程序用 `Authorization: Bearer <令牌>` |
| 风险标注 | 每个操作带 `x-ops-risk`（R0 至 R3），见 [AI 接入与安全](../architecture/ai-access.md) |

## 修改接口的步骤

1. 在规格里写明接口变更。
2. 修改 `api/openapi.yaml`，包括 `summary`、`description` 和 `x-ops-risk`。
3. 重新生成前端类型。
4. 实现后端，补测试。
5. 更新 `CHANGELOG.md`。

## 待补

- [ ] 错误码清单
- [ ] 事件类型与载荷清单
- [ ] 令牌作用域与接口的对应表
