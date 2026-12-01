#!/usr/bin/env bash
# Seeds the approval demo of SPEC-0007 batch 1 on the development instance.
#
#   testdata/demo/approvals-demo.sh token
#       creates the agent credential "demo-ai" (secret in $OPS_HOME/demo-ai-token, 0600):
#       reads, restarts with a budget (10/h, 10m cooldown), stops only with a user's
#       approval after a dry run (require_approval + require_plan), may pause automation.
#   testdata/demo/approvals-demo.sh ask <unit-id> [reason]
#       as demo-ai: dry run of a stop, then the stop with its plan_id -> a pending ticket.
#   testdata/demo/approvals-demo.sh reject <approval-id> <comment>
#       as the local admin (unix socket): rejects a ticket.
#
# Only for OPS_HOME=.dev: it talks to the instance's own socket and HTTP address.
set -euo pipefail
HOME_DIR=${OPS_HOME:-$PWD/.dev}
SOCK=$HOME_DIR/run/ops.sock
ADDR=$(tr -d '\n' < "$HOME_DIR/run/http.addr")
TOKEN_FILE=$HOME_DIR/demo-ai-token

local_api() { curl -sS --fail-with-body --unix-socket "$SOCK" -H 'Content-Type: application/json' "http://ops.local/api/v1$1" "${@:2}"; }
ai_api() { curl -sS -H "Authorization: Bearer $(cat "$TOKEN_FILE")" -H 'Content-Type: application/json' "$ADDR/api/v1$1" "${@:2}"; }
field() { python3 -c "import json,sys; d=json.load(sys.stdin); print(eval('d' + sys.argv[1]))" "$1"; }

case "${1:-}" in
token)
  [ -s "$TOKEN_FILE" ] && { echo "demo-ai exists ($TOKEN_FILE)"; exit 0; }
  body='{"name":"demo-ai","kind":"agent","expires_in":"720h","statements":[
    {"permissions":["units:read","logs:read","jobs:read","boots:read","alerts:read","audit:read"],"resources":{"all":true},"effect":"allow"},
    {"permissions":["units:control","alerts:ack","automation:pause"],"resources":{"all":true},"effect":"allow",
     "conditions":{"max_per_hour":10,"cooldown_per_unit":"10m"}},
    {"permissions":["units:stop","groups:write","units:edit","units:delete","inbox:manage","alerts:rules"],"resources":{"all":true},
     "effect":"require_approval","conditions":{"require_plan":true}},
    {"permissions":["access_path:close"],"resources":{"all":true},"effect":"deny"}]}'
  umask 077
  local_api /tokens -X POST -d "$body" | field "['secret']" > "$TOKEN_FILE"
  echo "created demo-ai; secret in $TOKEN_FILE"
  ;;
ask)
  unit=${2:?unit id}
  reason=${3:-演示：这个服务需要停一下}
  path=/units/$unit/actions/stop
  plan=$(ai_api "$path" -X POST -d "{\"dry_run\":true,\"reason\":\"$reason\"}" | field "['plan']['id']")
  ai_api "$path" -X POST -d "{\"plan_id\":\"$plan\",\"reason\":\"$reason\"}" | field "['approval_id']"
  ;;
reject)
  id=${2:?approval id}
  comment=${3:?comment}
  local_api "/approvals/$id/reject" -X POST -d "{\"comment\":\"$comment\"}" | field "['approval']['state']"
  ;;
*)
  sed -n '2,15p' "$0"
  exit 2
  ;;
esac
