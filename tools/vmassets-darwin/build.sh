#!/bin/sh
# Builds the vm backend's bundle for macOS: vmchamp-krun (cmd/vmchamp-krun)
# with libkrun linked in, signed ad hoc with the entitlement
# com.apple.security.hypervisor, and the USB helper vmchamp-usbd
# (cmd/vmchamp-usbd) with libusb linked in, and the desktop window
# vmchamp-gpuview (tools/gpuview) with SDL3 and libvncclient linked in,
# into out/<goarch>/ and out/vmassets-darwin-<goarch>.tar.xz. ../../build.sh embeds it
# (tools/vmassets.sh). It runs on a Mac with Apple Silicon only: docker has
# neither Apple's SDK nor codesign.
#
# Needs Xcode or its command line tools, go, and the Rust in RUST_VERSION
# below (cargo and rustc in PATH; with rustup: rustup toolchain install
# <version>, then RUSTUP_TOOLCHAIN=<version>). It downloads libkrun from
# GitHub and its crates from crates.io (the commit and Cargo.lock are the
# checksums), and the tarballs of libusb, SDL3, LibVNCServer and cmake
# (their sums are pinned below) into ${XDG_CACHE_HOME:-~/.cache}/vmchamp-build/darwin-src.
# libkrun's imago (its qcow2 code) comes from its crates.io file (the sum
# below) with patches/imago/ applied, through [patch.crates-io].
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
LIBUSB_VERSION=1.0.30
LIBUSB_SHA256=fea36f34f9156400209595e300840767ab1a385ede1dc7ee893015aea9c6dbaf
SDL3_VERSION=3.4.22
SDL3_SHA256=60311d7eb782ba4db8dcf29c01c25e04071973a464a31dd96016dcdbe3ec9427
LIBVNC_VERSION=0.9.15
LIBVNC_SHA256=62352c7795e231dfce044beb96156065a05a05c974e5de9e023d688d8ff675d7
# Kitware's build: only for SDL3 and libvncclient, macOS has no cmake.
CMAKE_VERSION=4.5.1
CMAKE_SHA256=e1fb288543e4eb2a410e385ecebc64323bda51f0205782f2b094ccd5d572ca2d
IMAGO_VERSION=0.2.6
IMAGO_SHA256=806cbce8c1481e696ef9edf13e8cb41fea77557607146f60f9ceba809ba36238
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
	git -C "$src" fetch -q --depth 1 "${LIBKRUN_GIT:-https://github.com/libkrun/libkrun.git}" "$LIBKRUN_COMMIT"
	git -C "$src" checkout -q FETCH_HEAD
	[ "$(git -C "$src" rev-parse HEAD)" = "$LIBKRUN_COMMIT" ] || die "libkrun: not $LIBKRUN_COMMIT"
