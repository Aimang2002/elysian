package process

import "github.com/Aimang2002/operations/internal/core"

// schema describes the "process" section for form rendering. Server-side
// validation is Validate, not this schema.
const schema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "process",
  "type": "object",
  "required": ["process"],
  "additionalProperties": false,
  "properties": {
    "process": {
      "type": "object",
      "required": ["command"],
      "additionalProperties": false,
      "properties": {
        "type": {"type": "string", "enum": ["daemon", "oneshot"], "default": "daemon"},
        "command": {"type": "array", "items": {"type": "string"}, "minItems": 1},
        "cwd": {"type": "string", "description": "absolute working directory"},
        "runtime": {
          "type": "object",
          "required": ["type"],
          "properties": {
            "type": {"type": "string", "enum": ["python-venv", "shell-login"]},
            "path": {"type": "string", "description": "python-venv: virtual environment directory"},
            "shell": {"type": "string", "description": "shell-login: absolute shell path"}
          }
        },
        "env": {"type": "object", "additionalProperties": {"type": "string"}},
        "env_file": {"type": "string"},
        "runner": {"type": "string", "enum": ["native"], "default": "native"},
        "restart": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "policy": {"type": "string", "enum": ["always", "on-failure", "never"]},
            "delay": {"type": "string", "default": "1s"},
            "max_delay": {"type": "string", "default": "60s"},
            "stable_after": {"type": "string", "default": "60s"}
          }
        },
        "stop": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "signal": {"type": "string", "enum": ["TERM", "INT", "QUIT", "HUP", "KILL", "USR1", "USR2"], "default": "TERM"},
            "timeout": {"type": "string", "default": "10s"},
            "kill_tree": {"type": "boolean", "default": true}
          }
        },
        "logs": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "max_size": {"type": "string", "default": "20MB"},
            "keep": {"type": "integer", "minimum": 0, "maximum": 100, "default": 5}
          }
        }
      }
    }
  }
}`

// Schema implements core.Provider.
func (p *Provider) Schema() core.JSONSchema { return core.JSONSchema(schema) }
