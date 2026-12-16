#!/bin/bash
# Demo panel (SPEC-0022): the dev instance on fake data, in one command.
#
#   scripts/demo.sh up        build, start the fakes and the dev instance, adopt the demo units
#   scripts/demo.sh down      stop the demo units, then the processes this script started
#   scripts/demo.sh restart   restart only the dev instance (after a rebuild)
#   scripts/demo.sh status    what is running
#
# Everything lives in .dev/ of this checkout. Nothing here reads the real
# Docker, systemd, /proc or nvidia-smi: those are the fakes below. Processes
# are stopped only by the pids recorded in .dev/*.pid, after checking that the
# pid still runs the program this script started.
set -u
cd "$(dirname "$0")/.." || exit 1
REPO=$PWD
DEV=$REPO/.dev
LISTEN=${ELYSIAN_LISTEN:-127.0.0.1:7790}
NOTIFY=${DEMO_NOTIFY_LISTEN:-127.0.0.1:7791}
SET=${SET:-owner}
GO=${GO:-go}
export ELYSIAN_HOME=$DEV

# name|binary|arguments (the binary path is what "down" checks against).
parts() {
	cat <<EOF
fake-docker|$REPO/bin/fake-docker|serve -socket $DEV/docker.sock -control $DEV/fake-docker.ctl
fake-systemd|$REPO/bin/fake-systemd|serve -dir $DEV/fake-systemd
fake-host|$REPO/bin/fake-host|serve -dir $DEV/fake-host -set $SET -interval 250ms
fake-notify|$REPO/bin/fake-notify|-listen $NOTIFY -dir $DEV/fake-notify
serve|$REPO/bin/elysian|serve --dev
EOF
}

# running NAME BINARY: the recorded pid is alive and runs BINARY.
running() {
	local pid
	pid=$(cat "$DEV/$1.pid" 2>/dev/null) || return 1
	[ -n "$pid" ] && [ -r "/proc/$pid/cmdline" ] || return 1
	[ "$(tr '\0' '\n' <"/proc/$pid/cmdline" | head -1)" = "$2" ]
}

start() { # NAME BINARY ARGS
	if running "$1" "$2"; then
		echo "  $1 already running (pid $(cat "$DEV/$1.pid"))"
		return
	fi
	[ -f "$DEV/$1.log" ] && mv "$DEV/$1.log" "$DEV/$1.log.prev"
	# shellcheck disable=SC2086 # the arguments are split on purpose
	ELYSIAN_LISTEN=$LISTEN setsid nohup "$2" $3 >"$DEV/$1.log" 2>&1 </dev/null &
	echo $! >"$DEV/$1.pid"
	echo "  $1 started (pid $!)"
}

stop() { # NAME BINARY
	local pid
	pid=$(cat "$DEV/$1.pid" 2>/dev/null) || {
		echo "  $1: no pid file"
		return
	}
	if ! running "$1" "$2"; then
		echo "  $1: pid $pid is not $2 any more, left alone"
		rm -f "$DEV/$1.pid"
		return
	fi
	kill -TERM "$pid"
	for _ in $(seq 1 100); do
		[ -e "/proc/$pid" ] || break
		sleep 0.1
	done
	if [ -e "/proc/$pid" ]; then
		echo "  $1 (pid $pid) still running after 10s"
		return 1
	fi
	rm -f "$DEV/$1.pid"
	echo "  $1 stopped"
}

api() { curl -sf --unix-socket "$DEV/run/elysian.sock" "http://elysian.local/api/v1/$1"; }

write_config() {
	[ -f "$DEV/config.yaml" ] && return
	cat >"$DEV/config.yaml" <<EOF
# Written by scripts/demo.sh: every provider and the host sampler read the
# fakes in this directory, never this machine.
boot:
  settle_timeout: 60s
providers:
  docker:
    socket: $DEV/docker.sock
  systemd:
    user_bus: unix:path=$DEV/fake-systemd/user.sock
    system_bus: unix:path=$DEV/fake-systemd/system.sock
    journalctl: $DEV/fake-systemd/journalctl
    cgroup_root: $DEV/fake-systemd/cgroup
    systemctl: $DEV/fake-systemd/fake-systemctl
    systemd_run: $DEV/fake-systemd/fake-systemctl
host:
  proc_root: $DEV/fake-host/root/proc
  sys_root: $DEV/fake-host/root/sys
  statfs_file: $DEV/fake-host/root/statfs
  nvidia_smi: $DEV/fake-host/nvidia-smi
EOF
	echo "  wrote .dev/config.yaml"
}

