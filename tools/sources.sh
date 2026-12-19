#!/bin/sh
# Builds vmchamp-<version>-sources.tar.xz: exactly the source the
# licenses of the embedded programs require with a binary release: QEMU
# (GPLv2, SeaBIOS and ROMs included) with our patches and build scripts,
# virtiofsd with its crates and the statically linked LGPL libraries
# (GLib from its release tarball; libseccomp, libusb, libcap-ng from
# Alpine; LGPL-2.1 section 6: enough to
# relink), and the viewer bundle's LibVNCServer (GPLv2) and GLib with the
# build. Permissive parts and GCC's runtime
# (exception) are left out;
# the README in the tarball says why. A release builds it in the stage
# "sources" of tools/release/Dockerfile.
#
#   tools/sources.sh [--bundle FILE] [--viewer-bundle FILE] [--no-licence-check] <version> [outdir]
#                                 (default outdir: build/release/v<version>)
#   tools/sources.sh --check [--no-licence-check] <version>
#                                 only the checks before a release: THIRD-PARTY.md
#                                 names the record's versions, THIRD-PARTY-GO.txt
#                                 is current (go run ./tools/licences -check)
#
# Contents follow the embedded bundles' VERSIONS: those in --bundle and
# --viewer-bundle (each must have the recorded sha256), else the record. Every download is
# checked against a pin (sha256, git commit, APKBUILD sha512sums). The
# tarball is reproducible: the same VERSIONS give the same bytes.
# --no-licence-check: the caller checks THIRD-PARTY-GO.txt (the release
# Dockerfile's build stage does).
#
#   VMCHAMP_SOURCES_WORK  work and download folder, kept between runs
#                         (default build/sources)
#   VMASSETS_ENGINE       docker or podman for cargo vendor in the bundle's
#                         Rust image (default: docker), or none: cargo on
#                         PATH, whose rustc must be VERSIONS' (the release
#                         Dockerfile runs it in that image)
set -eu
cd "$(dirname "$0")/.."
root=$(pwd)

die() {
	echo "sources.sh: $*" >&2
	exit 1
}

usage="usage: tools/sources.sh [--bundle FILE] [--viewer-bundle FILE] [--no-licence-check] <version> [outdir]
       tools/sources.sh --check [--no-licence-check] <version>"
check=
bundle_arg=
viewer_arg=
licence_check=1
while [ $# -gt 0 ]; do
	case $1 in
	--check) check=1 ;;
	--no-licence-check) licence_check= ;;
	--bundle)
		[ $# -ge 2 ] || die "--bundle needs a file"
		bundle_arg=$2
		shift
		;;
	--viewer-bundle)
		[ $# -ge 2 ] || die "--viewer-bundle needs a file"
		viewer_arg=$2
		shift
		;;
	-*) die "unknown option $1
$usage" ;;
	*) break ;;
	esac
	shift
