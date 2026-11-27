package systemd

import "github.com/Aimang2002/operations/internal/core"

// schema describes the "systemd" section for the edit form, with the
// x-ops-* annotations documented in docs/guides/development.md. Scope and
// unit name the managed object and cannot change after creation; nothing
// here needs a restart to take effect.
const schema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "systemd 单元",
  "type": "object",
  "required": ["systemd"],
  "additionalProperties": false,
  "properties": {
    "systemd": {
      "type": "object",
      "title": "systemd 单元",
      "x-ops-effect": "immediate",
      "required": ["scope", "unit"],
      "additionalProperties": false,
      "properties": {
        "scope": {
          "type": "string", "enum": ["user", "system"], "default": "user", "title": "作用域",
          "description": "用户级单元可以启停、改开机自启；系统级单元只观测（需要 root 的操作面板不做）。创建后不能修改。",
          "x-ops-enum-labels": {"user": "用户级（systemctl --user）", "system": "系统级（只读）"},
          "x-ops-immutable": true, "x-ops-order": 10
        },
        "unit": {
          "type": "string", "title": "单元名",
          "description": "已有单元的名字，以 .service 结尾，不能是模板单元（foo@.service）。面板不创建、不修改、不删除单元文件；创建后不能修改。",
          "x-ops-immutable": true, "x-ops-placeholder": "bticket-monitor.service", "x-ops-order": 20
        }
      }
    }
  }
}`

// Schema implements core.Provider.
func (p *Provider) Schema() core.JSONSchema { return core.JSONSchema(schema) }
