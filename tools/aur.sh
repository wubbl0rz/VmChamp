#!/bin/sh
# Writes the AUR packages of a release into build/aur/:
#
#   tools/aur.sh [--out DIR] v1.4.2
#
#   build/aur/vmchamp-bin/{PKGBUILD,.SRCINFO}  the release's binary
#   build/aur/vmchamp-git/{PKGBUILD,.SRCINFO}  built from git (pkgver of
#                                              the tag; makepkg updates it)
#
# vmchamp-bin's sums are those of the release's SHA256SUMS, after its
# signature SHA256SUMS.minisig2 verified with minisign 2 against the
# release key in internal/upgrade/release.go (the one self upgrade
# checks) and its trusted comment named this version. The licence files
# (LICENSE, THIRD-PARTY.md, THIRD-PARTY-GO.txt when the release has no
# asset of it) are the tag's, from raw.githubusercontent.com, summed from
# the tag here: the tag must be in this clone.
#
# The version for pacman: v0.1.0-beta.2 is pkgver 0.1.0beta.2 (vercmp
# sorts it before 0.1.0 and beta.10, after alpha); the tag stays in
# _tag for the URLs.
#
# .SRCINFO comes from makepkg --printsrcinfo: the host's makepkg, else
# one in an archlinux container (docker, else podman; AUR_ENGINE picks).
# Nothing is pushed: the end prints the commands to publish.
#
#   AUR_RELEASES  another base for the releases (tests; also file://)
#   AUR_RAW       another base for the tag's files (tests; also file://)
set -eu
cd "$(dirname "$0")/.."

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/aur.sh [--out DIR] v1.2.3"
out=build/aur
tag=
next=
for a; do
	if [ "$next" = out ]; then
		next=
		out=$a
		continue
	fi
	case $a in
	--help | -h)
		sed -n '2,/^set -eu$/{/^set -eu$/d;s/^# \{0,1\}//;p}' "$0"
		exit 0
		;;
	--out) next=out ;;
	--out=*) out=${a#*=} ;;
	-*) die "unknown option $a" "$usage" ;;
	*)
		[ -z "$tag" ] || die "one version only" "$usage"
		tag=v${a#v}
		;;
	esac
done
[ -z "$next" ] || die "--out needs a folder" "$usage"
[ -n "$tag" ] || die "which release?" "$usage"
version=${tag#v}
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
echo "$version" | grep -Eq "$semver" || die "$tag is no version" "a version is v1.2.3 or v1.3.0-beta.2"

# pkgver: the first "-" goes (0.1.0-beta.2 is 0.1.0beta.2: vercmp puts it
# before 0.1.0; 0.1.0.beta.2 or 0.1.0_beta.2 would sort after it), any
# other "-" is a "." (pacman takes no "-" in a version).
case $version in
*-*) pkgver=${version%%-*}$(echo "${version#*-}" | tr - .) ;;
*) pkgver=$version ;;
esac

releases=${AUR_RELEASES:-https://github.com/wubbl0rz/VmChamp/releases}
raw=${AUR_RAW:-https://raw.githubusercontent.com/wubbl0rz/VmChamp}

PATH=${XDG_CACHE_HOME:-$HOME/.cache}/vmchamp-release/bin:$PATH
for t in git curl sha256sum; do
	command -v "$t" >/dev/null || die "missing: $t"
done
mver=
command -v minisign >/dev/null && mver=$(minisign -v 2>/dev/null | sed -n '1s/^minisign //p')
case $mver in
[2-9].* | [1-9][0-9]*) ;;
*) die "missing: minisign 2${mver:+ (have $mver)} (checks the release's SHA256SUMS)" \
	"tools/release.sh --install-tools --dry-run installs it into ~/.cache/vmchamp-release" ;;
esac
git rev-parse -q --verify "refs/tags/$tag" >/dev/null ||
	die "no tag $tag here: the licence files are summed from it" "git fetch --tags <the GitHub remote>"
commit=$(git rev-parse --short=7 "$tag^{commit}")
relkey=$(sed -n 's/^var releaseKey = "\(.*\)"$/\1/p' internal/upgrade/release.go)
[ -n "$relkey" ] || die "no release key in internal/upgrade/release.go"

