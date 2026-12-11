#!/usr/bin/env bash
# Seeds the AI demo of SPEC-0007 (batches 1 and 2) on the development instance.
#
#   testdata/demo/approvals-demo.sh agent [name] [template]
#       creates an AI agent (default demo-ai, template ai_ops) as the local admin; its
#       long-lived ops_agt_ credential goes to $ELYSIAN_HOME/<name>.credential (0600).
#   testdata/demo/approvals-demo.sh session [name]
#       exchanges that credential for a session (ops_ses_, 1h) and prints the secret.
#   testdata/demo/approvals-demo.sh delegate [name]
#       as the local admin (unix socket): a session delegated to the agent (user → agent).
#   testdata/demo/approvals-demo.sh ask <unit-id> [reason] [name]
#       as the agent (a fresh session): dry run of a stop, then the stop with its plan_id
#       -> a pending approval ticket (prints its id).
#   testdata/demo/approvals-demo.sh reject <approval-id> <comment>
#       as the local admin: rejects a ticket.
#
# Only for ELYSIAN_HOME=.dev: it talks to the instance's own socket and HTTP address.
set -euo pipefail
HOME_DIR=${ELYSIAN_HOME:-$PWD/.dev}
SOCK=$HOME_DIR/run/elysian.sock
ADDR=$(tr -d '\n' < "$HOME_DIR/run/http.addr")

local_api() { curl -sS --fail-with-body --unix-socket "$SOCK" -H 'Content-Type: application/json' "http://elysian.local/api/v1$1" "${@:2}"; }
bearer_api() { local s=$1; shift; curl -sS -H "Authorization: Bearer $s" -H 'Content-Type: application/json' "$ADDR/api/v1$1" "${@:2}"; }
field() { python3 -c "import json,sys; d=json.load(sys.stdin); print(eval('d' + sys.argv[1]))" "$1"; }
session_of() { bearer_api "$(cat "$HOME_DIR/${1}.credential")" /agents/session -X POST -d '{}' | field "['secret']"; }

case "${1:-}" in
agent)
  name=${2:-demo-ai}
  tmpl=${3:-ai_ops}
  file=$HOME_DIR/$name.credential
  [ -s "$file" ] && { echo "$name exists ($file)"; exit 0; }
  umask 077
  local_api /agents -X POST -d "{\"name\":\"$name\",\"template\":\"$tmpl\",\"description\":\"演示代理（开发实例）\"}" | field "['secret']" > "$file"
  echo "created agent $name; credential in $file"
  ;;
session)
  session_of "${2:-demo-ai}"
  ;;
delegate)
  local_api /agents/session -X POST -d "{\"agent\":\"${2:-demo-ai}\"}" | field "['secret']"
  ;;
ask)
  unit=${2:?unit id}
  reason=${3:-演示：这个服务需要停一下}
  ses=$(session_of "${4:-demo-ai}")
  path=/units/$unit/actions/stop
  plan=$(bearer_api "$ses" "$path" -X POST -d "{\"dry_run\":true,\"reason\":\"$reason\"}" | field "['plan']['id']")
  bearer_api "$ses" "$path" -X POST -d "{\"plan_id\":\"$plan\",\"reason\":\"$reason\"}" | field "['approval_id']"
  ;;
reject)
  id=${2:?approval id}
  comment=${3:?comment}
  local_api "/approvals/$id/reject" -X POST -d "{\"comment\":\"$comment\"}" | field "['approval']['state']"
  ;;
*)
  sed -n '2,19p' "$0"
  exit 2
  ;;
esac
