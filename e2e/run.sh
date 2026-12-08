#!/bin/bash
# The nightly and weekly runs of the live suite (docs/dev/testing.md):
#
#   e2e/run.sh nightly   full mode, every distro and backend, the cache
#                        kept from the run before (bases, feature layers,
#                        the builder): ~1.5 h
#   e2e/run.sh weekly    the same from an empty cache (every base and
#                        layer built, the builder bootstrapped), 3
#                        container reboots, TestFeatures on Podman: ~3 h
#
# Then TestLiveGroups (the shipped groups against the real services).
# Logs, times and the run's root go under $E2E_WORK (one dir per run);
# the cache is $E2E_CACHE, kept across runs (the weekly empties it).
# Runs from the checkout it is in; nothing is pushed or installed.
#
# Settings (environment): E2E_WORK (/var/tmp/vmchamp-nightly), E2E_CACHE
# (/var/tmp/vmchamp-nightly-cache), DOCKER_HOST
# (unix:///var/run/docker.sock), VMCHAMP_LIVE_PODMAN (Podman's API,
# $XDG_RUNTIME_DIR/podman/podman.sock), VMCHAMP_LIVE_DISTROS (all),
# VMCHAMP_LIVE_PARALLEL (3), VMCHAMP_LIVE_MACHINES (8; go test's
# -timeout, 4h nightly and 8h weekly, grows by 8/machines below 8: with
# 5, 6h24 and 12h48).
set -u
mode=${1:-}
case $mode in
nightly) suite_mode=full minutes=240 ;;
weekly) suite_mode=weekly minutes=480 ;;
*)
	echo "usage: $0 nightly|weekly" >&2
	exit 2
	;;
esac

src=$(cd "$(dirname "$0")/.." && pwd)
work=${E2E_WORK:-/var/tmp/vmchamp-nightly}
cache=${E2E_CACHE:-/var/tmp/vmchamp-nightly-cache}
run=$work/$(date +%Y%m%d-%H%M)-$mode
mkdir -p "$run/logs" "$run/tmp" || exit 1

if [ "$mode" = weekly ]; then
	# Empty: the suite then also removes the images and volumes the old
	# cache left on Docker and Podman (they carry its label).
	rm -rf "$cache"
fi

export PATH=$PATH:/usr/sbin:/sbin
export DOCKER_HOST=${DOCKER_HOST:-unix:///var/run/docker.sock}
export VMCHAMP_LIVE_PODMAN=${VMCHAMP_LIVE_PODMAN:-unix://${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/podman/podman.sock}
# The suite's roots in $work: a run killed before its cleanup is
# cleaned up by the next one there.
export TMPDIR=$run/tmp VMCHAMP_LIVE_CACHE=$cache VMCHAMP_LIVE_DIR=$work

times=$run/logs/times
cd "$src" || exit 1
echo "$mode of $(git rev-parse --short HEAD 2>/dev/null) in $run" | tee "$times"

machines=${VMCHAMP_LIVE_MACHINES:-8}
# The timeout is for 8 machines at once: fewer take longer (the same
# machines queue for fewer slots), so it grows by 8/machines.
case $machines in
'' | *[!0-9]* | 0)
	echo "VMCHAMP_LIVE_MACHINES=$machines: want a number above 0" >&2
	exit 2
	;;
esac
[ "$machines" -lt 8 ] && minutes=$((minutes * 8 / machines))
timeout=${minutes}m

echo "main start $(date +%T), $machines machines at once, -timeout $timeout" >>"$times"
# -parallel: go test's cap on parallel tests counts the distros waiting
# for their turn (VMCHAMP_LIVE_PARALLEL) too; the machines are capped by
# VMCHAMP_LIVE_MACHINES.
VMCHAMP_LIVE_MODE=$suite_mode VMCHAMP_LIVE_DISTROS=${VMCHAMP_LIVE_DISTROS:-all} \
	VMCHAMP_LIVE_BACKENDS=vm,docker,podman \
	VMCHAMP_LIVE_PARALLEL=${VMCHAMP_LIVE_PARALLEL:-3} VMCHAMP_LIVE_MACHINES=$machines \
	go test -tags vmlive -count=1 -v -parallel 100 -timeout "$timeout" ./e2e/ </dev/null >"$run/logs/main.log" 2>&1
rc=$?
echo "main end $(date +%T) exit $rc" >>"$times"

echo "groups start $(date +%T)" >>"$times"
VMCHAMP_LIVE_GROUPS=1 VMCHAMP_LIVE_MEMORY=3072 VMCHAMP_LIVE_BACKENDS=vm VMCHAMP_LIVE_DISTROS=debian \
	go test -tags vmlive -count=1 -v -timeout 90m -run TestLiveGroups ./e2e/ </dev/null >"$run/logs/groups.log" 2>&1
grc=$?
echo "groups end $(date +%T) exit $grc" >>"$times"

rm -rf "$run/tmp"
grep -E '^(--- FAIL|FAIL|ok|PASS)' "$run/logs/main.log" "$run/logs/groups.log" >"$run/logs/summary" 2>/dev/null
cat "$times"
[ $rc -eq 0 ] && [ $grc -eq 0 ]
