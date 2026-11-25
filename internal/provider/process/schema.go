package process

import "github.com/Aimang2002/operations/internal/core"

// schema describes the "process" section for the create/edit form, with
// the x-ops-* UI annotations documented in docs/guides/development.md.
// Server-side validation is Validate, not this schema. Every field here
// takes effect at the next start (x-ops-effect: restart), matching
// Fingerprint.
const schema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "进程",
  "type": "object",
  "required": ["process"],
  "additionalProperties": false,
  "properties": {
    "process": {
      "type": "object",
      "title": "进程",
      "x-ops-effect": "restart",
      "required": ["command"],
      "additionalProperties": false,
      "properties": {
        "command": {
          "type": "array", "items": {"type": "string"}, "minItems": 1,
          "title": "命令", "description": "第一个是可执行文件（绝对路径、相对于工作目录的路径，或在 PATH 里的名字），其余是参数，每格一个。",
          "x-ops-widget": "args", "x-ops-order": 10
        },
        "cwd": {"type": "string", "title": "工作目录", "description": "绝对路径；留空为管理器用户的主目录。", "x-ops-order": 20},
        "type": {
          "type": "string", "enum": ["daemon", "oneshot"], "default": "daemon",
          "title": "类型", "description": "daemon 持续运行；oneshot 运行一次，正常退出即完成。",
          "x-ops-enum-labels": {"daemon": "常驻", "oneshot": "一次性"}, "x-ops-order": 30, "x-ops-advanced": true
        },
        "runtime": {
          "type": "object", "title": "运行环境", "x-ops-order": 40,
          "properties": {
            "type": {"type": "string", "enum": ["python-venv", "shell-login"], "title": "预设",
              "x-ops-enum-labels": {"python-venv": "Python 虚拟环境", "shell-login": "登录 Shell"}},
            "path": {"type": "string", "title": "虚拟环境目录", "description": "相对于工作目录或绝对路径。", "x-ops-when": {"type": ["python-venv"]}},
            "shell": {"type": "string", "title": "Shell", "default": "/bin/bash", "x-ops-when": {"type": ["shell-login"]}}
          }
        },
        "env": {
          "type": "object", "additionalProperties": {"type": "string"},
          "title": "环境变量", "x-ops-widget": "kv", "x-ops-notice": "plaintext-secrets", "x-ops-order": 50
        },
        "env_file": {"type": "string", "title": "环境变量文件", "description": "KEY=VALUE 格式；相对于工作目录。", "x-ops-order": 60, "x-ops-advanced": true},
        "restart": {
          "type": "object", "title": "崩溃后重启", "x-ops-order": 70, "x-ops-advanced": true,
          "additionalProperties": false,
          "properties": {
            "policy": {"type": "string", "enum": ["always", "on-failure", "never"], "title": "策略",
              "x-ops-enum-labels": {"always": "总是", "on-failure": "失败时", "never": "从不"}},
            "delay": {"type": "string", "default": "1s", "title": "首次等待", "x-ops-widget": "duration"},
            "max_delay": {"type": "string", "default": "60s", "title": "最长等待", "x-ops-widget": "duration"},
            "stable_after": {"type": "string", "default": "60s", "title": "稳定运行多久后重置等待", "x-ops-widget": "duration"}
          }
        },
        "stop": {
          "type": "object", "title": "停止方式", "x-ops-order": 80, "x-ops-advanced": true,
          "additionalProperties": false,
          "properties": {
            "signal": {"type": "string", "enum": ["TERM", "INT", "QUIT", "HUP", "KILL", "USR1", "USR2"], "default": "TERM", "title": "信号"},
            "timeout": {"type": "string", "default": "10s", "title": "等待多久后强制结束", "x-ops-widget": "duration"},
            "kill_tree": {"type": "boolean", "default": true, "title": "结束整个进程树"}
          }
        },
        "logs": {
          "type": "object", "title": "日志", "x-ops-order": 90, "x-ops-advanced": true,
          "additionalProperties": false,
          "properties": {
            "max_size": {"type": "string", "default": "20MB", "title": "单个文件上限"},
            "keep": {"type": "integer", "minimum": 0, "maximum": 100, "default": 5, "title": "保留份数"}
          }
        },
        "runner": {"type": "string", "enum": ["native"], "default": "native", "title": "托管方式", "x-ops-advanced": true, "x-ops-order": 100}
      }
    }
  }
}`

// Schema implements core.Provider.
func (p *Provider) Schema() core.JSONSchema { return core.JSONSchema(schema) }
