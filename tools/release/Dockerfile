# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#
# Everything a vmchamp release builds, in one multi-stage build
# (docs/dev/release.md). tools/release.sh runs it with the tag as the
# context, never the working tree:
#
#   git archive vX | docker buildx build -f tools/release/Dockerfile \
#     --build-arg VERSION=X --build-arg SOURCE_DATE_EPOCH=<the tag's commit time> \
#     --build-arg BUNDLE_FROM=recorded --build-arg VIEWER_FROM=recorded \
#     --build-context bundlectx=<folder with the recorded bundles> \
#     --target out --output type=local,dest=build/release/vX -
#
# tools/qemu-static/build.sh builds the target qemu-static of it (the
# vmassets bundle, checked against its record there),
# tools/viewer-static/build.sh the target viewer-static (the viewer).
#
# Network: only the steps that download (ADD, apt-get, apk, git, cargo,
# go mod download, the sources' fetches) have it; every other RUN is
# --network=none, so this file shows which steps fetch anything. Every
# download is checked: ADD --checksum, Debian's signed apt, Alpine's
# signed apk, git commits, Cargo.lock's and go.sum's sums.
#
# Images by digest (a tag can move). Update the pins in the monthly
# check (docs/dev/recurring.md, "Supply chain": a new version at least
# 7 days old by its official release date).
ARG DEBIAN=debian:trixie-20261218-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
# The bundle's images (in its VERSIONS: a change is a new bundle). Each
# bundle stage runs apk upgrade first: every package it records in
# VERSIONS is then the branch's current one, those of the image too
# (upkeep's check).
ARG ALPINE=alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG RUST=rust:1.100.1-alpine3.24@sha256:32e43b6a08f287871bc66c9ef95d5e0f6cb5e0db05a6aad97f35c3fea831a0e7
# makepkg --printsrcinfo for the AUR files.
ARG ARCH=archlinux:base-20261129.0.632636@sha256:2c5ac1ad1892a11f26b77c0de62d15556ab4b11e97c166db9706f13e35ab77a7

# The bundle's pins (tools/upkeep.sh reads them here). The QEMU release
# key (Michael Roth's) is tools/qemu-static/qemu-release-key.asc.
ARG QEMU_VERSION=11.1.4
ARG QEMU_SHA256=2ec793f6eb71425797906837e05f7539df2ba580810d5bcfcbb06f2dc9b07458
ARG QEMU_SIGNER=CEACC9E15534EBABB82D3FA03353C9CEF108B584
ARG VIRTIOFSD_TAG=v1.15.0
ARG VIRTIOFSD_COMMIT=697f63cebc85d7fa06995599116e0e15b4591d7c
# rust-vmm/vhost-device main after v0.3.0 (v0.3.0 loses vsock after a
# reboot inside), plus patches/vhost-device-vsock-*.patch.
ARG VSOCK_VERSION=main@ff9c679
ARG VSOCK_COMMIT=ff9c67975d2b87d4e4ba7132a1ae36c4bb09b769
# GLib for QEMU (with GIO: -display dbus), built here: Alpine's static
# libgio needs libmount and libblkid (util-linux), whose crc32c clashes
# with QEMU's at the static link; ours has no libmount (and no NLS, so
# no libintl). 2.90.3 (2026-12-18, security fixes), sha256 as in
# download.gnome.org's glib-2.90.3.sha256sum, recomputed from the
# download (2026-12-19).
ARG GLIB_VERSION=2.90.3
ARG GLIB_SHA256=03210c169b2e5f122fd7e12070c7423f4fbf9139cecdeb9c6a11ef4d46773574
# The vm GPU, amd64 only (QARCH x86_64; arm64 builds without them):
# virglrenderer for virtio-gpu-gl's DRM native context on AMD GPUs
# (amdgpu only: no Venus, no video), with the libdrm (amdgpu only) and
# libepoxy it links. virglrenderer 1.3 always builds vrend (its OpenGL
# path, which needs libepoxy) but QEMU never starts it
# (patches/qemu-virtio-gpu-gl-without-opengl.patch). virglrenderer
# 1.3.0 (2026-02-10) by the tag's commit (freedesktop's GitLab has no
# release tarball, only generated archives); libdrm 2.4.134 (2026-05-29)
# and libepoxy 1.5.10 (2022-03-18), their tarballs' sha256 (2026-12-17;
# libepoxy's as in download.gnome.org's .sha256sum).
ARG VIRGLRENDERER_VERSION=1.3.0
ARG VIRGLRENDERER_COMMIT=ca50e008863837e094747a69974dde3ae148aeaa
ARG LIBDRM_VERSION=2.4.134
ARG LIBDRM_SHA256=ac5e74d157830eb8bee44c6a6bf3ad49774ef0dd2a72bdad74a8f20308b52a95
ARG LIBEPOXY_VERSION=1.5.10
ARG LIBEPOXY_SHA256=072cda4b59dd098bba8c2363a6247299db1fa89411dc221c8b81b8ee8192e623
# amd64; tools/qemu-static/build.sh passes arm64's (QARCH=aarch64,
# QEMU_FDT=--enable-fdt=internal: dtc at the commit in QEMU's dtc.wrap).
ARG QARCH=x86_64
ARG QEMU_FDT=--disable-fdt
ARG GOARCH=amd64

# The viewer bundle's pins (tools/upkeep.sh reads them here). The viewer
# (tools/gpuview) links SDL3, GLib and libvncclient statically and only
# glibc dynamically (SDL3 loads Wayland, X11, libdecor and EGL itself), so
# it builds on Ubuntu 22.04: glibc 2.35 headers, binary needs 2.34 (its
# VERSIONS lines say). 22.04 also has the headers SDL3 compiles against.
ARG UBUNTU=ubuntu:jammy-20261114.1@sha256:b000e69a50ff940390233025e7a337fb8469b509e2334fa4d018ac30f3e18cdb
# SDL3 for the GPU viewer: 3.4.22 (2026-12-01), sha256 of the release
# tarball, the same as GitHub's asset digest (2026-12-17).
ARG SDL3_VERSION=3.4.22
ARG SDL3_SHA256=60311d7eb782ba4db8dcf29c01c25e04071973a464a31dd96016dcdbe3ec9427
# meson for the viewer's static GLib (GLIB_VERSION above; 22.04's meson
# is too old for it): 1.12.1 (2026-09-22), the release tarball, sha256 as
# GitHub's asset digest (2026-12-17). Pure Python, run from the tarball.
ARG MESON_VERSION=1.12.1
ARG MESON_SHA256=ab0a6ca09f8ef70c564c8241fb5a23957886a0b53fb58412b5e07eaf07dba743
# libvncclient (LibVNCServer) for the viewer's VNC desktops: 0.9.15
# (2024-12-22), GitHub's archive of the tag, sha256 of the download
# (2026-12-17). Only zlib: no TLS, JPEG, LZO or SASL.
ARG LIBVNC_VERSION=0.9.15
ARG LIBVNC_SHA256=62352c7795e231dfce044beb96156065a05a05c974e5de9e023d688d8ff675d7

# Go of go.mod's toolchain line (release.sh's preflight compares), the
# official tarball; its sha256 from https://go.dev/dl/?mode=json&include=all,
# recomputed from the download (2026-12-09).
ARG GO_VERSION=1.27.5
ARG GO_SHA256=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
# nfpm (https://nfpm.goreleaser.com) makes the .deb and the .rpm. 2.49.0
# (2026-11-12): the sha256 of its checksums.txt and GitHub's asset
# digest, the same (2026-12-09).
ARG NFPM_VERSION=2.49.0
ARG NFPM_SHA256=2afaa5ffb5e3493402e31e7c67a5a1fb42133e3f66fc315ca0051934125561c7

# From release.sh: recorded (the bundle of tools/qemu-static/
# vmassets-amd64.sha256 from the named context bundlectx) or built (no
# release has it yet: built here, and it must match the record).
ARG BUNDLE_FROM=recorded
# The same for the viewer bundle (tools/viewer-static/viewer-amd64.sha256).
ARG VIEWER_FROM=recorded
ARG VERSION=0.0.0-dev

# ---------------------------------------------------------------------
# The vmassets bundle: static qemu, its ROMs, virtiofsd, vhost-device-vsock
# (docs/dev/qemu-static.md).

