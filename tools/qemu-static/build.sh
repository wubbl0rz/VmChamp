#!/bin/sh
# Builds the vm backend's static qemu, ROMs, virtiofsd and
# vhost-device-vsock for goarch (default: the host's) into out/<goarch>/
# and out/vmassets-<goarch>.tar.xz: the target qemu-static of
# ../release/Dockerfile (its stages and pins; the release builds the same
# stages), with docker buildx. ../../build.sh usually downloads the
# bundle instead (VMASSETS_BUILD=1 builds); either way it must match the
# record here. See docs/qemu-static.md.
#
# The result must match vmassets-<goarch>.versions and .sha256 (the build
# is reproducible), else it fails into out/rejected-<goarch>/.
# VMASSETS_UPDATE=1 records the new result instead (after a pin or patch
# change). VMASSETS_BUILD_FLAGS go to docker buildx build (--no-cache to
# recheck reproducibility).
set -eu
cd "$(dirname "$0")"

goarch=${1:-$(go env GOARCH 2>/dev/null || uname -m)}
# name: the bundle's (vmassets-<name>.tar.xz, its record files); platform:
# the one it is built for. tcg-arm64 is the emulator bundle (experimental):
# qemu-system-aarch64 with TCG for an amd64 host (stage qemu-tcg).
target=qemu-static jobs=
case $goarch in
amd64 | x86_64) goarch=amd64 qarch=x86_64 fdt=--disable-fdt ;;
arm64 | aarch64) goarch=arm64 qarch=aarch64 fdt=--enable-fdt=internal ;;
tcg-arm64) goarch=amd64 qarch=aarch64 fdt=--enable-fdt=internal target=qemu-tcg-static jobs=${QEMU_JOBS:-} ;;
*) echo "qemu-static: no recipe for $goarch" >&2; exit 1 ;;
esac
name=$goarch
[ "$target" = qemu-static ] || name=tcg-arm64

docker buildx version >/dev/null 2>&1 || {
	echo "qemu-static: needs docker with buildx (docker buildx version)" >&2
	exit 1
}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/qemu-static.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# The context: only what the stages read, from the working tree (a pin
# or patch change is built before it is committed), third-party.sh and the
# licence texts (THIRD-PARTY.txt). The QEMU tarball and
# its signature are downloaded and checked in the Dockerfile.
(cd ../.. && tar -cf - tools/release/Dockerfile tools/release/third-party.sh \
	tools/qemu-static/qemu-release-key.asc tools/qemu-static/devices \
	tools/qemu-static/patches tools/qemu-static/licences) |
	docker buildx build ${VMASSETS_BUILD_FLAGS:-} --platform "linux/$goarch" \
		-f tools/release/Dockerfile --target "$target" \
		--build-arg QARCH=$qarch --build-arg QEMU_FDT=$fdt --build-arg GOARCH=$goarch --build-arg QEMU_JOBS=$jobs \
		--output "type=local,dest=$tmp" -

(cd "$tmp/$name" && sha256sum -c --quiet SHA256SUMS)
(cd "$tmp" && sha256sum "vmassets-$name.tar.xz") > "$tmp/vmassets-$name.sha256"

# Compare with what is recorded: the same VERSIONS must give the same
# bundle (the build is reproducible), other VERSIONS need VMASSETS_UPDATE=1.
mkdir -p out
rm -rf "out/$name" "out/vmassets-$name.tar.xz" "out/rejected-$name"
if [ "${VMASSETS_UPDATE:-}" = 1 ]; then
	cp "$tmp/$name/VERSIONS" "vmassets-$name.versions"
	cp "$tmp/vmassets-$name.sha256" "vmassets-$name.sha256"
	echo "qemu-static: recorded vmassets-$name.versions and vmassets-$name.sha256"
elif ! cmp -s "$tmp/$name/VERSIONS" "vmassets-$name.versions"; then
	cp -R "$tmp" "out/rejected-$name"
	diff -u "vmassets-$name.versions" "$tmp/$name/VERSIONS" >&2 || true
	echo "qemu-static: the build's VERSIONS differ from vmassets-$name.versions" \
		"(above); VMASSETS_UPDATE=1 takes them. The result: out/rejected-$name/" >&2
	exit 1
elif ! cmp -s "$tmp/vmassets-$name.sha256" "vmassets-$name.sha256"; then
	cp -R "$tmp" "out/rejected-$name"
	echo "qemu-static: same VERSIONS, another bundle than vmassets-$name.sha256:" \
		"the build is not reproducible. The result: out/rejected-$name/" >&2
	cat "$tmp/vmassets-$name.sha256" "vmassets-$name.sha256" >&2
	exit 1
fi
cp -R "$tmp/$name" "out/$name"
cp "$tmp/vmassets-$name.tar.xz" out/
cat "vmassets-$name.sha256"
ls -l "out/vmassets-$name.tar.xz"
