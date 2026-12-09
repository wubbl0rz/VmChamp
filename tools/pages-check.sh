#!/bin/sh
# Checks a release's apt and dnf site (vmchamp-repo-vX.tar.gz, made by
# tools/repo.sh --pack) before GitHub Pages serves it; the Pages
# workflow (.github/workflows/pages.yml) runs it from the tag's
# checkout. The tarball is not in SHA256SUMS (that is signed before the
# repos are made), so every file in it must be vouched for on its own:
#
#   tools/pages-check.sh [--url URL] [--gh OWNER/REPO] vX RELEASES OUT
#
# RELEASES/v<version>/ holds each release's SHA256SUMS,
# SHA256SUMS.minisig2 and .rpm, and RELEASES/vX/ the tarball; with --gh
# what is missing there is downloaded from those GitHub releases (gh
# release download, GH_TOKEN). OUT (new) gets the checked site.
#
# The rules; a file no rule covers fails the check:
#   - the tarball: only files and folders (no links, devices, fifos),
#     names of [A-Za-z0-9._+~-] parts (no absolute path, no . or ..,
#     none twice), 100 MB a file, 1 GB in all; folders deb, rpm,
#     rpm/repodata only
#   - each version's SHA256SUMS verifies with the release key (minisig,
#     vmchamp's own check, the key compiled in; trusted comment exactly
#     "vmchamp <version>"); vX must be one of them
#   - deb/vmchamp_<v>_amd64.deb: its sum in v's SHA256SUMS
#   - rpm/vmchamp-<v>-1.x86_64.rpm: signed by the repo key (rpmkeys
#     --checksig: digests signatures OK, only tools/repo-key.pub.asc
#     known), and apart from its signature header the bytes of v's
#     release asset, whose sum is in v's SHA256SUMS (rpmsign --addsign
#     changes the signature header only; the main header holds the
#     payload's digest, which --checksig checks)
#   - deb/InRelease and deb/Release.gpg (over deb/Release) signed by
#     the repo key, InRelease's text is Release; Packages and Packages.gz
#     match Release's SHA256 lines, Packages.gz is Packages, each
#     Packages entry names a deb here with its SHA256 and each deb has one
#   - rpm/repodata/repomd.xml.asc signed by the repo key; every other
#     file in rpm/repodata is named in repomd.xml with its sha256; the
#     primary list names each rpm here with its sha256
#   - vmchamp.asc is tools/repo-key.pub.asc
#   - index.html, vmchamp.sources, vmchamp.repo: byte for byte what
#     tools/repo-site.sh writes for the URL, the key and the versions
# gpg runs in a home of its own (never ~/.gnupg).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
. "$here/repo-site.sh"

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/pages-check.sh [--url URL] [--gh OWNER/REPO] vX RELEASES OUT

  RELEASES    v<version>/ folders: SHA256SUMS, SHA256SUMS.minisig2, the
              .rpm; vX/ also vmchamp-repo-vX.tar.gz
  OUT         where the checked site goes (must not exist)
  --url URL   where the site is served (default $default_url)
  --gh REPO   download what RELEASES lacks from REPO's releases (gh)"
url=$default_url
gh_repo=
next=
set_pos=
for a; do
	if [ -n "$next" ]; then
		case $next in url) url=$a ;; gh) gh_repo=$a ;; esac
		next=
		continue
	fi
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--url | --gh) next=${a#--} ;;
	--url=*) url=${a#*=} ;;
	--gh=*) gh_repo=${a#*=} ;;
	-*) die "unknown option $a" "$(echo "$usage" | head -1)" ;;
	*) set_pos="$set_pos$a
" ;;
	esac