FROM ${DEBIAN} AS qemu-src
RUN apt-get update && apt-get install -y --no-install-recommends gpg gpgv && rm -rf /var/lib/apt/lists/*
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QEMU_SIGNER
ADD --checksum=sha256:${QEMU_SHA256} https://download.qemu.org/qemu-${QEMU_VERSION}.tar.xz /dl/
# The signature vouches for the pinned sha256 (what counts when the pin
# changes); the sha256 is checked by ADD.
ADD https://download.qemu.org/qemu-${QEMU_VERSION}.tar.xz.sig /dl/
COPY tools/qemu-static/qemu-release-key.asc /key/
RUN --network=none gpg --dearmor < /key/qemu-release-key.asc > /tmp/qemu.gpg && \
    gpgv --keyring /tmp/qemu.gpg --status-fd 1 /dl/qemu-${QEMU_VERSION}.tar.xz.sig /dl/qemu-${QEMU_VERSION}.tar.xz 2>/dev/null > /tmp/status; \
    grep -q "^\[GNUPG:\] VALIDSIG ${QEMU_SIGNER} " /tmp/status || { echo "qemu-${QEMU_VERSION}.tar.xz: no good signature by ${QEMU_SIGNER}" >&2; exit 1; }; \
    rm /tmp/qemu.gpg /tmp/status
# GLib (LGPL: the sources tarball ships it from here), libdrm, libepoxy.
ARG GLIB_VERSION
ARG GLIB_SHA256
ADD --checksum=sha256:${GLIB_SHA256} https://download.gnome.org/sources/glib/${GLIB_VERSION%.*}/glib-${GLIB_VERSION}.tar.xz /dl/
ARG LIBDRM_VERSION
ARG LIBDRM_SHA256
ADD --checksum=sha256:${LIBDRM_SHA256} https://dri.freedesktop.org/libdrm/libdrm-${LIBDRM_VERSION}.tar.xz /dl/
ARG LIBEPOXY_VERSION
ARG LIBEPOXY_SHA256
ADD --checksum=sha256:${LIBEPOXY_SHA256} https://download.gnome.org/sources/libepoxy/${LIBEPOXY_VERSION%.*}/libepoxy-${LIBEPOXY_VERSION}.tar.xz /dl/

FROM ${ALPINE} AS qemu
RUN apk upgrade --no-cache && apk add --no-cache build-base python3 py3-setuptools py3-wheel py3-pip ninja meson pkgconf bash perl flex bison linux-headers xz \
    pcre2-dev pcre2-static libffi-dev zlib-dev zlib-static pixman-dev pixman-static \
    libseccomp-dev libseccomp-static git \
    libusb-dev musl-libintl py3-yaml
# musl-libintl: only libintl.h (GLib's meson wants it even with -Dnls=disabled;
# musl has the functions itself). py3-yaml: virglrenderer's meson needs it.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QARCH
ARG QEMU_FDT
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG VIRGLRENDERER_VERSION
ARG VIRGLRENDERER_COMMIT
ARG LIBDRM_VERSION
ARG LIBDRM_SHA256
ARG LIBEPOXY_VERSION
ARG LIBEPOXY_SHA256
# The libraries built here go to /opt/dep (static only); QEMU's configure
# finds them first, and GLib's gdbus-codegen.
ENV PKG_CONFIG_PATH=/opt/dep/lib/pkgconfig PATH=/opt/dep/bin:$PATH
COPY --from=qemu-src /dl/glib-${GLIB_VERSION}.tar.xz /dl/libdrm-${LIBDRM_VERSION}.tar.xz /dl/libepoxy-${LIBEPOXY_VERSION}.tar.xz /src/
# GLib: static, no libmount (see the pin), no NLS, SELinux, libelf, docs
# or tests.
RUN --network=none cd /src && echo "${GLIB_SHA256}  glib-${GLIB_VERSION}.tar.xz" | sha256sum -c && tar xf glib-${GLIB_VERSION}.tar.xz && \
    cd glib-${GLIB_VERSION} && meson setup b --prefix=/opt/dep --libdir=lib --buildtype=release --default-library=static --wrap-mode=nodownload \
      -Dlibmount=disabled -Dselinux=disabled -Dnls=disabled -Dlibelf=disabled -Dsysprof=disabled -Ddtrace=disabled -Dsystemtap=disabled \
      -Dintrospection=disabled -Dman-pages=disabled -Ddocumentation=false -Dtests=false -Dinstalled_tests=false >/dev/null && \
    ninja -C b install >/dev/null && cd .. && rm -rf glib-${GLIB_VERSION}
# The GPU (x86_64 only): libdrm with amdgpu only, libepoxy without EGL,
# GLX or X11 (vrend's GL calls, never made), virglrenderer at its
# commit with the amdgpu DRM native context only (no EGL, GLX, Venus or
# video). arm64 skips them.
RUN --network=none if [ "${QARCH}" = x86_64 ]; then cd /src && echo "${LIBDRM_SHA256}  libdrm-${LIBDRM_VERSION}.tar.xz" | sha256sum -c && \
      tar xf libdrm-${LIBDRM_VERSION}.tar.xz && cd libdrm-${LIBDRM_VERSION} && \
      meson setup b --prefix=/opt/dep --libdir=lib --buildtype=release --default-library=static -Damdgpu=enabled -Dintel=disabled -Dradeon=disabled \
        -Dnouveau=disabled -Dvmwgfx=disabled -Domap=disabled -Dexynos=disabled -Dfreedreno=disabled -Dtegra=disabled -Dvc4=disabled -Detnaviv=disabled \
        -Dcairo-tests=disabled -Dman-pages=disabled -Dvalgrind=disabled -Dudev=false -Dtests=false -Dinstall-test-programs=false >/dev/null && \
      ninja -C b install >/dev/null && cd .. && rm -rf libdrm-${LIBDRM_VERSION} && \
      echo "${LIBEPOXY_SHA256}  libepoxy-${LIBEPOXY_VERSION}.tar.xz" | sha256sum -c && tar xf libepoxy-${LIBEPOXY_VERSION}.tar.xz && \
      cd libepoxy-${LIBEPOXY_VERSION} && meson setup b --prefix=/opt/dep --libdir=lib --buildtype=release --default-library=static \
        -Degl=no -Dglx=no -Dx11=false -Dtests=false -Ddocs=false >/dev/null && \
      ninja -C b install >/dev/null && cd .. && rm -rf libepoxy-${LIBEPOXY_VERSION}; fi
RUN if [ "${QARCH}" = x86_64 ]; then git init -q /src/virglrenderer && \
      git -C /src/virglrenderer fetch -q --depth 1 https://gitlab.freedesktop.org/virgl/virglrenderer.git "${VIRGLRENDERER_COMMIT}" && \
      git -C /src/virglrenderer checkout -q FETCH_HEAD && test "$(git -C /src/virglrenderer rev-parse HEAD)" = "${VIRGLRENDERER_COMMIT}"; fi
# vmchamp's virglrenderer patches (patches/virglrenderer-*.patch, each
# says why); the GPU memory budget's test and the DRM context's (a hostile
# guest) run here, no GPU needed.
COPY tools/qemu-static/patches/virglrenderer-*.patch /vpatches/
RUN --network=none if [ "${QARCH}" = x86_64 ]; then cd /src/virglrenderer && \
      for p in /vpatches/*.patch; do patch -p1 < "$p"; done && \
      cc -std=c11 -Wall -Wextra -Werror -o /tmp/drm_mem_budget_test src/drm/drm_mem_budget_test.c && \
      /tmp/drm_mem_budget_test && rm /tmp/drm_mem_budget_test && \
      meson setup b --prefix=/opt/dep --libdir=lib --buildtype=release --default-library=static -Dplatforms= \
        -Ddrm-renderers=amdgpu-experimental -Dvenus=false -Dvideo=false -Dtests=false -Dtracing=none >/dev/null && \
      ninja -C b install >/dev/null && \
      cc -std=gnu11 -D_GNU_SOURCE -Wall -include b/config.h -Isrc -Isrc/drm -Isrc/mesa -Isrc/mesa/util -Isrc/mesa/compat -Isrc/mesa/pipe -Isrc/gallium/include -Ib/src -Ib -o /tmp/drm_context_test \
        src/drm/drm_context_test.c b/src/libvirglrenderer.a $(pkg-config --static --cflags --libs libdrm_amdgpu epoxy) -lm -pthread && \
      /tmp/drm_context_test && rm /tmp/drm_context_test && mkdir -p /opt/lic/virglrenderer && cp COPYING /opt/lic/virglrenderer/ && \
      cd .. && rm -rf virglrenderer; fi
COPY --from=qemu-src /dl/qemu-${QEMU_VERSION}.tar.xz /src/
RUN --network=none cd /src && echo "${QEMU_SHA256}  qemu-${QEMU_VERSION}.tar.xz" | sha256sum -c && tar xf qemu-${QEMU_VERSION}.tar.xz
WORKDIR /src/qemu-${QEMU_VERSION}
# vmchamp's patches (patches/qemu-*.patch, each says why).
COPY tools/qemu-static/patches/qemu-*.patch /patches/
RUN --network=none for p in /patches/*.patch; do patch -p1 < "$p"; done
COPY tools/qemu-static/devices/${QARCH}.mak configs/devices/${QARCH}-softmmu/vmchamp.mak
# arm64 only (--enable-fdt=internal): dtc, at the commit of the signed
# tarball's subprojects/dtc.wrap, the one download of this stage; amd64
# skips it. Then meson takes it as present (--disable-download below).
RUN if [ "${QARCH}" = aarch64 ]; then \
      rev=$(sed -n 's/^revision = //p' subprojects/dtc.wrap) && \
      url=$(sed -n 's/^url = //p' subprojects/dtc.wrap) && \
      git init -q subprojects/dtc && git -C subprojects/dtc fetch -q --depth 1 "$url" "$rev" && \
      git -C subprojects/dtc checkout -q FETCH_HEAD && test "$(git -C subprojects/dtc rev-parse HEAD)" = "$rev"; fi

# The tree up to here is also the emulator's (stage qemu-tcg). The same
# ARGs as above, so the steps below are what they were in one stage.
FROM qemu AS qemu-kvm
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QARCH
ARG QEMU_FDT
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG VIRGLRENDERER_VERSION
ARG VIRGLRENDERER_COMMIT
ARG LIBDRM_VERSION
ARG LIBDRM_SHA256
ARG LIBEPOXY_VERSION
ARG LIBEPOXY_SHA256
# --disable-download: mkvenv installs pycotap and qemu.qmp from the
# signed tarball's own python/wheels and takes setuptools, wheel and pip
# from Alpine (py3-*, above), never PyPI; meson fetches no subproject.
# So configure runs without network. --enable-libusb: usb-host, the
# device a machine's picked USB devices go through (vmchamp opens each
# and hands QEMU the fd; docs/dev/qemu-static.md); Alpine's libusb-dev
# has the static lib, built without udev. --enable-gio and
# --enable-dbus-display: -display dbus, the GPU viewer's (p2p over a
# socket vmchamp hands over; dmabuf=on, our patch, passes scanouts
# without EGL). x86_64 adds --enable-virglrenderer: virtio-gpu-gl-pci
# with the DRM native context and no OpenGL in QEMU (our patch; no
# --enable-opengl, so no EGL or GBM).
RUN --network=none gpu=; if [ "${QARCH}" = x86_64 ]; then gpu=--enable-virglrenderer; fi; \
    ./configure --prefix=/opt/qemu --static --target-list=${QARCH}-softmmu \
      --without-default-features --without-default-devices --with-devices-${QARCH}=vmchamp \
      --enable-kvm --disable-tcg --enable-seccomp --enable-vhost-user --disable-vhost-kernel \
      --enable-libusb --enable-pixman --enable-gio --enable-dbus-display $gpu \
      ${QEMU_FDT} --disable-download --disable-docs --disable-user --disable-tools --disable-werror
# The build tree goes in the same step: the layer stays small.
RUN --network=none make -j"$(nproc)" && make install && strip /opt/qemu/bin/qemu-system-${QARCH} && rm -rf build
RUN --network=none mkdir -p /opt/share && if [ "${QARCH}" = x86_64 ]; then \
      cp /opt/qemu/share/qemu/bios-256k.bin /opt/qemu/share/qemu/linuxboot_dma.bin /opt/share/; fi && \
    apk info -v 2>/dev/null | sort > /opt/apk-qemu.txt
# The licence texts of what qemu-system and its ROM are made of, for the
# bundle's THIRD-PARTY.txt (tools/release/third-party.sh): from the
# sources above; the Alpine libraries' from tools/qemu-static/licences,
# which must be of the versions linked (else this fails: run
# tools/qemu-static/licences.sh).
COPY tools/release/third-party.sh /usr/local/bin/
COPY tools/qemu-static/licences/ /lic/
RUN --network=none set -e; t=third-party.sh; q=/src/qemu-${QEMU_VERSION}; l=/tmp/lic; mkdir -p $l; \
    tar -xf /src/glib-${GLIB_VERSION}.tar.xz -C $l glib-${GLIB_VERSION}/COPYING glib-${GLIB_VERSION}/LICENSES; \
    { $t section "QEMU ${QEMU_VERSION}" "GPL-2.0-only, parts GPL-2.0-or-later, LGPL, BSD, MIT (its LICENSE)" $q/LICENSE $q/COPYING $q/COPYING.LIB; \
      if [ "${QARCH}" = x86_64 ]; then \
        $t section "SeaBIOS (bios-256k.bin, QEMU ${QEMU_VERSION}'s roms/seabios)" LGPL-3.0-only $q/roms/seabios/COPYING.LESSER $q/roms/seabios/COPYING; fi; \
      if [ "${QARCH}" = aarch64 ]; then \
        $t section "dtc (libfdt, QEMU ${QEMU_VERSION}'s subprojects/dtc)" "GPL-2.0-or-later OR BSD-2-Clause" \
          $(ls -d $q/subprojects/dtc/* | grep -E '/(README.license|BSD-2-Clause|GPL)$'); fi; \
      $t section "GLib ${GLIB_VERSION}" "LGPL-2.1-or-later (LICENSES: of single files)" $l/glib-${GLIB_VERSION}/COPYING $l/glib-${GLIB_VERSION}/LICENSES/*; \
      if [ "${QARCH}" = x86_64 ]; then \
        tar -xf /src/libdrm-${LIBDRM_VERSION}.tar.xz -C $l libdrm-${LIBDRM_VERSION}/xf86drm.c libdrm-${LIBDRM_VERSION}/amdgpu/amdgpu_device.c; \
        tar -xf /src/libepoxy-${LIBEPOXY_VERSION}.tar.xz -C $l libepoxy-${LIBEPOXY_VERSION}/COPYING; \
        $t section "virglrenderer ${VIRGLRENDERER_VERSION}" MIT /opt/lic/virglrenderer/COPYING; \
        $t comment "libdrm ${LIBDRM_VERSION} (no licence file: its sources' comments)" MIT \
          $l/libdrm-${LIBDRM_VERSION}/xf86drm.c $l/libdrm-${LIBDRM_VERSION}/amdgpu/amdgpu_device.c; \
        $t section "libepoxy ${LIBEPOXY_VERSION}" MIT $l/libepoxy-${LIBEPOXY_VERSION}/COPYING; fi; \
      $t alpine /lic musl:musl-dev pcre2:pcre2-static zlib:zlib-static libffi:libffi-dev pixman:pixman-static \
        libseccomp:libseccomp-static libusb:libusb-dev; \
    } > /opt/third-party-qemu.txt; rm -rf $l

FROM ${RUST} AS virtiofsd
RUN apk upgrade --no-cache && apk add --no-cache git libcap-ng-static libseccomp-static musl-dev
ARG VIRTIOFSD_TAG
ARG VIRTIOFSD_COMMIT
RUN git clone --depth 1 --branch "${VIRTIOFSD_TAG}" https://gitlab.com/virtio-fs/virtiofsd.git /src && \
    test "$(git -C /src rev-parse HEAD)" = "${VIRTIOFSD_COMMIT}"
WORKDIR /src
# cargo fetches the crates of Cargo.lock (--locked: their sums).
RUN RUSTFLAGS='-C target-feature=+crt-static -C link-self-contained=yes' \
    LIBSECCOMP_LINK_TYPE=static LIBSECCOMP_LIB_PATH=/usr/lib LIBCAPNG_LINK_TYPE=static LIBCAPNG_LIB_PATH=/usr/lib \
    cargo build --locked --release --target "$(uname -m)-unknown-linux-musl" && \
    cp "target/$(uname -m)-unknown-linux-musl/release/virtiofsd" /virtiofsd && strip /virtiofsd && \
    { rustc --version; apk info -v 2>/dev/null | sort; } > /apk-virtiofsd.txt && rm -rf target
# Licence texts (see the qemu stage): virtiofsd's, every crate it links,
# the Alpine libraries, the Rust standard library (vhost-device-vsock's
# too: the same Rust).
COPY tools/release/third-party.sh /usr/local/bin/
COPY tools/qemu-static/licences/ /lic/
RUN --network=none set -e; t=third-party.sh; \
    { $t section "virtiofsd ${VIRTIOFSD_TAG}" "Apache-2.0 AND BSD-3-Clause" $(ls -d /src/* | grep -E '/LICENSE[^/]*$'); \
      $t crates virtiofsd "$(uname -m)-unknown-linux-musl" /src; \
      $t alpine /lic libseccomp:libseccomp-static libcap-ng:libcap-ng-static; \
      $t rust; } > /third-party-virtiofsd.txt

# rust-vmm's vhost-device-vsock at a commit of main (v0.3.0 loses vsock
# after a reboot inside), with vmchamp's patches
# (patches/vhost-device-vsock-*.patch, each says why).
FROM ${RUST} AS vsock
RUN apk upgrade --no-cache && apk add --no-cache git musl-dev
ARG VSOCK_COMMIT
RUN git init -q /src && git -C /src fetch -q --depth 1 https://github.com/rust-vmm/vhost-device.git "${VSOCK_COMMIT}" && \
    git -C /src checkout -q FETCH_HEAD && test "$(git -C /src rev-parse HEAD)" = "${VSOCK_COMMIT}"
WORKDIR /src
COPY tools/qemu-static/patches/vhost-device-vsock-*.patch /patches/
RUN --network=none for p in /patches/*.patch; do git apply "$p"; done
RUN RUSTFLAGS='-C target-feature=+crt-static -C link-self-contained=yes' \
    cargo build --locked --release -p vhost-device-vsock --target "$(uname -m)-unknown-linux-musl" && \
    cp "target/$(uname -m)-unknown-linux-musl/release/vhost-device-vsock" /vhost-device-vsock && strip /vhost-device-vsock && \
    rustc --version > /rustc-vsock.txt && rm -rf target
# Licence texts (see the qemu stage): vhost-device's and every crate
# vhost-device-vsock links.
ARG VSOCK_VERSION
COPY tools/release/third-party.sh /usr/local/bin/
RUN --network=none set -e; t=third-party.sh; \
    { $t section "vhost-device-vsock ${VSOCK_VERSION}" "Apache-2.0 OR BSD-3-Clause" $(ls -d /src/* | grep -E '/LICENSE[^/]*$'); \
      $t crates vhost-device-vsock "$(uname -m)-unknown-linux-musl" /src vhost-device-vsock; } > /third-party-vsock.txt

FROM ${ALPINE} AS pack
RUN apk add --no-cache tar xz
ARG ALPINE
ARG RUST
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QARCH
ARG GOARCH
ARG VIRTIOFSD_TAG
ARG VIRTIOFSD_COMMIT
ARG VSOCK_VERSION
ARG VSOCK_COMMIT
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG VIRGLRENDERER_VERSION
ARG VIRGLRENDERER_COMMIT
ARG LIBDRM_VERSION
ARG LIBDRM_SHA256
ARG LIBEPOXY_VERSION
ARG LIBEPOXY_SHA256
COPY --from=qemu-kvm /opt/qemu/bin/qemu-system-${QARCH} /out/${GOARCH}/
COPY --from=qemu-kvm /opt/share/ /out/${GOARCH}/share/
COPY --from=qemu-kvm /opt/apk-qemu.txt /opt/third-party-qemu.txt /
COPY --from=virtiofsd /virtiofsd /apk-virtiofsd.txt /third-party-virtiofsd.txt /
COPY --from=vsock /vhost-device-vsock /rustc-vsock.txt /third-party-vsock.txt /
COPY tools/qemu-static/patches/*.patch /patches/
COPY tools/release/third-party.sh /usr/local/bin/
# status reads the "qemu <version>", "virtiofsd <tag>" and
# "vhost-device-vsock <version>" lines of VERSIONS (engine.parseVersions),
# without extracting the bundle.
RUN --network=none set -e; d=/out/${GOARCH}; cp /virtiofsd /vhost-device-vsock $d/; \
    chmod 0755 $d/qemu-system-${QARCH} $d/virtiofsd $d/vhost-device-vsock; \
    { echo "qemu ${QEMU_VERSION} sha256:${QEMU_SHA256}"; \
      echo "virtiofsd ${VIRTIOFSD_TAG} commit:${VIRTIOFSD_COMMIT}"; \
      echo "vhost-device-vsock ${VSOCK_VERSION} commit:${VSOCK_COMMIT}"; \
      echo "glib ${GLIB_VERSION} sha256:${GLIB_SHA256}"; \
      if [ "${QARCH}" = x86_64 ]; then echo "virglrenderer ${VIRGLRENDERER_VERSION} commit:${VIRGLRENDERER_COMMIT}"; \
        echo "libdrm ${LIBDRM_VERSION} sha256:${LIBDRM_SHA256}"; echo "libepoxy ${LIBEPOXY_VERSION} sha256:${LIBEPOXY_SHA256}"; fi; \
      for p in /patches/*.patch; do echo "patch $(basename "$p") sha256:$(sha256sum < "$p" | cut -d' ' -f1)"; done; \
      echo "image ${ALPINE} (qemu, pack)"; echo "image ${RUST} (virtiofsd, vhost-device-vsock)"; \
      echo; echo "# apk, qemu stage"; cat /apk-qemu.txt; \
      echo; echo "# virtiofsd stage"; cat /apk-virtiofsd.txt; \
      echo; echo "# vhost-device-vsock stage"; cat /rustc-vsock.txt; } > $d/VERSIONS; \
    { echo "Licences of the programs in this bundle and of what they link in (vmchamp's"; \
      echo "THIRD-PARTY.md, \"The programs in the bundle\"; VERSIONS has every version)."; \
      echo "qemu-system-${QARCH}: QEMU, its ROMs, GLib, the GPU libraries (amd64) and Alpine's"; \
      echo "libraries; virtiofsd and vhost-device-vsock: their crates, Rust's standard library"; \
      echo "(and the musl of its musl target), virtiofsd also libseccomp and libcap-ng. libgcc"; \
      echo "and libatomic (GCC) are GPL-3.0-or-later WITH GCC-exception-3.1, which asks for"; \
      echo "nothing here. The source of the GPL and LGPL parts is in each release's"; \
      echo "vmchamp-<version>-sources.tar.xz."; \
      cat /third-party-qemu.txt /third-party-virtiofsd.txt /third-party-vsock.txt; } > $d/THIRD-PARTY.txt; \
    third-party.sh check $d/THIRD-PARTY.txt QEMU GLib musl pcre2 zlib libffi pixman libseccomp libusb libcap-ng \
      virtiofsd vhost-device-vsock Rust; \
    if [ "${QARCH}" = x86_64 ]; then third-party.sh check $d/THIRD-PARTY.txt SeaBIOS virglrenderer libdrm libepoxy; fi; \
    cd $d && find . -type f ! -name SHA256SUMS | sed 's|^\./||' | sort | xargs sha256sum > SHA256SUMS; \
    find . -exec touch -h -d @0 {} +; \
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - SHA256SUMS THIRD-PARTY.txt VERSIONS share qemu-system-${QARCH} vhost-device-vsock virtiofsd | \
      xz -9 -T1 -c > /out/vmassets-${GOARCH}.tar.xz

# tools/qemu-static/build.sh's target: the bundle and its unpacked
# files; build.sh compares them with the record.
FROM scratch AS qemu-static
COPY --from=pack /out/ /

# ---------------------------------------------------------------------
# The emulator bundle (experimental, docs/dev/qemu-static.md "arm64 on an
# amd64 host"): qemu-system-aarch64 with TCG and no KVM, built for the
# host (--platform linux/amd64, QARCH=aarch64), for arm64 vm machines on
# an amd64 Linux host. virtiofsd and vhost-device-vsock run on the host:
# the amd64 bundle's. No ROMs (direct kernel boot), no GPU, no D-Bus
# display. tools/qemu-static/build.sh tcg-arm64 builds the target
# qemu-tcg-static; QEMU_JOBS caps make's jobs.
FROM qemu AS qemu-tcg
ARG QEMU_VERSION
ARG QARCH
ARG QEMU_FDT
ARG GLIB_VERSION
ARG QEMU_JOBS
RUN --network=none test "${QARCH}" = aarch64 && \
    ./configure --prefix=/opt/qemu --static --target-list=${QARCH}-softmmu,${QARCH}-linux-user \
      --without-default-features --without-default-devices --with-devices-${QARCH}=vmchamp \
      --enable-tcg --disable-kvm --enable-seccomp --enable-vhost-user --disable-vhost-kernel \
      --enable-libusb --enable-pixman --enable-attr \
      ${QEMU_FDT} --disable-download --disable-docs --disable-tools --disable-werror
RUN --network=none make -j"${QEMU_JOBS:-$(nproc)}" && make install && strip /opt/qemu/bin/qemu-system-${QARCH} /opt/qemu/bin/qemu-${QARCH} && rm -rf build && \
    apk info -v 2>/dev/null | sort > /opt/apk-qemu.txt
COPY tools/release/third-party.sh /usr/local/bin/
COPY tools/qemu-static/licences/ /lic/
RUN --network=none set -e; t=third-party.sh; q=/src/qemu-${QEMU_VERSION}; l=/tmp/lic; mkdir -p $l; \
    tar -xf /src/glib-${GLIB_VERSION}.tar.xz -C $l glib-${GLIB_VERSION}/COPYING glib-${GLIB_VERSION}/LICENSES; \
    { $t section "QEMU ${QEMU_VERSION}" "GPL-2.0-only, parts GPL-2.0-or-later, LGPL, BSD, MIT (its LICENSE)" $q/LICENSE $q/COPYING $q/COPYING.LIB; \
      $t section "dtc (libfdt, QEMU ${QEMU_VERSION}'s subprojects/dtc)" "GPL-2.0-or-later OR BSD-2-Clause" \
        $(ls -d $q/subprojects/dtc/* | grep -E '/(README.license|BSD-2-Clause|GPL)$'); \
      $t section "GLib ${GLIB_VERSION}" "LGPL-2.1-or-later (LICENSES: of single files)" $l/glib-${GLIB_VERSION}/COPYING $l/glib-${GLIB_VERSION}/LICENSES/*; \
      $t alpine /lic musl:musl-dev pcre2:pcre2-static zlib:zlib-static libffi:libffi-dev pixman:pixman-static \
        libseccomp:libseccomp-static libusb:libusb-dev; \
    } > /opt/third-party-qemu.txt; rm -rf $l

FROM ${ALPINE} AS pack-tcg
RUN apk add --no-cache tar xz
ARG ALPINE
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG GLIB_VERSION
ARG GLIB_SHA256
COPY --from=qemu-tcg /opt/qemu/bin/qemu-system-aarch64 /opt/qemu/bin/qemu-aarch64 /out/tcg-arm64/
COPY --from=qemu-tcg /opt/apk-qemu.txt /opt/third-party-qemu.txt /
COPY tools/qemu-static/patches/qemu-*.patch /patches/
COPY tools/release/third-party.sh /usr/local/bin/
RUN --network=none set -e; d=/out/tcg-arm64; chmod 0755 $d/qemu-system-aarch64 $d/qemu-aarch64; \
    { echo "qemu ${QEMU_VERSION} sha256:${QEMU_SHA256} tcg attr"; \
      echo "glib ${GLIB_VERSION} sha256:${GLIB_SHA256}"; \
      for p in /patches/*.patch; do echo "patch $(basename "$p") sha256:$(sha256sum < "$p" | cut -d' ' -f1)"; done; \
      echo "image ${ALPINE} (qemu, pack)"; \
      echo; echo "# apk, qemu stage"; cat /apk-qemu.txt; } > $d/VERSIONS; \
    { echo "Licences of qemu-system-aarch64 and qemu-aarch64 (the emulators) and of what"; \
      echo "they link in (vmchamp's THIRD-PARTY.md; VERSIONS has every version): QEMU, dtc,"; \
      echo "GLib and Alpine's libraries. libgcc (GCC) is GPL-3.0-or-later WITH GCC-exception-3.1."; \
      cat /third-party-qemu.txt; } > $d/THIRD-PARTY.txt; \
    third-party.sh check $d/THIRD-PARTY.txt QEMU GLib musl pcre2 zlib libffi pixman libseccomp libusb; \
    cd $d && find . -type f ! -name SHA256SUMS | sed 's|^\./||' | sort | xargs sha256sum > SHA256SUMS; \
    find . -exec touch -h -d @0 {} +; \
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - SHA256SUMS THIRD-PARTY.txt VERSIONS qemu-aarch64 qemu-system-aarch64 | \
      xz -9 -T1 -c > /out/vmassets-tcg-arm64.tar.xz

FROM scratch AS qemu-tcg-static
COPY --from=pack-tcg /out/ /

# The bundle a release embeds and ships: the recorded one, from the
# named context bundlectx (release.sh fills it from the content-addressed
# cache, tools/vmassets.sh), or the one built just now. Either must have
# the recorded sha256.
FROM ${DEBIAN} AS bundle-recorded
ARG GOARCH
COPY --from=bundlectx vmassets-${GOARCH}.tar.xz /bundle/
COPY tools/qemu-static/vmassets-${GOARCH}.sha256 /bundle/
RUN --network=none cd /bundle && sha256sum -c --strict vmassets-${GOARCH}.sha256 && rm vmassets-${GOARCH}.sha256

# A bundle built here must be the recorded one, too. If not, it says
# what differs (VERSIONS against vmassets-<goarch>.versions: mostly
# Alpine's packages, which move on) and what to do: record it anew.
FROM ${DEBIAN} AS bundle-built
ARG GOARCH
COPY --from=pack /out/vmassets-${GOARCH}.tar.xz /bundle/
COPY --from=pack /out/${GOARCH}/VERSIONS /check/VERSIONS
COPY tools/qemu-static/vmassets-${GOARCH}.sha256 tools/qemu-static/vmassets-${GOARCH}.versions /check/
RUN --network=none cd /bundle && sha256sum -c --strict --status /check/vmassets-${GOARCH}.sha256 || { \
      echo "the bundle built here is not the one tools/qemu-static/vmassets-${GOARCH}.sha256 records" >&2; \
      if diff -u /check/vmassets-${GOARCH}.versions /check/VERSIONS >&2; then \
        echo "VERSIONS are the same: the build is not reproducible (a bug; docs/dev/qemu-static.md)" >&2; \
      else \
        echo "VERSIONS differ (above: - recorded, + built here). To take the new bundle: VMASSETS_UPDATE=1 tools/qemu-static/build.sh ${GOARCH}, commit tools/qemu-static/vmassets-${GOARCH}.sha256 and .versions (THIRD-PARTY.md too if a version there changed), then release again" >&2; \
      fi; exit 1; }

FROM bundle-${BUNDLE_FROM} AS bundle

# ---------------------------------------------------------------------
# The viewer bundle: vmchamp-gpuview (stage gpuview), the one viewer of
# machine desktops: QEMU's D-Bus display (GPU machines) and VNC (Xvnc of
# the desktop feature; no TLS or passwords: it only ever talks to the
# user's own 0600 Unix socket of an ssh forward).
# docs/dev/viewer-static.md; tools/viewer-static/build.sh builds the
# target viewer-static. Its pins are at the top.


# The tarballs, checked by ADD; the sources tarball takes them from here.
FROM ${DEBIAN} AS viewer-src
ARG SDL3_VERSION
ARG SDL3_SHA256
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG MESON_VERSION
ARG MESON_SHA256
ADD --checksum=sha256:${SDL3_SHA256} https://github.com/libsdl-org/SDL/releases/download/release-${SDL3_VERSION}/SDL3-${SDL3_VERSION}.tar.gz /dl/gpuview/
ADD --checksum=sha256:${GLIB_SHA256} https://download.gnome.org/sources/glib/${GLIB_VERSION%.*}/glib-${GLIB_VERSION}.tar.xz /dl/gpuview/
ADD --checksum=sha256:${MESON_SHA256} https://github.com/mesonbuild/meson/releases/download/${MESON_VERSION}/meson-${MESON_VERSION}.tar.gz /dl/gpuview/
ARG LIBVNC_VERSION
ARG LIBVNC_SHA256
ADD --checksum=sha256:${LIBVNC_SHA256} https://github.com/LibVNC/libvncserver/archive/refs/tags/LibVNCServer-${LIBVNC_VERSION}.tar.gz /dl/gpuview/libvncserver-${LIBVNC_VERSION}.tar.gz

# vmchamp-gpuview (tools/gpuview): C on SDL3 (window, GL, input), GLib's
# GDBus (QEMU's D-Bus display) and libvncclient (VNC), all linked in; dynamic only
# against glibc (libc, libm): SDL3 loads the host's Wayland, X11, libdecor
# and EGL at run time, which the dmabuf import needs anyway. The -dev
# packages are only the headers SDL3 compiles against. apt-get upgrade
# first, as apk upgrade in the Alpine stages: VERSIONS lists every package
# (a change is a new bundle). It records the glibc the binary needs (its
# symbol versions) and the libraries it links.
FROM ${UBUNTU} AS gpuview
RUN export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get upgrade -y --no-install-recommends && \
    apt-get install -y --no-install-recommends gcc libc6-dev pkg-config binutils cmake ninja-build python3 xz-utils patch \
      libffi-dev libpcre2-dev zlib1g-dev \
      libwayland-dev wayland-protocols libxkbcommon-dev libegl-dev libgles-dev libgl-dev libdecor-0-dev \
      libx11-dev libxext-dev libxrandr-dev libxcursor-dev libxfixes-dev libxi-dev libxss-dev libxtst-dev && \
    rm -rf /var/lib/apt/lists/*
ARG SDL3_VERSION
ARG GLIB_VERSION
ARG MESON_VERSION
ARG LIBVNC_VERSION
COPY --from=viewer-src /dl/gpuview/ /dl/
# GLib static, as QEMU's (no libmount, NLS, SELinux, docs, tests), its
# GIO module path one no host has.
RUN --network=none set -e; tar xf /dl/meson-${MESON_VERSION}.tar.gz -C /opt; \
    ln -s /opt/meson-${MESON_VERSION}/meson.py /usr/local/bin/meson; \
    cd /tmp && tar xf /dl/glib-${GLIB_VERSION}.tar.xz && cd glib-${GLIB_VERSION}; \
    meson setup b --prefix=/opt/glib --libdir=lib --buildtype=release --default-library=static --wrap-mode=nodownload \
      -Dlibmount=disabled -Dselinux=disabled -Dxattr=false -Dnls=disabled -Dlibelf=disabled -Dsysprof=disabled -Ddtrace=disabled \
      -Dsystemtap=disabled -Dintrospection=disabled -Dman-pages=disabled -Ddocumentation=false -Dtests=false \
      -Dinstalled_tests=false -Dc_args=-ffile-prefix-map=/tmp/= >/dev/null; \
    ninja -C b install >/dev/null; cd /tmp && rm -rf glib-${GLIB_VERSION}
# SDL3 static, only video and events: Wayland (with libdecor) and X11,
# both loaded at run time; GL/GLES through EGL (or GLX).
RUN --network=none set -e; cd /tmp && tar xf /dl/SDL3-${SDL3_VERSION}.tar.gz && cd SDL3-${SDL3_VERSION}; \
    cmake -S . -B b -G Ninja -DCMAKE_BUILD_TYPE=MinSizeRel -DCMAKE_INSTALL_PREFIX=/opt/sdl \
      -DCMAKE_C_FLAGS="-ffunction-sections -fdata-sections -ffile-prefix-map=/tmp/=" -DSDL_SHARED=OFF -DSDL_STATIC=ON \
      -DSDL_TESTS=OFF -DSDL_EXAMPLES=OFF -DSDL_AUDIO=OFF -DSDL_JOYSTICK=OFF -DSDL_HAPTIC=OFF -DSDL_HIDAPI=OFF -DSDL_SENSOR=OFF \
      -DSDL_CAMERA=OFF -DSDL_POWER=OFF -DSDL_GPU=OFF -DSDL_RENDER=OFF -DSDL_VULKAN=OFF -DSDL_DIALOG=OFF -DSDL_TRAY=OFF \
      -DSDL_DBUS=OFF -DSDL_IBUS=OFF -DSDL_LIBUDEV=OFF -DSDL_KMSDRM=OFF -DSDL_OFFSCREEN=OFF -DSDL_DUMMYVIDEO=OFF \
      -DSDL_WAYLAND=ON -DSDL_WAYLAND_SHARED=ON -DSDL_WAYLAND_LIBDECOR=ON -DSDL_WAYLAND_LIBDECOR_SHARED=ON \
      -DSDL_X11=ON -DSDL_X11_SHARED=ON -DSDL_OPENGL=ON -DSDL_OPENGLES=ON >/tmp/sdl.log; \
    grep -q "Video drivers: wayland(dynamic) x11(dynamic)" /tmp/sdl.log || { cat /tmp/sdl.log >&2; exit 1; }; \
    ninja -C b install >/dev/null; cd /tmp && rm -rf SDL3-${SDL3_VERSION} sdl.log
# libvncclient static, only zlib (GLib's): its headers and the archive,
# with upstream's fixes (tools/viewer-static/patches, each says why).
# bounds_test.c: a hostile server, against a build with AddressSanitizer.
COPY tools/viewer-static/patches/ /vnc-patches/
COPY tools/viewer-static/bounds_test.c /
RUN --network=none set -e; cd /tmp && tar xzf /dl/libvncserver-${LIBVNC_VERSION}.tar.gz && cd libvncserver-LibVNCServer-${LIBVNC_VERSION}; \
    for p in /vnc-patches/*.patch; do patch -p1 < "$p"; done; \
    cmake -S . -B b -G Ninja -DCMAKE_BUILD_TYPE=MinSizeRel -DCMAKE_INSTALL_PREFIX=/opt/vnc -DBUILD_SHARED_LIBS=OFF \
      -DCMAKE_C_FLAGS="-ffunction-sections -fdata-sections -ffile-prefix-map=/tmp/=" \
      -DWITH_ZLIB=ON -DWITH_LZO=OFF -DWITH_JPEG=OFF -DWITH_PNG=OFF -DWITH_SDL=OFF -DWITH_GTK=OFF -DWITH_LIBSSHTUNNEL=OFF \
      -DWITH_THREADS=ON -DWITH_GNUTLS=OFF -DWITH_OPENSSL=OFF -DWITH_SYSTEMD=OFF -DWITH_GCRYPT=OFF -DWITH_FFMPEG=OFF \
      -DWITH_TIGHTVNC_FILETRANSFER=OFF -DWITH_WEBSOCKETS=OFF -DWITH_SASL=OFF -DWITH_XCB=OFF -DWITH_EXAMPLES=OFF \
      -DWITH_TESTS=OFF -DWITH_QT=OFF >/dev/null; \
    cmake -S . -B asan -G Ninja -DBUILD_SHARED_LIBS=OFF -DCMAKE_C_FLAGS="-g -fsanitize=address" $(sed -n 's/^\(WITH_[A-Z_]*\):BOOL=/-D\1=/p' b/CMakeCache.txt) >/dev/null; \
    ninja -C asan vncclient >/dev/null; gcc -g -Wall -Werror -fsanitize=address -Iinclude -Iasan/include -o /tmp/bounds_test /bounds_test.c asan/libvncclient.a -lz -pthread; \
    for t in trle zrle ultrazip; do ASAN_OPTIONS=detect_leaks=0 /tmp/bounds_test $t; done; rm /tmp/bounds_test; \
    ninja -C b vncclient >/dev/null; mkdir -p /opt/vnc/lib /opt/vnc/include/rfb; cp b/libvncclient.a /opt/vnc/lib/; \
    cp include/rfb/*.h b/include/rfb/rfbconfig.h /opt/vnc/include/rfb/; cd /tmp && rm -rf libvncserver-LibVNCServer-${LIBVNC_VERSION}
COPY tools/gpuview/ /src/
WORKDIR /src
# src_vnc_test.c: the VNC source's frame handling (a fake rfbClient).
RUN --network=none set -e; export PKG_CONFIG_PATH=/opt/glib/lib/pkgconfig:/opt/sdl/lib/pkgconfig; \
    gcc -O1 -Wall -Werror -o /tmp/src_vnc_test src_vnc_test.c keymap.c $(pkg-config --cflags sdl3) -I/opt/vnc/include \
      /opt/vnc/lib/libvncclient.a -L/opt/sdl/lib $(pkg-config --static --libs sdl3) -lz -lm -pthread -ldl; \
    /tmp/src_vnc_test; rm /tmp/src_vnc_test
# -ffile-prefix-map, no build id, stripped: the same bytes for the same
# packages. Only libc and libm dynamic, else it fails.
RUN --network=none set -e; export PKG_CONFIG_PATH=/opt/glib/lib/pkgconfig:/opt/sdl/lib/pkgconfig; \
    libs=$(pkg-config --static --libs-only-l gio-2.0 gio-unix-2.0 sdl3 | tr ' ' '\n' | grep -v -x -e -lm -e -lpthread -e -latomic -e -ldl -e -lrt | tr '\n' ' '); \
    gcc -O2 -g0 -Wall -ffile-prefix-map=/src/= -ffunction-sections -fdata-sections -o /vmchamp-gpuview gpuview.c src_dbus.c src_vnc.c keymap.c wlshm.c hostkeys.c \
      $(pkg-config --cflags gio-2.0 gio-unix-2.0 sdl3) -I/opt/vnc/include -L/opt/glib/lib -L/opt/sdl/lib \
      -Wl,-Bstatic /opt/vnc/lib/libvncclient.a $libs -Wl,-Bdynamic \
      -lm -pthread -ldl -Wl,--gc-sections -Wl,--as-needed -Wl,--build-id=none -s; \
    links=$(readelf -dW /vmchamp-gpuview | sed -n 's/.*Shared library: \[\(.*\)\]/\1/p' | tr '\n' ' ' | sed 's/ $//'); \
    [ "$links" = "libm.so.6 libc.so.6" ] || { echo "vmchamp-gpuview links $links" >&2; exit 1; }; \
    glibc=$(objdump -T /vmchamp-gpuview | sed -n 's/.*GLIBC_\([0-9.]*\).*/\1/p' | sort -uV | tail -1); \
    { for f in *; do echo "gpuview-src $f sha256:$(sha256sum "$f" | cut -d' ' -f1)"; done; \
      echo "gpuview needs glibc >= $glibc and the host's GL driver (EGL); SDL3 $(pkg-config --modversion sdl3), GLib $(pkg-config --modversion glib-2.0), libvncclient ${LIBVNC_VERSION} linked in"; \
      echo "gpuview links $links"; \
    } > /gpuview.txt; \
    dpkg-query -W -f '${Package}-${Version}\n' | sort > /dpkg-gpuview.txt
