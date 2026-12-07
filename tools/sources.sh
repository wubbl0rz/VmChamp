#!/bin/sh
# Builds vmchamp-<version>-sources.tar.xz: the source that the licenses
# of the programs embedded in vmchamp ask a binary release to offer, and
# only that: QEMU (GPLv2, with SeaBIOS and its ROMs in its tarball) with
# our patches and build scripts, virtiofsd with its crates (it links the
# LGPL libseccomp and libcap-ng statically: LGPL-2.1 section 6 asks for
# what lets one relink it), and the LGPL libraries linked statically
# (glib, libintl of gettext, libseccomp, libcap-ng). Not in it: the
# permissive parts (musl, PCRE2, zlib, pixman, vhost-device-vsock and
# its crates, the Rust standard library) and GCC (libgcc, libatomic: GCC
# Runtime Library Exception); the README in the tarball says why.
# release.sh runs it; it also runs on its own:
#
#   tools/sources.sh <version> [outdir]    (default outdir: build/release/v<version>)
#   tools/sources.sh --check <version>     only checks what a run needs
#
# What goes in follows the VERSIONS of the bundle that is embedded
# (internal/engine/vmassets/vmassets-amd64.tar.xz, else the recorded
# tools/qemu-static/vmassets-amd64.versions); every download is checked
# against a pin (sha256, git commit, the sha512sums of the APKBUILD).
# The tarball is reproducible: the same VERSIONS give the same bytes.
#
#   VMCHAMP_SOURCES_WORK  work and download folder (default build/sources;
#                         downloads and the crates are kept for the next run)
#   VMASSETS_ENGINE       docker or podman, for cargo vendor (default: as
#                         tools/qemu-static/build.sh picks it)
set -eu
cd "$(dirname "$0")/.."
root=$(pwd)

die() {
	echo "sources.sh: $*" >&2
	exit 1
}

# --check: only what a run needs (tools, docker or podman, THIRD-PARTY.md
# up to date, the hosts it downloads from answering), all problems at
# once, git-style on stdout; nothing is downloaded or written.
check=
if [ "${1:-}" = --check ]; then
	check=1
	shift
fi
errs=
# problem <message> <fix>: fatal, but noted and gone on with in --check.
problem() {
	[ -n "$check" ] || die "$1 ($2)"
	errs="${errs}error: $1
  $2
"
}

