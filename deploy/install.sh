#!/usr/bin/env bash
# Install a built hearth binary into a runtime directory.
#
#   deploy/install.sh <binary> <runtime dir>     (make install DEST=<dir>)
#
# The runtime directory has no default and must already exist. A directory
# that contains manager.py (the old manager) is refused. The current
# binary is kept as hearth.prev for rollback, then the new one replaces it
# atomically (same-directory rename). This script never starts or stops a
# process and never touches systemd or crontab: restarting the manager is
# a separate, manual step.
set -euo pipefail

die() {
	echo "install: $*" >&2
	exit 1
}

src=${1:-}
dest=${2:-}
[[ -n "$dest" ]] || die "no target directory: pass DEST=<runtime dir> (there is no default)"
[[ "$dest" == /* ]] || die "DEST must be an absolute path: $dest"
[[ -d "$dest" ]] || die "DEST does not exist: $dest (create it first: mkdir -m 700 -p $dest)"
[[ -n "$src" && -f "$src" && -x "$src" ]] || die "no binary at ${src:-<empty>}; run make build first"

real=$(cd "$dest" && pwd -P)
[[ "$real" != "/" && "$real" != "$(cd "$HOME" && pwd -P)" ]] || die "refusing to install into $real"
for d in "$dest" "$real"; do
	[[ ! -e "$d/manager.py" ]] || die "$d contains manager.py: this is the old manager's directory; refusing"
done

tmp="$real/.hearth.new.$$"
prev_tmp="$real/.hearth.prev.$$"
cleanup() {
	unlink "$tmp" 2>/dev/null || true
	unlink "$prev_tmp" 2>/dev/null || true
}
trap cleanup EXIT

cp "$src" "$tmp"
chmod 0755 "$tmp"
version=$("$tmp" version) || die "the new binary does not run: $src"

if [[ -e "$real/hearth" ]]; then
	cp -p "$real/hearth" "$prev_tmp"
	mv -f "$prev_tmp" "$real/hearth.prev"
	echo "install: previous binary kept as $real/hearth.prev"
fi
mv -f "$tmp" "$real/hearth"
sync "$real" 2>/dev/null || sync
echo "install: $version installed as $real/hearth"
echo "install: nothing was started or stopped; restart the manager yourself (see docs/guides/deployment.md)"
