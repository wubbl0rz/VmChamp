#!/bin/sh
# Builds the vm backend's bundle for macOS: vmchamp-krun (cmd/vmchamp-krun)
# with libkrun linked in, signed ad hoc with the entitlement
# com.apple.security.hypervisor, into out/<goarch>/ and
# out/vmassets-darwin-<goarch>.tar.xz. ../../build.sh embeds it
# (tools/vmassets.sh). It runs on a Mac with Apple Silicon only: docker has
# neither Apple's SDK nor codesign.
#
# Needs Xcode or its command line tools, go, and the Rust in RUST_VERSION
# below (cargo and rustc in PATH; with rustup: rustup toolchain install
# <version>, then RUSTUP_TOOLCHAIN=<version>). It downloads libkrun from
# GitHub and its crates from crates.io (the commit and Cargo.lock are the
# checksums) into ${XDG_CACHE_HOME:-~/.cache}/vmchamp-build/darwin-src.
#
# The result must match vmassets-darwin-<goarch>.versions and .sha256, else
# it fails into out/rejected-<goarch>/. VMASSETS_UPDATE=1 records the new
# result instead: after a change of a pin, of patches/, of cmd/vmchamp-krun
# or of internal/krun, or with another go, Xcode or SDK than recorded.
#
#   LIBKRUN_GIT   another repository to fetch the pinned commit from (a path)
set -eu
cd "$(dirname "$0")"

LIBKRUN_VERSION=1.19.8
LIBKRUN_COMMIT=c4d283c233bc0ae1993c289ec2a1b4da2242f1f8
RUST_VERSION=1.100.1
MACOS_MIN=14.0

die() {
	echo "vmassets-darwin: $*" >&2
	exit 1
}

goarch=${1:-arm64}
goarch=${goarch#darwin-}
[ "$goarch" = arm64 ] || die "no recipe for $goarch: vms need Apple Silicon"
[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || die "builds on a Mac with Apple Silicon only"
command -v cargo >/dev/null && command -v rustc >/dev/null || die "needs cargo and rustc $RUST_VERSION in PATH"
rust=$(rustc --version)
case $rust in "rustc $RUST_VERSION "*) ;; *) die "needs rustc $RUST_VERSION, this is $rust" ;; esac
clang=$(xcrun -f clang) || die "needs Xcode or its command line tools (xcode-select --install)"