done
[ $# -ge 1 ] || die "$usage"
errs=
# problem <message> <fix>: fatal, but noted and gone on with in --check.
problem() {
	[ -n "$check" ] || die "$1 ($2)"
	errs="${errs}error: $1
  $2
"
}

version=$1
out=${2:-build/release/v$version}
arch=amd64
qs=tools/qemu-static
vs=tools/viewer-static
work=${VMCHAMP_SOURCES_WORK:-build/sources}
case $work in /*) ;; *) work=$root/$work ;; esac
case $out in /*) ;; *) out=$root/$out ;; esac
[ -f LICENSE ] || problem "no LICENSE" "restore it: git checkout LICENSE"
[ -f THIRD-PARTY.md ] || problem "no THIRD-PARTY.md" "restore it: git checkout THIRD-PARTY.md"

engine=
if [ -z "$check" ]; then
	for t in bash curl git tar xz sha256sum sha512sum timeout; do
		command -v $t >/dev/null || die "no $t: install it"
	done
	engine=${VMASSETS_ENGINE:-docker}
	case $engine in
	none) command -v cargo >/dev/null || die "VMASSETS_ENGINE=none, and no cargo on PATH" ;;
	*) command -v "$engine" >/dev/null || die "no $engine for cargo vendor (VMASSETS_ENGINE: docker, podman or none)" ;;
	esac
fi
bash=$(command -v bash || echo bash)

dl=$work/dl
name=vmchamp-$version-sources
stage=$work/stage/$name

# The VERSIONS of what is embedded: the bundle's (--bundle, or the
# placed one tools/vmassets.sh puts there), when it is the recorded one,
# else the record (the same text: tools/qemu-static/build.sh checks that).
versions=$qs/vmassets-$arch.versions
want=$(cut -d' ' -f1 "$qs/vmassets-$arch.sha256")
bundle=${bundle_arg:-internal/engine/vmassets/vmassets-$arch.tar.xz}
if [ -n "$bundle_arg" ]; then
	[ -f "$bundle" ] || die "no $bundle"
	[ "$(sha256sum "$bundle" | cut -d' ' -f1)" = "$want" ] ||
		die "$bundle is not the bundle $qs/vmassets-$arch.sha256 records"
fi
if [ -z "$check" ] && [ -f "$bundle" ] && [ "$(sha256sum "$bundle" | cut -d' ' -f1)" = "$want" ]; then
	mkdir -p "$work"
	tar -xOJf "$bundle" VERSIONS >"$work/VERSIONS"
	versions=$work/VERSIONS
fi
[ -f "$versions" ] || die "no $versions"
field() { # field <first word> <n> [file]: the n-th word of that VERSIONS line
	awk -v k="$1" -v n="$2" '$1 == k { print $n; exit }' "${3:-$versions}"
}
qemu_version=$(field qemu 2)
qemu_sha256=$(field qemu 3 | sed 's/^sha256://')
virtiofsd_tag=$(field virtiofsd 2)
virtiofsd_commit=$(field virtiofsd 3 | sed 's/^commit://')
vsock_commit=$(field vhost-device-vsock 3 | sed 's/^commit://')
glib_version=$(field glib 2)
glib_sha256=$(field glib 3 | sed 's/^sha256://')
# The GPU's libraries (amd64 only; permissive: only named in THIRD-PARTY.md).
virglrenderer_version=$(field virglrenderer 2)
libdrm_version=$(field libdrm 2)
libepoxy_version=$(field libepoxy 2)
rust_image=$(awk '$1 == "image" && $2 ~ /^rust:/ { print $2; exit }' "$versions")
for v in qemu_version qemu_sha256 virtiofsd_tag virtiofsd_commit vsock_commit glib_version glib_sha256 rust_image; do
	eval "[ -n \"\$$v\" ]" || die "VERSIONS has no $v"
done

# The viewer bundle's VERSIONS, chosen the same way.
vversions=$vs/viewer-$arch.versions
vwant=$(cut -d' ' -f1 "$vs/viewer-$arch.sha256")
vbundle=${viewer_arg:-internal/engine/viewer/viewer-$arch.tar.xz}
if [ -n "$viewer_arg" ]; then
	[ -f "$vbundle" ] || die "no $vbundle"
	[ "$(sha256sum "$vbundle" | cut -d' ' -f1)" = "$vwant" ] ||
		die "$vbundle is not the bundle $vs/viewer-$arch.sha256 records"
fi
if [ -z "$check" ] && [ -f "$vbundle" ] && [ "$(sha256sum "$vbundle" | cut -d' ' -f1)" = "$vwant" ]; then
	mkdir -p "$work"
	tar -xOJf "$vbundle" VERSIONS >"$work/VERSIONS.viewer"
	vversions=$work/VERSIONS.viewer
fi
[ -f "$vversions" ] || die "no $vversions"
libvnc_version=$(field libvncserver 2 "$vversions")
libvnc_sha256=$(field libvncserver 3 "$vversions" | sed 's/^sha256://')
vglib_version=$(field glib 2 "$vversions")
for v in libvnc_version libvnc_sha256 vglib_version; do
	eval "[ -n \"\$v\" ]" || die "the viewer's VERSIONS has no $v"
done
# The viewer's GLib is the bundle's: its tarball (1c) serves both.
[ "$vglib_version" = "$glib_version" ] || die "the viewer's GLib $vglib_version is not the bundle's $glib_version"

# The statically linked LGPL libraries from Alpine, shipped as aport (at
# the commit that built them) plus distfiles: <origin>:<package in
# VERSIONS>:<VERSIONS section>. alpine_named: linked but permissive (or
# GCC's, with its runtime exception), only checked against
# THIRD-PARTY.md. GLib is not Alpine's (the Dockerfile builds it, without
# libmount and NLS): its release tarball goes along (1c below).
alpine_pkgs="libseccomp:libseccomp-static:apk libusb:libusb-dev:apk
libseccomp:libseccomp-static:virtiofsd libcap-ng:libcap-ng-static:virtiofsd"
alpine_named="musl:musl-dev:apk pcre2:pcre2-static:apk zlib:zlib-static:apk
pixman:pixman-static:apk libffi:libffi-dev:apk gcc:libgcc-static:apk"
section() { # section <stage>: the lines of that VERSIONS section (of $secfile)
	awk -v s="$1" '/^# / { w = $2; sub(/,$/, "", w); on = (w == s) } on && !/^#/' "${secfile:-$versions}"
}
# pkg_version <spec>: sets origin, pkg, pv (<ver>-rN) and rel (3.25) of
# a spec; notes it in $stale if THIRD-PARTY.md does not name it.
pkg_version() {
	origin=${1%%:*}
	rest=${1#*:}
	pkg=${rest%%:*}
	sec=${rest#*:}
	pv=$(section "$sec" | sed -n "s/^$pkg-\([0-9].*-r[0-9]*\)\$/\1/p")
	rel=$(section "$sec" | sed -n 's/^alpine-release-\([0-9]*\.[0-9]*\)\..*/\1/p')
	[ -n "$pv" ] && [ -n "$rel" ] || die "VERSIONS: no $pkg or alpine-release in section $sec"
	grep -qF "$origin $pv (" THIRD-PARTY.md 2>/dev/null || stale="$stale $origin-$pv"
}