# A first admin with a generated password, kept in .dev/admin-password (0600).
init_admin() {
	[ -f "$DEV/admin-password" ] && return
	local pw
	pw=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
	if printf '%s\n' "$pw" | ./bin/elysian admin init >/dev/null 2>&1; then
		(umask 077 && printf '%s\n' "$pw" >"$DEV/admin-password")
		echo "  admin account created"
	else
		echo "  an admin account already exists; log in with its password"
	fi
}

wait_socket() {
	for _ in $(seq 1 100); do
		api healthz >/dev/null 2>&1 && return 0
		sleep 0.2
	done
	echo "  the dev instance did not come up; see .dev/serve.log"
	return 1
}

adopt() {
	local f
	touch "$DEV/demo-healthy"
	mkdir -p -m 700 "$DEV/groups.d"
	cp -n testdata/demo/groups.d/*.yaml "$DEV/groups.d/" 2>/dev/null
	for f in units docker-units systemd-units; do
		sed "s#@REPO@#$REPO#g" "testdata/demo/$f.yaml.in" >"$DEV/demo-$f.yaml"
		./bin/elysian apply -f "$DEV/demo-$f.yaml" >/dev/null 2>&1 || echo "  apply $f failed (see: ./bin/elysian apply -f .dev/demo-$f.yaml)"
	done
	# One unit paused by hand, as in the development guide's demo data.
	sleep 3
	./bin/elysian stop demo-paused --reason demo >/dev/null 2>&1
	echo "  demo units adopted"
}

# The fake nvidia-smi lists one compute process so the GPU memory ranking
# has something to rank: pid 40001, which the fake systemd places in
# demo-sysd-web's cgroup. The host sampler reads the fake /proc, so the pid
# gets a minimal entry there too ("fake-host ctl set" rebuilds that root;
# run "make demo" again afterwards).
gpu_app() {
	local p=$DEV/fake-host/root/proc/40001
	[ -d "$DEV/fake-host/root/proc" ] || return
	mkdir -p "$p"
	echo "40001 (demo-gpu) S 1 40001 40001 0 -1 0 0 0 0 0 0 0 0 20 0 1 0 0 0 0" >"$p/stat"
	echo "0::/user.slice/user-1000.slice/user@1000.service/app.slice/demo-sysd-web.service" >"$p/cgroup"
	echo "GPU-00000000-0000-0000-0000-000000000001, 40001, 640" >"$DEV/fake-host/nvidia-smi.apps"
}

# Stop the demo's own processes (process provider), which outlive the manager.
stop_units() {
	api units >/dev/null 2>&1 || return
	api units | python3 -c '
import json, sys
for u in json.load(sys.stdin)["items"]:
    if u["unit"]["spec"].get("provider") == "process" and u["status"].get("pid"):
        print(u["unit"]["metadata"]["name"])' 2>/dev/null | while read -r n; do
		./bin/elysian stop "$n" --confirm "$n" --reason demo-down >/dev/null 2>&1
	done
	echo "  demo processes stopped"
}

case "${1:-}" in
up)
	mkdir -p -m 700 "$DEV"
	echo "build"
	make -s build >"$DEV/demo-build.log" 2>&1 || {
		echo "  build failed; see .dev/demo-build.log"
		exit 1
	}
	for c in fake-docker fake-systemd fake-host fake-notify; do
		CGO_ENABLED=0 $GO build -o "bin/$c" "./cmd/$c" || exit 1
	done
	echo "start"
	write_config
	init_admin
	while IFS='|' read -r n b a; do
		start "$n" "$b" "$a"
		[ "$n" = fake-systemd ] && sleep 1 # its buses must exist before the manager dials them
	done < <(parts)
	wait_socket || exit 1
	adopt
	gpu_app
	echo
	echo "demo panel: http://$LISTEN  (from another machine: ssh -L ${LISTEN##*:}:$LISTEN <server>)"
	[ -f "$DEV/admin-password" ] && echo "password:   .dev/admin-password"
	;;
down)
	stop_units
	tac < <(parts) | while IFS='|' read -r n b _; do stop "$n" "$b"; done
	;;
restart)
	stop serve "$REPO/bin/elysian" || exit 1
	start serve "$REPO/bin/elysian" "serve --dev"
	wait_socket
	;;
status)
	while IFS='|' read -r n b _; do
		if running "$n" "$b"; then echo "  $n running (pid $(cat "$DEV/$n.pid"))"; else echo "  $n not running"; fi
	done < <(parts)
	;;
*)
	sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac
