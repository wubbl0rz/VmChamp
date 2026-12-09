# Maintainer: wubbl0rz <30373916+wubbl0rz@users.noreply.github.com>
#
# Written by tools/aur.sh in https://github.com/wubbl0rz/VmChamp from
# tools/aur/vmchamp-git.PKGBUILD.
#
# vmchamp is built from git with Arch's go. The QEMU bundle it embeds
# (static QEMU, virtiofsd, vhost-device-vsock: tools/qemu-static, built
# with docker) is not built here: it is the one the checkout records in
# tools/qemu-static/vmassets-amd64.sha256, downloaded from the latest
# release and checked against that sum; if the checkout records a newer
# one, tools/vmassets.sh fetches it from the release that has it.

pkgname=vmchamp-git
pkgver=@PKGVER@
pkgrel=1
pkgdesc='Sandboxed VMs and containers for projects, tests and AI agents (QEMU embedded; git version)'
arch=('x86_64')
url='https://github.com/wubbl0rz/VmChamp'
license=('GPL-3.0-only')
makedepends=('git' 'go' 'curl')
optdepends=('docker: container machines'
            'podman: container machines (rootless)')
provides=("vmchamp=${pkgver}")
conflicts=('vmchamp')
# A static Go binary (vmchamp is the initramfs's /init of its vms, so no
# PIE, no cgo): nothing to strip, no debug package.
options=('!strip' '!debug')
source=("vmchamp::git+${url}.git"
        "vmassets-latest-amd64.tar.xz::${url}/releases/latest/download/vmassets-amd64.tar.xz")
# The bundle is checked in prepare() against the sum the checkout records.
sha256sums=('SKIP'
            'SKIP')

pkgver() {
  cd vmchamp
  # The VCS guidelines' form without the "v": v0.1.0-5-gabc1234 is
  # 0.1.0.r5.gabc1234. A pre-release's first "-" goes, as in vmchamp-bin:
  # v0.1.0-beta.2-5-gabc1234 is 0.1.0beta.2.r5.gabc1234 (vercmp: after
  # 0.1.0beta.2, before 0.1.0beta.3 and 0.1.0).
  git describe --long --tags --abbrev=7 --match 'v[0-9]*' |
    sed 's/^v//;s/^\([0-9]*\.[0-9]*\.[0-9]*\)-\(.*-[0-9]*-g[0-9a-f]*\)$/\1\2/;s/\([^-]*-g\)/r\1/;s/-/./g'
}

_goenv() {
  export GOPATH="${srcdir}/go"
  # go.mod's "go" line is the least Go it builds with; its "toolchain"
  # line is not downloaded.
  export GOTOOLCHAIN=local
  export GOFLAGS='-mod=readonly -modcacherw -trimpath'
  export CGO_ENABLED=0
}

prepare() {
  cd vmchamp
  _goenv
  go mod download

  local want cache
  want=$(cut -d' ' -f1 tools/qemu-static/vmassets-amd64.sha256)
  cache="${srcdir}/vmassets-cache"
  mkdir -p "${cache}"
  if [ "$(sha256sum <"${srcdir}/vmassets-latest-amd64.tar.xz" | cut -d' ' -f1)" = "${want}" ]; then
    cp "${srcdir}/vmassets-latest-amd64.tar.xz" "${cache}/${want}.tar.xz"
  else
    echo "the latest release's bundle is not the one this checkout records: looking in the other releases"
  fi
  VMASSETS_CACHE="${cache}" tools/vmassets.sh get amd64
}

build() {
  cd vmchamp
  _goenv
  go build -tags vmassets -o build/vmchamp ./cmd/vmchamp
}

package() {
  cd vmchamp
  install -Dm755 build/vmchamp "${pkgdir}/usr/bin/vmchamp"

  # The scripts run the installed vmchamp (--path), not the one in
  # ${pkgdir} that prints them.
  local vmchamp="${pkgdir}/usr/bin/vmchamp" shell file
  for shell in bash zsh fish; do
    case ${shell} in
      bash) file=/usr/share/bash-completion/completions/vmchamp ;;
      zsh) file=/usr/share/zsh/site-functions/_vmchamp ;;
      fish) file=/usr/share/fish/vendor_completions.d/vmchamp.fish ;;
    esac
    install -dm755 "${pkgdir}${file%/*}"
    "${vmchamp}" completion --path /usr/bin/vmchamp "${shell}" >"${pkgdir}${file}"
    if grep -qF "${pkgdir}" "${pkgdir}${file}" || ! grep -qF /usr/bin/vmchamp "${pkgdir}${file}"; then
      echo "${file} does not run /usr/bin/vmchamp" >&2
      return 1
    fi
  done

  install -Dm644 -t "${pkgdir}/usr/share/licenses/vmchamp" LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt
}