# THIRD-PARTY.md names the versions embedded: checked first, before
# anything is downloaded.
stale=
for v in "$qemu_version" "$virtiofsd_tag" "$vsock_commit" "Rust $(awk '$1 == "rustc" { print $2; exit }' "$versions")" \
	"LibVNCServer $libvnc_version" "SDL $(field sdl3 2 "$vversions")" "GLib $glib_version" \
	${virglrenderer_version:+"virglrenderer $virglrenderer_version"} \
	${libdrm_version:+"libdrm $libdrm_version"} ${libepoxy_version:+"libepoxy $libepoxy_version"}; do
	grep -qF "$v" THIRD-PARTY.md 2>/dev/null || stale="$stale $v"
done
for spec in $alpine_named $alpine_pkgs; do
	pkg_version "$spec"
done
[ -z "$stale" ] || problem "THIRD-PARTY.md does not name:$stale" "update THIRD-PARTY.md to $versions and $vversions"
# The macOS bundle links libvncclient (GPL) into vmchamp-gpuview and libusb
# (LGPL) into vmchamp-usbd: their source is the one in here, the viewer's
# LibVNCServer tarball (the same sha256) and the libusb release tarball
# that is Alpine's distfile (the same version).
dversions=tools/vmassets-darwin/vmassets-darwin-arm64.versions
[ -f "$dversions" ] || die "no $dversions"
dvnc=$(field libvncserver 2 "$dversions")
[ "$(field libvncserver 3 "$dversions")" = "sha256:$libvnc_sha256" ] ||
	problem "the macOS bundle's LibVNCServer $dvnc is not the viewer's $libvnc_version (sha256 $libvnc_sha256): its source would not be in here" \
		"build both bundles from the same LibVNCServer tarball"
dusb=$(field libusb 2 "$dversions")
pkg_version libusb:libusb-dev:apk
[ "$dusb" = "${pv%-r*}" ] ||
	problem "the macOS bundle's libusb $dusb is not the Linux bundle's (Alpine libusb $pv): its source would not be in here" \
		"build both bundles with the same libusb version"
