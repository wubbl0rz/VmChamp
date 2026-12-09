#!/bin/sh
# Writes the AUR packages of a release:
#
#   tools/aur.sh --sums SHA256SUMS --commit abc1234 [--out DIR] v1.4.2
#
#   DIR/vmchamp-bin/{PKGBUILD,.SRCINFO}  the release's binary
#   DIR/vmchamp-git/{PKGBUILD,.SRCINFO}  built from git (pkgver of the
#                                        tag; makepkg updates it)
#
# The release Dockerfile's stage "aur" runs it (an archlinux image, as
# nobody: makepkg refuses root) in the tag's tree, with the SHA256SUMS
# the stage "sums" made, before anything is signed or published; the
# files land in build/release/vX/aur/. vmchamp-bin's sums are that
# SHA256SUMS's (the one minisign then signs). The licence files
# (LICENSE, THIRD-PARTY.md) are summed here, in the folder it runs in:
# the tag's; THIRD-PARTY-GO.txt is a release asset (its sum from
# SHA256SUMS). --commit is the tag's short commit (7), for vmchamp-git's
# pkgver (the context has no .git).
#
# The version for pacman: v0.1.0-beta.2 is pkgver 0.1.0beta.2 (vercmp
# sorts it before 0.1.0 and beta.10, after alpha); the tag stays in
# _tag for the URLs. .SRCINFO comes from makepkg --printsrcinfo.
# Nothing is pushed: release.sh prints the commands to publish.
#
#   AUR_RAW  another base for the tag's files (tests)
set -eu
cd "$(dirname "$0")/.."

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/aur.sh --sums SHA256SUMS --commit HASH [--out DIR] v1.2.3"
out=build/aur
tag=
sumsfile=
commit=
next=
for a; do
	if [ -n "$next" ]; then
		case $next in
		out) out=$a ;;
		sums) sumsfile=$a ;;
		commit) commit=$a ;;
		esac
		next=
		continue
	fi
	case $a in
	--help | -h)
		sed -n '2,/^set -eu$/{/^set -eu$/d;s/^# \{0,1\}//;p}' "$0"
		exit 0
		;;
	--out | --sums | --commit) next=${a#--} ;;
	--out=*) out=${a#*=} ;;
	--sums=*) sumsfile=${a#*=} ;;
	--commit=*) commit=${a#*=} ;;
	-*) die "unknown option $a" "$usage" ;;
	*)
		[ -z "$tag" ] || die "one version only" "$usage"
		tag=v${a#v}
		;;
	esac
done
[ -z "$next" ] || die "--$next needs a value" "$usage"
[ -n "$tag" ] || die "which release?" "$usage"
[ -n "$sumsfile" ] || die "no --sums: the release's SHA256SUMS" "$usage"
[ -f "$sumsfile" ] || die "no $sumsfile"
echo "$commit" | grep -Eq '^[0-9a-f]{7}$' || die "--commit takes the tag's short commit (7 hex digits), not \"$commit\"" "$usage"
version=${tag#v}
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
echo "$version" | grep -Eq "$semver" || die "$tag is no version" "a version is v1.2.3 or v1.3.0-beta.2"
command -v makepkg >/dev/null || die "no makepkg here: tools/aur.sh runs in the release Dockerfile's stage aur (archlinux)"
[ "$(id -u)" != 0 ] || die "makepkg refuses root: run tools/aur.sh as another user"

# pkgver: the first "-" goes (0.1.0-beta.2 is 0.1.0beta.2: vercmp puts it
# before 0.1.0; 0.1.0.beta.2 or 0.1.0_beta.2 would sort after it), any
# other "-" is a "." (pacman takes no "-" in a version).
case $version in
*-*) pkgver=${version%%-*}$(echo "${version#*-}" | tr - .) ;;
*) pkgver=$version ;;
esac

raw=${AUR_RAW:-https://raw.githubusercontent.com/wubbl0rz/VmChamp}

work=$(mktemp -d "${TMPDIR:-/tmp}/vmchamp-aur.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

listed() { awk -v f="$1" '$2 == f || $2 == "*" f { print $1; exit }' "$sumsfile"; }
binsum=$(listed vmchamp-linux-amd64)
[ -n "$binsum" ] || die "$sumsfile lists no vmchamp-linux-amd64"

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
	elif [ "$f" != THIRD-PARTY-GO.txt ] && [ -f "$f" ]; then
		s=$(sha256sum "$f" | cut -d' ' -f1)
		add "$f" "$raw/\${_tag}/$f" "$s"
	else
		die "no $f: $sumsfile lists THIRD-PARTY-GO.txt, LICENSE and THIRD-PARTY.md are the tag's (run it in the tag's tree)"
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
	(cd "$1" && makepkg --printsrcinfo)
}
for p in "$bin" "$gitp"; do
	srcinfo "$p" >"$work/srcinfo" || die "makepkg --printsrcinfo failed for $p/PKGBUILD"
	grep -q '^pkgbase = ' "$work/srcinfo" || die "makepkg --printsrcinfo wrote no .SRCINFO for $p"
	mv "$work/srcinfo" "$p/.SRCINFO"
done

echo "wrote $bin (pkgver $pkgver) and $gitp (pkgver $pkgver.r0.g$commit; makepkg's pkgver() updates it)"
