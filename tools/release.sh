#!/bin/sh
# Builds a vmchamp release of the tag at HEAD (v1.4.2) into
# build/release/v1.4.2/: vmchamp-linux-amd64 (with qemu and virtiofsd
# embedded; no arm64 release), vmassets-amd64.tar.xz (that bundle,
# which build.sh downloads; it must match the recorded
# tools/qemu-static/vmassets-amd64.sha256), SHA256SUMS of them and
# SHA256SUMS.minisig2, the signature with the release key
# (minisign 2, SLH-DSA; trusted comment "vmchamp 1.4.2"), which vmchamp
# self upgrade checks, and vmchamp-1.4.2-sources.tar.xz (tools/sources.sh:
# the source the GPL and LGPL of the programs embedded ask for, and no
# more; in SHA256SUMS too). The key is offline and has a password: run it on your
# own machine, never in CI. docs/dev/release.md has the steps.
#
#   VMCHAMP_RELEASE_SECKEY  the secret key (default: minisign 2's own,
#                           ~/.minisign/minisign2.key)
#
# tools/release.sh --sources-only <version> builds only the sources
# tarball, into build/release/v<version>/ (no tag, key or minisign needed).
set -eu
cd "$(dirname "$0")/.."

die() {
	echo "release.sh: $*" >&2
	exit 1
}

if [ "${1:-}" = --sources-only ]; then
	[ $# -eq 2 ] || die "usage: tools/release.sh --sources-only <version>"
	exec tools/sources.sh "$2"
fi
command -v minisign >/dev/null || die "no minisign: install minisign 2.0.0 or newer (https://github.com/jedisct1/minisign/releases)"
case $(minisign -v) in
"minisign "[2-9].*) ;;
*) die "$(minisign -v) cannot make SLH-DSA signatures: install minisign 2.0.0 or newer" ;;
esac
tag=$(git describe --tags --exact-match HEAD 2>/dev/null) || die "HEAD has no tag: git tag v1.2.3 first"
version=${tag#v}
# The version as vmchamp reads it (internal/version.Parse): x.y.z[-pre].
echo "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$' ||
	die "tag $tag is no version (v1.2.3, v1.3.0-rc.1)"
[ -z "$(git status --porcelain)" ] || die "the tree has changes: a release is of the tag alone"
# The public key compiled in: the release must verify with it.
pub=$(sed -n 's/^var releaseKey = "\(.*\)"$/\1/p' internal/upgrade/release.go)
[ -n "$pub" ] || die "no release key in internal/upgrade/release.go: a release without one cannot upgrade itself (docs/dev/release.md)"

out=build/release/$tag
rm -rf "$out"
mkdir -p "$out"
arch=amd64
bundle=internal/engine/vmassets/vmassets-$arch.tar.xz
if [ ! -f "$bundle" ]; then
	[ -f "tools/qemu-static/out/vmassets-$arch.tar.xz" ] || tools/qemu-static/build.sh "$arch"
	mkdir -p internal/engine/vmassets
	cp "tools/qemu-static/out/vmassets-$arch.tar.xz" "$bundle"
fi
# The bundle released is the one build.sh's download is checked against.
[ "$(sha256sum "$bundle" | cut -d' ' -f1)" = "$(cut -d' ' -f1 "tools/qemu-static/vmassets-$arch.sha256")" ] ||
	die "$bundle does not match tools/qemu-static/vmassets-$arch.sha256: remove it to build it anew"
cp "$bundle" "$out/vmassets-$arch.tar.xz"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -tags vmassets \
	-ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=$version" \
	-o "$out/vmchamp-linux-$arch" ./cmd/vmchamp
echo "built $out/vmchamp-linux-$arch"
# The sources of the bundle just embedded (its VERSIONS).
tools/sources.sh "$version" "$out"
(cd "$out" && sha256sum "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" "vmchamp-$version-sources.tar.xz" >SHA256SUMS)
# Asks for the key's password. minisign 2 writes SHA256SUMS.minisig2.
minisign -S -s "${VMCHAMP_RELEASE_SECKEY:-$HOME/.minisign/minisign2.key}" -m "$out/SHA256SUMS" -t "vmchamp $version"
[ -f "$out/SHA256SUMS.minisig2" ] || die "no $out/SHA256SUMS.minisig2: is ${VMCHAMP_RELEASE_SECKEY:-$HOME/.minisign/minisign2.key} an SLH-DSA (minisign 2) key?"
minisign -V -P "$pub" -m "$out/SHA256SUMS" -x "$out/SHA256SUMS.minisig2"
echo "release $tag in $out: upload these 5 files to the GitHub release $tag:"
for f in "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" SHA256SUMS SHA256SUMS.minisig2 "vmchamp-$version-sources.tar.xz"; do
	[ -f "$out/$f" ] || die "no $out/$f"
	echo "  $f ($(du -h "$out/$f" | cut -f1))"
done
