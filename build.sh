#!/bin/sh
# Builds vmchamp into ./build/vmchamp, with qemu and virtiofsd embedded
# (tools/qemu-static, built when missing). VMCHAMP_NO_VMASSETS=1 skips
# that: such a vmchamp has no vm backend (but for a developer's
# VMCHAMP_QEMU and VMCHAMP_VIRTIOFSD).
set -eu
cd "$(dirname "$0")"
tags=
if [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ]; then
	goarch=$(go env GOARCH)
	bundle=internal/engine/vmassets/vmassets-$goarch.tar.xz
	if [ ! -f "$bundle" ]; then
		[ -f "tools/qemu-static/out/vmassets-$goarch.tar.xz" ] || tools/qemu-static/build.sh "$goarch"
		mkdir -p internal/engine/vmassets
		cp "tools/qemu-static/out/vmassets-$goarch.tar.xz" "$bundle"
	fi
	tags=vmassets
fi
rm -rf build
mkdir -p build
CGO_ENABLED=0 go build -trimpath -tags "$tags" -o build/vmchamp ./cmd/vmchamp
echo "built build/vmchamp"
