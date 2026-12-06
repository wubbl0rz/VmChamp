# Static musl qemu-system-<arch> with only vmchamp's devices, its ROMs, a
# static virtiofsd and a static vhost-device-vsock. build.sh passes the
# pins; see docs/qemu-static.md.
# By digest (of the multi-arch index): a tag can move. Each build stage
# runs apk upgrade first: every package it records in VERSIONS is then
# the branch's current one, those of the image too (upkeep's check).
ARG ALPINE=alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG RUST=rust:1.100.1-alpine3.24@sha256:18f976945a72e7862f00f6aa3b3c96e4abb0db4316dbb098498b0eb1b936c915

FROM ${ALPINE} AS qemu
RUN apk upgrade --no-cache && apk add --no-cache build-base python3 py3-setuptools ninja meson pkgconf bash perl flex bison linux-headers xz \
    glib-dev glib-static pcre2-static libffi-dev zlib-dev zlib-static pixman-dev pixman-static \
    libseccomp-dev libseccomp-static gettext-static util-linux-static util-linux-dev git
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
ARG QEMU_VERSION
ARG QEMU_SHA256
ARG QARCH
# --disable-fdt (x86) or --enable-fdt=internal: dtc at the commit in QEMU's dtc.wrap.
ARG QEMU_FDT
COPY dl/qemu-${QEMU_VERSION}.tar.xz /src/
RUN cd /src && echo "${QEMU_SHA256}  qemu-${QEMU_VERSION}.tar.xz" | sha256sum -c && tar xf qemu-${QEMU_VERSION}.tar.xz
WORKDIR /src/qemu-${QEMU_VERSION}
# vmchamp's patches (patches/qemu-*.patch, each says why).
COPY patches/qemu-*.patch /patches/
RUN for p in /patches/*.patch; do patch -p1 < "$p"; done
COPY devices/${QARCH}.mak configs/devices/${QARCH}-softmmu/vmchamp.mak
RUN ./configure --prefix=/opt/qemu --static --target-list=${QARCH}-softmmu \
      --without-default-features --without-default-devices --with-devices-${QARCH}=vmchamp \
      --enable-kvm --disable-tcg --enable-seccomp --enable-vhost-user --disable-vhost-kernel \
      --enable-pixman ${QEMU_FDT} --disable-docs --disable-user --disable-tools --disable-werror
# The build tree goes in the same step: the layer stays small.
RUN make -j"$(nproc)" && make install && strip /opt/qemu/bin/qemu-system-${QARCH} && rm -rf build
RUN mkdir -p /opt/share && if [ "${QARCH}" = x86_64 ]; then \
      cp /opt/qemu/share/qemu/bios-256k.bin /opt/qemu/share/qemu/linuxboot_dma.bin /opt/share/; fi && \
    apk info -v 2>/dev/null | sort > /opt/apk-qemu.txt

FROM ${RUST} AS virtiofsd
RUN apk upgrade --no-cache && apk add --no-cache git libcap-ng-static libseccomp-static musl-dev
ARG VIRTIOFSD_TAG
ARG VIRTIOFSD_COMMIT
RUN git clone --depth 1 --branch "${VIRTIOFSD_TAG}" https://gitlab.com/virtio-fs/virtiofsd.git /src && \
    test "$(git -C /src rev-parse HEAD)" = "${VIRTIOFSD_COMMIT}"
WORKDIR /src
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
COPY patches/vhost-device-vsock-*.patch /patches/
RUN for p in /patches/*.patch; do git apply "$p"; done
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
COPY patches/*.patch /patches/
# status reads the "qemu <version>", "virtiofsd <tag>" and
# "vhost-device-vsock <version>" lines of VERSIONS (engine.parseVersions),
# without extracting the bundle.
RUN set -e; d=/out/${GOARCH}; cp /virtiofsd /vhost-device-vsock $d/; \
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

FROM scratch
COPY --from=pack /out/ /