# The arm64 emulator bundle (embedded in the Linux binary, tag arm64tcg)
# is QEMU and GLib of the same tarballs, with the same QEMU patches and
# Alpine's same LGPL libraries as the bundle: its source is the one in here.
tversions=$qs/vmassets-tcg-arm64.versions
[ -f "$tversions" ] || die "no $tversions"
for k in qemu glib; do
	[ "$(field $k 3 "$tversions")" = "$(field $k 3)" ] ||
		problem "the arm64 emulator bundle's $k $(field $k 2 "$tversions") is not the bundle's $(field $k 2) (another tarball): its source would not be in here" \
			"build both bundles from the same $k tarball"
done
[ "$(grep '^patch qemu-' "$tversions")" = "$(grep '^patch qemu-' "$versions")" ] ||
	problem "the arm64 emulator bundle's QEMU patches are not the bundle's: their source would not be in here" \
		"build both bundles with the same patches"
for spec in libseccomp:libseccomp-static:apk libusb:libusb-dev:apk; do
	pkg_version "$spec"
	want_pv=$pv
	secfile=$tversions pkg_version "$spec"
	[ "$pv" = "$want_pv" ] ||
		problem "the arm64 emulator bundle's $origin $pv is not the bundle's $want_pv: its source would not be in here" \
			"build both bundles with the same Alpine packages"
done
# THIRD-PARTY-GO.txt and THIRD-PARTY.md's Go modules are those linked.
if [ -n "$licence_check" ] && ! lic=$(go run ./tools/licences -check 2>&1); then
	problem "$(printf '%s\n' "$lic" | sed '/^run: /d; /^exit status /d; s/^licences: //' | awk '{ printf "%s%s", (NR > 1 ? "; " : ""), $0 }')" \
		"go run ./tools/licences, and commit THIRD-PARTY-GO.txt and THIRD-PARTY.md"
fi

if [ -n "$check" ]; then
	if [ -n "$errs" ]; then
		printf '%s' "$errs"
		exit 1
	fi
	echo "qemu $qemu_version, virtiofsd $virtiofsd_tag, LibVNCServer $libvnc_version: THIRD-PARTY.md names them"
	exit 0
fi

# engine none: cargo here must be the bundle's Rust (its first rustc line).
if [ "$engine" = none ]; then
	want_rustc=$(awk '$1 == "rustc" { print; exit }' "$versions")
	have_rustc=$(rustc --version 2>/dev/null) || have_rustc="no rustc"
	[ "$have_rustc" = "$want_rustc" ] || die "VMASSETS_ENGINE=none: $have_rustc here, the bundle was built with $want_rustc"
fi

rm -rf "$work/stage" "$work/tmp" "$work"/APKINDEX-v*
mkdir -p "$dl" "$stage" "$work/tmp" "$work/cargo" "$out"

# Every network step is time-boxed: a mirror that hangs fails the run
# instead of stalling it. get <url> <file>: one download, at most 5 min.
get() {
	curl -fsSL --retry 2 --connect-timeout 30 --max-time 300 -o "$2" "$1"
}

# fetch <url> <file> <sha256|sha512> <sum>: download once into $dl, check.
fetch() {
	fetch_f=$dl/$2
	if ! echo "$4  $fetch_f" | ${3}sum -c --status 2>/dev/null; then
		get "$1" "$fetch_f.part" || return 1
		echo "$4  $fetch_f.part" | ${3}sum -c --status || {
			rm -f "$fetch_f.part"
			echo "sources.sh: $1: $3 mismatch" >&2
			return 1
		}
		mv "$fetch_f.part" "$fetch_f"
	fi
}

# 1. QEMU (with roms/seabios and the other ROM sources) and the build
# scripts with our patches.
echo "sources.sh: qemu $qemu_version"
mkdir -p "$stage/qemu"
qt=qemu-$qemu_version.tar.xz
if echo "$qemu_sha256  $qs/dl/$qt" | sha256sum -c --status 2>/dev/null; then
	cp "$qs/dl/$qt" "$stage/qemu/"
else
	fetch "https://download.qemu.org/$qt" "$qt" sha256 "$qemu_sha256" || die "no $qt"
	cp "$dl/$qt" "$stage/qemu/"
fi
if [ -f "$qs/dl/$qt.sig" ]; then
	cp "$qs/dl/$qt.sig" "$stage/qemu/"
