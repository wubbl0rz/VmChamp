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
ARG DEBIAN=debian:trixie-20261123-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
# The bundle's images (in its VERSIONS: a change is a new bundle). Each
# bundle stage runs apk upgrade first: every package it records in
# VERSIONS is then the branch's current one, those of the image too
# (upkeep's check).
ARG ALPINE=alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG RUST=rust:1.100.1-alpine3.24@sha256:18f976945a72e7862f00f6aa3b3c96e4abb0db4316dbb098498b0eb1b936c915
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
# no libintl). 2.90.2 (2026-11-25), sha256 as in download.gnome.org's
# glib-2.90.2.sha256sum, recomputed from the download (2026-12-17).
ARG GLIB_VERSION=2.90.2
ARG GLIB_SHA256=edf473b4f5ee70a31d2410622ee605dc4a2c8c46dbc0ec53c9abbaf3960232fd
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

# The viewer bundle's pins (tools/upkeep.sh reads them here): TigerVNC,
# FLTK (1.3: TigerVNC 1.16 refuses 1.4) and x.org's libraries Alpine
# ships without a static archive. The viewer stages build on ${ALPINE}.
ARG TIGERVNC_VERSION=1.16.2
ARG TIGERVNC_SHA256=b107c0c8b8a962594281690366c24186e95c2ea4a169acbc0076aa62ed01f467
ARG FLTK_VERSION=1.3.11
ARG FLTK_SHA256=92805abc84505e3e7e27aec775ab0754ecb4182fe2d8ff2a9d568ccdcb2811ac
ARG LIBXAU_VERSION=1.0.12
ARG LIBXAU_SHA256=74d0e4dfa3d39ad8939e99bda37f5967aba528211076828464d2777d477fc0fb
ARG LIBXDMCP_VERSION=1.1.5
ARG LIBXDMCP_SHA256=d8a5222828c3adab70adf69a5583f1d32eb5ece04304f7f8392b6a353aa2228c
ARG LIBXRENDER_VERSION=0.9.13
ARG LIBXRENDER_SHA256=3fe88c609df6782e1e7af2e4de36b2563d70cd70ff7dcb1cda561ad64912bb64
ARG LIBXFIXES_VERSION=6.0.2
ARG LIBXFIXES_SHA256=39f115d72d9c5f8111e4684164d3d68cc1fd21f9b27ff2401b08fddfc0f409ba
ARG LIBXFT_VERSION=2.3.9
ARG LIBXFT_SHA256=60a25b78945ed6932635b3bb1899a517d31df7456e69867ffba27f89ff3976f5
ARG LIBXCURSOR_VERSION=1.2.3
ARG LIBXCURSOR_SHA256=fde9402dd4cfe79da71e2d96bb980afc5e6ff4f8a7d74c159e1966afb2b2c2c0
ARG LIBXINERAMA_VERSION=1.1.6
ARG LIBXINERAMA_SHA256=d00fc1599c303dc5cbc122b8068bdc7405d6fcb19060f4597fc51bd3a8be51d7
ARG LIBXRANDR_VERSION=1.5.5
ARG LIBXRANDR_SHA256=72b922c2e765434e9e9f0960148070bd4504b288263e2868a4ccce1b7cf2767a
ARG LIBXDAMAGE_VERSION=1.1.7
ARG LIBXDAMAGE_SHA256=127067f521d3ee467b97bcb145aeba1078e2454d448e8748eb984d5b397bde24
# The GPU viewer (tools/gpuview) links SDL3 and GLib statically and only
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
# says why); the GPU memory budget's own test (no GPU needed) runs here.
COPY tools/qemu-static/patches/virglrenderer-*.patch /vpatches/
RUN --network=none if [ "${QARCH}" = x86_64 ]; then cd /src/virglrenderer && \
      for p in /vpatches/*.patch; do patch -p1 < "$p"; done && \
      cc -std=c11 -Wall -Wextra -Werror -o /tmp/drm_mem_budget_test src/drm/drm_mem_budget_test.c && \
      /tmp/drm_mem_budget_test && rm /tmp/drm_mem_budget_test && \
      meson setup b --prefix=/opt/dep --libdir=lib --buildtype=release --default-library=static -Dplatforms= \
        -Ddrm-renderers=amdgpu-experimental -Dvenus=false -Dvideo=false -Dtests=false -Dtracing=none >/dev/null && \
      ninja -C b install >/dev/null && cd .. && rm -rf virglrenderer; fi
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
COPY --from=qemu /opt/qemu/bin/qemu-system-${QARCH} /out/${GOARCH}/
COPY --from=qemu /opt/share/ /out/${GOARCH}/share/
COPY --from=qemu /opt/apk-qemu.txt /
COPY --from=virtiofsd /virtiofsd /apk-virtiofsd.txt /
COPY --from=vsock /vhost-device-vsock /rustc-vsock.txt /
COPY tools/qemu-static/patches/*.patch /patches/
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
    cd $d && find . -type f ! -name SHA256SUMS | sed 's|^\./||' | sort | xargs sha256sum > SHA256SUMS; \
    find . -exec touch -h -d @0 {} +; \
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - SHA256SUMS VERSIONS share qemu-system-${QARCH} vhost-device-vsock virtiofsd | \
      xz -9 -T1 -c > /out/vmassets-${GOARCH}.tar.xz

# tools/qemu-static/build.sh's target: the bundle and its unpacked
# files; build.sh compares them with the record.
FROM scratch AS qemu-static
COPY --from=pack /out/ /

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
# The viewer bundle: TigerVNC's vncviewer, fully static (musl, FLTK 1.3,
# X11 + Xft; no TLS, RSA-AES, H.264 or translations: it only ever talks
# to the user's own 0600 Unix socket of an ssh forward). Beside it
# vmchamp-gpuview (stage gpuview), the viewer of GPU machines, dynamic.
# docs/dev/viewer-static.md; tools/viewer-static/build.sh builds the
# target viewer-static. Its pins are at the top.


# The tarballs, checked by ADD; the sources tarball takes them from here.
FROM ${DEBIAN} AS viewer-src
ARG TIGERVNC_VERSION
ARG TIGERVNC_SHA256
ARG FLTK_VERSION
ARG FLTK_SHA256
ARG LIBXAU_VERSION
ARG LIBXAU_SHA256
ARG LIBXDMCP_VERSION
ARG LIBXDMCP_SHA256
ARG LIBXRENDER_VERSION
ARG LIBXRENDER_SHA256
ARG LIBXFIXES_VERSION
ARG LIBXFIXES_SHA256
ARG LIBXFT_VERSION
ARG LIBXFT_SHA256
ARG LIBXCURSOR_VERSION
ARG LIBXCURSOR_SHA256
ARG LIBXINERAMA_VERSION
ARG LIBXINERAMA_SHA256
ARG LIBXRANDR_VERSION
ARG LIBXRANDR_SHA256
ARG LIBXDAMAGE_VERSION
ARG LIBXDAMAGE_SHA256
# TigerVNC publishes no source tarball: GitHub's archive of the tag.
ADD --checksum=sha256:${TIGERVNC_SHA256} https://github.com/TigerVNC/tigervnc/archive/refs/tags/v${TIGERVNC_VERSION}.tar.gz /dl/tigervnc-${TIGERVNC_VERSION}.tar.gz
ADD --checksum=sha256:${FLTK_SHA256} https://github.com/fltk/fltk/releases/download/release-${FLTK_VERSION}/fltk-${FLTK_VERSION}-source.tar.gz /dl/
ADD --checksum=sha256:${LIBXAU_SHA256} https://www.x.org/releases/individual/lib/libXau-${LIBXAU_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXDMCP_SHA256} https://www.x.org/releases/individual/lib/libXdmcp-${LIBXDMCP_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXRENDER_SHA256} https://www.x.org/releases/individual/lib/libXrender-${LIBXRENDER_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXFIXES_SHA256} https://www.x.org/releases/individual/lib/libXfixes-${LIBXFIXES_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXFT_SHA256} https://www.x.org/releases/individual/lib/libXft-${LIBXFT_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXCURSOR_SHA256} https://www.x.org/releases/individual/lib/libXcursor-${LIBXCURSOR_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXINERAMA_SHA256} https://www.x.org/releases/individual/lib/libXinerama-${LIBXINERAMA_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXRANDR_SHA256} https://www.x.org/releases/individual/lib/libXrandr-${LIBXRANDR_VERSION}.tar.xz /dl/xlib/
ADD --checksum=sha256:${LIBXDAMAGE_SHA256} https://www.x.org/releases/individual/lib/libXdamage-${LIBXDAMAGE_VERSION}.tar.xz /dl/xlib/
# The GPU viewer's: SDL3, GLib (LGPL, linked in: its source ships), meson.
ARG SDL3_VERSION
ARG SDL3_SHA256
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG MESON_VERSION
ARG MESON_SHA256
ADD --checksum=sha256:${SDL3_SHA256} https://github.com/libsdl-org/SDL/releases/download/release-${SDL3_VERSION}/SDL3-${SDL3_VERSION}.tar.gz /dl/gpuview/
ADD --checksum=sha256:${GLIB_SHA256} https://download.gnome.org/sources/glib/${GLIB_VERSION%.*}/glib-${GLIB_VERSION}.tar.xz /dl/gpuview/
ADD --checksum=sha256:${MESON_SHA256} https://github.com/mesonbuild/meson/releases/download/${MESON_VERSION}/meson-${MESON_VERSION}.tar.gz /dl/gpuview/

FROM ${ALPINE} AS viewer
RUN apk upgrade --no-cache && apk add --no-cache build-base cmake samurai pkgconf perl linux-headers \
    xorgproto xtrans util-macros libx11-dev libx11-static libxcb-dev libxcb-static libxext-dev libxext-static \
    libxi-dev libxi-static fontconfig-dev fontconfig-static freetype-dev freetype-static expat-dev expat-static \
    libpng-dev libpng-static zlib-dev zlib-static bzip2-dev bzip2-static brotli-dev brotli-static \
    libjpeg-turbo-dev libjpeg-turbo-static pixman-dev pixman-static linux-pam-dev
SHELL ["/bin/sh", "-e", "-c"]
ARG TIGERVNC_VERSION
ARG FLTK_VERSION
COPY --from=viewer-src /dl/ /dl/
# -ffile-prefix-map: no build path in the binary (reproducible).
ENV CFLAGS="-Os -ffunction-sections -fdata-sections -ffile-prefix-map=/src/=" \
    CXXFLAGS="-Os -ffunction-sections -fdata-sections -ffile-prefix-map=/src/="
WORKDIR /src
# In the order they need each other.
RUN --network=none for l in libXau libXdmcp libXrender libXfixes libXft libXcursor libXinerama libXrandr libXdamage; do \
      t=$(echo /dl/xlib/$l-[0-9]*.tar.xz); tar xf "$t"; d=$(basename "$t" .tar.xz); \
      (cd "$d" && ./configure -q --prefix=/usr --enable-static --disable-shared >/dev/null && \
        make -s -j"$(nproc)" >/dev/null && make -s install >/dev/null); \
      rm -rf "$d"; done
# CMake finds only static archives: set after project() (a -D of it loses
# against CMake's platform files). TigerVNC wants PAM even for the viewer
# alone (headers; the empty archive is never linked into it).
RUN --network=none echo 'set(CMAKE_FIND_LIBRARY_SUFFIXES .a)' > /src/static.cmake && ar rcs /src/libpam.a && \
    pkg-config --static --libs xft fontconfig freetype2 xcursor xinerama xrandr xfixes xdamage xi xext x11 xcb xrender libpng zlib > /src/libs && \
    echo "-Wl,--start-group $(cat /src/libs) -lXau -lXdmcp -lbz2 -lbrotlidec -lbrotlicommon -lstdc++ -Wl,--end-group" > /src/libs
RUN --network=none tar xf /dl/fltk-${FLTK_VERSION}-source.tar.gz && cd fltk-${FLTK_VERSION} && LIBS=$(cat /src/libs) && \
    cmake -G Ninja -B b -DCMAKE_BUILD_TYPE=MinSizeRel -DCMAKE_INSTALL_PREFIX=/usr -DCMAKE_PROJECT_INCLUDE=/src/static.cmake \
      -DCMAKE_EXE_LINKER_FLAGS=-static -DCMAKE_CXX_STANDARD_LIBRARIES="$LIBS" -DCMAKE_C_STANDARD_LIBRARIES="$LIBS" \
      -DOPTION_BUILD_SHARED_LIBS=OFF -DOPTION_USE_XFT=ON -DOPTION_USE_PANGO=OFF -DOPTION_USE_GL=OFF -DOPTION_CAIRO=OFF \
      -DOPTION_BUILD_FLUID=OFF -DFLTK_BUILD_TEST=OFF -DFLTK_BUILD_EXAMPLES=OFF -DFLTK_BUILD_FLUID=OFF \
      -DOPTION_BUILD_HTML_DOCUMENTATION=OFF -DOPTION_BUILD_PDF_DOCUMENTATION=OFF \
      -DOPTION_USE_SYSTEM_LIBJPEG=ON -DOPTION_USE_SYSTEM_LIBPNG=ON -DOPTION_USE_SYSTEM_ZLIB=ON >/dev/null && \
    cmake --build b >/dev/null && cmake --install b >/dev/null && cd .. && rm -rf fltk-${FLTK_VERSION}
# vncviewer shows its build time ("Built on"): SOURCE_DATE_EPOCH, which
# CMake takes, is the tag's commit time (the archive's mtimes).
RUN --network=none tar xf /dl/tigervnc-${TIGERVNC_VERSION}.tar.gz && cd tigervnc-${TIGERVNC_VERSION} && LIBS=$(cat /src/libs) && \
    export SOURCE_DATE_EPOCH=$(stat -c %Y CMakeLists.txt) && \
    cmake -G Ninja -B b -DCMAKE_BUILD_TYPE=MinSizeRel -DCMAKE_PROJECT_INCLUDE=/src/static.cmake -DBUILD_VIEWER=ON -DBUILD_JAVA=OFF \
      -DENABLE_NLS=OFF -DENABLE_GNUTLS=OFF -DENABLE_NETTLE=OFF -DENABLE_H264=OFF -DENABLE_WAYLAND=OFF \
      -DPAM_LIBRARY=/src/libpam.a -DPAM_INCLUDE_DIR=/usr/include \
      -DCMAKE_EXE_LINKER_FLAGS="-static -Wl,--gc-sections -s" -DCMAKE_REQUIRED_LINK_OPTIONS=-static \
      -DCMAKE_CXX_STANDARD_LIBRARIES="$LIBS" -DCMAKE_C_STANDARD_LIBRARIES="$LIBS" >/dev/null && \
    cmake --build b --target vncviewer >/dev/null && cp b/vncviewer/vncviewer /vncviewer && cd .. && rm -rf tigervnc-${TIGERVNC_VERSION} && \
    if readelf -lW /vncviewer | grep -q INTERP || readelf -dW /vncviewer | grep -q NEEDED; then echo "vncviewer is not static" >&2; exit 1; fi && \
    apk info -v 2>/dev/null | sort > /apk-viewer.txt

# vmchamp-gpuview (tools/gpuview): C on SDL3 (window, GL, input) and
# GLib's GDBus (QEMU's D-Bus display), both linked in; dynamic only
# against glibc (libc, libm): SDL3 loads the host's Wayland, X11, libdecor
# and EGL at run time, which the dmabuf import needs anyway. The -dev
# packages are only the headers SDL3 compiles against. apt-get upgrade
# first, as apk upgrade in the Alpine stages: VERSIONS lists every package
# (a change is a new bundle). It records the glibc the binary needs (its
# symbol versions) and the libraries it links.
FROM ${UBUNTU} AS gpuview
RUN export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get upgrade -y --no-install-recommends && \
    apt-get install -y --no-install-recommends gcc libc6-dev pkg-config binutils cmake ninja-build python3 xz-utils \
      libffi-dev libpcre2-dev zlib1g-dev \
      libwayland-dev wayland-protocols libxkbcommon-dev libegl-dev libgles-dev libgl-dev libdecor-0-dev \
      libx11-dev libxext-dev libxrandr-dev libxcursor-dev libxfixes-dev libxi-dev libxss-dev libxtst-dev && \
    rm -rf /var/lib/apt/lists/*
ARG SDL3_VERSION
ARG GLIB_VERSION
ARG MESON_VERSION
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
COPY tools/gpuview/ /src/
WORKDIR /src
# -ffile-prefix-map, no build id, stripped: the same bytes for the same
# packages. Only libc and libm dynamic, else it fails.
RUN --network=none set -e; export PKG_CONFIG_PATH=/opt/glib/lib/pkgconfig:/opt/sdl/lib/pkgconfig; \
    libs=$(pkg-config --static --libs-only-l gio-2.0 gio-unix-2.0 sdl3 | tr ' ' '\n' | grep -v -x -e -lm -e -lpthread -e -latomic -e -ldl -e -lrt | tr '\n' ' '); \
    gcc -O2 -g0 -Wall -ffile-prefix-map=/src/= -ffunction-sections -fdata-sections -o /vmchamp-gpuview gpuview.c src_dbus.c \
      $(pkg-config --cflags gio-2.0 gio-unix-2.0 sdl3) -L/opt/glib/lib -L/opt/sdl/lib -Wl,-Bstatic $libs -Wl,-Bdynamic \
      -lm -pthread -ldl -Wl,--gc-sections -Wl,--as-needed -Wl,--build-id=none -s; \
    links=$(readelf -dW /vmchamp-gpuview | sed -n 's/.*Shared library: \[\(.*\)\]/\1/p' | tr '\n' ' ' | sed 's/ $//'); \
    [ "$links" = "libm.so.6 libc.so.6" ] || { echo "vmchamp-gpuview links $links" >&2; exit 1; }; \
    glibc=$(objdump -T /vmchamp-gpuview | sed -n 's/.*GLIBC_\([0-9.]*\).*/\1/p' | sort -uV | tail -1); \
    { for f in *; do echo "gpuview-src $f sha256:$(sha256sum "$f" | cut -d' ' -f1)"; done; \
      echo "gpuview needs glibc >= $glibc and the host's GL driver (EGL); SDL3 $(pkg-config --modversion sdl3), GLib $(pkg-config --modversion glib-2.0) linked in"; \
      echo "gpuview links $links"; \
    } > /gpuview.txt; \
    dpkg-query -W -f '${Package}-${Version}\n' | sort > /dpkg-gpuview.txt

