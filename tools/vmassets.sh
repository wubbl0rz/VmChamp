#!/bin/sh
# The vmassets bundle (static qemu, ROMs, virtiofsd, vhost-device-vsock)
# that `go build -tags vmassets` embeds from internal/engine/vmassets/.
# Only the bundle tools/qemu-static/vmassets-<goarch>.sha256 records is
# used; a file there with another sum is replaced.
#
#   tools/vmassets.sh get [--build] [goarch]
#       puts the recorded bundle in place: from the cache, a local copy, or
#       a release; else builds it with --build (VMASSETS_BUILD=1 always
#       builds). Without --build, no release with it is an error.
#   tools/vmassets.sh plan [goarch]
#       says where `get` would take it from (first word: cache, local,
#       asset, binary, url, build or offline); downloads only SHA256SUMS.
#   tools/vmassets.sh cache
#       prints the cache folder.
#
# --viewer first (tools/vmassets.sh --viewer get …) does the same for the
# viewer bundle (static vncviewer, tools/viewer-static/viewer-<goarch>.sha256,
# embedded by the build tag viewer from internal/engine/viewer/), with its
# own cache folder (vmchamp-build/viewer). VMASSETS_BUILD and VMASSETS_URL
# apply to it too.
#
# The goarch darwin-arm64 is the bundle for macOS (vmchamp-krun with
# libkrun, tools/vmassets-darwin, recorded and built there). No release has
# it, so none is asked: it is cached, local, from VMASSETS_URL or built,
# and only on a Mac.
#
# The cache is content-addressed (<cache>/<sha256>.tar.xz, checked on every
# use) and shared by all clones: ${XDG_CACHE_HOME:-~/.cache}/vmchamp-build/
# vmassets, not vmchamp/ (where vmchamp unpacks bundles); VMASSETS_CACHE
# overrides it.
#
# Releases tried: the newest tag before HEAD and GitHub's latest. One
# without the vmassets asset (v0.1.0-beta) still embeds the bundle in
# vmchamp-linux-<goarch>, so it is cut out of that binary. VMASSETS_URL:
# a base URL (also file://) to download from instead.
set -eu
cd "$(dirname "$0")/.."

kind=vmassets
if [ "${1:-}" = --viewer ]; then
	kind=viewer
	shift
fi

# VMASSETS_RELEASES: another base for the releases (tests; also file://).
releases=${VMASSETS_RELEASES:-https://github.com/wubbl0rz/VmChamp/releases}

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
		curl -fsSL --retry 3 --connect-timeout 20 -o "$2" "$1"
	elif command -v wget >/dev/null; then
		wget -q --tries=3 --timeout=20 -O "$2" "$1"
	else
		echo "error: neither curl nor wget to download $1" >&2
		return 1
	fi
}

# sum_of file: its sha256 (older macOS has only shasum).
if command -v sha256sum >/dev/null; then
	sum_of() { sha256sum "$1" | cut -d' ' -f1; }
else
	sum_of() { shasum -a 256 "$1" | cut -d' ' -f1; }
fi

# latest_tag: the tag of GitHub's latest release (empty if unknown).
latest_tag() {
	if command -v curl >/dev/null; then
		u=$(curl -fsS --connect-timeout 20 -o /dev/null -w '%{redirect_url}' "$releases/latest" 2>/dev/null) || u=
	else
		u=$(wget -q --max-redirect=0 -S -O /dev/null "$releases/latest" 2>&1 | sed -n 's/^ *Location: *//p' | head -1) || u=
	fi
	case $u in */releases/tag/*) echo "${u##*/releases/tag/}" ;; esac
}

# candidates: the release tags to look at, newest first: the newest tag
# before HEAD (not one at HEAD: that is the release being made), then
# the latest release.
candidates() {
	[ -n "$released" ] || return 0
	c=
	head_tag=$(git describe --tags --exact-match HEAD 2>/dev/null) || head_tag=
	rev=HEAD
	[ -z "$head_tag" ] || rev=HEAD^
	if t=$(git describe --tags --abbrev=0 "$rev" 2>/dev/null); then
		c=$t
	fi
	l=$(latest_tag)
	[ -z "$l" ] || [ "$l" = "$c" ] || c="$c $l"
	echo "$c"
}

goarch_of() {
	g=${1:-$(go env GOARCH 2>/dev/null || uname -m)}
	case $g in x86_64) g=amd64 ;; aarch64) g=arm64 ;; esac
	echo "$g"
}

