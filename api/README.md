# api/

`openapi.yaml` 放在这里，是接口的唯一事实来源（M0 WP2 创建）。`internal/api` 的测试会检查路由表与它一一对应、每个操作都有 `summary`、`description` 和 `x-ops-risk`，且风险等级一致。约定见 [docs/api/README.md](../docs/api/README.md)。
