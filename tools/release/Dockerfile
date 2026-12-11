# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#
# Everything a vmchamp release builds, in one multi-stage build
# (docs/dev/release.md). tools/release.sh runs it with the tag as the
# context, never the working tree:
#
#   git archive vX | docker buildx build -f tools/release/Dockerfile \
#     --build-arg VERSION=X --build-arg SOURCE_DATE_EPOCH=<the tag's commit time> \
#     --build-arg BUNDLE_FROM=recorded \
#     --build-context bundlectx=<folder with the recorded bundle> \
#     --target out --output type=local,dest=build/release/vX -
#
# tools/qemu-static/build.sh builds the target qemu-static of it (the
# vmassets bundle, checked against its record there).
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
# amd64; tools/qemu-static/build.sh passes arm64's (QARCH=aarch64,
# QEMU_FDT=--enable-fdt=internal: dtc at the commit in QEMU's dtc.wrap).
ARG QARCH=x86_64
ARG QEMU_FDT=--disable-fdt
ARG GOARCH=amd64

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

FROM ${ALPINE} AS qemu
RUN apk upgrade --no-cache && apk add --no-cache build-base python3 py3-setuptools py3-wheel py3-pip ninja meson pkgconf bash perl flex bison linux-headers xz \
    glib-dev glib-static pcre2-static libffi-dev zlib-dev zlib-static pixman-dev pixman-static \
    libseccomp-dev libseccomp-static gettext-static util-linux-static util-linux-dev git \
    libusb-dev
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QARCH
ARG QEMU_FDT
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
# has the static lib, built without udev.
RUN --network=none ./configure --prefix=/opt/qemu --static --target-list=${QARCH}-softmmu \
      --without-default-features --without-default-devices --with-devices-${QARCH}=vmchamp \
      --enable-kvm --disable-tcg --enable-seccomp --enable-vhost-user --disable-vhost-kernel \
      --enable-libusb --enable-pixman ${QEMU_FDT} --disable-download --disable-docs --disable-user --disable-tools --disable-werror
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
# The sources tarball: what the licences of the embedded programs ask
# for (tools/sources.sh), from the VERSIONS of the bundle above. cargo
# vendor runs here directly, in the bundle's Rust image (sources.sh
# compares rustc with VERSIONS).

FROM ${RUST} AS sources
RUN apk add --no-cache bash curl git tar xz coreutils
WORKDIR /src
COPY . .
COPY --from=bundle /bundle/ /bundle/
COPY --from=qemu-src /dl/ tools/qemu-static/dl/
ARG VERSION
ARG GOARCH
RUN VMASSETS_ENGINE=none VMCHAMP_SOURCES_WORK=/tmp/sources \
    tools/sources.sh --bundle /bundle/vmassets-${GOARCH}.tar.xz --no-licence-check "${VERSION}" /out && rm -rf /tmp/sources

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
ARG VERSION
# THIRD-PARTY-GO.txt is the binary's (the licences of what it links).
RUN --network=none go run ./tools/licences -check && \
    GOOS=linux GOARCH=${GOARCH} go build -trimpath -tags vmassets \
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
# SHA256SUMS of the six release files (minisign signs it afterwards, on
# the maintainer's machine), and the AUR files with its sums.

FROM ${DEBIAN} AS sums
ARG GOARCH
ARG VERSION
WORKDIR /r
COPY --from=build /out/ ./
COPY --from=bundle /bundle/vmassets-${GOARCH}.tar.xz ./
COPY --from=sources /out/vmchamp-${VERSION}-sources.tar.xz ./
COPY --from=packages /out/ ./
RUN --network=none sha256sum vmchamp-linux-${GOARCH} vmassets-${GOARCH}.tar.xz vmchamp-${VERSION}-sources.tar.xz \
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