# setup goarch: sets name, record, want, cache, placed, built, builder,
# released (whether releases have such a bundle), with (what builds it) and
# cutout (whether a release binary without the asset may hold it:
# v0.1.0-beta's, for vmassets only).
setup() {
	goarch=$(goarch_of "${1:-}")
	name=$kind-$goarch.tar.xz
	released=1
	with="docker buildx"
	if [ "$kind-$goarch" = vmassets-darwin-arm64 ]; then
		dir=tools/vmassets-darwin
		update="VMASSETS_BUILD=1 VMASSETS_UPDATE=1 ./build.sh"
		cutout=
		released=
		with="on a Mac, $dir/build.sh"
	elif [ "$kind" = viewer ]; then
		dir=tools/viewer-static
		update="VMASSETS_BUILD=1 VIEWER_UPDATE=1 ./build.sh"
		cutout=
	else
		dir=tools/qemu-static
		update="VMASSETS_BUILD=1 VMASSETS_UPDATE=1 ./build.sh"
		cutout=1
	fi
	builder=$dir/build.sh
	record=$dir/$kind-$goarch.sha256
	[ -f "$record" ] || die "no $record: no $kind bundle recorded for $goarch" \
		"to build and record one: $update"
	want=$(cut -d' ' -f1 "$record")
	cache=${VMASSETS_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/vmchamp-build/$kind}
	cached=$cache/$want.tar.xz
	placed=internal/engine/$kind/$name
	built=$dir/out/$name
}

short() { echo "$1" | cut -c1-8; }

# in_cache: the cached bundle is there and is what its name says (a
# broken one is removed).
in_cache() {
	[ -f "$cached" ] || return 1
	[ "$(sum_of "$cached")" = "$want" ] && return 0
	rm -f "$cached"
	return 1
}

# to_cache file: copies file (whose sum is $want) into the cache.
to_cache() {
	mkdir -p "$cache"
	cp "$1" "$cached.$$"
	mv "$cached.$$" "$cached"
}

# local_file: a local bundle with the recorded sum (the embed's own copy
# or tools/qemu-static/out's), if any.
local_file() {
	for f in "$placed" "$built"; do
		if [ -f "$f" ] && [ "$(sum_of "$f")" = "$want" ]; then
			echo "$f"
			return 0
		fi
	done
	return 1
}

# release_sums tag file: the release's SHA256SUMS into file.
release_sums() {
	fetch "$releases/download/$1/SHA256SUMS" "$2" 2>/dev/null
}

# listed file sumsfile: the sum SHA256SUMS lists for file.
listed() { awk -v f="$1" '$2 == f || $2 == "*" f { print $1; exit }' "$2"; }

