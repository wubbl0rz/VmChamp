#!/bin/sh
# Builds vmchamp into ./build/vmchamp, with qemu and virtiofsd embedded:
# the bundle internal/engine/vmassets/vmassets-<goarch>.tar.xz (not in
# git). When it is missing, build.sh takes tools/qemu-static/out/'s, else
# downloads it from the GitHub release (the one of the newest tag before
# HEAD, else the latest release) and checks it against the recorded
# tools/qemu-static/vmassets-<goarch>.sha256. A failed download or a
# mismatch stops the build: nothing falls back to building the bundle.
#
#   VMASSETS_BUILD=1      build the bundle here instead (tools/qemu-static/
#                         build.sh, with docker or podman; no download)
#   VMASSETS_URL          download from there instead: a URL (also file://)
#                         that /vmassets-<goarch>.tar.xz is appended to
#   VMCHAMP_NO_VMASSETS=1 no bundle at all: such a vmchamp has no vm
#                         backend (but for a developer's VMCHAMP_QEMU and
#                         VMCHAMP_VIRTIOFSD)
set -eu
cd "$(dirname "$0")"

# die message [line...]: git-style error, the lines indented below it.
die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

# fetch url file: downloads url into file; fails on any error (404 too).
fetch() {
	if command -v curl >/dev/null; then
		curl -fsSL --retry 3 -o "$2" "$1"
	elif command -v wget >/dev/null; then
		wget -nv -O "$2" "$1"
	else
		echo "error: neither curl nor wget to download $1" >&2
		return 1
	fi
}

# download_bundle goarch bundle: the release's bundle for goarch, checked
# against its recorded sha256, into bundle.
download_bundle() {
	name=vmassets-$1.tar.xz
	sum=tools/qemu-static/vmassets-$1.sha256
	hint="to build it yourself: VMASSETS_BUILD=1 ./build.sh"
	[ -f "$sum" ] || die "no $sum recorded: no release has a vmassets bundle for $1" \
		"to build and record one: VMASSETS_BUILD=1 VMASSETS_UPDATE=1 ./build.sh"
	want=$(cut -d' ' -f1 "$sum")
	if [ -n "${VMASSETS_URL:-}" ]; then
		urls=${VMASSETS_URL%/}/$name
	else
		releases=https://github.com/wubbl0rz/VmChamp/releases
		urls=
		if tag=$(git describe --tags --abbrev=0 2>/dev/null); then
			urls="$releases/download/$tag/$name "
		fi
		urls="$urls$releases/latest/download/$name"
	fi
	mkdir -p "$(dirname "$2")"
	tmp=$2.download
	trap 'rm -f "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM
	got=
	for url in $urls; do
		echo "downloading $url"
		if fetch "$url" "$tmp"; then
			got=$url
			break
		fi
	done
	[ -n "$got" ] || die "could not download the vmassets bundle $name" "$hint"
	if [ "$(sha256sum "$tmp" | cut -d' ' -f1)" != "$want" ]; then
		rm -f "$tmp"
		die "the downloaded vmassets bundle does not match $sum" \
			"investigate before building; $hint" "(downloaded from $got)"
	fi
	mv "$tmp" "$2"
	trap - EXIT HUP INT TERM
	echo "$2: matches $sum"
}

tags=
if [ "${VMCHAMP_NO_VMASSETS:-}" != 1 ]; then
	goarch=$(go env GOARCH)
	bundle=internal/engine/vmassets/vmassets-$goarch.tar.xz
	built=tools/qemu-static/out/vmassets-$goarch.tar.xz
	if [ ! -f "$bundle" ]; then
		if [ "${VMASSETS_BUILD:-}" = 1 ] || [ -f "$built" ]; then
			[ -f "$built" ] || tools/qemu-static/build.sh "$goarch"
			mkdir -p internal/engine/vmassets
			cp "$built" "$bundle"
		else
			download_bundle "$goarch" "$bundle"
		fi
	fi
	tags=vmassets
fi
rm -rf build
mkdir -p build
CGO_ENABLED=0 go build -trimpath -tags "$tags" -o build/vmchamp ./cmd/vmchamp
echo "built build/vmchamp"
