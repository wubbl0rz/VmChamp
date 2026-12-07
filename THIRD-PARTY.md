# Third-party software in vmchamp

vmchamp's own code is licensed under the GNU General Public License,
version 3 (`LICENSE`).

The vmchamp binary for linux/amd64 also carries a bundle of separate
programs, `vmassets-amd64.tar.xz`, as data. vmchamp unpacks it to disk
and runs these programs as their own processes; it talks to them through
command-line arguments and sockets (QMP, vhost-user). They are not linked
with vmchamp, and each keeps its own license: putting them next to
vmchamp is mere aggregation (GPLv2 section 2, GPLv3 section 5). Their
exact versions, patches and every package of the build are in the
bundle's `VERSIONS` (`tools/qemu-static/vmassets-amd64.versions`).

## Where the source is

Each release on https://github.com/wubbl0rz/VmChamp/releases has, next to
the binary, `vmchamp-<version>-sources.tar.xz` with the source the
copyleft licenses below ask for: the QEMU release tarball (GPL; it holds
SeaBIOS and the option ROM sources), our patches and the build scripts;
the Alpine sources (aport and distfiles) of the LGPL libraries linked
statically (GLib, libintl, libseccomp, libcap-ng); and virtiofsd with its
vendored crates, since it links libseccomp and libcap-ng statically and
the LGPL asks for what lets one relink it. It leaves out the parts under
permissive licenses (vhost-device-vsock and its crates, the Rust
standard library, musl, PCRE2, zlib, pixman), whose licenses ask for no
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
files they change, not vmchamp's GPLv3: the QEMU patch under
GPL-2.0-or-later, the vhost-device-vsock patches under Apache-2.0 OR
BSD-3-Clause.

## Libraries linked statically into QEMU, virtiofsd and vhost-device-vsock

From Alpine Linux (https://alpinelinux.org); the sources are the aports
at the commit that built that version
(https://gitlab.alpinelinux.org/alpine/aports) plus the upstream
distfiles. The build also installs libffi and util-linux, but QEMU links
neither (it uses no gobject and, built as it is, no gio).

| Library | Alpine package | Linked into | License |
|---|---|---|---|
| musl | musl 1.2.6-r7 (3.25) | qemu | MIT |
| GLib | glib 2.90.2-r0 (3.25) | qemu | LGPL-2.1-or-later |
| PCRE2 | pcre2 10.49-r0 (3.25) | qemu | BSD-3-Clause |
| zlib | zlib 1.4-r0 (3.25) | qemu | Zlib |
| pixman | pixman 0.46.4-r0 (3.25) | qemu | MIT |
| libintl (gettext) | gettext 1.0-r0 (3.25) | qemu | LGPL-2.1-or-later |
| libseccomp | libseccomp 2.6.1-r0 (3.25 and 3.24) | qemu, virtiofsd | LGPL-2.1-only |
| libgcc (GCC) | gcc 15.2.0-r9 (3.25) | qemu | GPL-3.0-or-later WITH GCC-exception-3.1 |
| libcap-ng | libcap-ng 0.8.5-r2 (3.24) | virtiofsd | LGPL-2.1-or-later |

The versions are those of the current bundle; `VERSIONS` in the bundle
and in each sources tarball is the record for that release.
The LGPL libraries are linked statically: the sources tarball holds what
is needed to relink them (their source, and the source and build of
QEMU and virtiofsd).