# extract binary out: cuts the xz stream with the recorded sum out of
# binary into out. An xz stream starts with FD 37 7A 58 5A 00 and two
# flag bytes and ends with the same two flag bytes and "YZ".
extract() {
	command -v od >/dev/null && echo | grep -P '' >/dev/null 2>&1 || return 1
	for off in $(LC_ALL=C grep -obUaP '\xfd7zXZ\x00' "$1" | cut -d: -f1); do
		flags=$(od -An -tx1 -j $((off + 6)) -N 2 "$1" | tr -d ' \n')
		[ ${#flags} -eq 4 ] || continue
		for end in $(LC_ALL=C grep -obUaP "\\x$(echo "$flags" | cut -c1-2)\\x$(echo "$flags" | cut -c3-4)YZ" "$1" | cut -d: -f1); do
			len=$((end + 4 - off))
			[ "$len" -gt 32 ] && [ "$len" -lt 268435456 ] || continue
			tail -c +$((off + 1)) "$1" | head -c "$len" >"$2"
			[ "$(sum_of "$2")" = "$want" ] && return 0
		done
	done
	rm -f "$2"
	return 1
}

# plan: says where get takes the bundle from; exit 0 always (but for a
# missing record).
plan() {
	setup "${1:-}"
	s=$(short "$want")
	if [ "${VMASSETS_BUILD:-}" = 1 ]; then
		echo "build $s… · VMASSETS_BUILD=1: built here ($with)"
		return 0
	fi
	if in_cache; then
		echo "cache $s… · cached ($cached)"
		return 0
	fi
	if f=$(local_file); then
		echo "local $s… · $f"
		return 0
	fi
	if [ -n "${VMASSETS_URL:-}" ]; then
		echo "url $s… · from ${VMASSETS_URL%/}/$name (checked after the download)"
		return 0
	fi
	if [ -z "$released" ]; then
		echo "build $s… · releases have no such bundle; built here ($with)"
		return 0
	fi
	tmp=$(mktemp "${TMPDIR:-/tmp}/vmassets-sums.XXXXXX")
	bin=
	notes=
	reached=
	for t in $(candidates); do
		if ! release_sums "$t" "$tmp"; then
			notes="$notes; $t: no SHA256SUMS"
			continue
		fi
		reached=1
		got=$(listed "$name" "$tmp")
		if [ "$got" = "$want" ]; then
			rm -f "$tmp"
			echo "asset $s… · from release $t (unchanged)"
			return 0
		fi
		if [ -n "$got" ]; then
			notes="$notes; $t has $(short "$got")…"
		elif [ -n "$cutout" ] && [ -z "$bin" ] && [ -n "$(listed "vmchamp-linux-$goarch" "$tmp")" ]; then
			bin=$t
		fi
	done
	rm -f "$tmp"
	if [ -n "$bin" ]; then
		echo "binary $s… · from release $bin's vmchamp-linux-$goarch (it has no $name asset: cut out of the binary, checked)"
		return 0
	fi
	if [ -z "$reached" ] && [ -z "$(latest_tag)" ]; then
		echo "offline $s… · GitHub's releases not reachable: cannot tell whether a release has it"
		return 0
	fi
	echo "build $s… · new: no release has it${notes:+ (${notes#; })}; built here (docker buildx)"
}

# build_it: tools/qemu-static/build.sh (or viewer-static's), which checks
# the result against the record (or records it, VMASSETS_UPDATE=1 or
# VIEWER_UPDATE=1).
build_it() {
	"$builder" "$goarch"
	want=$(cut -d' ' -f1 "$record")
	cached=$cache/$want.tar.xz
	[ "$(sum_of "$built")" = "$want" ] || die "$built does not match $record"
	to_cache "$built"
}

# get [--build] goarch
get() {
	may_build=
	if [ "${1:-}" = --build ]; then
		may_build=1
		shift
	fi
	setup "${1:-}"
	if [ "${VMASSETS_BUILD:-}" = 1 ]; then
		build_it
	elif in_cache; then
		:
	elif f=$(local_file); then
		to_cache "$f"
	else
		mkdir -p "$cache"
		tmp=$(mktemp -d "$cache/.get.XXXXXX")
		trap 'rm -rf "$tmp"' EXIT
		trap 'exit 1' HUP INT TERM
		hint="to build it here: VMASSETS_BUILD=1 ./build.sh ($with)"
		if [ -n "${VMASSETS_URL:-}" ]; then
			url=${VMASSETS_URL%/}/$name
			echo "downloading $url"
			fetch "$url" "$tmp/b" || die "could not download $url" "$hint"
			[ "$(sum_of "$tmp/b")" = "$want" ] || die "$url does not match $record" \
				"investigate before building; $hint"
			to_cache "$tmp/b"
		else
			for t in $(candidates); do
				release_sums "$t" "$tmp/sums" || continue
				got=$(listed "$name" "$tmp/sums")
				if [ "$got" = "$want" ]; then
					echo "downloading $name of release $t"
					fetch "$releases/download/$t/$name" "$tmp/b" || continue
					if [ "$(sum_of "$tmp/b")" = "$want" ]; then
						to_cache "$tmp/b"
						break
					fi
					echo "warning: $name of release $t does not match its SHA256SUMS" >&2
				elif [ -z "$got" ] && [ -n "$cutout" ]; then
					bsum=$(listed "vmchamp-linux-$goarch" "$tmp/sums")
					[ -n "$bsum" ] || continue
					echo "downloading vmchamp-linux-$goarch of release $t (it embeds the bundle)"
					fetch "$releases/download/$t/vmchamp-linux-$goarch" "$tmp/bin" || continue
					[ "$(sum_of "$tmp/bin")" = "$bsum" ] || {
						echo "warning: vmchamp-linux-$goarch of release $t does not match its SHA256SUMS" >&2
						continue
					}
					if extract "$tmp/bin" "$tmp/b"; then
						echo "cut the bundle out of release $t's vmchamp-linux-$goarch"
						to_cache "$tmp/b"
						break
					fi
					echo "release $t embeds another bundle"
					rm -f "$tmp/bin"
				fi
			done
			if ! in_cache; then
				[ -n "$may_build" ] || [ -n "$released" ] || die "no $kind bundle for $goarch here ($(short "$want")…)" "$hint"
				[ -n "$may_build" ] || die "no release has the $kind bundle $record records ($(short "$want")…)" \
					"it is new (VMASSETS_UPDATE=1), or the download failed; $hint"
				echo "no release has the bundle $(short "$want")…: building it"
				build_it
			fi
		fi
		rm -rf "$tmp"
		trap - EXIT HUP INT TERM
	fi
	# The embed's copy: replaced unless it is the recorded bundle already.
	if [ ! -f "$placed" ] || ! cmp -s "$cached" "$placed"; then
		mkdir -p "$(dirname "$placed")"
		cp "$cached" "$placed.$$"
		mv "$placed.$$" "$placed"
	fi
	echo "$placed: $(short "$want")…, as $record records"
}

case ${1:-} in
get) shift; get "$@" ;;
plan) shift; plan "$@" ;;
cache) setup "${2:-}"; echo "$cache" ;;
*) die "usage: tools/vmassets.sh [--viewer] get [--build] [goarch] | plan [goarch] | cache" ;;
esac
