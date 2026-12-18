#!/bin/sh
# Refreshes tools/qemu-static/licences/: the licence texts of the Alpine
# libraries linked into the vmassets bundle's programs. Alpine's binary
# packages carry none (its -doc packages only some), so they come from
# the upstream release tarball Alpine builds the package from (its
# distfile on distfiles.alpinelinux.org, checked against the APKBUILD's
# sha512; the APKBUILD is only read, never run), once per upstream
# version. The bundle build (tools/release/Dockerfile, stages qemu and
# virtiofsd) puts them into the bundle's THIRD-PARTY.txt and fails while
# a version here is not the one it links: then run this and commit
# tools/qemu-static/licences/.
#
#   tools/qemu-static/licences.sh [VERSIONS]   (default: vmassets-amd64.versions)
set -eu
cd "$(dirname "$0")"
versions=${1:-vmassets-amd64.versions}
die() {
	echo "licences.sh: $*" >&2
	exit 1
}
[ -f "$versions" ] || die "no $versions"
for t in curl tar sha512sum; do
	command -v $t >/dev/null || die "no $t: install it"
done

# origin package VERSIONS-section SPDX files...
specs='musl musl-dev apk MIT COPYRIGHT
pcre2 pcre2-static apk BSD-3-Clause LICENCE.md
zlib zlib-static apk Zlib LICENSE
libffi libffi-dev apk MIT LICENSE
pixman pixman-static apk MIT COPYING
libseccomp libseccomp-static apk LGPL-2.1-only LICENSE
libusb libusb-dev apk LGPL-2.1-or-later COPYING
libcap-ng libcap-ng-static virtiofsd LGPL-2.1-or-later COPYING.LIB'

section() { # the lines of a VERSIONS section
	awk -v s="$1" '/^# / { w = $2; sub(/,$/, "", w); on = (w == s) } on && !/^#/' "$versions"
}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
out=licences.new
rm -rf "$out"
mkdir -p "$out"
echo "$specs" | while read -r origin pkg sec spdx files; do
	pv=$(section "$sec" | sed -n "s/^$pkg-\([0-9].*\)-r[0-9]*\$/\1/p")
	rel=$(section "$sec" | sed -n 's/^alpine-release-\([0-9]*\.[0-9]*\)\..*/\1/p')
	[ -n "$pv" ] && [ -n "$rel" ] || die "$versions: no $pkg or alpine-release in section $sec"
	curl -fsSL --retry 2 --max-time 60 -o "$tmp/APKBUILD" \
		"https://gitlab.alpinelinux.org/alpine/aports/-/raw/$rel-stable/main/$origin/APKBUILD" ||
		die "$origin: no APKBUILD on $rel-stable"
	have=$(sed -n 's/^pkgver=//p' "$tmp/APKBUILD" | head -1)
	[ "$have" = "$pv" ] || die "$origin: $rel-stable has $have, $versions $pv"
	# The release tarball: the sha512sums line of a .tar.* named after the
	# package and its version.
	set -- $(awk '/^sha512sums=/ { on = 1; next } on && /^"/ { exit } on' "$tmp/APKBUILD" |
		awk -v v="$pv" '$2 ~ /\.tar\.(gz|xz|bz2|zst)$/ && index($2, v) { print $1, $2; exit }')
	[ $# -eq 2 ] || die "$origin: no release tarball in the APKBUILD's sha512sums"
	sum=$1 f=$2
	curl -fsSL --retry 2 --max-time 300 -o "$tmp/$f" "https://distfiles.alpinelinux.org/distfiles/v$rel/$f" ||
		die "$origin: cannot fetch $f from Alpine's distfiles"
	echo "$sum  $tmp/$f" | sha512sum -c --status || die "$origin: $f is not the APKBUILD's sha512"
	mkdir -p "$tmp/x" "$out/$origin"
	tar -xf "$tmp/$f" -C "$tmp/x"
	for n in $files; do
		p=$(find "$tmp/x" -maxdepth 2 -type f -name "$n" | head -1)
		[ -n "$p" ] || die "$origin: no $n in $f"
		cp "$p" "$out/$origin/$n"
	done
	rm -rf "$tmp/x" "$tmp/$f"
	echo "$origin $pv $spdx $f sha512:$sum" >>"$out/SOURCES"
	echo "licences.sh: $origin $pv ($f): $files"
done
rm -rf licences
mv "$out" licences
