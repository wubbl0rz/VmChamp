#!/bin/sh
# Builds the viewer bundle for goarch (default: the host's):
# vmchamp-gpuview (tools/gpuview; dynamic only against glibc),
# into out/<goarch>/ and out/viewer-<goarch>.tar.xz: the target
# viewer-static of ../release/Dockerfile (its stages and pins; the release
# builds the same stages), with docker buildx. ../../build.sh usually
# downloads the bundle instead (VIEWER_BUILD=1 builds); either way it must
# match the record here. See docs/dev/viewer-static.md.
#
# The result must match viewer-<goarch>.versions and .sha256 (the build
# is reproducible), else it fails into out/rejected-<goarch>/.
# VIEWER_UPDATE=1 records the new result instead (after a pin change).
# VIEWER_BUILD_FLAGS go to docker buildx build (--no-cache to recheck
# reproducibility).
set -eu
cd "$(dirname "$0")"

goarch=${1:-$(go env GOARCH 2>/dev/null || uname -m)}
case $goarch in
amd64 | x86_64) goarch=amd64 ;;
arm64 | aarch64) goarch=arm64 ;;
*) echo "viewer-static: no recipe for $goarch" >&2; exit 1 ;;
esac

docker buildx version >/dev/null 2>&1 || {
	echo "viewer-static: needs docker with buildx (docker buildx version)" >&2
	exit 1
}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/viewer-static.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# The context: the Dockerfile (the tarballs are downloaded and checked
# in it), its third-party.sh (THIRD-PARTY.txt), the GPU viewer's source,
# libvncclient's patches and their test.
(cd ../.. && tar -cf - tools/release/Dockerfile tools/release/third-party.sh tools/gpuview \
	tools/viewer-static/patches tools/viewer-static/bounds_test.c) |
	docker buildx build ${VIEWER_BUILD_FLAGS:-} --platform "linux/$goarch" \
		-f tools/release/Dockerfile --target viewer-static \
		--build-arg GOARCH=$goarch --output "type=local,dest=$tmp" -

(cd "$tmp/$goarch" && sha256sum -c --quiet SHA256SUMS)
(cd "$tmp" && sha256sum "viewer-$goarch.tar.xz") > "$tmp/viewer-$goarch.sha256"

# Compare with what is recorded: the same VERSIONS must give the same
# bundle (the build is reproducible), other VERSIONS need VIEWER_UPDATE=1.
mkdir -p out
rm -rf "out/$goarch" "out/viewer-$goarch.tar.xz" "out/rejected-$goarch"
if [ "${VIEWER_UPDATE:-}" = 1 ]; then
	cp "$tmp/$goarch/VERSIONS" "viewer-$goarch.versions"
	cp "$tmp/viewer-$goarch.sha256" "viewer-$goarch.sha256"
	echo "viewer-static: recorded viewer-$goarch.versions and viewer-$goarch.sha256"
elif ! cmp -s "$tmp/$goarch/VERSIONS" "viewer-$goarch.versions"; then
	cp -R "$tmp" "out/rejected-$goarch"
	diff -u "viewer-$goarch.versions" "$tmp/$goarch/VERSIONS" >&2 || true
	echo "viewer-static: the build's VERSIONS differ from viewer-$goarch.versions" \
		"(above); VIEWER_UPDATE=1 takes them. The result: out/rejected-$goarch/" >&2
	exit 1
elif ! cmp -s "$tmp/viewer-$goarch.sha256" "viewer-$goarch.sha256"; then
	cp -R "$tmp" "out/rejected-$goarch"
	echo "viewer-static: same VERSIONS, another bundle than viewer-$goarch.sha256:" \
		"the build is not reproducible. The result: out/rejected-$goarch/" >&2
	cat "$tmp/viewer-$goarch.sha256" "viewer-$goarch.sha256" >&2
	exit 1
fi
cp -R "$tmp/$goarch" "out/$goarch"
cp "$tmp/viewer-$goarch.tar.xz" out/
cat "viewer-$goarch.sha256"
ls -l "out/viewer-$goarch.tar.xz"
