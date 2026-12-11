#!/usr/bin/env bash
# The project was renamed from Operations / ops to Hearth / hearth
# (SPEC-0011), then to Elysian / elysian (SPEC-0016). Fail when an old name
# shows up again in a tracked file, except in history (closed specs,
# handoffs, ADRs, CHANGELOG), the names the specs keep on purpose and the
# compatibility code for the old names.
#
#   scripts/check-names.sh        (part of make check)
set -euo pipefail
cd "$(dirname "$0")/.."

# Old names. Lower-case "operations" is only an old name in paths and
# identifiers (the module path, the repo directory, operations-web); as an
# English word ("batch operations") and openapi-typescript's generated
# `operations` interface it is fine.
pattern='Operations|OPERATIONS'
pattern+='|[/_-]operations\b|\boperations[-_/]'
pattern+='|mcp add operations\b|"operations": '
pattern+='|(^|[^[:alnum:]_./-])ops (serve|mcp|status|admin|apply|start|stop|restart|logs|delete|token|sentinel|import-legacy|version)\b'
pattern+='|`ops`|\bbin/ops\b|\bcmd/ops\b|\bops\.(sock|service|prev)\b|\bops-sentinel\b'
pattern+='|Hearth|HEARTH|\bhearth\b'
pattern+='|\bOPS_(HOME|LISTEN|TOKEN|SERVER|LOG_LEVEL|NODE|RECONCILE_INTERVAL|TEST_[A-Z_]+|UPDATE_FIXTURES|FAKE_SECRET)\b'

# History and generated lock files: never rewritten.
exclude=(
	':!docs/specs/'          # closed specs, handoffs and SPEC-0011 itself
	':!docs/adr/'            # decision records
	':!CHANGELOG.md'         # past entries are history
	':!web/pnpm-lock.yaml'
	':!scripts/check-names.sh'
)

# Allowed lines, as "path-regex<TAB>line-regex" (extended regex). Keep each
# entry narrow and say why.
allow=$(cat <<'EOF'
.*	SPEC-0011|SPEC-0016|改名|原名|曾用名
.*	~/Operations([^.]|$)
^internal/config/config\.go:	"ops\.sock"|LegacySocketPath|"hearth\.sock"|HearthSocketPath|HEARTH_
^internal/client/client\.go:	run/hearth\.sock|HEARTH_\*
^cmd/elysian/main\.go:	HEARTH_\*
^docs/guides/deployment\.md:	^\| (环境变量|本机套接字|哨兵配置目录|运行目录) 
^internal/config/config_test\.go:	OPS_|ops\.sock|HEARTH_|[Hh]earth
^internal/sentinel/sentinel(_test)?\.go:	ops-sentinel|hearth-sentinel|hearth\)
^internal/provider/process/(env\.go|spec_test\.go):	OPS_|HEARTH_
^cmd/elysian/cli_e2e_linux_test\.go:	OPS_|ops\.sock|HEARTH_
EOF
)

hits=$(git grep -n -I -E "$pattern" -- . "${exclude[@]}" || true)
bad=""
while IFS= read -r line; do
	[[ -n "$line" ]] || continue
	ok=0
	while IFS=$'\t' read -r pre rx; do
		if [[ "$line" =~ $pre ]]; then
			content=${line#*:*:}
			if [[ "$content" =~ $rx ]]; then
				ok=1
				break
			fi
		fi
	done <<<"$allow"
	((ok)) || bad+="$line"$'\n'
done <<<"$hits"

if [[ -n "$bad" ]]; then
	echo "check-names: old project names (SPEC-0011, SPEC-0016); rename them or extend the allowlist in scripts/check-names.sh:" >&2
	printf '%s' "$bad" >&2
	exit 1
fi
echo "check-names: ok"
