# Third-party software in vmchamp

vmchamp's own code is licensed under the GNU General Public License,
version 3 only (GPL-3.0-only, `LICENSE`). The Go modules linked into it and the data
embedded in it are at the end of this file.

The vmchamp binary for linux/amd64 also carries a bundle of separate
programs, `vmassets-amd64.tar.xz`, as data. vmchamp unpacks it to disk
and runs these programs as their own processes; it talks to them through
command-line arguments and sockets (QMP, vhost-user). They are not linked
with vmchamp, and each keeps its own license: putting them next to
vmchamp is mere aggregation (GPLv2 section 2, GPLv3 section 5). Their
exact versions, patches and every package of the build are in the
bundle's `VERSIONS` (`tools/qemu-static/vmassets-amd64.versions`).

A second bundle, `viewer-amd64.tar.xz`, carries vmchamp's own viewer
`vmchamp-gpuview` for `start --desktop`, the same way: unpacked to disk and run
as its own process with command-line arguments, not linked with
vmchamp. Its record is `tools/viewer-static/viewer-amd64.versions`.

A third bundle, `vmassets-tcg-arm64.tar.xz`, carries the arm64 emulator
for arm64 vm machines (setting `arch`, experimental): QEMU's
`qemu-system-aarch64` and `qemu-aarch64`, the same way (unpacked to disk,
run as their own processes). They are built from the same QEMU and GLib
tarballs, with the same patches and Alpine packages, as
`vmassets-amd64.tar.xz`, so the sources below cover them too;
`tools/sources.sh --check` fails when they differ. Its record is
`tools/qemu-static/vmassets-tcg-arm64.versions`, and it is a release
asset as well. For these machines the binary also embeds a linux/arm64
build of vmchamp itself (vmchamp's own source).

## Where the source is

Each release on https://github.com/wubbl0rz/VmChamp/releases has, next to
the binary, `vmchamp-<version>-sources.tar.xz` with the source the
copyleft licenses below ask for: the QEMU release tarball (GPL; it holds
SeaBIOS and the option ROM sources), our patches and the build scripts;
GLib's release tarball (LGPL; we build it ourselves); the Alpine
sources (aport and distfiles) of the other LGPL libraries linked
statically (libseccomp, libusb, libcap-ng); and virtiofsd with its
vendored crates, since it links libseccomp and libcap-ng statically and
the LGPL asks for what lets one relink it. It leaves out the parts under
permissive licenses (vhost-device-vsock and its crates, the Rust
standard library, musl, PCRE2, zlib, pixman, libffi, virglrenderer,
libdrm, libepoxy), whose licenses ask for no
source with a binary, and GCC: libgcc is covered by the GCC Runtime
Library Exception. All of these are public at the versions in
`VERSIONS`. `tools/sources.sh` builds the tarball; its `README` lists
what is in it and why; `tools/qemu-static/` is how the binaries are
built. The bundle itself is a release asset too,
`vmassets-amd64.tar.xz` (in the signed `SHA256SUMS`); `build.sh`
(`tools/vmassets.sh`) downloads it, or cuts it out of a release's
binary, and checks it against the recorded
`tools/qemu-static/vmassets-amd64.sha256`, or builds it with
`VMASSETS_BUILD=1 ./build.sh`.

For the viewer the sources tarball holds LibVNCServer's source (GPL,
its libvncclient linked in), GLib's (the same tarball as QEMU's), the
viewer's own source (`tools/gpuview/`) and its build
(`tools/viewer-static/`, the Dockerfile's gpuview stage). The viewer's
other libraries are under permissive licenses (below) and ask for no
source. The bundle is a release asset too, `viewer-amd64.tar.xz`,
checked against `tools/viewer-static/viewer-amd64.sha256`.

The macOS bundle's copyleft parts, libvncclient and libusb, are built
from the same source files as these, and the tarball has its build
(`tools/vmassets-darwin/`); see "The bundle for macOS" below.

## The licence texts in the bundles

Each bundle has a `THIRD-PARTY.txt` with the licence texts of what its
programs are made of; `tools/release/third-party.sh` writes it in the
build (`tools/release/Dockerfile`, stages qemu, virtiofsd, vsock and
pack; gpuview and viewer-pack) from the sources and packages the build
uses: the release tarballs (QEMU's with SeaBIOS', GLib's, virglrenderer's,
libdrm's source comments, libepoxy's, SDL3's with the copyrights of its
Wayland protocols, LibVNCServer's), each crate of virtiofsd and
vhost-device-vsock from cargo's registry, the Rust standard library's,
and Ubuntu's copyright files of the viewer's libffi, PCRE2, zlib and
libwayland. Alpine's binary packages carry no licence texts: those of
musl, PCRE2, zlib, libffi, pixman, libseccomp, libusb and libcap-ng are
in `tools/qemu-static/licences/`, from the release tarballs Alpine builds
them from (`tools/qemu-static/licences.sh` refreshes them; the build
fails while their version is not the one linked). The pack stages fail
when a part's text is missing, and the release's build stages
(`third-party.sh check-bundle`) when a bundle it embeds has none.

## The programs in the bundle

| Program | Version | License | Upstream |
|---|---|---|---|
| QEMU (`qemu-system-x86_64`), patched | 11.1.4 | GPL-2.0-only (parts GPL-2.0-or-later, LGPL, BSD, MIT) | https://www.qemu.org, https://download.qemu.org/qemu-11.1.4.tar.xz |
| SeaBIOS (`bios-256k.bin`, the build QEMU ships; source in QEMU's tarball, `roms/seabios`) | 1.17.0 | LGPL-3.0-only | https://www.seabios.org |
| QEMU option ROM `linuxboot_dma.bin` (source in QEMU's tarball, `pc-bios/optionrom`) | from QEMU 11.1.4 | GPL-2.0-or-later | https://www.qemu.org |
| virtiofsd | v1.15.0 (commit 697f63cebc85d7fa06995599116e0e15b4591d7c) | Apache-2.0 AND BSD-3-Clause | https://gitlab.com/virtio-fs/virtiofsd |
| vhost-device-vsock (rust-vmm/vhost-device), patched | main at ff9c67975d2b87d4e4ba7132a1ae36c4bb09b769 | Apache-2.0 OR BSD-3-Clause | https://github.com/rust-vmm/vhost-device |
| The Rust crates virtiofsd and vhost-device-vsock are built with (`Cargo.lock`; virtiofsd's in `vendor/` in the sources tarball) | as locked | each crate's own (MIT, Apache-2.0, BSD-3-Clause and similar) | https://crates.io |
| The Rust standard library, and the musl and libunwind Rust ships for its musl target, in virtiofsd and vhost-device-vsock | Rust 1.100.1 | MIT OR Apache-2.0; musl MIT; libunwind Apache-2.0 WITH LLVM-exception | https://www.rust-lang.org |

Our patches (`tools/qemu-static/patches/`) are under the license of the
files they change, not vmchamp's GPLv3: the QEMU patches under
GPL-2.0-or-later (the parts in `ui/dbus*.c` under those files' MIT
license), the virglrenderer patches under MIT, the vhost-device-vsock
patches under Apache-2.0 OR BSD-3-Clause. libvncclient's
(`tools/viewer-static/patches/`) is upstream's own, GPL-2.0-or-later.

## Libraries linked statically into QEMU, virtiofsd and vhost-device-vsock

GLib, and on amd64 virglrenderer, libdrm and libepoxy (for the GPU), are
built from their release sources, pinned by sha256 (virglrenderer by
the tag's commit) in `tools/release/Dockerfile`: GLib without libmount
and NLS, libdrm with only its amdgpu part, libepoxy without EGL and GLX,
virglrenderer with only the amdgpu DRM native context (no Venus, no
video, no EGL/GLX/GBM).

| Library | Version | Linked into | License |
|---|---|---|---|
| GLib (with GIO and GObject) | GLib 2.90.3 | qemu | LGPL-2.1-or-later |
| virglrenderer (amd64), patched | virglrenderer 1.3.0 (commit ca50e008863837e094747a69974dde3ae148aeaa) | qemu | MIT |
| libdrm, libdrm_amdgpu (amd64) | libdrm 2.4.134 | qemu | MIT |
| libepoxy (amd64; virglrenderer needs it, nothing calls into GL) | libepoxy 1.5.10 | qemu | MIT |

The rest are from Alpine Linux (https://alpinelinux.org); the sources
are the aports at the commit that built that version
(https://gitlab.alpinelinux.org/alpine/aports) plus the upstream
distfiles.

| Library | Alpine package | Linked into | License |
|---|---|---|---|
| musl | musl 1.2.6-r9 (3.25) | qemu | MIT |
| PCRE2 | pcre2 10.49-r0 (3.25) | qemu | BSD-3-Clause |
| zlib | zlib 1.4-r0 (3.25) | qemu | Zlib |
| libffi (for GObject) | libffi 3.8.3-r0 (3.25) | qemu | MIT |
| pixman | pixman 0.46.4-r0 (3.25) | qemu | MIT |
| libseccomp | libseccomp 2.6.2-r0 (3.25 and 3.24) | qemu, virtiofsd | LGPL-2.1-only |
| libusb | libusb 1.0.30-r0 (3.25) | qemu | LGPL-2.1-or-later |
| libgcc (GCC) | gcc 15.2.0-r9 (3.25) | qemu | GPL-3.0-or-later WITH GCC-exception-3.1 |
| libcap-ng | libcap-ng 0.8.5-r2 (3.24) | virtiofsd | LGPL-2.1-or-later |

The versions are those of the current bundle; `VERSIONS` in the bundle
and in each sources tarball is the record for that release.
The LGPL libraries are linked statically: the sources tarball holds what
is needed to relink them (their source, and the source and build of
QEMU and virtiofsd).

## The viewer bundle

`vmchamp-gpuview` (vmchamp's own viewer of machine desktops, QEMU's
D-Bus display and VNC, `tools/gpuview`, GPL-3.0-only like vmchamp)
links these statically, built from their
release tarballs (pinned by sha256 in `tools/release/Dockerfile`), and
only glibc dynamically; SDL3 loads the host's Wayland, X11, libdecor and
EGL/GL libraries at run time (none of them is shipped):

| Library | Version | License |
|---|---|---|
| SDL3 (video and events only) | SDL 3.4.22 | Zlib |
| GLib (GLib, GObject, GIO) | GLib 2.90.3 | LGPL-2.1-or-later |
| libvncclient (VNC; only zlib: no TLS, JPEG, LZO or SASL), patched | LibVNCServer 0.9.15 | GPL-2.0-or-later |
| libffi, PCRE2, zlib (GLib's, Ubuntu 22.04 packages) | see VERSIONS | MIT, BSD-3-Clause, Zlib |

On Wayland it draws through the host's `libwayland-client`, the one SDL3
loaded (looked up with dlsym, not linked); it is compiled against
libwayland's `wayland-util.h` (MIT, Ubuntu's libwayland-dev, see
VERSIONS).

GLib's and LibVNCServer's source are in the sources tarball (`glib/`,
`viewer/`), with what is needed to relink. It carries a key code
table generated with keycodemapdb (from QEMU 11.1.4's
`subprojects/keycodemapdb`, https://gitlab.com/keycodemap/keycodemapdb):
GPL-2.0-or-later or BSD-3-Clause, used under GPL-2.0-or-later (as part
of the GPL-3.0-only `vmchamp-gpuview`).

## The bundle for macOS

vmchamp for macOS (`vmchamp-darwin-arm64`) carries
`vmassets-darwin-arm64.tar.xz` instead of the bundles above, with three
programs: `vmchamp-krun`, the USB helper `vmchamp-usbd` and the desktop
window `vmchamp-gpuview`. Their own source is vmchamp's
(`cmd/vmchamp-krun`, `cmd/vmchamp-usbd`, `cmd/vmchamp-gpuview`, GPLv3);
libkrun, libusb, SDL3, libvncclient, the Go standard library and
golang.org/x/sys (BSD-3-Clause, the same licence text as Go's; in
`vmchamp-krun` and `vmchamp-usbd`, at the version in `go.mod`) are
linked into them. `vmchamp-gpuview` carries the same keycodemapdb key
table as on Linux (above). Releases ship the bundle as an asset too.
`tools/vmassets-darwin/build.sh` builds it; every crate with its licence
is in the bundle's `VERSIONS`
(`tools/vmassets-darwin/vmassets-darwin-arm64.versions`).

| Part | Version | License | Upstream |
|---|---|---|---|
| libkrun, patched, without its guest init and without libkrunfw | v1.19.8 (commit c4d283c233bc0ae1993c289ec2a1b4da2242f1f8) | Apache-2.0 | https://github.com/libkrun/libkrun |
| The Rust crates it is built with (`Cargo.lock`) | as locked | each crate's own (MIT, Apache-2.0, BSD, ISC, Zlib, Unicode-3.0) | https://crates.io |
| The Rust standard library | Rust 1.100.1 | MIT OR Apache-2.0 | https://www.rust-lang.org |
| krun-rutabaga-gfx (libkrun's copy of crosvm's rutabaga_gfx), in libkrun | v1.19.8 | BSD-3-Clause | https://github.com/libkrun/libkrun |
| imago (libkrun's qcow2 code), patched, in libkrun | 0.2.6 (sha256 806cbce8c1481e696ef9edf13e8cb41fea77557607146f60f9ceba809ba36238) | MIT | https://crates.io/crates/imago |
| libusb, in `vmchamp-usbd` | 1.0.30 (sha256 fea36f34f9156400209595e300840767ab1a385ede1dc7ee893015aea9c6dbaf) | LGPL-2.1-or-later | https://github.com/libusb/libusb |
| SDL3, in `vmchamp-gpuview` | 3.4.22 (sha256 60311d7eb782ba4db8dcf29c01c25e04071973a464a31dd96016dcdbe3ec9427) | Zlib | https://github.com/libsdl-org/SDL |
| libvncclient of LibVNCServer, in `vmchamp-gpuview` | 0.9.15 (sha256 62352c7795e231dfce044beb96156065a05a05c974e5de9e023d688d8ff675d7) | GPL-2.0-or-later | https://github.com/LibVNC/libvncserver |

Our patches (`tools/vmassets-darwin/patches/`) are under the license of
the files they change: Apache-2.0 for libkrun's, MIT for imago's
(`patches/imago/`).

All of these are compatible with the GPLv3. libusb (LGPL-2.1) is linked
statically into a GPLv3 program whose whole source, with the build script
that relinks it against any libusb, is vmchamp's; the others but
libvncclient ask for no source with a binary, but for their notices: the bundle's `THIRD-PARTY.txt` has the
licence texts and NOTICE files of every crate (krun-rutabaga-gfx's own
too), of libkrun, SDL3, LibVNCServer, Rust's and Go's standard library.
libvncclient (GPL-2.0-or-later) is used under the GPLv3. The sources
tarball of each release holds the source of both: `viewer/` has the
LibVNCServer tarball (the same sha256 as above), `alpine/` has the
libusb 1.0.30 release tarball (Alpine's distfile, the same file), and
`tools/vmassets-darwin/` the build that links them; `tools/sources.sh
--check` fails when the macOS bundle has another version of either than
the Linux bundles.

## Go modules linked into vmchamp

vmchamp's binary is built with Go and links the Go standard library and
the Go modules below (those of the release builds, linux/amd64 and
darwin/arm64, in one list). Unlike the bundle, they are part of the
vmchamp program; all their licences are
compatible with the GPLv3. Their licence texts, and the NOTICE files of
the Apache-2.0 modules that have one, are in `THIRD-PARTY-GO.txt`, which
each release ships next to the binary and in the sources tarball. The
modules' source is public on the Go module proxy
(`https://proxy.golang.org/<module>/@v/<version>.zip`) at the versions
below, which `go.sum` pins.

`go run ./tools/licences` makes this table (with where the source of
its MPL-2.0 modules is, MPL-2.0 section 3.2) and `THIRD-PARTY-GO.txt`
from the release build; its test and `tools/sources.sh --check` fail
when they are out of date.

<!-- go-modules: generated by go run ./tools/licences, do not edit -->

| Module | Version | Licence |
|---|---|---|
| std | go1.27.5 | BSD-3-Clause |
| github.com/atotto/clipboard | v0.1.4 | BSD-3-Clause |
| github.com/aymanbagabas/go-osc52/v2 | v2.0.1 | MIT |
| github.com/charmbracelet/bubbles | v1.0.1 | MIT |
| github.com/charmbracelet/bubbletea | v1.3.11 | MIT |
| github.com/charmbracelet/colorprofile | v0.4.1 | MIT |
| github.com/charmbracelet/lipgloss | v1.1.1 | MIT |
| github.com/charmbracelet/x/ansi | v0.11.6 | MIT |
| github.com/charmbracelet/x/cellbuf | v0.0.15 | MIT |
| github.com/charmbracelet/x/term | v0.2.2 | MIT |
| github.com/clipperhouse/displaywidth | v0.9.0 | MIT |
| github.com/clipperhouse/stringish | v0.1.1 | MIT |
| github.com/clipperhouse/uax29/v2 | v2.5.0 | MIT |
| github.com/cloudflare/circl | v1.6.5 | BSD-3-Clause |
| github.com/containerd/errdefs | v1.0.0 | Apache-2.0 |
| github.com/containerd/errdefs/pkg | v0.3.0 | Apache-2.0 |
| github.com/containerd/log | v0.2.0 | Apache-2.0 |
| github.com/containerd/platforms | v1.0.0-rc.5 | Apache-2.0 |
| github.com/containerd/typeurl/v2 | v2.3.0 | Apache-2.0 |
| github.com/containers/gvisor-tap-vsock | v0.9.1 | Apache-2.0 |
| github.com/cyphar/filepath-securejoin | v0.7.0 | BSD-3-Clause AND MPL-2.0 |
| github.com/docker/cli | v29.10.1+incompatible | Apache-2.0 |
| github.com/docker/docker-credential-helpers | v0.9.13 | MIT |
| github.com/docker/go-units | v0.5.0 | Apache-2.0 |
| github.com/fsouza/go-dockerclient | v1.13.3 | BSD-2-Clause |
| github.com/go-git/go-billy/v5 | v5.9.2 | Apache-2.0 |
| github.com/godbus/dbus/v5 | v5.2.4 | BSD-2-Clause |
| github.com/google/btree | v1.1.3 | Apache-2.0 |
| github.com/google/go-containerregistry | v0.22.1 | Apache-2.0 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 |
| github.com/insomniacslk/dhcp | v0.0.0-20261014062924-c6bb46ad3f3a | BSD-3-Clause |
| github.com/jezek/xgb | v1.3.1 | BSD-3-Clause |
| github.com/klauspost/compress | v1.20.5 | Apache-2.0 |
| github.com/klauspost/pgzip | v1.3.0 | MIT |
| github.com/kr/fs | v0.1.0 | BSD-3-Clause |
| github.com/lucasb-eyer/go-colorful | v1.3.0 | MIT |
| github.com/mattn/go-isatty | v0.0.20 | MIT |
| github.com/mattn/go-runewidth | v0.0.19 | MIT |
| github.com/miekg/dns | v1.1.74 | BSD-3-Clause |
| github.com/moby/buildkit | v0.35.1 | Apache-2.0 |
| github.com/moby/go-archive | v0.3.3 | Apache-2.0 |
| github.com/moby/moby/api | v1.57.0 | Apache-2.0 |
| github.com/moby/moby/client | v0.6.3 | Apache-2.0 |
| github.com/moby/patternmatcher | v0.6.1 | Apache-2.0 |
| github.com/moby/sys/capability | v0.5.0 | BSD-2-Clause |
| github.com/moby/sys/mountinfo | v0.7.4 | Apache-2.0 |
| github.com/moby/sys/sequential | v0.7.0 | Apache-2.0 |
| github.com/moby/sys/user | v0.5.1 | Apache-2.0 |
| github.com/moby/sys/userns | v0.2.1 | Apache-2.0 |
| github.com/moby/term | v0.5.2 | Apache-2.0 |
| github.com/muesli/ansi | v0.0.0-20230316100256-276c6243b2f6 | MIT |
| github.com/muesli/cancelreader | v0.2.2 | MIT |
| github.com/muesli/termenv | v0.16.0 | MIT |
| github.com/opencontainers/go-digest | v1.0.0 | Apache-2.0 AND CC-BY-SA-4.0 |
| github.com/opencontainers/image-spec | v1.1.1 | Apache-2.0 |
| github.com/opencontainers/runtime-spec | v1.3.0 | Apache-2.0 |
| github.com/openshift/imagebuilder | v1.2.22 | Apache-2.0 |
| github.com/pelletier/go-toml/v2 | v2.4.3 | MIT |
| github.com/pierrec/lz4/v4 | v4.1.35 | BSD-2-Clause AND BSD-3-Clause |
| github.com/pkg/errors | v0.9.1 | BSD-2-Clause |
| github.com/pkg/sftp | v1.13.13 | BSD-2-Clause |
| github.com/planetscale/vtprotobuf | v0.6.1-0.20240319094008-0393e58bdf10 | BSD-3-Clause |
| github.com/rasky/go-xdr | v0.0.0-20170124162913-1a41d1a06c93 | ISC |
| github.com/rivo/uniseg | v0.4.7 | MIT |
| github.com/sirupsen/logrus | v1.10.2 | MIT |
| github.com/tonistiigi/dchapes-mode | v0.0.0-20250318174251-73d941a28323 | BSD-2-Clause |
| github.com/u-root/uio | v0.0.0-20240224005618-d2acac8f3701 | BSD-3-Clause |
| github.com/ulikunitz/xz | v0.5.18 | BSD-3-Clause |
| github.com/willscott/go-nfs-client | v0.0.1 | BSD-2-Clause |
| github.com/xo/terminfo | v0.0.0-20220910002029-abceb7e1c41e | MIT |
| go.podman.io/storage | v1.65.1 | Apache-2.0 |
| golang.org/x/crypto | v0.62.0 | BSD-3-Clause |
| golang.org/x/exp | v0.0.0-20261201173642-769317750722 | BSD-3-Clause |
| golang.org/x/image | v0.49.0 | BSD-3-Clause |
| golang.org/x/net | v0.65.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.51.0 | BSD-3-Clause |
| golang.org/x/text | v0.45.0 | BSD-3-Clause |
| golang.org/x/time | v0.16.0 | BSD-3-Clause |
| google.golang.org/protobuf | v1.36.12 | BSD-3-Clause |
| gvisor.dev/gvisor | v0.0.0-20260413194555-9680d69bf798 | Apache-2.0 |
| k8s.io/klog | v1.0.0 | Apache-2.0 |

github.com/cyphar/filepath-securejoin v0.7.0 is BSD-3-Clause AND MPL-2.0 (its licence files in `THIRD-PARTY-GO.txt` say which file is under which).
The MPL-2.0 files of this module are in vmchamp's binary. Their
Source Code Form is the module github.com/cyphar/filepath-securejoin v0.7.0:
https://proxy.golang.org/github.com/cyphar/filepath-securejoin/@v/v0.7.0.zip
https://github.com/cyphar/filepath-securejoin/tree/v0.7.0

github.com/hashicorp/golang-lru/v2 v2.0.7 is MPL-2.0 (its licence files in `THIRD-PARTY-GO.txt` say which file is under which).
The MPL-2.0 files of this module are in vmchamp's binary. Their
Source Code Form is the module github.com/hashicorp/golang-lru/v2 v2.0.7:
https://proxy.golang.org/github.com/hashicorp/golang-lru/v2/@v/v2.0.7.zip

<!-- end go-modules -->

## Data embedded in vmchamp

| What | Where | License | Upstream |
|---|---|---|---|
| Podman's default seccomp profile, verbatim (`podman-seccomp.json`; container machines get a profile made from it) | `internal/engine/podman-seccomp.json` | Apache-2.0 (its text is in `THIRD-PARTY-GO.txt`) | containers/container-libs at dadba8bfe851, `common/pkg/seccomp/seccomp.json`: https://github.com/containers/container-libs |

`internal/nfs3` is derived from github.com/willscott/go-nfs v0.1.0
(Apache-2.0, its LICENSE is in that directory); `internal/nfs3/doc.go`
says what was changed.

`internal/netd/dhcp.go` and `internal/netd/link.go` are derived from
github.com/containers/gvisor-tap-vsock (Apache-2.0; listed above); their
headers say so and what was changed.