done
[ -z "$next" ] || die "--$next needs a value" "$(echo "$usage" | head -1)"
[ "$(printf %s "$set_pos" | grep -c '')" = 3 ] || die "vX, RELEASES and OUT" "$(echo "$usage" | head -1)"
tag=$(printf %s "$set_pos" | sed -n 1p)
rel=$(printf %s "$set_pos" | sed -n 2p)
out=$(printf %s "$set_pos" | sed -n 3p)
url=${url%/}
case $url in https://* | http://*) ;; *) die "--url takes http(s)://…, not \"$url\"" ;; esac
v=${tag#v}
[ "v$v" = "$tag" ] && echo "$v" | grep -Eq "$semver" || die "not a release's tag: \"$tag\" (v1.2.3)"
[ ! -e "$out" ] || die "$out is there already"

missing=
for t in tar gzip sha256sum gpg gpgconf rpmkeys minisig od awk cmp find sort; do
	command -v "$t" >/dev/null || missing="$missing $t"
done
[ -z "$gh_repo" ] || command -v gh >/dev/null || missing="$missing gh"
[ -z "$missing" ] || die "missing:$missing"
pubkey=$here/repo-key.pub.asc
[ -f "$pubkey" ] || die "no tools/repo-key.pub.asc: the repo key's public half"

work=$(mktemp -d "${TMPDIR:-/tmp}/vmchamp-pages.XXXXXX")
home=$work/gnupg
cleanup() {
	if [ -d "$home" ]; then
		GNUPGHOME=$home gpgconf --kill all 2>/dev/null || :
		GNUPGHOME=$home gpgconf --remove-socketdir 2>/dev/null || :
	fi
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# get <version> <name>: RELEASES/v<version>/<name>, downloaded with --gh.
get() {
	if [ ! -f "$rel/v$1/$2" ] && [ -n "$gh_repo" ]; then
		mkdir -p "$rel/v$1"
		gh release download "v$1" --repo "$gh_repo" --dir "$rel/v$1" --pattern "$2" >"$work/gh.log" 2>&1 ||
			die "cannot download $2 of the release v$1 ($gh_repo): $(cat "$work/gh.log")"
	fi
	[ -f "$rel/v$1/$2" ] || die "no $rel/v$1/$2" "${gh_repo:+(not in the release v$1 of $gh_repo)}"
}
# sumof <version> <name>: its sum in that release's SHA256SUMS.
sumof() {
	awk -v n="$2" '$2 == n && $1 ~ /^[0-9a-f]+$/ && length($1) == 64 { print $1; c++ } END { exit c != 1 }' "$rel/v$1/SHA256SUMS" ||
		die "v$1's SHA256SUMS has no (or more than one) line for $2"
}
sha() { sha256sum <"$1" | cut -d' ' -f1; }

# --- the release's SHA256SUMS, the trust anchor ---
tb=vmchamp-repo-$tag.tar.gz
checked=
sums_ok() { # sums_ok <version>: its SHA256SUMS verified, once
	case " $checked " in *" $1 "*) return 0 ;; esac
	get "$1" SHA256SUMS
	get "$1" SHA256SUMS.minisig2
	said=$(minisig verify -m "$rel/v$1/SHA256SUMS" -x "$rel/v$1/SHA256SUMS.minisig2" -t "vmchamp $1" 2>&1) ||
		die "v$1's SHA256SUMS does not verify with the release key (or is not signed for vmchamp $1)" "$said"
	checked="$checked $1"
}
get "$v" "$tb"
sums_ok "$v"
tarball=$rel/v$v/$tb
echo "checking $tb (the site for $url)"

# --- the tarball: what it holds, before anything is unpacked ---
gzip -t "$tarball" 2>/dev/null || die "$tb is no gzip file"
LC_ALL=C tar --list --verbose --numeric-owner --quoting-style=escape -zf "$tarball" >"$work/list" 2>"$work/tar.log" ||
	die "$tb is no tar file: $(cat "$work/tar.log")"
bad=$(LC_ALL=C awk -v files="$work/files" -v dirs="$work/dirs" '
	{
		t = substr($1, 1, 1); n = $6
		if (NF != 6 || (t != "-" && t != "d")) { print "  not a plain file or folder: " $0; next }
		if (t == "d") sub(/\/$/, "", n)
		if (n !~ /^[A-Za-z0-9._+~-]+(\/[A-Za-z0-9._+~-]+)*$/) { print "  unsafe name: " $6; next }
		k = split(n, p, "/")
		for (i = 1; i <= k; i++) if (p[i] == "." || p[i] == "..") { print "  unsafe name: " $6; next }
		if (seen[n]++) { print "  twice: " n; next }
		if ($3 !~ /^[0-9]+$/) { print "  no size: " $0; next }
		if ($3 > 104857600) print "  over 100 MB (GitHub Pages): " n
		total += $3
		if (t == "d") print n >dirs; else print n >files
	}
	END { if (total > 1073741824) print "  over 1 GB in all (GitHub Pages)" }' "$work/list")
[ -z "$bad" ] || die "$tb holds what it must not:
$bad"
touch "$work/files" "$work/dirs"
while read -r d; do
	case $d in deb | rpm | rpm/repodata) ;; *) die "a folder no rule covers: $d" ;; esac
