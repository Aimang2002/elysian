package docker

import "github.com/Aimang2002/operations/internal/core"

// schema describes the "docker" section for the edit form, with the
// x-ops-* annotations documented in docs/guides/development.md. The
// container name cannot change after creation; nothing here needs a
// restart to take effect.
const schema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Docker 容器",
  "type": "object",
  "required": ["docker"],
  "additionalProperties": false,
  "properties": {
    "docker": {
      "type": "object",
      "title": "Docker 容器",
      "x-ops-effect": "immediate",
      "required": ["container"],
      "additionalProperties": false,
      "properties": {
        "container": {
          "type": "string", "title": "容器名",
          "description": "已有容器的名字（docker ps 的 NAMES 列）。面板只管理它的启停，不创建、不删除容器；创建后不能修改。",
          "x-ops-immutable": true, "x-ops-placeholder": "napcat", "x-ops-order": 10
        }
      }
    }
  }
}`

// Schema implements core.Provider.
func (p *Provider) Schema() core.JSONSchema { return core.JSONSchema(schema) }
