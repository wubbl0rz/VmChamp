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
case $goarch in
amd64 | x86_64) goarch=amd64 qarch=x86_64 fdt=--disable-fdt ;;
arm64 | aarch64) goarch=arm64 qarch=aarch64 fdt=--enable-fdt=internal ;;
*) echo "qemu-static: no recipe for $goarch" >&2; exit 1 ;;
esac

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
		-f tools/release/Dockerfile --target qemu-static \
		--build-arg QARCH=$qarch --build-arg QEMU_FDT=$fdt --build-arg GOARCH=$goarch \
		--output "type=local,dest=$tmp" -

(cd "$tmp/$goarch" && sha256sum -c --quiet SHA256SUMS)
(cd "$tmp" && sha256sum "vmassets-$goarch.tar.xz") > "$tmp/vmassets-$goarch.sha256"

# Compare with what is recorded: the same VERSIONS must give the same
# bundle (the build is reproducible), other VERSIONS need VMASSETS_UPDATE=1.
mkdir -p out
rm -rf "out/$goarch" "out/vmassets-$goarch.tar.xz" "out/rejected-$goarch"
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