else
	get "https://download.qemu.org/$qt.sig" "$stage/qemu/$qt.sig" || die "no $qt.sig"
fi
mkdir -p "$stage/tools"
# The build: tools/qemu-static and the Dockerfile with its stages, the
# viewer's (tools/viewer-static, tools/gpuview) and the macOS bundle's
# (tools/vmassets-darwin: it links libusb and libvncclient). In a
# git clone the files git has; in the release's context (the tag, no
# .git) all of them but dl/ and out/.
build_files() {
	if git rev-parse --git-dir >/dev/null 2>&1; then
		git ls-files -co --exclude-standard "$qs" "$vs" tools/gpuview tools/vmassets-darwin tools/release/Dockerfile tools/release/third-party.sh
	else
		find "$qs" "$vs" tools/gpuview tools/vmassets-darwin tools/release/Dockerfile tools/release/third-party.sh -type f ! -path "$qs/dl/*" ! -path "$qs/out/*" \
			! -path "$vs/dl/*" ! -path "$vs/out/*" ! -path "tools/vmassets-darwin/out/*" | sort
	fi
}
build_files | while read -r f; do
	mkdir -p "$stage/$(dirname "$f")"
	cp -p "$f" "$stage/$f"
done
# The patches shipped are the patches built in.
awk '$1 == "patch" { print $3 "  " $2 }' "$versions" | sed 's/^sha256://' |
	(cd "$qs/patches" && sha256sum -c --quiet) || die "$qs/patches differ from the patches in VERSIONS"
cp "$versions" "$stage/VERSIONS"
cp "$vversions" "$stage/VERSIONS.viewer"

# 1b. The viewer: LibVNCServer (GPLv2, its libvncclient linked in), the
# tarball the Dockerfile builds from (its stage viewer-src puts it in
# $vs/dl/gpuview, else downloaded and checked here); its GLib is 1c's.
# Its build is tools/gpuview and the Dockerfile, copied above.
echo "sources.sh: libvncserver $libvnc_version"
mkdir -p "$stage/viewer"
# viewer_tarball <file> <sha256> <url>
viewer_tarball() {
	if echo "$2  $vs/dl/gpuview/$1" | sha256sum -c --status 2>/dev/null; then
		cp "$vs/dl/gpuview/$1" "$stage/viewer/"
	else
		fetch "$3" "$1" sha256 "$2" || die "no $1"
		cp "$dl/$1" "$stage/viewer/"
	fi
}
viewer_tarball "libvncserver-$libvnc_version.tar.gz" "$libvnc_sha256" \
	"https://github.com/LibVNC/libvncserver/archive/refs/tags/LibVNCServer-$libvnc_version.tar.gz"

# 1c. GLib (LGPL-2.1-or-later), linked statically into QEMU and the
# viewer: its release
# tarball, which the Dockerfile builds from (its stage qemu-src puts it
# in $qs/dl, else downloaded and checked here); the build is
# tools/release/Dockerfile (the qemu stage's meson options), copied above.
echo "sources.sh: glib $glib_version"
mkdir -p "$stage/glib"
gt=glib-$glib_version.tar.xz
if echo "$glib_sha256  $qs/dl/$gt" | sha256sum -c --status 2>/dev/null; then
	cp "$qs/dl/$gt" "$stage/glib/"
else
	fetch "https://download.gnome.org/sources/glib/${glib_version%.*}/$gt" "$gt" sha256 "$glib_sha256" || die "no $gt"
	cp "$dl/$gt" "$stage/glib/"
fi

# cargo_vendor <dir>: cargo vendor (Cargo.lock as is) into <dir>/vendor,
# in the image the bundle's Rust programs were built in (at most 15 min;
# the crates downloaded stay in $work/cargo for the next run).
cargo_vendor() {
	if [ "$engine" = none ]; then
		(cd "$1" && CARGO_HOME=$work/cargo HOME=${HOME:-/tmp} timeout 900 cargo vendor --locked --versioned-dirs vendor >cargo-vendor.toml) ||
			die "cargo vendor in $1 failed"
		return
	fi
	timeout 900 $engine run --rm --user "$(id -u):$(id -g)" -e CARGO_HOME=/cargo -e HOME=/tmp \
		-v "$work/cargo:/cargo" -v "$1:/src" -w /src "$rust_image" \
		cargo vendor --locked --versioned-dirs vendor >"$1/cargo-vendor.toml" ||
		die "cargo vendor in $1 failed"
}

