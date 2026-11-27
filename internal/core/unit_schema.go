package core

// UnitSchema is the JSON Schema of the generic (provider-independent)
// part of a unit document, with x-ops-* UI annotations (vocabulary in
// docs/guides/development.md). The API fills in the probe types and the
// probe-specific health fields from the probe registry ("x-ops-probes").
// Everything here applies immediately (x-ops-effect: immediate).
const UnitSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "服务",
  "type": "object",
  "required": ["metadata", "spec"],
  "properties": {
    "metadata": {
      "type": "object", "title": "基本信息", "x-ops-order": 10, "required": ["name"],
      "properties": {
        "name": {"type": "string", "title": "名称", "pattern": "^[a-z0-9][a-z0-9._-]{0,62}$",
          "description": "小写字母、数字、点、下划线或连字符；创建后不可修改。", "x-ops-immutable": true, "x-ops-order": 10},
        "title": {"type": "string", "title": "显示名", "x-ops-order": 20},
        "group": {"type": "string", "title": "分组", "x-ops-widget": "group-ref", "x-ops-order": 30},
        "tags": {"type": "array", "items": {"type": "string"}, "title": "标签", "x-ops-widget": "tags", "x-ops-order": 40, "x-ops-advanced": true}
      }
    },
    "spec": {
      "type": "object", "title": "运行设置", "x-ops-order": 20, "x-ops-effect": "immediate",
      "properties": {
        "provider": {"type": "string", "title": "来源", "x-ops-immutable": true, "x-ops-hidden": true},
        "enabled": {"type": "boolean", "title": "开机自启", "description": "开机后是否自动运行；不影响现在是否在运行。", "default": false, "x-ops-order": 10},
        "protected": {"type": "boolean", "title": "受保护", "description": "停止、重启、删除时需要输入名称确认。", "default": false, "x-ops-order": 20},
        "access_path": {"type": "boolean", "title": "接入通道", "description": "这是对外访问的通道（例如 frpc）。远程能否关闭它由部署者的 policy.access_path 决定；只有管理员会话或本机通道可以设置。", "default": false, "x-ops-order": 22, "x-ops-admin-only": true},
        "access_check": {
          "type": "object", "title": "恢复判定", "x-ops-order": 24, "x-ops-advanced": true, "x-ops-optional-section": true,
          "description": "重启后除了单元回到运行，还要这个本机探测通过才算恢复。",
          "properties": {
            "http": {"type": "string", "title": "探测地址", "description": "只应指向本机，例如 http://127.0.0.1:7400/api/status"},
            "expect": {"type": "string", "title": "判定", "enum": ["frp_all_running"],
              "x-ops-enum-labels": {"frp_all_running": "frpc 报告的所有代理都在运行"}}
          }
        },
        "auto_repair": {"type": "boolean", "title": "自动修复", "description": "应运行却停止时自动拉起；留空使用来源的默认值。", "x-ops-widget": "tri-state", "x-ops-order": 30, "x-ops-advanced": true},
        "depends_on": {
          "type": "array", "title": "依赖", "x-ops-order": 40,
          "items": {"type": "object", "required": ["unit"], "properties": {
            "unit": {"type": "string", "title": "服务", "x-ops-widget": "unit-ref"},
            "condition": {"type": "string", "enum": ["started", "healthy"], "default": "started", "title": "条件",
              "x-ops-enum-labels": {"started": "已启动", "healthy": "已健康"}}
          }}
        },
        "health": {
          "type": "object", "title": "健康检查", "x-ops-order": 50, "x-ops-optional-section": true, "required": ["type"],
          "properties": {
            "type": {"type": "string", "title": "方式", "x-ops-probes": true, "x-ops-order": 10},
            "interval": {"type": "string", "default": "15s", "title": "间隔", "x-ops-widget": "duration", "x-ops-order": 50},
            "timeout": {"type": "string", "default": "3s", "title": "超时", "x-ops-widget": "duration", "x-ops-order": 60},
            "failures": {"type": "integer", "minimum": 1, "default": 3, "title": "连续失败几次判为不健康", "x-ops-order": 70},
            "start_period": {"type": "string", "title": "启动宽限期", "description": "启动后这段时间内检查失败不计数，显示为启动中。", "x-ops-widget": "duration", "x-ops-order": 80},
            "on_unhealthy": {"type": "string", "enum": ["none", "restart", "notify"], "default": "none", "title": "不健康时",
              "x-ops-enum-labels": {"none": "只显示", "restart": "重启", "notify": "通知"}, "x-ops-order": 90}
          }
        },
        "links": {
          "type": "array", "title": "相关链接", "x-ops-order": 60, "x-ops-advanced": true,
          "items": {"type": "object", "required": ["url"], "properties": {
            "title": {"type": "string", "title": "名称"},
            "url": {"type": "string", "title": "地址"}
          }}
        }
      }
    }
  }
}`