FROM ${ALPINE} AS viewer-pack
RUN apk add --no-cache tar xz
ARG ALPINE
ARG UBUNTU
ARG GOARCH
ARG TIGERVNC_VERSION
ARG TIGERVNC_SHA256
ARG FLTK_VERSION
ARG FLTK_SHA256
ARG LIBXAU_VERSION
ARG LIBXAU_SHA256
ARG LIBXDMCP_VERSION
ARG LIBXDMCP_SHA256
ARG LIBXRENDER_VERSION
ARG LIBXRENDER_SHA256
ARG LIBXFIXES_VERSION
ARG LIBXFIXES_SHA256
ARG LIBXFT_VERSION
ARG LIBXFT_SHA256
ARG LIBXCURSOR_VERSION
ARG LIBXCURSOR_SHA256
ARG LIBXINERAMA_VERSION
ARG LIBXINERAMA_SHA256
ARG LIBXRANDR_VERSION
ARG LIBXRANDR_SHA256
ARG LIBXDAMAGE_VERSION
ARG LIBXDAMAGE_SHA256
ARG SDL3_VERSION
ARG SDL3_SHA256
ARG GLIB_VERSION
ARG GLIB_SHA256
ARG MESON_VERSION
ARG MESON_SHA256
COPY --from=viewer /vncviewer /apk-viewer.txt /
COPY --from=gpuview /vmchamp-gpuview /gpuview.txt /dpkg-gpuview.txt /
# engine reads the "tigervnc <version>" line of VERSIONS.
RUN --network=none set -e; d=/out/${GOARCH}; mkdir -p $d; cp /vncviewer /vmchamp-gpuview $d/; chmod 0755 $d/vncviewer $d/vmchamp-gpuview; \
    { echo "tigervnc ${TIGERVNC_VERSION} sha256:${TIGERVNC_SHA256}"; \
      echo "fltk ${FLTK_VERSION} sha256:${FLTK_SHA256}"; \
      echo "libXau ${LIBXAU_VERSION} sha256:${LIBXAU_SHA256}"; \
      echo "libXdmcp ${LIBXDMCP_VERSION} sha256:${LIBXDMCP_SHA256}"; \
      echo "libXrender ${LIBXRENDER_VERSION} sha256:${LIBXRENDER_SHA256}"; \
      echo "libXfixes ${LIBXFIXES_VERSION} sha256:${LIBXFIXES_SHA256}"; \
      echo "libXft ${LIBXFT_VERSION} sha256:${LIBXFT_SHA256}"; \
      echo "libXcursor ${LIBXCURSOR_VERSION} sha256:${LIBXCURSOR_SHA256}"; \
      echo "libXinerama ${LIBXINERAMA_VERSION} sha256:${LIBXINERAMA_SHA256}"; \
      echo "libXrandr ${LIBXRANDR_VERSION} sha256:${LIBXRANDR_SHA256}"; \
      echo "libXdamage ${LIBXDAMAGE_VERSION} sha256:${LIBXDAMAGE_SHA256}"; \
      echo "sdl3 ${SDL3_VERSION} sha256:${SDL3_SHA256}"; \
      echo "glib ${GLIB_VERSION} sha256:${GLIB_SHA256}"; \
      echo "meson ${MESON_VERSION} sha256:${MESON_SHA256}"; \
      echo "image ${ALPINE} (viewer, pack)"; \
      cat /gpuview.txt; echo "image ${UBUNTU} (gpuview)"; \
      echo; echo "# apk, viewer stage"; cat /apk-viewer.txt; \
      echo; echo "# dpkg, gpuview stage"; cat /dpkg-gpuview.txt; } > $d/VERSIONS; \
    cd $d && sha256sum VERSIONS vncviewer vmchamp-gpuview > SHA256SUMS; \
    find . -exec touch -h -d @0 {} +; \
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - SHA256SUMS VERSIONS vmchamp-gpuview vncviewer | \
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
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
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

