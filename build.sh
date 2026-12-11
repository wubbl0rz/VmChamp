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
set -eu
cd "$(dirname "$0")"

tags=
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