done <"$work/dirs"
site=$work/site
mkdir "$site"
tar -xzf "$tarball" -C "$site" --no-same-owner --no-same-permissions 2>"$work/tar.log" ||
	die "$tb does not unpack: $(cat "$work/tar.log")"
odd=$(find "$site" -mindepth 1 ! -type f ! -type d)
[ -z "$odd" ] || die "unpacked, it has more than files and folders: $odd"
(cd "$site" && find . -type f | sed 's|^\./||' | LC_ALL=C sort) >"$work/found"
LC_ALL=C sort "$work/files" | cmp -s - "$work/found" || die "unpacked, its files are not those listed"

# --- every file under a rule ---
fixed="deb/Packages deb/Packages.gz deb/Release deb/InRelease deb/Release.gpg rpm/repodata/repomd.xml rpm/repodata/repomd.xml.asc vmchamp.asc vmchamp.sources vmchamp.repo index.html"
debvs= rpmvs= repodata=
while read -r f; do
	case " $fixed " in *" $f "*) continue ;; esac
	case $f in
	deb/vmchamp_*_amd64.deb)
		x=${f#deb/vmchamp_}
		x=${x%_amd64.deb}
		echo "$x" | grep -Eq "$semver" || die "a file no rule covers: $f"
		debvs="$debvs $x"
		;;
	rpm/vmchamp-*-1.x86_64.rpm)
		x=${f#rpm/vmchamp-}
		x=${x%-1.x86_64.rpm}
		echo "$x" | grep -Eq "$semver" || die "a file no rule covers: $f"
		rpmvs="$rpmvs $x"
		;;
	rpm/repodata/*) repodata="$repodata ${f#rpm/repodata/}" ;;
	*) die "a file no rule covers: $f" ;;
	esac
done <"$work/found"
for f in $fixed; do
	[ -f "$site/$f" ] || die "no $f"
done
words() { echo "$1" | tr ' ' '\n' | grep . | LC_ALL=C sort; }
[ "$(words "$debvs")" = "$(words "$rpmvs")" ] || die "the debs ($debvs ) and rpms ($rpmvs ) are not of the same versions"
case " $debvs " in *" $v "*) ;; *) die "no packages of $tag in $tb (only$debvs)" ;; esac
versions=$(words "$debvs" | semsort | awk '{ l[n++] = $0 } END { while (n) print l[--n] }' | tr '\n' ' ')

# --- the repo key: tools/repo-key.pub.asc, alone ---
mkdir -m 700 "$home"
GNUPGHOME=$home gpg --batch --quiet --import "$pubkey" 2>/dev/null || die "tools/repo-key.pub.asc is no OpenPGP key"
fpr=$(GNUPGHOME=$home gpg --batch --with-colons --list-keys 2>/dev/null |
	awk -F: '$1 == "pub" { p = 1; next } $1 == "fpr" && p { print $10; p = 0 }')
[ "$(echo "$fpr" | grep -c .)" = 1 ] || die "tools/repo-key.pub.asc must hold one key"
# signed <gpg verify args>: a good signature of the repo key (its
# primary key's fingerprint), no bad one.
signed() {
	GNUPGHOME=$home gpg --batch --status-fd 1 "$@" 2>/dev/null </dev/null |
		awk -v f="$fpr" '$1 == "[GNUPG:]" && $2 == "VALIDSIG" && $NF == f { ok = 1 }
			$1 == "[GNUPG:]" && ($2 == "BADSIG" || $2 == "ERRSIG" || $2 == "EXPKEYSIG" || $2 == "REVKEYSIG") { bad = 1 }
			END { exit !(ok && !bad) }'
}
cmp -s "$pubkey" "$site/vmchamp.asc" || die "vmchamp.asc is not tools/repo-key.pub.asc"

# --- the packages, per version ---
rpmdb=$work/rpmdb
mkdir -p "$rpmdb"
rpmkeys --dbpath "$rpmdb" --import "$pubkey" 2>"$work/rpm.log" || die "rpmkeys cannot import tools/repo-key.pub.asc: $(cat "$work/rpm.log")"
# rpm_main <file>: where the main header starts, after the 96-byte lead
# and the signature header (16 bytes, 16 an entry, its data, padded to 8).
rpm_main() {
	[ "$(od -An -tx1 -j96 -N8 "$1" | tr -d ' \n')" = 8eade80100000000 ] || return 1
	set -- $(od -An -tu1 -j104 -N8 "$1")
	[ $# = 8 ] || return 1
	rm_s=$((16 + 16 * (($1 << 24) + ($2 << 16) + ($3 << 8) + $4) + (($5 << 24) + ($6 << 16) + ($7 << 8) + $8)))
	echo $((96 + (rm_s + 7) / 8 * 8))
}
for pv in $versions; do
	sums_ok "$pv"
	set -- $(pkgs "$pv")
	deb=$1 rpm=$2
	[ "$(sha "$site/deb/$deb")" = "$(sumof "$pv" "$deb")" ] || die "deb/$deb does not match v$pv's SHA256SUMS"
	get "$pv" "$rpm"
	orig=$rel/v$pv/$rpm
	[ "$(sha "$orig")" = "$(sumof "$pv" "$rpm")" ] || die "$orig (the release's) does not match v$pv's SHA256SUMS"
	k=$(rpmkeys --dbpath "$rpmdb" --checksig "$site/rpm/$rpm" 2>&1) || :
	[ "$k" = "$site/rpm/$rpm: digests signatures OK" ] || die "rpm/$rpm is not signed by the repo key: $k"
	so=$(rpm_main "$site/rpm/$rpm") && oo=$(rpm_main "$orig") || die "rpm/$rpm or the release's is no rpm"
	[ "$(head -c 96 "$site/rpm/$rpm" | sha256sum)" = "$(head -c 96 "$orig" | sha256sum)" ] &&
		[ "$(tail -c "+$((so + 1))" "$site/rpm/$rpm" | sha256sum)" = "$(tail -c "+$((oo + 1))" "$orig" | sha256sum)" ] ||
		die "rpm/$rpm is not v$pv's release rpm (apart from its signature)"
	echo "  v$pv: SHA256SUMS signed by the release key; $deb its own; $rpm the release's, signed by the repo key"
done

# --- apt ---
signed --verify "$site/deb/InRelease" || die "deb/InRelease is not signed by the repo key $fpr"
signed --verify "$site/deb/Release.gpg" "$site/deb/Release" || die "deb/Release.gpg is not the repo key's signature of deb/Release"
GNUPGHOME=$home gpg --batch --quiet --output "$work/InRelease.txt" --decrypt "$site/deb/InRelease" 2>/dev/null </dev/null || :
cmp -s "$work/InRelease.txt" "$site/deb/Release" || die "deb/InRelease does not sign deb/Release's text"
awk '/^SHA256:/ { s = 1; next } /^[^ ]/ { s = 0 } s && NF == 3 { print $1, $2, $3 }' "$site/deb/Release" >"$work/release.sums"
for f in Packages Packages.gz; do
	awk -v n="$f" '$3 == n { c++ } END { exit c != 1 }' "$work/release.sums" || die "deb/Release has no SHA256 line for $f"
done
while read -r h s n; do
	case $n in Packages | Packages.gz) ;; *) die "deb/Release names $n, no file here" ;; esac
	[ "$(sha "$site/deb/$n")" = "$h" ] && [ "$(wc -c <"$site/deb/$n")" -eq "$s" ] || die "deb/$n does not match deb/Release"
done <"$work/release.sums"
gzip -dc "$site/deb/Packages.gz" | cmp -s - "$site/deb/Packages" || die "deb/Packages.gz is not deb/Packages"
awk 'BEGIN { RS = "" } { f = h = ""; n = split($0, l, "\n")
	for (i = 1; i <= n; i++) { if (l[i] ~ /^Filename: /) f = substr(l[i], 11); if (l[i] ~ /^SHA256: /) h = substr(l[i], 9) }
	print h, f }' "$site/deb/Packages" >"$work/packages"
for pv in $versions; do
	set -- $(pkgs "$pv")
	awk -v n="./$1" '$2 == n { c++ } END { exit c != 1 }' "$work/packages" || die "deb/Packages has no (or more than one) entry for $1"
done
while read -r h f; do
	case $f in ./vmchamp_*_amd64.deb) ;; *) die "deb/Packages names \"$f\", no deb here" ;; esac
	[ -f "$site/deb/${f#./}" ] && [ "$(sha "$site/deb/${f#./}")" = "$h" ] || die "deb/Packages: $f does not match"
done <"$work/packages"
echo "  deb: InRelease, Release.gpg signed by the repo key; Packages its; each deb in it"

# --- dnf ---
signed --verify "$site/rpm/repodata/repomd.xml.asc" "$site/rpm/repodata/repomd.xml" ||
	die "rpm/repodata/repomd.xml.asc is not the repo key's signature of repomd.xml"
awk '/<data type="/ { t = $0; sub(/.*<data type="/, "", t); sub(/".*/, "", t); h = l = "" }
	/<checksum type="sha256">/ { h = $0; sub(/.*<checksum type="sha256">/, "", h); sub(/<.*/, "", h) }
	/<location href="/ { l = $0; sub(/.*<location href="/, "", l); sub(/".*/, "", l) }
	/<\/data>/ { print t, h, l; t = "" }' "$site/rpm/repodata/repomd.xml" >"$work/repomd"
for r in $repodata; do
	case $r in repomd.xml | repomd.xml.asc) continue ;; esac
	h=$(awk -v n="repodata/$r" '$3 == n { print $2 }' "$work/repomd")
	[ -n "$h" ] || die "a file no rule covers: rpm/repodata/$r (not in repomd.xml with a sha256)"
	[ "$(sha "$site/rpm/repodata/$r")" = "$h" ] || die "rpm/repodata/$r does not match repomd.xml"