work=$(mktemp -d "${TMPDIR:-/tmp}/vmchamp-aur.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

# --- the release's sums, verified ---
for f in SHA256SUMS SHA256SUMS.minisig2; do
	curl -fsSL --connect-timeout 20 --max-time 120 -o "$work/$f" "$releases/download/$tag/$f" ||
		die "cannot download $releases/download/$tag/$f" "is $tag released (signed with minisign 2)?"
done
said=$(minisign -V -P "$relkey" -m "$work/SHA256SUMS" -x "$work/SHA256SUMS.minisig2" 2>&1) ||
	die "$tag's SHA256SUMS does not verify with the release key in internal/upgrade/release.go" "$said"
echo "$said" | grep -qx "Trusted comment: vmchamp $version" ||
	die "$tag's SHA256SUMS is signed for another version" "$said"
listed() { awk -v f="$1" '$2 == f || $2 == "*" f { print $1; exit }' "$work/SHA256SUMS"; }
binsum=$(listed vmchamp-linux-amd64)
[ -n "$binsum" ] || die "$tag's SHA256SUMS lists no vmchamp-linux-amd64"
echo "$tag: SHA256SUMS signed by the release key, for vmchamp $version"

# --- the licence files ---
# The source and sum lines for the template: one per file, indented, the
# first without its indent and the last without a newline (the template
# has "        @SOURCES@)").
licences=
sources=
sums=
add() { # add <file> <url> <sum>
	licences="$licences '$1'"
	sources="$sources
        \"$1-\${pkgver}::$2\""
	sums="$sums
            '$3'"
}
for f in LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt; do
	s=
	if [ "$f" = THIRD-PARTY-GO.txt ] && s=$(listed "$f") && [ -n "$s" ]; then
		add "$f" "\${url}/releases/download/\${_tag}/$f" "$s"
	elif git cat-file -e "$tag:$f" 2>/dev/null; then
		s=$(git show "$tag:$f" | sha256sum | cut -d' ' -f1)
		add "$f" "$raw/\${_tag}/$f" "$s"
	elif [ "$f" = LICENSE ]; then
		die "$tag has no LICENSE"
	else
		echo "note: $tag has no $f (neither an asset nor in the tag): not packaged"
	fi
done
sources=${sources#?        }
sums=${sums#?            }
licences=${licences# }

# --- the PKGBUILDs ---
# fill <template> <pkgver>: the template with its placeholders replaced
# (awk: no sed quoting of the multi-line ones).
fill() {
	TAG=$tag PKGVER=$2 BINSUM=$binsum LICENCES=$licences SOURCES=$sources SUMS=$sums awk '
	BEGIN { n = split("TAG PKGVER BINSUM LICENCES SOURCES SUMS", keys, " ") }
	{
		for (k = 1; k <= n; k++) {
			key = "@" keys[k] "@"
			while ((i = index($0, key)) > 0)
				$0 = substr($0, 1, i - 1) ENVIRON[keys[k]] substr($0, i + length(key))
		}
		print
	}' "$1"
}

bin=$out/vmchamp-bin
gitp=$out/vmchamp-git
rm -rf "$bin" "$gitp"
mkdir -p "$bin" "$gitp"
fill tools/aur/vmchamp-bin.PKGBUILD "$pkgver" >"$bin/PKGBUILD"
fill tools/aur/vmchamp-git.PKGBUILD "$pkgver.r0.g$commit" >"$gitp/PKGBUILD"
for p in "$bin" "$gitp"; do
	bash -n "$p/PKGBUILD" || die "$p/PKGBUILD is no valid bash (tools/aur.sh's template?)"
done

# --- .SRCINFO ---
srcinfo() { # srcinfo <dir>
	if command -v makepkg >/dev/null && [ "$(id -u)" != 0 ]; then
		(cd "$1" && makepkg --printsrcinfo)
		return
	fi
	engine=${AUR_ENGINE:-}
	if [ -z "$engine" ]; then
		if command -v docker >/dev/null && docker info >/dev/null 2>&1; then
			engine=docker
		elif command -v podman >/dev/null; then
			engine=podman
		else
			die "no makepkg here and no docker or podman for an archlinux container" \
				"install one, or run makepkg --printsrcinfo >.SRCINFO in $1 on Arch"
		fi
	fi
	# makepkg refuses root: nobody, the folder read-only.
	"$engine" run --rm -u 65534:65534 -e BUILDDIR=/tmp -e PKGDEST=/tmp -e SRCDEST=/tmp -e SRCPKGDEST=/tmp -e LOGDEST=/tmp -v "$(cd "$1" && pwd):/pkg:ro" -w /pkg \
		"${AUR_IMAGE:-docker.io/library/archlinux:latest}" makepkg --printsrcinfo
}
for p in "$bin" "$gitp"; do
	srcinfo "$p" >"$work/srcinfo" || die "makepkg --printsrcinfo failed for $p/PKGBUILD"
	grep -q '^pkgbase = ' "$work/srcinfo" || die "makepkg --printsrcinfo wrote no .SRCINFO for $p"
	mv "$work/srcinfo" "$p/.SRCINFO"
done

echo "wrote $bin (pkgver $pkgver) and $gitp (pkgver $pkgver.r0.g$commit; makepkg's pkgver() updates it)"
echo "nothing is pushed. To publish (your AUR ssh key; test first: makepkg -si and namcap in each):"
for p in vmchamp-bin vmchamp-git; do
	echo "  git clone ssh://aur@aur.archlinux.org/$p.git /tmp/aur-$p"
	echo "  cp $out/$p/PKGBUILD $out/$p/.SRCINFO /tmp/aur-$p/"
	echo "  git -C /tmp/aur-$p add PKGBUILD .SRCINFO"
	echo "  git -C /tmp/aur-$p commit -m 'vmchamp $version'"
	echo "  git -C /tmp/aur-$p push"
done
