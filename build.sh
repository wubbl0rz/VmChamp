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
# The viewer bundle (static vncviewer, tools/viewer-static) comes the same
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
#
# On macOS the bundle is vmassets-darwin-arm64.tar.xz: vmchamp-krun, which
# runs vms with libkrun. No release has it; VMASSETS_BUILD=1 builds it once
# (tools/vmassets-darwin/build.sh says what that needs), then it comes from
# the cache. Without it vmchamp is built anyway, with a warning. There is no
# viewer bundle. Also embedded is a Linux vmchamp of the same source, which
# machines run (internal/engine/linuxbin_other.go).
set -eu
cd "$(dirname "$0")"

tags=
if [ "$(go env GOOS)" = darwin ]; then
	dir=internal/engine/linuxbin
	bin=$dir/vmchamp-linux-$(go env GOARCH)
	rm -rf "$dir"
	mkdir -p "$dir"
	GOOS=linux CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$bin" ./cmd/vmchamp
	gzip -9n "$bin"
	tags=linuxbin
	if [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ] && [ "$(go env GOARCH)" = arm64 ]; then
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
	tools/vmassets.sh get "$(go env GOARCH)"
	tags=vmassets
fi
if [ "${VMCHAMP_NO_VIEWER:-}" != 1 ]; then
	if tools/vmassets.sh --viewer get "$(go env GOARCH)"; then
		tags="$tags viewer"
	else
		echo "warning: built without the viewer bundle: start --desktop runs the host's vncviewer" >&2
	fi
fi
rm -rf build
mkdir -p build
CGO_ENABLED=0 go build -trimpath -tags "$(echo $tags | tr ' ' ,)" -o build/vmchamp ./cmd/vmchamp
echo "built build/vmchamp"