fi
git -C "$src" reset -q --hard
git -C "$src" clean -qfdx
for p in "$root"/tools/vmassets-darwin/patches/*.patch; do
	git -C "$src" apply "$p" || die "$p does not apply"
done

# imago with our patches, in place of the crates.io one. Its sum is the one
# Cargo.lock has; the lock drops source and checksum for a path crate. In
# libkrun's tree (excluded from its workspace): cargo hashes the path of a
# path crate outside it into the symbols, so the build would differ.
imcrate=$dl/imago-$IMAGO_VERSION.crate
if [ ! -f "$imcrate" ] || [ "$(sum <"$imcrate")" != "$IMAGO_SHA256" ]; then
	curl -fsSL -o "$imcrate.part" "https://static.crates.io/crates/imago/imago-$IMAGO_VERSION.crate"
	[ "$(sum <"$imcrate.part")" = "$IMAGO_SHA256" ] || die "imago: the crate is not $IMAGO_SHA256"
	mv "$imcrate.part" "$imcrate"
fi
grep -q "^checksum = \"$IMAGO_SHA256\"" "$src/Cargo.lock" || die "imago: libkrun's Cargo.lock has another imago than $IMAGO_VERSION"
imago=vendor/imago-$IMAGO_VERSION
mkdir -p "$src/vendor"
tar -xzf "$imcrate" -C "$src/vendor"
for p in "$root"/tools/vmassets-darwin/patches/imago/*.patch; do
	patch -s -p1 -d "$src/$imago" <"$p" || die "$p does not apply"
done
grep -q '^exclude = \["examples/gtk_display"\]$' "$src/Cargo.toml" || die "libkrun's Cargo.toml: no exclude line as expected"
sed -i '' "s|^exclude = \[\"examples/gtk_display\"\]$|exclude = [\"examples/gtk_display\", \"$imago\"]|" "$src/Cargo.toml"
printf '\n[patch.crates-io]\nimago = { path = "%s" }\n' "$imago" >>"$src/Cargo.toml"
awk '/^name = "imago"$/ { im = 1 } /^$/ { im = 0 } !(im && /^(source|checksum) = /)' \
	"$src/Cargo.lock" >"$tmp/Cargo.lock"
cp "$tmp/Cargo.lock" "$src/Cargo.lock"

# Without its default features: no guest init (vmchamp has its own), so no
# Linux cross compiler. Linked in, not a dylib: the hardened runtime below
# would refuse an ad hoc signed one. Paths are mapped away, so the result
# does not depend on where it is built.
export CARGO_HOME="${CARGO_HOME:-$dl/cargo}" MACOSX_DEPLOYMENT_TARGET=$MACOS_MIN ZERO_AR_DATE=1
LIBCLANG_PATH=$(dirname "$(dirname "$clang")")/lib
export LIBCLANG_PATH
(cd "$src" && CARGO_TARGET_DIR="$tmp/target" CARGO_PROFILE_RELEASE_STRIP=none \
	RUSTFLAGS="--remap-path-prefix=$src=/libkrun --remap-path-prefix=$CARGO_HOME=/cargo --remap-path-prefix=$tmp=/build" \
	cargo rustc --locked --release -p libkrun --lib --crate-type staticlib --no-default-features --features blk,net,gpu,input)
mkdir "$tmp/lib"
cp "$tmp/target/release/libkrun.a" "$tmp/lib/"
# The tests our patches bring for the gpu and input devices (a guest must
# not reach a panic there), for the shares (a guest's links lead nowhere) and
# for the display resize.
(cd "$src" && CARGO_TARGET_DIR="$tmp/target-test" \
	cargo test --locked -q -p krun-devices --no-default-features --features gpu,input --lib -- virtio::gpu virtio::input virtio::fs >&2 &&
	CARGO_TARGET_DIR="$tmp/target-test" \
	cargo test --locked -q -p libkrun --no-default-features --features blk,net,gpu,input --lib -- display_resize >&2)

# libusb for vmchamp-usbd, from its release tarball (the sum is checked).
# Linked in, not a dylib, for the same reason as libkrun; LGPL-2.1 allows it
# in vmchamp (GPL-3.0), whose source with this script rebuilds it.
usbtar=$dl/libusb-$LIBUSB_VERSION.tar.bz2
if [ ! -f "$usbtar" ] || [ "$(sum <"$usbtar")" != "$LIBUSB_SHA256" ]; then
	curl -fsSL -o "$usbtar.part" "https://github.com/libusb/libusb/releases/download/v$LIBUSB_VERSION/libusb-$LIBUSB_VERSION.tar.bz2"
	[ "$(sum <"$usbtar.part")" = "$LIBUSB_SHA256" ] || die "libusb: the tarball is not $LIBUSB_SHA256"
	mv "$usbtar.part" "$usbtar"
fi
tar -xjf "$usbtar" -C "$tmp"
(cd "$tmp/libusb-$LIBUSB_VERSION" &&
	# pipe2 is in the SDK, but only macOS 27 has it.
	ac_cv_func_pipe2=no CC="xcrun clang" CFLAGS="-O2 -mmacosx-version-min=$MACOS_MIN -ffile-prefix-map=$tmp=/build" \
		./configure -q --prefix="$tmp/libusb" --disable-shared --enable-static >/dev/null &&
	make -s -j4 >/dev/null && make -s install >/dev/null)

d=$tmp/$goarch
mkdir "$d"
(cd "$root" && CGO_ENABLED=1 GOFLAGS= \
	CGO_CFLAGS="-O2 -I$src/include -mmacosx-version-min=$MACOS_MIN" \
	CGO_LDFLAGS="-L$tmp/lib -mmacosx-version-min=$MACOS_MIN" \
	go build -trimpath -buildvcs=false -tags krun \
	-ldflags "-s -w -buildid= -X main.version=$LIBKRUN_VERSION" -o "$d/vmchamp-krun" ./cmd/vmchamp-krun)

(cd "$root" && CGO_ENABLED=1 GOFLAGS= \
	CGO_CFLAGS="-O2 -I$tmp/libusb/include/libusb-1.0 -mmacosx-version-min=$MACOS_MIN -ffile-prefix-map=$root=/vmchamp" \
	CGO_LDFLAGS="-L$tmp/libusb/lib -mmacosx-version-min=$MACOS_MIN" \
	go build -trimpath -buildvcs=false -tags usbd \
	-ldflags "-s -w -buildid= -X main.version=libusb-$LIBUSB_VERSION" -o "$d/vmchamp-usbd" ./cmd/vmchamp-usbd)
# The capture's own tests, with the libusb just built (no device needed).
(cd "$root" && CGO_ENABLED=1 GOFLAGS= \
	CGO_CFLAGS="-O2 -I$tmp/libusb/include/libusb-1.0 -mmacosx-version-min=$MACOS_MIN" \
	CGO_LDFLAGS="-L$tmp/libusb/lib -mmacosx-version-min=$MACOS_MIN" \
	go test -count=1 -tags usbd ./internal/usbd/libusb ./internal/usbd/iokit >&2)
# Root runs it: the hardened runtime, no entitlement.
codesign --force --sign - --identifier vmchamp-usbd --options runtime --timestamp=none "$d/vmchamp-usbd"
codesign --verify --strict "$d/vmchamp-usbd"

# Hypervisor.framework asks for the entitlement; an ad hoc signature will
# do. The hardened runtime keeps foreign libraries out of a process that
# works on a guest's input (see main.go).
codesign --force --sign - --identifier vmchamp-krun --options runtime --timestamp=none \
	--entitlements entitlements.plist "$d/vmchamp-krun"
codesign --verify --strict "$d/vmchamp-krun"
"$d/vmchamp-krun" probe >/dev/null

# vmchamp-gpuview (tools/gpuview): the window of a vm machine's display
# (vmchamp-krun's socket) and of VNC desktops. C on SDL3 (only video and
# events) and libvncclient (only zlib, the system's), both linked in from
# their release tarballs (the sums are checked); dynamic only against the
# system's frameworks and libraries. Paths are mapped away and archives
# have no dates (ZERO_AR_DATE above): the same bytes on every build.
fetch() { # URL FILE SHA256: FILE in $dl with that sum
	if [ ! -f "$dl/$2" ] || [ "$(sum <"$dl/$2")" != "$3" ]; then
		curl -fsSL -o "$dl/$2.part" "$1"
		[ "$(sum <"$dl/$2.part")" = "$3" ] || die "$2: the download is not $3"
		mv "$dl/$2.part" "$dl/$2"
	fi
}
fetch "https://github.com/Kitware/CMake/releases/download/v$CMAKE_VERSION/cmake-$CMAKE_VERSION-macos-universal.tar.gz" \
	"cmake-$CMAKE_VERSION-macos-universal.tar.gz" "$CMAKE_SHA256"
fetch "https://github.com/libsdl-org/SDL/releases/download/release-$SDL3_VERSION/SDL3-$SDL3_VERSION.tar.gz" \
	"SDL3-$SDL3_VERSION.tar.gz" "$SDL3_SHA256"
fetch "https://github.com/LibVNC/libvncserver/archive/refs/tags/LibVNCServer-$LIBVNC_VERSION.tar.gz" \
	"libvncserver-$LIBVNC_VERSION.tar.gz" "$LIBVNC_SHA256"
tar -xzf "$dl/cmake-$CMAKE_VERSION-macos-universal.tar.gz" -C "$tmp"
tar -xzf "$dl/SDL3-$SDL3_VERSION.tar.gz" -C "$tmp"
tar -xzf "$dl/libvncserver-$LIBVNC_VERSION.tar.gz" -C "$tmp"
# The viewer bundle's patches of libvncclient (upstream's fixes).
for p in "$root"/tools/viewer-static/patches/*.patch; do
	patch -s -p1 -d "$tmp/libvncserver-LibVNCServer-$LIBVNC_VERSION" <"$p" || die "$p does not apply"
done
cmake=$tmp/cmake-$CMAKE_VERSION-macos-universal/CMake.app/Contents/bin/cmake
cflags="-ffile-prefix-map=$tmp=/build -ffunction-sections -fdata-sections"
cmake_mac() { # SRC BUILD ARGS...
	s=$1 b=$2
	shift 2
	"$cmake" -S "$s" -B "$b" -G "Unix Makefiles" -DCMAKE_BUILD_TYPE=MinSizeRel -DCMAKE_C_COMPILER="$clang" \
		-DCMAKE_OSX_ARCHITECTURES=arm64 -DCMAKE_OSX_DEPLOYMENT_TARGET=$MACOS_MIN \
		-DCMAKE_C_FLAGS="$cflags" -DCMAKE_OBJC_FLAGS="$cflags" "$@" >"$b.log" 2>&1 ||
		{ cat "$b.log" >&2; die "cmake failed in $s"; }
}
cmake_mac "$tmp/SDL3-$SDL3_VERSION" "$tmp/sdl-build" -DCMAKE_INSTALL_PREFIX="$tmp/sdl" \
	-DSDL_SHARED=OFF -DSDL_STATIC=ON -DSDL_TESTS=OFF -DSDL_EXAMPLES=OFF -DSDL_AUDIO=OFF -DSDL_JOYSTICK=OFF \
	-DSDL_HAPTIC=OFF -DSDL_HIDAPI=OFF -DSDL_SENSOR=OFF -DSDL_CAMERA=OFF -DSDL_POWER=OFF -DSDL_GPU=OFF \
	-DSDL_RENDER=OFF -DSDL_VULKAN=OFF -DSDL_METAL=OFF -DSDL_DIALOG=OFF -DSDL_TRAY=OFF -DSDL_OFFSCREEN=OFF \
	-DSDL_DUMMYVIDEO=OFF -DSDL_OPENGL=ON -DSDL_OPENGLES=OFF
grep -q "Video drivers: *cocoa" "$tmp/sdl-build.log" || { cat "$tmp/sdl-build.log" >&2; die "SDL3 without Cocoa"; }
make -s -C "$tmp/sdl-build" -j4 install >/dev/null
# LibVNCServer's CMakeLists predates cmake 4's oldest policy.
cmake_mac "$tmp/libvncserver-LibVNCServer-$LIBVNC_VERSION" "$tmp/vnc-build" -DCMAKE_POLICY_VERSION_MINIMUM=3.5 \
	-DBUILD_SHARED_LIBS=OFF -DWITH_ZLIB=ON -DWITH_LZO=OFF -DWITH_JPEG=OFF -DWITH_PNG=OFF -DWITH_SDL=OFF \
	-DWITH_GTK=OFF -DWITH_LIBSSHTUNNEL=OFF -DWITH_THREADS=ON -DWITH_GNUTLS=OFF -DWITH_OPENSSL=OFF \
	-DWITH_SYSTEMD=OFF -DWITH_GCRYPT=OFF -DWITH_FFMPEG=OFF -DWITH_TIGHTVNC_FILETRANSFER=OFF \
	-DWITH_WEBSOCKETS=OFF -DWITH_SASL=OFF -DWITH_XCB=OFF -DWITH_EXAMPLES=OFF -DWITH_TESTS=OFF -DWITH_QT=OFF
make -s -C "$tmp/vnc-build" -j4 vncclient >/dev/null
mkdir -p "$tmp/vnc/include/rfb"
cp "$tmp/libvncserver-LibVNCServer-$LIBVNC_VERSION"/include/rfb/*.h "$tmp/vnc-build/include/rfb/rfbconfig.h" \
	"$tmp/vnc/include/rfb/"
# The frameworks SDL3 needs (sdl3.pc's Libs, without SDL3 itself) and the
# Objective-C runtime its Cocoa code calls.
sdl_libs="$(sed -n 's/^Libs: *//p' "$tmp/sdl/lib/pkgconfig/sdl3.pc" | sed 's/-L[^ ]*//; s/-lSDL3//') -lobjc"
(cd "$root/tools/gpuview" && xcrun clang -O2 -g0 -Wall -mmacosx-version-min=$MACOS_MIN \
	-ffile-prefix-map="$root"=/vmchamp -ffunction-sections -fdata-sections \
	-I"$tmp/sdl/include" -I"$tmp/vnc/include" -o "$d/vmchamp-gpuview" \
	gpuview.c gpuview_mac.m src_krun.c src_vnc.c keymap.c "$tmp/vnc-build/libvncclient.a" "$tmp/sdl/lib/libSDL3.a" \
	$sdl_libs -lz -Wl,-dead_strip -Wl,-S -Wl,-x)
