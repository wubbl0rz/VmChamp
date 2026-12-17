# Third-party software in vmchamp

vmchamp's own code is licensed under the GNU General Public License,
version 3 (`LICENSE`). The Go modules linked into it and the data
embedded in it are at the end of this file.

The vmchamp binary for linux/amd64 also carries a bundle of separate
programs, `vmassets-amd64.tar.xz`, as data. vmchamp unpacks it to disk
and runs these programs as their own processes; it talks to them through
command-line arguments and sockets (QMP, vhost-user). They are not linked
with vmchamp, and each keeps its own license: putting them next to
vmchamp is mere aggregation (GPLv2 section 2, GPLv3 section 5). Their
exact versions, patches and every package of the build are in the
bundle's `VERSIONS` (`tools/qemu-static/vmassets-amd64.versions`).

A second bundle, `viewer-amd64.tar.xz`, carries TigerVNC's `vncviewer`
(static) for `start --desktop`, the same way: unpacked to disk and run
as its own process with command-line arguments, not linked with
vmchamp. Its record is `tools/viewer-static/viewer-amd64.versions`.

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

For the viewer the sources tarball holds TigerVNC's source (GPL) and
FLTK's (LGPL with FLTK's exceptions), both linked into `vncviewer`, and
its build (`tools/viewer-static/`, the Dockerfile's viewer stages). The
viewer's other libraries are under permissive licenses (below) and ask
for no source. The bundle is a release asset too, `viewer-amd64.tar.xz`,
checked against `tools/viewer-static/viewer-amd64.sha256`.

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
patches under Apache-2.0 OR BSD-3-Clause.

## Libraries linked statically into QEMU, virtiofsd and vhost-device-vsock

GLib, and on amd64 virglrenderer, libdrm and libepoxy (for the GPU), are
built from their release sources, pinned by sha256 (virglrenderer by
the tag's commit) in `tools/release/Dockerfile`: GLib without libmount
and NLS, libdrm with only its amdgpu part, libepoxy without EGL and GLX,
virglrenderer with only the amdgpu DRM native context (no Venus, no
video, no EGL/GLX/GBM).

| Library | Version | Linked into | License |
|---|---|---|---|
| GLib (with GIO and GObject) | GLib 2.90.2 | qemu | LGPL-2.1-or-later |
| virglrenderer (amd64), patched | virglrenderer 1.3.0 (commit ca50e008863837e094747a69974dde3ae148aeaa) | qemu | MIT |
| libdrm, libdrm_amdgpu (amd64) | libdrm 2.4.134 | qemu | MIT |
| libepoxy (amd64; virglrenderer needs it, nothing calls into GL) | libepoxy 1.5.10 | qemu | MIT |

The rest are from Alpine Linux (https://alpinelinux.org); the sources
are the aports at the commit that built that version
(https://gitlab.alpinelinux.org/alpine/aports) plus the upstream
distfiles.

| Library | Alpine package | Linked into | License |
|---|---|---|---|
| musl | musl 1.2.6-r7 (3.25) | qemu | MIT |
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

| Program | Version | License | Upstream |
|---|---|---|---|
| TigerVNC (`vncviewer` only; no TLS, RSA-AES, H.264 or translations) | TigerVNC 1.16.2 | GPL-2.0-or-later | https://tigervnc.org, https://github.com/TigerVNC/tigervnc |

`vmchamp-gpuview` (vmchamp's own viewer of GPU machines, `tools/gpuview`,
GPL-3.0-or-later like vmchamp) links these statically, built from their
release tarballs (pinned by sha256 in `tools/release/Dockerfile`), and
only glibc dynamically; SDL3 loads the host's Wayland, X11, libdecor and
EGL/GL libraries at run time (none of them is shipped):

| Library | Version | License |
|---|---|---|
| SDL3 (video and events only) | SDL 3.4.22 | Zlib |
| GLib (GLib, GObject, GIO) | GLib 2.90.2 | LGPL-2.1-or-later |
| libffi, PCRE2, zlib (GLib's, Ubuntu 22.04 packages) | see VERSIONS | MIT, BSD-3-Clause, Zlib |

GLib's source is in the sources tarball (`tools/viewer-static/dl/gpuview/`),
with what is needed to relink. It carries a key code
table generated with keycodemapdb (from QEMU 11.1.4's
`subprojects/keycodemapdb`, https://gitlab.com/keycodemap/keycodemapdb):
GPL-2.0-or-later or BSD-3-Clause, used under BSD-3-Clause.

Libraries linked statically into `vncviewer`. FLTK and x.org's
libraries are built from their release tarballs (pinned by sha256 in
`tools/release/Dockerfile`), the rest are Alpine Linux packages
(https://alpinelinux.org):

| Library | Version | License |
|---|---|---|
| FLTK | FLTK 1.3.11 | LGPL-2.0-only with FLTK's exceptions (static linking allowed) |
| libXau, libXdmcp, libXrender, libXfixes, libXft, libXcursor, libXinerama, libXrandr, libXdamage (x.org) | 1.0.12, 1.1.5, 0.9.13, 6.0.2, 2.3.9, 1.2.3, 1.1.6, 1.5.5, 1.1.7 | MIT and MIT-like (X11) |
| libX11 | libx11 1.8.14-r0 (3.25) | MIT and MIT-like (X11) |
| libxcb | libxcb 1.17.0-r2 (3.25) | MIT (X11) |
| libXext | libxext 1.3.7-r0 (3.25) | MIT and MIT-like (X11) |
| libXi | libxi 1.8.4-r0 (3.25) | MIT and MIT-like (X11) |
| fontconfig | fontconfig 2.18.4-r0 (3.25) | MIT-like (HPND) |
| expat | expat 2.11.0-r0 (3.25) | MIT |
| FreeType | freetype 2.14.3-r0 (3.25) | FTL (chosen of FTL OR GPL-2.0-or-later) |
| libpng | libpng 1.6.59-r0 (3.25) | libpng-2.0 |
| zlib | zlib 1.4-r0 (3.25) | Zlib |
| bzip2 | bzip2 1.0.8-r6 (3.25) | bzip2-1.0.6 |
| brotli | brotli 1.2.1-r0 (3.25) | MIT |
| libjpeg-turbo | libjpeg-turbo 3.1.3-r0 (3.25) | IJG AND BSD-3-Clause |
| pixman | pixman 0.46.4-r0 (3.25) | MIT |
| musl | musl 1.2.6-r7 (3.25) | MIT |
| libstdc++, libgcc (GCC) | gcc 15.2.0-r9 (3.25) | GPL-3.0-or-later WITH GCC-exception-3.1 |

Portions of this software are copyright © The FreeType Project
(www.freetype.org). All rights reserved.

This software is based in part on the work of the Independent JPEG
Group.

## Go modules linked into vmchamp

vmchamp's binary is built with Go and links the Go standard library and
the Go modules below (those of the release build, linux/amd64). Unlike
the bundle, they are part of the vmchamp program; all their licences are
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
| github.com/godbus/dbus/v5 | v5.2.4 | BSD-2-Clause |
| github.com/google/btree | v1.1.3 | Apache-2.0 |
| github.com/google/go-containerregistry | v0.22.1 | Apache-2.0 |
| github.com/insomniacslk/dhcp | v0.0.0-20261014062924-c6bb46ad3f3a | BSD-3-Clause |
| github.com/jezek/xgb | v1.3.1 | BSD-3-Clause |
| github.com/klauspost/compress | v1.20.5 | Apache-2.0 |
| github.com/klauspost/pgzip | v1.3.0 | MIT |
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
| github.com/planetscale/vtprotobuf | v0.6.1-0.20240319094008-0393e58bdf10 | BSD-3-Clause |
| github.com/rivo/uniseg | v0.4.7 | MIT |
| github.com/sirupsen/logrus | v1.10.2 | MIT |
| github.com/tonistiigi/dchapes-mode | v0.0.0-20250318174251-73d941a28323 | BSD-2-Clause |
| github.com/u-root/uio | v0.0.0-20240224005618-d2acac8f3701 | BSD-3-Clause |
| github.com/ulikunitz/xz | v0.5.18 | BSD-3-Clause |
| github.com/xo/terminfo | v0.0.0-20220910002029-abceb7e1c41e | MIT |
| go.podman.io/storage | v1.65.1 | Apache-2.0 |
| golang.org/x/crypto | v0.60.0 | BSD-3-Clause |
| golang.org/x/exp | v0.0.0-20261201173642-769317750722 | BSD-3-Clause |
| golang.org/x/image | v0.48.0 | BSD-3-Clause |
| golang.org/x/net | v0.64.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause |
| golang.org/x/text | v0.44.0 | BSD-3-Clause |
| golang.org/x/time | v0.16.0 | BSD-3-Clause |
| google.golang.org/protobuf | v1.36.12 | BSD-3-Clause |
| gvisor.dev/gvisor | v0.0.0-20260413194555-9680d69bf798 | Apache-2.0 |
| k8s.io/klog | v1.0.0 | Apache-2.0 |

github.com/cyphar/filepath-securejoin v0.7.0 is BSD-3-Clause AND MPL-2.0 (its licence files in `THIRD-PARTY-GO.txt` say which file is under which).
The MPL-2.0 files of this module are in vmchamp's binary. Their
Source Code Form is the module github.com/cyphar/filepath-securejoin v0.7.0:
https://proxy.golang.org/github.com/cyphar/filepath-securejoin/@v/v0.7.0.zip
https://github.com/cyphar/filepath-securejoin/tree/v0.7.0

<!-- end go-modules -->

## Data embedded in vmchamp

| What | Where | License | Upstream |
|---|---|---|---|
| Podman's default seccomp profile, verbatim (`podman-seccomp.json`; container machines get a profile made from it) | `internal/engine/podman-seccomp.json` | Apache-2.0 (its text is in `THIRD-PARTY-GO.txt`) | containers/container-libs at dadba8bfe851, `common/pkg/seccomp/seccomp.json`: https://github.com/containers/container-libs |

`internal/netd/dhcp.go` and `internal/netd/link.go` are derived from
github.com/containers/gvisor-tap-vsock (Apache-2.0; listed above); their
headers say so and what was changed.
