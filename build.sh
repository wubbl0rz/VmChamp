#!/bin/sh
# Builds vmchamp into ./build/vmchamp, with qemu and virtiofsd embedded:
# the bundle internal/engine/vmassets/vmassets-<goarch>.tar.xz (not in
# git), which tools/vmassets.sh puts there: the one recorded in
# tools/qemu-static/vmassets-<goarch>.sha256, from the cache
# (~/.cache/vmchamp-build/vmassets/<sha256>.tar.xz), else downloaded from
# the release that has it (the newest tag before HEAD, else the latest
# release) and checked. When no release has it, the build stops: nothing
# falls back to building the bundle.
#
# The viewer bundle (vmchamp-gpuview, tools/viewer-static) comes the same
# way (tools/vmassets.sh --viewer); without it vmchamp is built anyway and
# start --desktop runs the host's vncviewer.
#
#   VMASSETS_BUILD=1      build the bundles here instead (tools/qemu-static/
#                         build.sh, tools/viewer-static/build.sh, with
#                         docker buildx; no download)
#   VMASSETS_URL          download from there instead: a URL (also file://)
#                         that /vmassets-<goarch>.tar.xz is appended to
#   VMASSETS_CACHE        the cache folder
#   VMCHAMP_NO_VMASSETS=1 no bundle at all: such a vmchamp has no vm
#                         backend (but for a developer's VMCHAMP_QEMU and
#                         VMCHAMP_VIRTIOFSD)
#   VMCHAMP_NO_VIEWER=1   no viewer bundle (the host's vncviewer)
#   VMCHAMP_NO_ARM64=1    no arm64 vm machines (setting arch, experimental).
#                         Else on linux/amd64 the emulator bundle
#                         vmassets-tcg-arm64.tar.xz (qemu-system-aarch64 and
#                         qemu-aarch64, TCG; tools/qemu-static/build.sh
#                         tcg-arm64) and a linux/arm64 vmchamp for the guest
#                         are embedded (tag arm64tcg, +19 MB), as in a
#                         release; without the bundle (no release has it,
#                         and not VMASSETS_BUILD=1) vmchamp is built without
#                         them, with a warning
#
# For another OS than Linux (GOOS=darwin GOARCH=arm64 ./build.sh) there is
# no Linux bundle: machines there run a linux build of vmchamp of the same
# arch, which is built first and embedded (internal/engine/guestbin/, tag
# guestbin; not in git). On macOS/arm64 the vm backend's bundle is
# vmassets-darwin-arm64.tar.xz: vmchamp-krun, which runs vms with libkrun.
# It comes like Linux's bundle (cache, release asset); one no release has
# yet only VMASSETS_BUILD=1 builds, on a Mac (tools/vmassets-darwin/build.sh
# says what that needs). Without it vmchamp is built anyway, with a
# warning.
set -eu
cd "$(dirname "$0")"

tags=
goos=$(go env GOOS)
goarch=$(go env GOARCH)
if [ "$goos" != linux ]; then
	mkdir -p internal/engine/guestbin
	g=internal/engine/guestbin/vmchamp-linux-$goarch
	CGO_ENABLED=0 GOOS=linux GOARCH=$goarch go build -trimpath -o "$g" ./cmd/vmchamp
	xz -9 -T0 -f "$g"
	tags=guestbin
	if [ "$goos" = darwin ] && [ "$goarch" = arm64 ] && [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ]; then
		if tools/vmassets.sh get darwin-arm64; then
			tags="$tags vmassets"
		elif [ "${VMASSETS_BUILD:-}" = 1 ]; then
			exit 1
		else
			echo "warning: built without the vm backend's helper" >&2
		fi
	fi
	VMCHAMP_NO_VMASSETS=1 VMCHAMP_NO_VIEWER=1 # none of Linux's
fi
if [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ]; then
	tools/vmassets.sh get "$goarch"
	tags=vmassets
fi
if [ "$goos/$goarch" = linux/amd64 ] && [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ] && [ "${VMCHAMP_NO_ARM64:-}" != 1 ]; then
	if tools/vmassets.sh get tcg-arm64; then
		mkdir -p internal/engine/guestbin
		g=internal/engine/guestbin/vmchamp-linux-arm64
		CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$g" ./cmd/vmchamp
		xz -9 -T0 -f "$g"
		tags="$tags arm64tcg"
	elif [ "${VMASSETS_BUILD:-}" = 1 ]; then
		exit 1
	else
		echo "warning: built without arm64 vm machines (no emulator bundle; VMCHAMP_NO_ARM64=1 leaves it out)" >&2
	fi
fi
if [ "${VMCHAMP_NO_VIEWER:-}" != 1 ]; then
	if tools/vmassets.sh --viewer get "$goarch"; then
		tags="$tags viewer"
	else
		echo "warning: built without the viewer bundle: start --desktop runs the host's vncviewer" >&2
	fi
fi
rm -rf build
mkdir -p build
CGO_ENABLED=0 go build -trimpath -tags "$(echo $tags | tr ' ' ,)" -o build/vmchamp ./cmd/vmchamp
echo "built build/vmchamp"