# 2. virtiofsd at the pinned tag, with its crates: it links the LGPL
# libseccomp and libcap-ng statically, so its source and all it takes to
# build it go along (LGPL-2.1 section 6: to relink with a changed library).
echo "sources.sh: virtiofsd $virtiofsd_tag"
d=$stage/virtiofsd/virtiofsd-$virtiofsd_tag
timeout 300 git clone -q -c advice.detachedHead=false --depth 1 --branch "$virtiofsd_tag" \
	https://gitlab.com/virtio-fs/virtiofsd.git "$d" || die "cannot clone virtiofsd $virtiofsd_tag"
[ "$(git -C "$d" rev-parse HEAD)" = "$virtiofsd_commit" ] || die "virtiofsd $virtiofsd_tag is no longer $virtiofsd_commit"
rm -rf "$d/.git"
cargo_vendor "$d"

# 3. The LGPL libraries linked statically (alpine_pkgs above).
api=https://gitlab.alpinelinux.org/api/v4/projects/alpine%2Faports/repository
# aport_commit <origin> <release> <pkg> <ver-rN>: the aports commit that
# built that version: APKINDEX's c: field, else (version gone from the
# repo) via the GitLab API, the commit that bumped APKBUILD to it (at
# most 200 commits back).
aport_commit() {
	idx=$work/APKINDEX-v$2
	if [ ! -s "$idx" ]; then
		get "https://dl-cdn.alpinelinux.org/alpine/v$2/main/x86_64/APKINDEX.tar.gz" "$idx.tgz" &&
			tar -xzOf "$idx.tgz" APKINDEX >"$idx" || rm -f "$idx"
		rm -f "$idx.tgz"
	fi
	if [ -s "$idx" ]; then
		found=$(awk -v p="$3" -v v="$4" -v o="$1" '
			/^$/ { if (P == p && V == v && O == o && C != "") { print C; exit } P = V = O = C = "" }
			/^P:/ { P = substr($0, 3) } /^V:/ { V = substr($0, 3) }
			/^o:/ { O = substr($0, 3) } /^c:/ { C = substr($0, 3) }' "$idx")
		[ -n "$found" ] && echo "$found" && return 0
	fi
	page=1
	found=
	while [ $page -le 4 ]; do
		ids=$(curl -fsS --retry 2 --max-time 60 "$api/commits?ref_name=$2-stable&path=main/$1/APKBUILD&per_page=50&page=$page" |
			grep -o '"id":"[0-9a-f]\{40\}"' | cut -d'"' -f4) || return 1
		[ -n "$ids" ] || break
		for c in $ids; do
			ab=$(curl -fsS --retry 2 --max-time 60 "$api/files/main%2F$1%2FAPKBUILD/raw?ref=$c") || return 1
			v=$(echo "$ab" | sed -n 's/^pkgver=["'\'']*\([^"'\'' ]*\).*/\1/p' | head -1)
			r=$(echo "$ab" | sed -n 's/^pkgrel=["'\'']*\([0-9]*\).*/\1/p' | head -1)
			if [ "$v-r$r" = "$4" ]; then
				found=$c
			elif [ -n "$found" ]; then
				echo "$found"
				return 0
			fi
		done
		page=$((page + 1))
	done
	[ -n "$found" ] && echo "$found"
}
missing=
for spec in $alpine_pkgs; do
	pkg_version "$spec"
	d=$stage/alpine/v$rel/$origin-$pv
	[ -d "$d" ] && continue
	echo "sources.sh: alpine v$rel $origin $pv"
	c=$(aport_commit "$origin" "$rel" "$pkg" "$pv") || c=
	if [ -z "$c" ]; then
		missing="$missing $origin-$pv(v$rel)"
		echo "sources.sh: no aports commit for $origin $pv in v$rel" >&2
		continue
	fi
	mkdir -p "$d/distfiles" "$work/tmp/a"
	get "$api/archive.tar.gz?sha=$c&path=main/$origin" "$work/tmp/a.tgz" ||
		die "aports archive of $origin at $c"
	tar -xzf "$work/tmp/a.tgz" -C "$work/tmp/a"
	mv "$work/tmp/a"/*/main/"$origin" "$d/aport"
	rm -rf "$work/tmp/a" "$work/tmp/a.tgz"
	echo "aports commit $c, main/$origin (Alpine v$rel)" >"$d/APORTS-COMMIT"
	# The distfiles: source= of the APKBUILD, evaluated as abuild does (no
	# commands to run: an empty PATH; bash, as APKBUILDs need more than
	# dash), each checked with its sha512sums.
	env -i PATH=/nonexistent CARCH=x86_64 CBUILD=x86_64-alpine-linux-musl \
		CHOST=x86_64-alpine-linux-musl CTARGET=x86_64-alpine-linux-musl \
		srcdir=/nonexistent startdir=/nonexistent \
		"$bash" -c '. "$1/aport/APKBUILD" >/dev/null 2>&1; printf "%s\n" $source; echo ---; printf "%s\n" "$sha512sums"' \
		bash "$d" >"$work/tmp/src" 2>/dev/null || true
	sed '/^---$/,$d' "$work/tmp/src" | while read -r s; do
		[ -n "$s" ] || continue
		case $s in
		*::*) f=${s%%::*} u=${s#*::} ;;
		*://*) f=${s##*/} u=$s ;;
		*) [ -f "$d/aport/$s" ] || echo "sources.sh: $origin: no $s in the aport" >&2; continue ;;
		esac
		sum=$(sed '1,/^---$/d' "$work/tmp/src" | awk -v f="$f" '$2 == f { print $1; exit }')
		[ -n "$sum" ] || die "$origin: no sha512 for $f"
		fetch "https://distfiles.alpinelinux.org/distfiles/v$rel/$f" "$f" sha512 "$sum" 2>/dev/null ||
			fetch "$u" "$f" sha512 "$sum" || die "$origin: cannot fetch $f ($u)"
		cp "$dl/$f" "$d/distfiles/$f"
	done
done
[ -z "$missing" ] || die "no aport found for:$missing"

# 4. The license texts and the notes.
cp LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt "$stage/"
cat >"$stage/README" <<EOF
vmchamp $version: the source that the licenses of the programs embedded
in vmchamp's binary ask to come with it (the vm assets:
qemu-system-x86_64 with its firmware, virtiofsd, vhost-device-vsock;
the viewer bundle: vmchamp-gpuview).
THIRD-PARTY.md lists every program and library in them and its license;
LICENSE is vmchamp's own (GPLv3); THIRD-PARTY-GO.txt has the license
texts and NOTICE files of the Go modules linked into vmchamp. vmchamp's own source is the git tag
v$version of https://github.com/wubbl0rz/VmChamp.