name=vmassets-darwin-$goarch
root=$(cd ../.. && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/vmassets-darwin.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
sum() { shasum -a 256 | cut -d' ' -f1; }

# libkrun at the pinned commit; git checks the content against it.
dl=${XDG_CACHE_HOME:-$HOME/.cache}/vmchamp-build/darwin-src
src=$dl/libkrun
mkdir -p "$dl"
if [ "$(git -C "$src" rev-parse HEAD 2>/dev/null)" != "$LIBKRUN_COMMIT" ] || [ ! -d "$src/.git" ]; then
	rm -rf "$src"
	git init -q --template= "$src"
	git -C "$src" fetch -q --depth 1 "${LIBKRUN_GIT:-https://github.com/containers/libkrun.git}" "$LIBKRUN_COMMIT"
	git -C "$src" checkout -q FETCH_HEAD
	[ "$(git -C "$src" rev-parse HEAD)" = "$LIBKRUN_COMMIT" ] || die "libkrun: not $LIBKRUN_COMMIT"
fi
git -C "$src" reset -q --hard
git -C "$src" clean -qfdx
for p in "$root"/tools/vmassets-darwin/patches/*.patch; do
	git -C "$src" apply "$p" || die "$p does not apply"
done

# Without its default features: no guest init (vmchamp has its own), so no
# Linux cross compiler. Linked in, not a dylib: the hardened runtime below
# would refuse an ad hoc signed one. Paths are mapped away, so the result
# does not depend on where it is built.
export CARGO_HOME="${CARGO_HOME:-$dl/cargo}" MACOSX_DEPLOYMENT_TARGET=$MACOS_MIN ZERO_AR_DATE=1
LIBCLANG_PATH=$(dirname "$(dirname "$clang")")/lib
export LIBCLANG_PATH
(cd "$src" && CARGO_TARGET_DIR="$tmp/target" CARGO_PROFILE_RELEASE_STRIP=none \
	RUSTFLAGS="--remap-path-prefix=$src=/libkrun --remap-path-prefix=$CARGO_HOME=/cargo --remap-path-prefix=$tmp=/build" \
	cargo rustc --locked --release -p libkrun --lib --crate-type staticlib --no-default-features --features blk,net)
mkdir "$tmp/lib"
cp "$tmp/target/release/libkrun.a" "$tmp/lib/"

d=$tmp/$goarch
mkdir "$d"
(cd "$root" && CGO_ENABLED=1 GOFLAGS= \
	CGO_CFLAGS="-O2 -I$src/include -mmacosx-version-min=$MACOS_MIN" \
	CGO_LDFLAGS="-L$tmp/lib -mmacosx-version-min=$MACOS_MIN" \
	go build -trimpath -buildvcs=false -tags krun \
	-ldflags "-s -w -buildid= -X main.version=$LIBKRUN_VERSION" -o "$d/vmchamp-krun" ./cmd/vmchamp-krun)

# Hypervisor.framework asks for the entitlement; an ad hoc signature will
# do. The hardened runtime keeps foreign libraries out of a process that
# works on a guest's input (see main.go).
codesign --force --sign - --identifier vmchamp-krun --options runtime --timestamp=none \
	--entitlements entitlements.plist "$d/vmchamp-krun"
codesign --verify --strict "$d/vmchamp-krun"
"$d/vmchamp-krun" probe >/dev/null

# status reads the "libkrun <version>" line of VERSIONS without extracting
# the bundle; TestKrunRecorded compares the one of vmchamp-krun.
{
	echo "libkrun $LIBKRUN_VERSION commit:$LIBKRUN_COMMIT"
	echo "vmchamp-krun source sha256:$(./source-sum.sh)"
	echo "$rust"
	(cd "$root" && go version)
	"$clang" --version | head -1
	echo "macOS SDK $(xcrun --show-sdk-version), for macOS $MACOS_MIN and later"
	echo
	echo "# crates linked into vmchamp-krun"
	(cd "$src" && cargo tree --locked --offline -p libkrun --no-default-features --features blk,net \
		--target aarch64-apple-darwin -e normal --prefix none --no-dedupe -f '{p} {l}') |
		sed 's| (/[^)]*)||' | LC_ALL=C sort -u
} >"$d/VERSIONS"
(cd "$d" && shasum -a 256 VERSIONS vmchamp-krun >SHA256SUMS)
TZ=UTC find "$d" -exec touch -h -t 197001010000 {} +
(cd "$d" && tar --format ustar --uid 0 --gid 0 --uname '' --gname '' --no-xattrs --no-mac-metadata \
	--options xz:compression-level=9,xz:threads=1 -cJf "$tmp/$name.tar.xz" SHA256SUMS VERSIONS vmchamp-krun)
mkdir "$tmp/check"
tar -xf "$tmp/$name.tar.xz" -C "$tmp/check"
(cd "$tmp/check" && shasum -a 256 -c SHA256SUMS >/dev/null) || die "the packed bundle is broken"
echo "$(sum <"$tmp/$name.tar.xz")  $name.tar.xz" >"$tmp/$name.sha256"

mkdir -p out
rm -rf "out/$goarch" "out/$name.tar.xz" "out/rejected-$goarch"
reject() {
	mkdir -p "out/rejected-$goarch"
	cp -R "$d" "$tmp/$name.tar.xz" "$tmp/$name.sha256" "out/rejected-$goarch/"
}
if [ "${VMASSETS_UPDATE:-}" = 1 ]; then
	cp "$d/VERSIONS" "$name.versions"
	cp "$tmp/$name.sha256" "$name.sha256"
	echo "vmassets-darwin: recorded $name.versions and $name.sha256"
elif ! cmp -s "$d/VERSIONS" "$name.versions"; then
	reject
	diff -u "$name.versions" "$d/VERSIONS" >&2 || true
	die "the build's VERSIONS differ from $name.versions (above); VMASSETS_UPDATE=1 takes them. The result: out/rejected-$goarch/"
elif ! cmp -s "$tmp/$name.sha256" "$name.sha256"; then
	reject
	die "same VERSIONS, another bundle than $name.sha256: the build is not reproducible. The result: out/rejected-$goarch/"
fi
cp -R "$d" "out/$goarch"
cp "$tmp/$name.tar.xz" out/
cat "$name.sha256"
ls -l "out/$name.tar.xz"