done
while read -r t h l; do
	case $l in repodata/*) ;; *) die "repomd.xml names \"$l\" outside repodata/" ;; esac
	[ -f "$site/rpm/$l" ] || die "repomd.xml names $l, which is not here"
done <"$work/repomd"
primary=$(awk '$1 == "primary" { print $3 }' "$work/repomd")
[ -n "$primary" ] || die "repomd.xml names no primary list"
gzip -dc "$site/rpm/$primary" 2>/dev/null | awk '
	/<package type="rpm">/ { h = l = "" }
	/<checksum type="sha256" pkgid="YES">/ { h = $0; sub(/.*pkgid="YES">/, "", h); sub(/<.*/, "", h) }
	/<location href="/ { l = $0; sub(/.*<location href="/, "", l); sub(/".*/, "", l) }
	/<\/package>/ { print h, l }' >"$work/primary"
for pv in $versions; do
	set -- $(pkgs "$pv")
	awk -v n="$2" '$2 == n { c++ } END { exit c != 1 }' "$work/primary" || die "the primary list has no (or more than one) entry for $2"
done
while read -r h l; do
	case $l in vmchamp-*-1.x86_64.rpm) ;; *) die "the primary list names \"$l\", no rpm here" ;; esac
	[ -f "$site/rpm/$l" ] && [ "$(sha "$site/rpm/$l")" = "$h" ] || die "the primary list: $l does not match"
done <"$work/primary"
echo "  rpm: repomd.xml signed by the repo key; repodata in it; each rpm in the primary list"

# --- the plain files, written again ---
mkdir "$work/expect"
site_files "$work/expect" "$url" "$fpr" "$versions"
for f in index.html vmchamp.sources vmchamp.repo; do
	cmp -s "$work/expect/$f" "$site/$f" || die "$f is not what tools/repo-site.sh writes (url $url, key $fpr, versions $versions)"
done
echo "  vmchamp.asc the repo key; index.html, vmchamp.sources, vmchamp.repo as tools/repo-site.sh writes them"

mkdir -p "$(dirname "$out")"
mv "$site" "$out"
echo "the site checked into $out: versions ${versions% }, repo key $fpr"