# The licence texts of what vmchamp-gpuview links (tools/release/third-party.sh):
# from the tarballs above and Ubuntu's copyright files of the -dev packages
# whose static libraries (and libwayland's header) go in.
COPY tools/release/third-party.sh /usr/local/bin/
RUN --network=none set -e; t=third-party.sh; l=/tmp/lic; mkdir -p $l; cd $l; \
    s=SDL3-${SDL3_VERSION}; g=glib-${GLIB_VERSION}; v=libvncserver-LibVNCServer-${LIBVNC_VERSION}; \
    tar -xzf /dl/$s.tar.gz $s/LICENSE.txt $s/src/video/yuv2rgb/LICENSE $s/wayland-protocols; \
    tar -xf /dl/$g.tar.xz $g/COPYING $g/LICENSES; tar -xzf /dl/libvncserver-${LIBVNC_VERSION}.tar.gz $v/COPYING; \
    deb() { echo "(Ubuntu's $1 $(dpkg-query -W -f '${Version}' "$1"))"; }; \
    { $t section "SDL3 ${SDL3_VERSION}" Zlib $s/LICENSE.txt; \
      $t section "SDL3 ${SDL3_VERSION} (its yuv2rgb)" BSD-3-Clause $s/src/video/yuv2rgb/LICENSE; \
      $t xmlcopyright "SDL3 ${SDL3_VERSION} (its Wayland protocol code)" MIT $s/wayland-protocols/*.xml; \
      $t section "GLib ${GLIB_VERSION}" "LGPL-2.1-or-later (LICENSES: of single files)" $g/COPYING $g/LICENSES/*; \
      $t section "LibVNCServer ${LIBVNC_VERSION} (libvncclient)" GPL-2.0-or-later $v/COPYING; \
      $t note "keycodemapdb (vmchamp-gpuview's key table, keymap.h)" GPL-2.0-or-later \
        "keymap.h is generated with keycodemapdb (https://gitlab.com/keycodemap/keycodemapdb, as shipped in QEMU's subprojects/keycodemapdb), used under GPL-2.0-or-later; the GPL-2.0 text is LibVNCServer's COPYING above."; \
      $t section "libffi $(deb libffi-dev)" "see the text" /usr/share/doc/libffi-dev/copyright; \
      $t section "PCRE2 $(deb libpcre2-dev)" "see the text" /usr/share/doc/libpcre2-dev/copyright; \
      $t section "zlib $(deb zlib1g-dev)" "see the text" /usr/share/doc/zlib1g-dev/copyright; \
      $t section "libwayland $(deb libwayland-dev) (only its header wayland-util.h)" "see the text" /usr/share/doc/libwayland-dev/copyright; \
    } > /third-party-gpuview.txt; cd / && rm -rf $l

FROM ${ALPINE} AS viewer-pack
RUN apk add --no-cache tar xz
ARG ALPINE
ARG UBUNTU
ARG GOARCH
ARG SDL3_VERSION
ARG SDL3_SHA256
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG MESON_VERSION
ARG MESON_SHA256
ARG LIBVNC_VERSION
ARG LIBVNC_SHA256
COPY --from=gpuview /vmchamp-gpuview /gpuview.txt /dpkg-gpuview.txt /third-party-gpuview.txt /
COPY tools/release/third-party.sh /usr/local/bin/
COPY tools/viewer-static/patches/ /patches/
# engine reads the "sdl3 <version>" line of VERSIONS.
RUN --network=none set -e; d=/out/${GOARCH}; mkdir -p $d; cp /vmchamp-gpuview $d/; chmod 0755 $d/vmchamp-gpuview; \
    { echo "sdl3 ${SDL3_VERSION} sha256:${SDL3_SHA256}"; \
      echo "glib ${GLIB_VERSION} sha256:${GLIB_SHA256}"; \
      echo "meson ${MESON_VERSION} sha256:${MESON_SHA256}"; \
      echo "libvncserver ${LIBVNC_VERSION} sha256:${LIBVNC_SHA256}"; \
      for p in /patches/*.patch; do echo "patch $(basename "$p") sha256:$(sha256sum < "$p" | cut -d' ' -f1)"; done; \
      echo "image ${ALPINE} (pack)"; \
      cat /gpuview.txt; echo "image ${UBUNTU} (gpuview)"; \
      echo; echo "# dpkg, gpuview stage"; cat /dpkg-gpuview.txt; } > $d/VERSIONS; \
    { echo "Licences of what vmchamp-gpuview links in (vmchamp's THIRD-PARTY.md, \"The viewer"; \
      echo "bundle\"; VERSIONS has every version). vmchamp-gpuview itself is vmchamp's"; \
      echo "(GPL-3.0-only). It links SDL3, GLib, libvncclient and Ubuntu's libffi, PCRE2"; \
      echo "and zlib statically, only glibc dynamically; libgcc (GCC) is GPL-3.0-or-later"; \
      echo "WITH GCC-exception-3.1, which asks for nothing here. The source of the GPL and LGPL"; \
      echo "parts is in each release's vmchamp-<version>-sources.tar.xz."; \
      cat /third-party-gpuview.txt; } > $d/THIRD-PARTY.txt; \
    third-party.sh check $d/THIRD-PARTY.txt SDL3 GLib LibVNCServer keycodemapdb libffi PCRE2 zlib libwayland; \
    cd $d && sha256sum THIRD-PARTY.txt VERSIONS vmchamp-gpuview > SHA256SUMS; \
    find . -exec touch -h -d @0 {} +; \
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - SHA256SUMS THIRD-PARTY.txt VERSIONS vmchamp-gpuview | \
      xz -9 -T1 -c > /out/viewer-${GOARCH}.tar.xz

# tools/viewer-static/build.sh's target.
FROM scratch AS viewer-static
COPY --from=viewer-pack /out/ /

# The viewer bundle a release embeds and ships, as the vmassets bundle
# above: the recorded one from bundlectx, or the one built here; either
# must have tools/viewer-static/viewer-<goarch>.sha256's sum.
FROM ${DEBIAN} AS viewer-recorded
ARG GOARCH
COPY --from=bundlectx viewer-${GOARCH}.tar.xz /bundle/
COPY tools/viewer-static/viewer-${GOARCH}.sha256 /bundle/
RUN --network=none cd /bundle && sha256sum -c --strict viewer-${GOARCH}.sha256 && rm viewer-${GOARCH}.sha256

FROM ${DEBIAN} AS viewer-built
ARG GOARCH
COPY --from=viewer-pack /out/viewer-${GOARCH}.tar.xz /bundle/
COPY --from=viewer-pack /out/${GOARCH}/VERSIONS /check/VERSIONS
COPY tools/viewer-static/viewer-${GOARCH}.sha256 tools/viewer-static/viewer-${GOARCH}.versions /check/
RUN --network=none cd /bundle && sha256sum -c --strict --status /check/viewer-${GOARCH}.sha256 || { \
      echo "the viewer bundle built here is not the one tools/viewer-static/viewer-${GOARCH}.sha256 records" >&2; \
      if diff -u /check/viewer-${GOARCH}.versions /check/VERSIONS >&2; then \
        echo "VERSIONS are the same: the build is not reproducible (a bug; docs/dev/viewer-static.md)" >&2; \
      else \
        echo "VERSIONS differ (above: - recorded, + built here). To take the new bundle: VIEWER_UPDATE=1 tools/viewer-static/build.sh ${GOARCH}, commit tools/viewer-static/viewer-${GOARCH}.sha256 and .versions (THIRD-PARTY.md too if a version there changed), then release again" >&2; \
      fi; exit 1; }

FROM viewer-${VIEWER_FROM} AS viewer-bundle

# The macOS bundle (vmchamp-krun with libkrun, signed ad hoc with the
# hypervisor entitlement and the hardened runtime): only a Mac builds it
# (tools/vmassets-darwin/build.sh: Apple's SDK and codesign), so a
# release never does. It is the recorded one, from bundlectx (release.sh
# fills it from the cache: an earlier release's asset, or a build on a
# Mac taken in with VMASSETS_URL), and must have the sum of
# tools/vmassets-darwin/vmassets-darwin-arm64.sha256.
FROM ${DEBIAN} AS darwin-bundle
COPY --from=bundlectx vmassets-darwin-arm64.tar.xz /bundle/
COPY tools/vmassets-darwin/vmassets-darwin-arm64.sha256 /bundle/
RUN --network=none cd /bundle && sha256sum -c --strict vmassets-darwin-arm64.sha256 && rm vmassets-darwin-arm64.sha256

# The arm64 emulator bundle (stage pack-tcg; arm64 vm machines on an
# amd64 host, the setting arch): the recorded one from bundlectx, as the
# macOS bundle. Its qemu stage needs QARCH=aarch64, so a release build
# never builds it beside the main bundle: release.sh puts it in the
# cache first (tools/vmassets.sh get --build tcg-arm64), and it must have
# the sum of tools/qemu-static/vmassets-tcg-arm64.sha256.
FROM ${DEBIAN} AS tcg-bundle
COPY --from=bundlectx vmassets-tcg-arm64.tar.xz /bundle/
COPY tools/qemu-static/vmassets-tcg-arm64.sha256 /bundle/
RUN --network=none cd /bundle && sha256sum -c --strict vmassets-tcg-arm64.sha256 && rm vmassets-tcg-arm64.sha256

# ---------------------------------------------------------------------
# The sources tarball: what the licences of the embedded programs ask
# for (tools/sources.sh), from the VERSIONS of the bundles above. cargo
# vendor runs here directly, in the bundle's Rust image (sources.sh
# compares rustc with VERSIONS).

FROM ${RUST} AS sources
RUN apk add --no-cache bash curl git tar xz coreutils
WORKDIR /src
COPY . .
COPY --from=bundle /bundle/ /bundle/
COPY --from=viewer-bundle /bundle/ /bundle/
COPY --from=qemu-src /dl/ tools/qemu-static/dl/
COPY --from=viewer-src /dl/ tools/viewer-static/dl/
ARG VERSION
ARG GOARCH
RUN VMASSETS_ENGINE=none VMCHAMP_SOURCES_WORK=/tmp/sources \
    tools/sources.sh --bundle /bundle/vmassets-${GOARCH}.tar.xz --viewer-bundle /bundle/viewer-${GOARCH}.tar.xz \
      --no-licence-check "${VERSION}" /out && rm -rf /tmp/sources

# ---------------------------------------------------------------------
# Go, the binary, the verifier.

FROM ${DEBIAN} AS go
# go mod download needs the CA certificates (Debian's signed apt).
# xz packs the linux/arm64 binary the macOS and Linux ones embed for arm64 machines.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates xz-utils && rm -rf /var/lib/apt/lists/*
ARG GO_VERSION
ARG GO_SHA256
ADD --checksum=sha256:${GO_SHA256} https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz /tmp/go.tar.gz
RUN --network=none tar -C /usr/local -xzf /tmp/go.tar.gz && rm /tmp/go.tar.gz
ENV PATH=/usr/local/go/bin:/root/go/bin:$PATH GOTOOLCHAIN=local CGO_ENABLED=0 GOFLAGS=-buildvcs=false
WORKDIR /src
# Only go.mod and go.sum: this layer stays cached until they change.
COPY go.mod go.sum ./
RUN go mod download && go mod verify

FROM go AS src
COPY . .
# From here on no network: GOPROXY=off makes a missing module an error.
ENV GOPROXY=off GOFLAGS="-buildvcs=false -mod=readonly"

FROM src AS minisig
RUN --network=none go build -trimpath -o /minisig ./tools/minisig

# The checks release.sh's preflight runs on HEAD before it tags:
# THIRD-PARTY-GO.txt and THIRD-PARTY.md up to date, THIRD-PARTY.md
# naming the bundle's versions.
FROM src AS check
RUN --network=none go run ./tools/licences -check && tools/sources.sh --check "0.0.0"

# The linux/arm64 vmchamp that arm64 machines run: those of the macOS
# binary, and the emulated arm64 vms of the Linux one (tag arm64tcg,
# internal/engine/guestbin, as ../../build.sh does).
FROM src AS guest-arm64
ARG VERSION
RUN --network=none mkdir /out && \
    GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=${VERSION}" \
      -o /out/vmchamp-linux-arm64 ./cmd/vmchamp && \
    xz -9 -T1 /out/vmchamp-linux-arm64

# The Linux binary embeds the bundle, the viewer bundle and, for arm64
# vm machines (setting arch, experimental), the emulator bundle and the
# linux/arm64 vmchamp (tag arm64tcg).
FROM src AS build
ARG GOARCH
COPY --from=bundle /bundle/vmassets-${GOARCH}.tar.xz internal/engine/vmassets/
COPY --from=viewer-bundle /bundle/viewer-${GOARCH}.tar.xz internal/engine/viewer/
COPY --from=tcg-bundle /bundle/vmassets-tcg-arm64.tar.xz internal/engine/vmassets/
COPY --from=guest-arm64 /out/vmchamp-linux-arm64.xz internal/engine/guestbin/
ARG VERSION
# THIRD-PARTY-GO.txt is the binary's (the licences of what it links).
# The bundles carry the licence texts of their parts (THIRD-PARTY.txt).
RUN --network=none tools/release/third-party.sh check-bundle internal/engine/vmassets/vmassets-${GOARCH}.tar.xz && \
    tools/release/third-party.sh check-bundle internal/engine/viewer/viewer-${GOARCH}.tar.xz && \
    tools/release/third-party.sh check-bundle internal/engine/vmassets/vmassets-tcg-arm64.tar.xz && \
    go run ./tools/licences -check && \
    GOOS=linux GOARCH=${GOARCH} go build -trimpath -tags vmassets,viewer,arm64tcg \
      -ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=${VERSION}" \
      -o /out/vmchamp-linux-${GOARCH} ./cmd/vmchamp && \
    cp THIRD-PARTY-GO.txt /out/ && /out/vmchamp-linux-${GOARCH} --version

# vmchamp for macOS on Apple Silicon: the macOS bundle, and the
# linux/arm64 vmchamp its machines run (internal/engine/guestbin, as
# ../../build.sh does on a Mac). Go's linker signs a darwin/arm64 binary
# ad hoc itself: it runs without codesign. Its Go modules are a subset of
# the Linux binary's (THIRD-PARTY-GO.txt covers them).
FROM src AS build-darwin
COPY --from=darwin-bundle /bundle/vmassets-darwin-arm64.tar.xz internal/engine/vmassets/
COPY --from=guest-arm64 /out/vmchamp-linux-arm64.xz internal/engine/guestbin/
ARG VERSION
RUN --network=none set -e; ld="-X github.com/wubbl0rz/VmChamp/internal/version.release=${VERSION}"; \
    tools/release/third-party.sh check-bundle internal/engine/vmassets/vmassets-darwin-arm64.tar.xz; \
    GOOS=darwin GOARCH=arm64 go build -trimpath -tags guestbin,vmassets -ldflags "$ld" \
      -o /out/vmchamp-darwin-arm64 ./cmd/vmchamp

# ---------------------------------------------------------------------
# The .deb and the .rpm (tools/nfpm.yaml): the binary, the completions
# it prints for its packaged path, the licence files.

FROM ${DEBIAN} AS nfpm
ARG NFPM_VERSION
ARG NFPM_SHA256
ADD --checksum=sha256:${NFPM_SHA256} https://github.com/goreleaser/nfpm/releases/download/v${NFPM_VERSION}/nfpm_${NFPM_VERSION}_Linux_x86_64.tar.gz /tmp/nfpm.tar.gz
RUN --network=none tar -xzf /tmp/nfpm.tar.gz -C /usr/local/bin nfpm && rm /tmp/nfpm.tar.gz

FROM nfpm AS packages
ARG GOARCH
WORKDIR /stage
COPY --from=build /out/vmchamp-linux-${GOARCH} vmchamp
COPY LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt tools/nfpm.yaml ./
ARG VERSION
ARG SOURCE_DATE_EPOCH
# The completions run the packaged /usr/bin/vmchamp (--path), not this
# one. The man pages are the guide's, written by the binary into
# man/man1 and man/man7 (dated by SOURCE_DATE_EPOCH) and gzipped without
# a name or time (-n); tools/nfpm.yaml's contents take man/man*/*.gz.
# The files get the tag's time, nfpm takes SOURCE_DATE_EPOCH for the
# rest: the packages are reproducible.
RUN --network=none set -e; \
    ./vmchamp completion bash --path /usr/bin/vmchamp > vmchamp.bash; \
    ./vmchamp completion zsh --path /usr/bin/vmchamp > _vmchamp; \
    ./vmchamp completion fish --path /usr/bin/vmchamp > vmchamp.fish; \
    ./vmchamp internal manpages man; \
    gzip -9n man/man1/*.1 man/man7/*.7; \
    find . -exec touch -h -d "@${SOURCE_DATE_EPOCH}" {} +; \
    mkdir /out; \
    VMCHAMP_VERSION=${VERSION} nfpm package -f nfpm.yaml -p deb -t /out/vmchamp_${VERSION}_${GOARCH}.deb; \
    VMCHAMP_VERSION=${VERSION} nfpm package -f nfpm.yaml -p rpm -t /out/vmchamp-${VERSION}-1.x86_64.rpm

# ---------------------------------------------------------------------
# SHA256SUMS of the ten release files (minisign signs it afterwards, on
# the maintainer's machine), and the AUR files with its sums.

FROM ${DEBIAN} AS sums
ARG GOARCH
ARG VERSION
WORKDIR /r
COPY --from=build /out/ ./
COPY --from=build-darwin /out/ ./
COPY --from=darwin-bundle /bundle/ ./
COPY --from=tcg-bundle /bundle/ ./
COPY --from=bundle /bundle/vmassets-${GOARCH}.tar.xz ./
COPY --from=viewer-bundle /bundle/viewer-${GOARCH}.tar.xz ./
COPY --from=sources /out/vmchamp-${VERSION}-sources.tar.xz ./
COPY --from=packages /out/ ./
RUN --network=none sha256sum vmchamp-linux-${GOARCH} vmassets-${GOARCH}.tar.xz viewer-${GOARCH}.tar.xz vmchamp-${VERSION}-sources.tar.xz \
      THIRD-PARTY-GO.txt vmchamp_${VERSION}_${GOARCH}.deb vmchamp-${VERSION}-1.x86_64.rpm \
      vmchamp-darwin-arm64 vmassets-darwin-arm64.tar.xz vmassets-tcg-arm64.tar.xz > SHA256SUMS

FROM ${ARCH} AS aur
WORKDIR /src
COPY . .
COPY --from=sums /r/SHA256SUMS /sums/
RUN --network=none mkdir /out && chown nobody: /out
ARG VERSION
# makepkg refuses root.
USER nobody
RUN --network=none HOME=/tmp tools/aur.sh --sums /sums/SHA256SUMS --out /out/aur "v${VERSION}"

# What release.sh gets in build/release/vX/.
FROM scratch AS out
COPY --from=sums /r/ /
COPY --from=aur /out/aur/ /aur/

# ---------------------------------------------------------------------
# The image of the signing container (tools/repo.sh --sign, release.sh
# runs it with --network none; the repo key never comes into it: it
# signs on the user's machine, gpgv here checks) and of the signature
# check (minisig verify).

FROM ${DEBIAN} AS repotools
RUN apt-get update && apt-get install -y --no-install-recommends gpg gpgv gpgconf apt-utils createrepo-c rpm && \
    rm -rf /var/lib/apt/lists/*
COPY --from=minisig /minisig /usr/local/bin/minisig
WORKDIR /src
COPY tools/repo.sh tools/repo-site.sh tools/pages-check.sh tools/repo-key.pub.asc tools/

# release.sh --test: the release tools' tests (tools/, the verifier), in
# the release's own tools, without network.
FROM repotools AS test
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates curl xz-utils util-linux gpg-agent && \
    rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
COPY --from=go /root/go/pkg/mod /gomod
COPY --from=nfpm /usr/local/bin/nfpm /usr/local/bin/nfpm
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local CGO_ENABLED=0 GOPROXY=off GOFLAGS="-buildvcs=false -mod=readonly" \
    GOMODCACHE=/gomod HOME=/tmp GOCACHE=/tmp/gocache TMPDIR=/tmp
COPY . .
# As nobody (makepkg, so aur.sh, refuses root); gpg-agent for the
# tests' throwaway keys (the fake signer, the user's machine).
USER nobody
RUN --network=none \
    go test -count=1 ./tools/... ./internal/upgrade/ ./internal/minisign/