In here:

VERSIONS              the bundle's record: pins, patches, every package
VERSIONS.viewer       the viewer bundle's record, the same
qemu/                 the QEMU release tarball and its signature: QEMU is
                      GPLv2, which asks for its complete source. It holds
                      roms/seabios (LGPL-3.0) and pc-bios/optionrom, the
                      source of the firmware in the bundle.
tools/qemu-static/    the build (GPLv2 section 3: the scripts to build):
                      build.sh, device lists, patches/ (ours, to QEMU and
                      vhost-device-vsock), QEMU's release key
tools/release/        Dockerfile: the build's stages and pins (qemu,
                      virtiofsd, vsock, pack; gpuview, viewer-pack);
                      third-party.sh writes each bundle's THIRD-PARTY.txt
glib/                 GLib's release tarball (LGPL-2.1-or-later), linked
                      statically into QEMU and vmchamp-gpuview; built by
                      the Dockerfile's qemu and gpuview stages (no
                      libmount, no NLS)
viewer/               LibVNCServer's source (GPLv2: the tag's archive, of
                      which only libvncclient is built), linked statically
                      into vmchamp-gpuview, on Linux and on macOS
tools/gpuview/        vmchamp-gpuview's source (GPLv3, vmchamp's own)
tools/viewer-static/  the viewer's build.sh and its record
tools/vmassets-darwin/ the macOS bundle's build.sh, record and patches
                      (to libkrun, Apache-2.0, and imago, MIT): it links
                      libvncclient (viewer/ above) into vmchamp-gpuview
                      and libusb (alpine/, its distfile is the libusb
                      release tarball it builds from) into vmchamp-usbd;
                      the rest of its source is vmchamp's (the git tag)