FROM src AS build
ARG GOARCH
COPY --from=bundle /bundle/vmassets-${GOARCH}.tar.xz internal/engine/vmassets/
COPY --from=viewer-bundle /bundle/viewer-${GOARCH}.tar.xz internal/engine/viewer/
ARG VERSION
# THIRD-PARTY-GO.txt is the binary's (the licences of what it links).
RUN --network=none go run ./tools/licences -check && \
    GOOS=linux GOARCH=${GOARCH} go build -trimpath -tags vmassets,viewer \
      -ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=${VERSION}" \
      -o /out/vmchamp-linux-${GOARCH} ./cmd/vmchamp && \
    cp THIRD-PARTY-GO.txt /out/ && /out/vmchamp-linux-${GOARCH} --version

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
# SHA256SUMS of the seven release files (minisign signs it afterwards, on
# the maintainer's machine), and the AUR files with its sums.

FROM ${DEBIAN} AS sums
ARG GOARCH
ARG VERSION
WORKDIR /r
COPY --from=build /out/ ./
COPY --from=bundle /bundle/vmassets-${GOARCH}.tar.xz ./
COPY --from=viewer-bundle /bundle/viewer-${GOARCH}.tar.xz ./
COPY --from=sources /out/vmchamp-${VERSION}-sources.tar.xz ./
COPY --from=packages /out/ ./
RUN --network=none sha256sum vmchamp-linux-${GOARCH} vmassets-${GOARCH}.tar.xz viewer-${GOARCH}.tar.xz vmchamp-${VERSION}-sources.tar.xz \
      THIRD-PARTY-GO.txt vmchamp_${VERSION}_${GOARCH}.deb vmchamp-${VERSION}-1.x86_64.rpm > SHA256SUMS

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
COPY tools/repo.sh tools/repo-site.sh tools/repo-key.pub.asc tools/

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