links=$(otool -L "$d/vmchamp-gpuview" | sed 1d | awk '{print $1}' | grep -v -e '^/usr/lib/' -e '^/System/Library/' || true)
[ -z "$links" ] || die "vmchamp-gpuview links $links"
# A desktop program, no entitlement: the hardened runtime as the others.
codesign --force --sign - --identifier vmchamp-gpuview --options runtime --timestamp=none "$d/vmchamp-gpuview"
codesign --verify --strict "$d/vmchamp-gpuview"
"$d/vmchamp-gpuview" --help >/dev/null

# own_crate name: the folder of libkrun's own crate name, relative to $src.
own_crate() {
	(cd "$src" && grep -rlx --include=Cargo.toml "name = \"$1\"" src | head -1 | sed 's|/Cargo.toml$||')
}
# status reads the "libkrun <version>" line of VERSIONS without extracting
# the bundle; TestKrunRecorded compares the one of vmchamp-krun.
{
	echo "libkrun $LIBKRUN_VERSION commit:$LIBKRUN_COMMIT"
	echo "vmchamp-krun source sha256:$(./source-sum.sh)"
	echo "libusb $LIBUSB_VERSION sha256:$LIBUSB_SHA256"
	echo "imago $IMAGO_VERSION sha256:$IMAGO_SHA256 with patches/imago"
	echo "vmchamp-usbd source sha256:$(./source-sum.sh usbd)"
	echo "sdl3 $SDL3_VERSION sha256:$SDL3_SHA256"
	echo "libvncserver $LIBVNC_VERSION sha256:$LIBVNC_SHA256 with tools/viewer-static/patches"
	echo "cmake $CMAKE_VERSION sha256:$CMAKE_SHA256 (builds SDL3 and libvncclient)"
	echo "vmchamp-gpuview source sha256:$(./source-sum.sh gpuview)"
	echo "$rust"
	(cd "$root" && go version)
	"$clang" --version | head -1
	echo "macOS SDK $(xcrun --show-sdk-version), for macOS $MACOS_MIN and later"
	echo
	echo "# crates linked into vmchamp-krun"
	(cd "$src" && cargo tree --locked --offline -p libkrun --no-default-features --features blk,net,gpu,input \
		--target aarch64-apple-darwin -e normal --prefix none --no-dedupe -f '{p} {l}') |
		sed 's| (/[^)]*)||' | LC_ALL=C sort -u | while read -r crate ver lic; do
		# libkrun's own crates with a licence file only (krun-rutabaga-gfx,
		# BSD-3-Clause from crosvm): its path.
		[ -n "$lic" ] || lic="license-file $(own_crate "$crate")/LICENSE"
		echo "$crate $ver $lic"
	done
} >"$d/VERSIONS"
# The licence texts and NOTICE files of what is linked in, which
# Apache-2.0 and MIT ask to ship with the binary: each crate's own (from
# cargo's registry; libkrun's crates have libkrun's), Rust's and Go's.
{
	echo "Licences of what vmchamp-krun, vmchamp-usbd and vmchamp-gpuview link in (THIRD-PARTY.md, \"The bundle for macOS\")."
	printf '\n==== libusb %s (in vmchamp-usbd): COPYING, LGPL-2.1-or-later\n\n' "$LIBUSB_VERSION"
	echo "Source: https://github.com/libusb/libusb/releases/download/v$LIBUSB_VERSION/libusb-$LIBUSB_VERSION.tar.bz2"
	echo "(sha256 $LIBUSB_SHA256). vmchamp's source and tools/vmassets-darwin/build.sh"
	echo "rebuild vmchamp-usbd with it, or with a changed libusb."
	echo
	cat "$tmp/libusb-$LIBUSB_VERSION/COPYING"
	printf '\n==== SDL3 %s (in vmchamp-gpuview): LICENSE.txt, Zlib\n\n' "$SDL3_VERSION"
	echo "Source: https://github.com/libsdl-org/SDL/releases/download/release-$SDL3_VERSION/SDL3-$SDL3_VERSION.tar.gz"
	echo "(sha256 $SDL3_SHA256)."
	echo
	cat "$tmp/SDL3-$SDL3_VERSION/LICENSE.txt"
	printf '\n==== LibVNCServer %s (libvncclient, in vmchamp-gpuview): COPYING, GPL-2.0-or-later\n\n' "$LIBVNC_VERSION"
	echo "Source: https://github.com/LibVNC/libvncserver/archive/refs/tags/LibVNCServer-$LIBVNC_VERSION.tar.gz"
	echo "(sha256 $LIBVNC_SHA256). vmchamp's source and tools/vmassets-darwin/build.sh"
	echo "rebuild vmchamp-gpuview with it."
	echo
	cat "$tmp/libvncserver-LibVNCServer-$LIBVNC_VERSION/COPYING"
	(cd "$src" && cargo tree --locked --offline -p libkrun --no-default-features --features blk,net,gpu,input \
		--target aarch64-apple-darwin -e normal --prefix none --no-dedupe -f '{p}') |
		sed 's| (/[^)]*)||' | LC_ALL=C sort -u | while read -r crate ver _; do
		dir=$(ls -d "$CARGO_HOME"/registry/src/*/"$crate-${ver#v}" "$src/vendor/$crate-${ver#v}" 2>/dev/null | head -1)
		if [ -z "$dir" ]; then
			# One of libkrun's own crates: its own licence where it has
			# another than libkrun's (krun-rutabaga-gfx: BSD-3-Clause),
			# and libkrun's once.
			own=$src/$(own_crate "$crate")
			for f in $(cd "$own" && ls | grep -iE '^(licen[cs]e|copying|notice)' | LC_ALL=C sort); do
				[ -f "$own/$f" ] && ! cmp -s "$own/$f" "$src/LICENSE" || continue
				printf '\n==== %s %s: %s\n\n' "$crate" "$ver" "$f"
				cat "$own/$f"
			done
			[ -z "${libkrun_done:-}" ] || continue
			libkrun_done=1 dir=$src crate=libkrun ver=v$LIBKRUN_VERSION
		fi
		for f in $(cd "$dir" && ls | grep -iE '^(licen[cs]e|copying|notice|unlicense|copyright)' | LC_ALL=C sort); do
			[ -f "$dir/$f" ] || continue
			printf '\n==== %s %s: %s\n\n' "$crate" "$ver" "$f"
			cat "$dir/$f"
		done
	done
	for f in $(cd "$(rustc --print sysroot)/share/doc/rust/licenses" && ls | LC_ALL=C sort); do
		printf '\n==== Rust standard library: %s\n\n' "$f"
		cat "$(rustc --print sysroot)/share/doc/rust/licenses/$f"
	done
	printf '\n==== Go standard library: LICENSE\n\n'
	# Homebrew's Go keeps it beside GOROOT.
	goroot=$(go env GOROOT)
	cat "$goroot/LICENSE" 2>/dev/null || cat "$goroot/../LICENSE"
} >"$d/THIRD-PARTY.txt"
(cd "$d" && shasum -a 256 THIRD-PARTY.txt VERSIONS vmchamp-gpuview vmchamp-krun vmchamp-usbd >SHA256SUMS)
TZ=UTC find "$d" -exec touch -h -t 197001010000 {} +
(cd "$d" && tar --format ustar --uid 0 --gid 0 --uname '' --gname '' --no-xattrs --no-mac-metadata \
	--options xz:compression-level=9,xz:threads=1 -cJf "$tmp/$name.tar.xz" SHA256SUMS THIRD-PARTY.txt VERSIONS vmchamp-gpuview vmchamp-krun vmchamp-usbd)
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