[ $# -ge 1 ] || die "usage: tools/sources.sh [--check] <version> [outdir]"
version=$1
out=${2:-build/release/v$version}
arch=amd64
qs=tools/qemu-static
work=${VMCHAMP_SOURCES_WORK:-build/sources}
case $work in /*) ;; *) work=$root/$work ;; esac
case $out in /*) ;; *) out=$root/$out ;; esac
for t in bash curl git tar xz sha256sum sha512sum timeout; do
	command -v $t >/dev/null || problem "no $t" "install $t"
done
bash=$(command -v bash || echo bash)
[ -f LICENSE ] || problem "no LICENSE" "restore it: git checkout LICENSE"
[ -f THIRD-PARTY.md ] || problem "no THIRD-PARTY.md" "restore it: git checkout THIRD-PARTY.md"

engine=${VMASSETS_ENGINE:-}
if [ -z "$engine" ]; then
	if command -v docker >/dev/null && docker info >/dev/null 2>&1; then
		engine=docker
	elif command -v podman >/dev/null; then
		engine=podman
	else
		problem "no docker or podman for cargo vendor (tools/sources.sh)" \
			"install one, start docker, or set VMASSETS_ENGINE"
	fi
fi

dl=$work/dl
name=vmchamp-$version-sources
stage=$work/stage/$name

# The VERSIONS of what is embedded: the bundle's, when it is the
# recorded one (tools/vmassets.sh puts it there), else the record (the
# same text: tools/qemu-static/build.sh checks that).
versions=$qs/vmassets-$arch.versions
bundle=internal/engine/vmassets/vmassets-$arch.tar.xz
if [ -z "$check" ] && [ -f "$bundle" ] &&
	[ "$(sha256sum "$bundle" | cut -d' ' -f1)" = "$(cut -d' ' -f1 "$qs/vmassets-$arch.sha256")" ]; then
	mkdir -p "$work"
	tar -xOJf "$bundle" VERSIONS >"$work/VERSIONS"
	versions=$work/VERSIONS
fi
[ -f "$versions" ] || die "no $versions"
field() { # field <first word> <n>: the n-th word of that VERSIONS line
	awk -v k="$1" -v n="$2" '$1 == k { print $n; exit }' "$versions"
}
qemu_version=$(field qemu 2)
qemu_sha256=$(field qemu 3 | sed 's/^sha256://')
virtiofsd_tag=$(field virtiofsd 2)
virtiofsd_commit=$(field virtiofsd 3 | sed 's/^commit://')
vsock_commit=$(field vhost-device-vsock 3 | sed 's/^commit://')
rust_image=$(awk '$1 == "image" && $2 ~ /^rust:/ { print $2; exit }' "$versions")
for v in qemu_version qemu_sha256 virtiofsd_tag virtiofsd_commit vsock_commit rust_image; do
	eval "[ -n \"\$$v\" ]" || die "VERSIONS has no $v"
done

# The LGPL libraries linked statically into the binaries: their aport
# (APKBUILD, patches) at the aports commit that built the version in
# VERSIONS, and their distfiles. <origin>:<a package of it in VERSIONS>:<stage>
# (stage: the "# ..." section of VERSIONS: apk = qemu, virtiofsd).
# alpine_named: linked too, but permissive (or GCC's, with its runtime
# library exception): not shipped, only checked to be in THIRD-PARTY.md.
# The build installs libffi and util-linux too; QEMU links neither (no
# gobject, and no gio, which would pull in libmount and libblkid).
alpine_pkgs="glib:glib-static:apk gettext:gettext-static:apk
libseccomp:libseccomp-static:apk
libseccomp:libseccomp-static:virtiofsd libcap-ng:libcap-ng-static:virtiofsd"
alpine_named="musl:musl-dev:apk pcre2:pcre2-static:apk zlib:zlib-static:apk
pixman:pixman-static:apk gcc:libgcc-static:apk"
section() { # section <stage>: the lines of that VERSIONS section
	awk -v s="$1" '/^# / { w = $2; sub(/,$/, "", w); on = (w == s) } on && !/^#/' "$versions"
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
for v in "$qemu_version" "$virtiofsd_tag" "$vsock_commit" "Rust $(awk '$1 == "rustc" { print $2; exit }' "$versions")"; do
	grep -qF "$v" THIRD-PARTY.md 2>/dev/null || stale="$stale $v"
done
for spec in $alpine_named $alpine_pkgs; do
	pkg_version "$spec"
done
[ -z "$stale" ] || problem "THIRD-PARTY.md does not name:$stale" "update THIRD-PARTY.md to $versions"

if [ -n "$check" ]; then
	# Every host a run downloads from answers (any HTTP status will do);
	# the Rust image comes through the engine.
	down=
	for h in download.qemu.org gitlab.com gitlab.alpinelinux.org dl-cdn.alpinelinux.org \
		distfiles.alpinelinux.org index.crates.io static.crates.io; do
		code=$(curl -s -o /dev/null -I --connect-timeout 10 --max-time 20 -w '%{http_code}' "https://$h/" 2>/dev/null) || true
		[ "${code:-000}" != 000 ] || down="$down $h"
	done
	[ -z "$down" ] || problem "no answer from:$down (tools/sources.sh downloads from them)" \
		"check the network (a filtered machine: allow these hosts)"
	if [ -n "$errs" ]; then
		printf '%s' "$errs"
		exit 1
	fi
	echo "qemu $qemu_version, virtiofsd $virtiofsd_tag, $engine for cargo vendor, its hosts answer"
	exit 0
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
git ls-files -co --exclude-standard "$qs" | while read -r f; do
	mkdir -p "$stage/$(dirname "$f")"
	cp -p "$f" "$stage/$f"
done
# The patches shipped are the patches built in.
awk '$1 == "patch" { print $3 "  " $2 }' "$versions" | sed 's/^sha256://' |
	(cd "$qs/patches" && sha256sum -c --quiet) || die "$qs/patches differ from the patches in VERSIONS"
cp "$versions" "$stage/VERSIONS"

# cargo_vendor <dir>: cargo vendor (Cargo.lock as is) into <dir>/vendor,
# in the image the bundle's Rust programs were built in (at most 15 min;
# the crates downloaded stay in $work/cargo for the next run).
cargo_vendor() {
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
# built that package version. Alpine's APKINDEX records it (c:) for the
# versions in the repository; for one that is no longer there, the
# GitLab API: the oldest commit of the newest run of commits whose
# APKBUILD has that version (the one that bumped it; at most 200 commits).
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
cp LICENSE THIRD-PARTY.md "$stage/"
cat >"$stage/README" <<EOF
vmchamp $version: the source that the licenses of the programs embedded
in vmchamp's binary ask to come with it (the vm assets:
qemu-system-x86_64 with its firmware, virtiofsd, vhost-device-vsock).
THIRD-PARTY.md lists every program and library in them and its license;
LICENSE is vmchamp's own (GPLv3). vmchamp's own source is the git tag
v$version of https://github.com/wubbl0rz/VmChamp.

In here:

VERSIONS              the bundle's record: pins, patches, every package
qemu/                 the QEMU release tarball and its signature: QEMU is
                      GPLv2, which asks for its complete source. It holds
                      roms/seabios (LGPL-3.0) and pc-bios/optionrom, the
                      source of the firmware in the bundle.
tools/qemu-static/    the build (GPLv2 section 3: the scripts to build):
                      Dockerfile, build.sh, device lists, patches/ (ours,
                      to QEMU and vhost-device-vsock)
virtiofsd/            virtiofsd at $virtiofsd_tag, vendor/ = its crates:
                      virtiofsd itself is Apache-2.0 AND BSD-3-Clause, but
                      it links libseccomp and libcap-ng (LGPL) statically,
                      and LGPL-2.1 section 6 asks for what lets one relink
                      it with a changed library: here, its source and all
                      that builds it
alpine/v<release>/    the LGPL libraries linked statically: GLib and
                      libintl (gettext) into QEMU, libseccomp into QEMU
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
- musl (MIT), PCRE2 (BSD-3-Clause), zlib (Zlib), pixman (MIT), linked
  into QEMU: permissive.
- libgcc and libatomic (GCC): GPL-3.0-or-later WITH GCC-exception-3.1.
  The exception allows conveying a program built with an unmodified GCC
  and linked with these under the program's own terms.
- libffi and util-linux: the build installs them, but QEMU links neither
  (no gobject, no gio).

Building: tools/qemu-static/build.sh $arch (needs docker or podman), with
qemu/qemu-$qemu_version.tar.xz copied to tools/qemu-static/dl/. It
fetches virtiofsd and vhost-device itself; to build virtiofsd offline
from here instead: cargo build --offline --config cargo-vendor.toml, with
the RUSTFLAGS and LIBSECCOMP_*/LIBCAPNG_* of the Dockerfile.
EOF

# 5. Pack: sorted, no owners, one mtime. xz in threaded mode with a fixed
# block size: its output does not depend on the number of threads (-T0:
# all cores; -T1 would be the single-threaded mode, other bytes), and it
# is about 4 times faster than -T1 on 15 cores. XZ_DEFAULTS and XZ_OPT
# are dropped: they could change the bytes.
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
