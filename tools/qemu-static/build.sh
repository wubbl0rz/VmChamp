#!/bin/sh
# Builds the vm backend's static qemu, ROMs, virtiofsd and
# vhost-device-vsock for goarch
# (default: the host's) into out/<goarch>/ and out/vmassets-<goarch>.tar.xz.
# The engine is $VMASSETS_ENGINE, else docker if it answers, else podman.
# ../../build.sh downloads the bundle from the GitHub release instead
# (tools/release.sh puts it there) and runs this only with
# VMASSETS_BUILD=1; either way the bundle is checked against the
# vmassets-<goarch>.sha256 recorded here.
#
# The build must give what vmassets-<goarch>.versions (the bundle's
# VERSIONS: pins, patches, every package) and vmassets-<goarch>.sha256
# record; else it fails and leaves its result in out/rejected-<goarch>/.
# VMASSETS_UPDATE=1 takes the new result and records it instead (after a
# pin or patch change, or new Alpine packages). VMASSETS_BUILD_FLAGS go to
# the engine's build (--no-cache: rebuild all, to check the build is
# reproducible).
set -eu
cd "$(dirname "$0")"

QEMU_VERSION=11.1.4
QEMU_SHA256=2ec793f6eb71425797906837e05f7539df2ba580810d5bcfcbb06f2dc9b07458
# The QEMU release key (Michael Roth's), in qemu-release-key.asc.
QEMU_KEY=CEACC9E15534EBABB82D3FA03353C9CEF108B584
VIRTIOFSD_TAG=v1.15.0
VIRTIOFSD_COMMIT=697f63cebc85d7fa06995599116e0e15b4591d7c
# rust-vmm/vhost-device main after v0.3.0 (v0.3.0 loses vsock after a
# reboot inside), plus patches/vhost-device-vsock-*.patch.
VSOCK_VERSION=main@ff9c679
VSOCK_COMMIT=ff9c67975d2b87d4e4ba7132a1ae36c4bb09b769

goarch=${1:-$(go env GOARCH 2>/dev/null || uname -m)}
case $goarch in
amd64 | x86_64) goarch=amd64 qarch=x86_64 fdt=--disable-fdt ;;
arm64 | aarch64) goarch=arm64 qarch=aarch64 fdt=--enable-fdt=internal ;;
*) echo "qemu-static: no recipe for $goarch" >&2; exit 1 ;;
esac

engine=${VMASSETS_ENGINE:-}
if [ -z "$engine" ]; then
	if command -v docker >/dev/null && docker info >/dev/null 2>&1; then
		engine=docker
	elif command -v podman >/dev/null; then
		engine=podman
	else
		echo "qemu-static: needs docker or podman (or VMASSETS_ENGINE)" >&2
		exit 1
	fi
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/qemu-static.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

mkdir -p dl
tarball=dl/qemu-$QEMU_VERSION.tar.xz
if ! echo "$QEMU_SHA256  $tarball" | sha256sum -c --status 2>/dev/null; then
	curl -fL --retry 3 -o "$tarball.part" "https://download.qemu.org/qemu-$QEMU_VERSION.tar.xz"
	echo "$QEMU_SHA256  $tarball.part" | sha256sum -c --status || {
		echo "qemu-static: $tarball: sha256 mismatch" >&2
		exit 1
	}
	mv "$tarball.part" "$tarball"
fi
# The signature vouches for the pinned sha256 (what counts when the pin
# changes); gpg is optional, the sha256 check is not.
[ -f "$tarball.sig" ] || curl -fL --retry 3 -o "$tarball.sig" "https://download.qemu.org/qemu-$QEMU_VERSION.tar.xz.sig"
if command -v gpg >/dev/null; then
	mkdir -m 700 "$tmp/gnupg"
	gpg --homedir "$tmp/gnupg" --batch --quiet --import qemu-release-key.asc 2>/dev/null
	gpg --homedir "$tmp/gnupg" --batch --status-fd 1 --verify "$tarball.sig" "$tarball" 2>/dev/null |
		grep -q "^\[GNUPG:\] VALIDSIG $QEMU_KEY " || {
		echo "qemu-static: $tarball: no good signature by $QEMU_KEY" >&2
		exit 1
	}
	echo "qemu-static: $tarball: good signature by $QEMU_KEY"
else
	echo "qemu-static: no gpg: $tarball's signature not checked (its sha256 is)" >&2
fi
$engine build ${VMASSETS_BUILD_FLAGS:-} --platform "linux/$goarch" \
	--build-arg QEMU_VERSION=$QEMU_VERSION --build-arg QEMU_SHA256=$QEMU_SHA256 \
	--build-arg VIRTIOFSD_TAG=$VIRTIOFSD_TAG --build-arg VIRTIOFSD_COMMIT=$VIRTIOFSD_COMMIT \
	--build-arg VSOCK_VERSION=$VSOCK_VERSION --build-arg VSOCK_COMMIT=$VSOCK_COMMIT \
	--build-arg QARCH=$qarch --build-arg QEMU_FDT=$fdt --build-arg GOARCH=$goarch \
	--output "type=local,dest=$tmp" .

(cd "$tmp/$goarch" && sha256sum -c --quiet SHA256SUMS)
(cd "$tmp" && sha256sum "vmassets-$goarch.tar.xz") > "$tmp/vmassets-$goarch.sha256"

# Compare with what is recorded: the same VERSIONS must give the same
# bundle (the build is reproducible), other VERSIONS need VMASSETS_UPDATE=1.
mkdir -p out
rm -rf "out/$goarch" "out/vmassets-$goarch.tar.xz" "out/rejected-$goarch"
rm -rf "$tmp/gnupg"
if [ "${VMASSETS_UPDATE:-}" = 1 ]; then
	cp "$tmp/$goarch/VERSIONS" "vmassets-$goarch.versions"
	cp "$tmp/vmassets-$goarch.sha256" "vmassets-$goarch.sha256"
	echo "qemu-static: recorded vmassets-$goarch.versions and vmassets-$goarch.sha256"
elif ! cmp -s "$tmp/$goarch/VERSIONS" "vmassets-$goarch.versions"; then
	cp -R "$tmp" "out/rejected-$goarch"
	diff -u "vmassets-$goarch.versions" "$tmp/$goarch/VERSIONS" >&2 || true
	echo "qemu-static: the build's VERSIONS differ from vmassets-$goarch.versions" \
		"(above); VMASSETS_UPDATE=1 takes them. The result: out/rejected-$goarch/" >&2
	exit 1
elif ! cmp -s "$tmp/vmassets-$goarch.sha256" "vmassets-$goarch.sha256"; then
	cp -R "$tmp" "out/rejected-$goarch"
	echo "qemu-static: same VERSIONS, another bundle than vmassets-$goarch.sha256:" \
		"the build is not reproducible. The result: out/rejected-$goarch/" >&2
	cat "$tmp/vmassets-$goarch.sha256" "vmassets-$goarch.sha256" >&2
	exit 1
fi
cp -R "$tmp/$goarch" "out/$goarch"
cp "$tmp/vmassets-$goarch.tar.xz" out/
cat "vmassets-$goarch.sha256"
ls -l "out/vmassets-$goarch.tar.xz"