virtiofsd/            virtiofsd at $virtiofsd_tag, vendor/ = its crates:
                      virtiofsd itself is Apache-2.0 AND BSD-3-Clause, but
                      it links libseccomp and libcap-ng (LGPL) statically,
                      and LGPL-2.1 section 6 asks for what lets one relink
                      it with a changed library: here, its source and all
                      that builds it
alpine/v<release>/    the LGPL libraries from Alpine linked statically:
                      libusb into QEMU (and vmchamp-usbd on macOS),
                      libseccomp into QEMU
                      and virtiofsd, libcap-ng into virtiofsd. aport/ =
                      APKBUILD and patches, at the aports commit in
                      APORTS-COMMIT; distfiles/ = the upstream sources.

Not in here, as their licenses ask for no source with a binary (each is
public, at the version in VERSIONS and THIRD-PARTY.md):

- vhost-device-vsock (rust-vmm/vhost-device at $vsock_commit,
  Apache-2.0 OR BSD-3-Clause; our patches to it are in
  tools/qemu-static/patches) and its crates: permissive, and it links no
  LGPL or GPL library (only Rust's standard library and musl).
- The Rust crates beyond virtiofsd's (vendor/ above has those), the Rust
  standard library and the musl and libunwind Rust ships: MIT OR
  Apache-2.0, MIT, Apache-2.0 WITH LLVM-exception.
- musl (MIT), PCRE2 (BSD-3-Clause), zlib (Zlib), pixman (MIT), libffi
  (MIT), and for the GPU virglrenderer, libdrm and libepoxy (MIT),
  linked into QEMU: permissive.
- libgcc and libatomic (GCC): GPL-3.0-or-later WITH GCC-exception-3.1.
  The exception allows conveying a program built with an unmodified GCC
  and linked with these under the program's own terms.
- The viewer's other libraries (SDL3 (Zlib), and from Ubuntu libffi
  (MIT), PCRE2 (BSD-3-Clause), zlib (Zlib)): permissive; credited in
  THIRD-PARTY.md.

Building: tools/qemu-static/build.sh $arch (needs docker with buildx;
it builds the target qemu-static of tools/release/Dockerfile), and
tools/viewer-static/build.sh $arch (the target viewer-static). The
Dockerfile downloads qemu-$qemu_version.tar.xz by its sha256 (the file
in qemu/ here) and fetches virtiofsd and vhost-device itself; to build
virtiofsd offline from here instead: cargo build --offline --config
cargo-vendor.toml, with the RUSTFLAGS and LIBSECCOMP_*/LIBCAPNG_* of the
Dockerfile.
EOF

# 5. Pack reproducibly: sorted, no owners, one mtime. Threaded xz with a
# fixed block size gives the same bytes for any thread count (-T1 would
# switch to single-threaded mode, other bytes); XZ_DEFAULTS and XZ_OPT
# could change the bytes, so they are dropped.
tarball=$out/$name.tar.xz
echo "sources.sh: packing $tarball"
tar -C "$work/stage" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner \
	--mode='u+rwX,go+rX,go-w' --format=posix \
	--pax-option=exthdr.name=%d/PaxHeaders/%f,delete=atime,delete=ctime \
	-cf - "$name" | env -u XZ_DEFAULTS -u XZ_OPT xz -6 -T0 --block-size=16MiB -c >"$tarball.part"
mv "$tarball.part" "$tarball"
rm -rf "$work/stage" "$work/tmp" "$work"/APKINDEX-v*
ls -l "$tarball"
echo "sources.sh: $name.tar.xz is $(du -h "$tarball" | cut -f1)"
