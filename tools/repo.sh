#!/bin/sh
# The apt and dnf repos of vmchamp's packages, a static site for GitHub
# Pages, in build/pages/. Two steps, which tools/release.sh runs:
#
#   tools/repo.sh --fetch [--dry-run] [--keep N]
#       on the workvm (git, curl, sha256sum): the newest N releases'
#       (default 3) SHA256SUMS, SHA256SUMS.minisig2, .deb and .rpm into
#       build/repo/v<version>/, from build/release/<tag>/ where
#       tools/release.sh left them, else downloaded from the GitHub
#       release; build/repo/versions lists them, newest first.
#   tools/repo.sh --sign [--url URL] [--key-wait S]
#       in the signing container (release.sh starts it: --network none,
#       the image of the release Dockerfile's stage repotools, build/
#       mounted): each release's SHA256SUMS must verify with the release
#       key (minisig, vmchamp's own check, the key compiled in) and name
#       exactly its version, each package its sum. Then it waits for the
#       repo key at $VMCHAMP_REPO_KEYDIR/repo-key.asc (default
#       /run/vmchamp-release, a tmpfs of the container only), imports it
#       into a GnuPG home beside it, checks it is the key of
#       tools/repo-key.pub.asc, signs (gpg may ask its password, by
#       pinentry-tty on this terminal) and deletes both at once, and on
#       every exit, success, failure or signal. No gpg call here uses
#       ~/.gnupg.
#   tools/repo.sh --pack vX
#       on the workvm (tar, gzip, git): build/pages as
#       build/release/vX/vmchamp-repo-vX.tar.gz, the same bytes for the
#       same site (sorted, mtime SOURCE_DATE_EPOCH or the tag's commit
#       time, owner 0, gzip -n). A release asset: the Pages workflow
#       (.github/workflows/pages.yml) checks it (tools/pages-check.sh)
#       and publishes it on "release published".
#
# The site: deb/ (an apt flat repo: Packages, Packages.gz, Release,
# InRelease, Release.gpg), rpm/ (a dnf repo: the rpms signed, repodata/
# with repomd.xml.asc), vmchamp.asc (the repo key's public half, from
# tools/repo-key.pub.asc), vmchamp.sources (apt, deb822), vmchamp.repo
# (dnf) and index.html with the install steps (tools/repo-site.sh).
# Nothing is pushed: release.sh prints the commands to publish.
# docs/dev/release.md has the steps.
#
#   VMCHAMP_RELEASES      where the releases are downloaded from (tests)
#   VMCHAMP_REPO_KEYDIR   the key's folder (on tmpfs; tests)
#   VMCHAMP_REPO_KEY_HINT the line that copies the key in, printed while
#                         it waits (release.sh's, for the user's machine)
set -eu
cd "$(dirname "$0")/.."
. tools/repo-site.sh

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/repo.sh --fetch [--dry-run] [--keep N]
       tools/repo.sh --sign [--url URL] [--key-wait S]
       tools/repo.sh --pack vX

  --fetch         the releases' packages into build/repo/ (the workvm)
  --sign          check and sign them into build/pages/ (the signing container)
  --pack vX       build/pages as build/release/vX/vmchamp-repo-vX.tar.gz (the workvm)
  --dry-run, -n   --fetch: only the overview; changes nothing
  --keep N        the newest N releases with packages (default 3)
  --url URL       where the site is served (default https://wubbl0rz.github.io/VmChamp)
  --key-wait S    wait at most S seconds for the repo key (default 1800)

docs/dev/release.md has the steps."
mode=
dry=
keep=3
url=$default_url
key_wait=1800
pack_tag=
next=
num() { case $2 in '' | *[!0-9]*) die "$1 takes a number, not \"$2\"" ;; esac; }
for a; do
	if [ -n "$next" ]; then
		case $next in
		keep) num --keep "$a" && keep=$a ;;
		key-wait) num --key-wait "$a" && key_wait=$a ;;
		url) url=$a ;;
		pack) pack_tag=$a ;;
		esac
		next=
		continue
	fi
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--fetch | --sign | --pack)
		[ -z "$mode" ] || die "one of --fetch, --sign and --pack" "$(echo "$usage" | head -1) (--help)"
		mode=${a#--}
		[ "$mode" != pack ] || next=pack
		;;
	--dry-run | -n) dry=1 ;;
	--keep | --key-wait | --url) next=${a#--} ;;
	--keep=*) num --keep "${a#*=}" && keep=${a#*=} ;;
	--key-wait=*) num --key-wait "${a#*=}" && key_wait=${a#*=} ;;
	--url=*) url=${a#*=} ;;
	*) die "unknown argument $a" "$(echo "$usage" | head -1) (--help)" ;;
	esac
done
[ -z "$next" ] || die "--$next needs a value" "$(echo "$usage" | head -1)"
[ -n "$mode" ] || die "--fetch, --sign or --pack?" "$(echo "$usage" | head -1) (--help)"
[ "$keep" -gt 0 ] || die "--keep takes 1 or more"
[ -z "$dry" ] || [ "$mode" = fetch ] || die "--dry-run goes with --fetch"
url=${url%/}
case $url in https://* | http://*) ;; *) die "--url takes http(s)://…, not \"$url\"" ;; esac
# For tests: where the releases are downloaded from.
releases=${VMCHAMP_RELEASES:-https://github.com/wubbl0rz/VmChamp/releases/download}
repo=build/repo

errs=
err() {
	errs="${errs}error: $1
  $2
"
}
# haspkgs <sums text> <version>
haspkgs() {
	for f in $(pkgs "$2"); do
		echo "$1" | grep -q "^[0-9a-f]\{64\}  $f\$" || return 1
	done
}
# pkgsums <dir> <version>: the packages match the SHA256SUMS there.
pkgsums() {
	(cd "$1" && grep -E "  ($(pkgs "$2" | sed 's/ /|/; s/\./\\./g'))\$" SHA256SUMS | sha256sum -c --quiet -)
}

# =====================================================================
if [ "$mode" = pack ]; then
	v=${pack_tag#v}
	echo "$v" | grep -Eq "$semver" || die "--pack takes a release's tag (v1.2.3), not \"$pack_tag\""
	missing=
	for t in git tar gzip find sort; do
		command -v "$t" >/dev/null || missing="$missing $t"
	done
	[ -z "$missing" ] || die "missing:$missing"
	site=build/pages
	[ -f "$site/deb/vmchamp_${v}_amd64.deb" ] && [ -f "$site/rpm/vmchamp-$v-1.x86_64.rpm" ] ||
		die "$site is no site with v$v's packages" "tools/repo.sh --fetch, then --sign (tools/release.sh runs them)"
	if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then
		num SOURCE_DATE_EPOCH "$SOURCE_DATE_EPOCH"
		epoch=$SOURCE_DATE_EPOCH
	else
		epoch=$(git log -1 --format=%ct "v$v^{commit}" 2>/dev/null) ||
			die "no tag v$v here for the time of the files" "set SOURCE_DATE_EPOCH"
	fi
	dir=build/release/v$v
	tarball=$dir/vmchamp-repo-v$v.tar.gz
	mkdir -p "$dir"
	# The same bytes for the same site: names sorted (no ./), one mtime,
	# owner 0, modes from u=rwX,go=rX, no extended attributes, gzip
	# without name or time.
	(cd "$site" && find . -mindepth 1 \( -type f -o -type d \) | sed 's|^\./||' | LC_ALL=C sort |
		tar --create --no-recursion --files-from=- --format=gnu --mtime="@$epoch" \
			--owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX --no-acls --no-xattrs --no-selinux) |
		gzip -9n >"$tarball.tmp" || die "could not pack $site"
	odd=$(cd "$site" && find . -mindepth 1 ! -type f ! -type d)
	[ -z "$odd" ] || { rm -f "$tarball.tmp"; die "$site has more than files and folders: $odd"; }
	mv "$tarball.tmp" "$tarball"
	echo "packed $site into $tarball ($(du -h "$tarball" | cut -f1); its files from $(date -u -d "@$epoch" +%Y-%m-%dT%H:%MZ 2>/dev/null || echo "@$epoch"))"
	exit 0
fi

if [ "$mode" = fetch ]; then
	missing=
	for t in git curl sha256sum; do
		command -v "$t" >/dev/null || missing="$missing $t"
	done
	[ -z "$missing" ] || die "missing:$missing"

	# The newest first: those in build/release/ and the tags. A release
	# is taken from build/release/<tag>/ when its SHA256SUMS lists its
	# .deb and .rpm and its signature is there, else from GitHub. The
	# first one on GitHub without packages ends the search: the older
	# ones have none either.
	local_ok() { # local_ok <version>
		d=build/release/v$1
		[ -f "$d/SHA256SUMS" ] && [ -f "$d/SHA256SUMS.minisig2" ] && haspkgs "$(cat "$d/SHA256SUMS")" "$1"
	}
	cands=$( (
		git tag -l 'v*'
		for d in build/release/v*/; do [ -d "$d" ] && basename "$d"; done
	) | sed 's/^v//' | grep -E "$semver" | sort -u | semsort | awk '{ l[n++] = $0 } END { while (n) print l[--n] }')
	picked=
	from=
	n=0
	for v in $cands; do
		[ "$n" -lt "$keep" ] || break
		if local_ok "$v"; then
			picked="$picked $v"
			from="$from, $v (build/release)"
			n=$((n + 1))
			continue
		fi
		if ! sums=$(curl -fsS --connect-timeout 10 --max-time 30 "$releases/v$v/SHA256SUMS" 2>/dev/null); then
			continue # a tag not released (yet)
		fi
		haspkgs "$sums" "$v" || break
		picked="$picked $v"
		from="$from, $v (GitHub)"
		n=$((n + 1))
	done
	from=${from#, }
	echo "apt and dnf repos: the packages into $repo"
	echo "  versions   ${from:-none} (keep $keep)"
	[ -n "$picked" ] || die "no release with packages, neither in build/release nor on GitHub" "make one with tools/release.sh"
	[ -z "$dry" ] || exit 0

	rm -rf "$repo"
	mkdir -p "$repo"
	for v in $picked; do
		w=$repo/v$v
		mkdir -p "$w"
		if local_ok "$v"; then
			for f in SHA256SUMS SHA256SUMS.minisig2 $(pkgs "$v"); do
				cp "build/release/v$v/$f" "$w/" || die "no build/release/v$v/$f"
			done
		else
			for f in SHA256SUMS SHA256SUMS.minisig2 $(pkgs "$v"); do
				curl -fsSL --connect-timeout 20 --max-time 900 -o "$w/$f" "$releases/v$v/$f" ||
					die "cannot download $releases/v$v/$f"
			done
		fi
		pkgsums "$w" "$v" || die "v$v's packages do not match its SHA256SUMS"
		echo "$v" >>"$repo/versions"
	done
	echo "fetched into $repo:$(echo "$picked" | sed 's/ / v/g') (the signature is checked by --sign)"
	exit 0
fi

# =====================================================================
# --sign: in the signing container.
keydir=${VMCHAMP_REPO_KEYDIR:-/run/vmchamp-release}
key=$keydir/repo-key.asc
gnupg=$keydir/gnupg
out=build/pages
work=$(pwd)/build/.pages-work
# Every gpg here uses a home of its own: the public one in the work
# folder, the secret one in RAM. Never ~/.gnupg.
pubhome=
drop_key() {
	if [ -d "$gnupg" ]; then
		GNUPGHOME=$gnupg gpgconf --kill all 2>/dev/null || :
		GNUPGHOME=$gnupg gpgconf --remove-socketdir 2>/dev/null || :
		rm -rf "$gnupg"
	fi
	rm -f "$key"
}
cleanup() {
	drop_key
	if [ -n "$pubhome" ] && [ -d "$pubhome" ]; then
		GNUPGHOME=$pubhome gpgconf --kill all 2>/dev/null || :
		GNUPGHOME=$pubhome gpgconf --remove-socketdir 2>/dev/null || :
	fi
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

missing=
for t in gpg gpgconf apt-ftparchive createrepo_c rpmsign rpmkeys minisig sha256sum gzip; do
	command -v "$t" >/dev/null || missing="$missing $t"
done
[ -z "$missing" ] || err "missing:$missing" "run it in the signing container (tools/release.sh starts it: the image of the release Dockerfile's stage repotools)"

# The repo key's public half, committed.
pubkey=tools/repo-key.pub.asc
fpr=
if ! command -v gpg >/dev/null; then
	:
elif [ ! -f "$pubkey" ]; then
	err "no $pubkey: the repo key's public half" "make the repo key and commit its public half (docs/dev/release.md, \"The repo key\")"
else
	pubhome=$(mktemp -d "${TMPDIR:-/tmp}/vmchamp-repo-pub.XXXXXX")
	fprs=$(GNUPGHOME=$pubhome gpg --batch --with-colons --show-keys "$pubkey" 2>/dev/null |
		awk -F: '$1 == "pub" { p = 1; next } $1 == "fpr" && p { print $10; p = 0 }') || fprs=
	GNUPGHOME=$pubhome gpgconf --kill all 2>/dev/null || :
	GNUPGHOME=$pubhome gpgconf --remove-socketdir 2>/dev/null || :
	rm -rf "$pubhome"
	pubhome=
	case $(echo "$fprs" | grep -c .) in
	1) fpr=$fprs ;;
	0) err "$pubkey has no OpenPGP public key" "export it again: gpg --armor --export <fingerprint> >$pubkey" ;;
	*) err "$pubkey has $(echo "$fprs" | grep -c .) keys, not one" "export only the repo key: gpg --armor --export <fingerprint> >$pubkey" ;;
	esac
fi
fstype() { stat -f -c %T "$1" 2>/dev/null; }
inram() { case $(fstype "$1") in tmpfs | ramfs) return 0 ;; esac; return 1; }
if [ ! -d "$keydir" ] || [ -L "$keydir" ]; then
	err "no folder $keydir for the repo key" "tools/release.sh starts the signing container with a tmpfs there"
	keyline="$key: no $keydir"
elif ! inram "$keydir"; then
	err "$keydir is on $(fstype "$keydir" || echo "an unknown file system"), not in RAM (tmpfs): the repo key must not touch a disk" \
		"tools/release.sh starts the signing container with a tmpfs there"
	keyline="$key: not on tmpfs"
else
	keyline="$key (tmpfs) · waited for before signing, deleted right after"
fi
[ -z "$fpr" ] || keyline="$keyline; repo key $fpr"
picked=
if [ -f "$repo/versions" ]; then
	picked=$(grep -E "$semver" "$repo/versions" | tr '\n' ' ')
fi
[ -n "$picked" ] || err "no releases in $repo/versions" "tools/repo.sh --fetch puts them there (tools/release.sh runs it)"

tools=
command -v gpg >/dev/null && tools="gpg $(gpg --version | sed -n '1s/.* //p')"
command -v apt-ftparchive >/dev/null && tools="$tools, apt-ftparchive $(apt-ftparchive --version 2>/dev/null | sed -n '1s/^apt \([^ ]*\).*/\1/p')"
command -v createrepo_c >/dev/null && tools="$tools, createrepo_c $(createrepo_c --version | sed -n '1s/^Version: *\([^ ]*\).*/\1/p')"
command -v rpmsign >/dev/null && tools="$tools, rpm $(rpm --version 2>/dev/null | sed -n '1s/.* //p')"

echo "apt and dnf repos into $out"
echo "  versions   ${picked% }"
echo "  url        $url"
echo "  key        $keyline"
echo "  tools      ${tools#, }, minisig"
if [ -n "$errs" ]; then
	printf '%s' "$errs" >&2
	exit 1
fi

# --- the packages, checked ---
rm -rf "$work"
mkdir -p "$work/site/deb" "$work/site/rpm"
pubhome=$work/gnupg-pub
mkdir -m 700 "$pubhome"
for v in $picked; do
	w=$repo/v$v
	for f in SHA256SUMS SHA256SUMS.minisig2 $(pkgs "$v"); do
		[ -f "$w/$f" ] || die "no $w/$f"
	done
	said=$(minisig verify -m "$w/SHA256SUMS" -x "$w/SHA256SUMS.minisig2" -t "vmchamp $v" 2>&1) ||
		die "v$v's SHA256SUMS does not verify with the release key (or is not signed for vmchamp $v)" "$said"
	pkgsums "$w" "$v" || die "v$v's packages do not match its SHA256SUMS"
	set -- $(pkgs "$v")
	cp "$w/$1" "$work/site/deb/"
	cp "$w/$2" "$work/site/rpm/"
	echo "v$v: SHA256SUMS signed by the release key, packages match"
done

# --- the key ---
if [ ! -f "$key" ]; then
	echo "waiting for the repo key at $key (at most $key_wait s; Ctrl+C stops) …"
	if [ -n "${VMCHAMP_REPO_KEY_HINT:-}" ]; then
		echo "  copy it in, on your own machine:"
		echo "    $(echo "$VMCHAMP_REPO_KEY_HINT" | sed "s/@FPR@/$fpr/g")"
	else
		echo "  copy it in: gpg --armor --export-secret-keys $fpr | <into $key>"
	fi
fi
waited=0
last=
while :; do
	if [ -f "$key" ] && [ -r "$key" ]; then
		size=$(wc -c <"$key")
		[ "$size" -eq 0 ] || [ "$size" != "$last" ] || break
		last=$size
	fi
	[ "$waited" -lt "$key_wait" ] || die "no complete key at $key after $key_wait s (nothing signed)" \
		"run it again; --key-wait <seconds> waits longer"
	sleep 1
	waited=$((waited + 1))
done
echo "key $key is there"
rm -rf "$gnupg"
mkdir -m 700 "$gnupg"
# Ask a password on this terminal, if there is one (pinentry-tty).
if t=$(tty 2>/dev/null); then
	GPG_TTY=$t
	export GPG_TTY
fi
[ ! -x /usr/bin/pinentry-tty ] || echo "pinentry-program /usr/bin/pinentry-tty" >"$gnupg/gpg-agent.conf"
GNUPGHOME=$gnupg gpg --batch --quiet --import "$key" 2>"$work/import.log" ||
	die "$key is no OpenPGP secret key: $(cat "$work/import.log")" "copy the repo key: gpg --armor --export-secret-keys $fpr"
secs=$(GNUPGHOME=$gnupg gpg --batch --with-colons --list-secret-keys 2>/dev/null |
	awk -F: '$1 == "sec" { p = 1; next } $1 == "fpr" && p { print $10; p = 0 }')
case $secs in
"$fpr") ;;
"") die "$key has no secret key" "copy the secret key (gpg --armor --export-secret-keys $fpr), not the public one" ;;
*) die "$key is key $(echo $secs), $pubkey is $fpr" "copy the repo key, or commit this key's public half as $pubkey" ;;
esac
# sign <gpg args>: with the repo key. A key with a password: gpg-agent
# asks it once through pinentry, on this terminal (GPG_TTY).
sign() {
	GNUPGHOME=$gnupg gpg --batch --yes --quiet --digest-algo SHA512 --local-user "$fpr" "$@" ||
		die "gpg could not sign with the repo key (build/pages unchanged)" \
			"a key with a password is asked for by pinentry: run it on a terminal"
}

# --- apt: a flat repo ---
(
	cd "$work/site/deb"
	apt-ftparchive packages . >Packages
	gzip -9n <Packages >Packages.gz
	apt-ftparchive \
		-o APT::FTPArchive::Release::Origin=vmchamp \
		-o APT::FTPArchive::Release::Label=vmchamp \
		-o APT::FTPArchive::Release::Architectures=amd64 \
		-o "APT::FTPArchive::Release::Description=vmchamp, $url" \
		release . >"$work/Release"
	mv "$work/Release" Release
)
sign --clearsign -o "$work/site/deb/InRelease" "$work/site/deb/Release"
sign --armor --detach-sign -o "$work/site/deb/Release.gpg" "$work/site/deb/Release"

# --- dnf: the rpms signed, the metadata signed ---
rpmdb=$work/rpmdb
mkdir -p "$rpmdb"
rpmsign --define "_dbpath $rpmdb" --define "_gpg_path $gnupg" --define "_gpg_name $fpr" \
	--define "_gpg_digest_algo sha512" --addsign "$work"/site/rpm/*.rpm >"$work/rpmsign.log" 2>&1 ||
	die "rpmsign failed: $(cat "$work/rpmsign.log")"
createrepo_c --quiet --no-database --general-compress-type=gz "$work/site/rpm" >/dev/null
sign --armor --detach-sign -o "$work/site/rpm/repodata/repomd.xml.asc" "$work/site/rpm/repodata/repomd.xml"
drop_key
echo "signed; deleted the key $key"

# --- checked with the public key alone ---
GNUPGHOME=$pubhome gpg --batch --quiet --import "$pubkey" 2>/dev/null
for s in "deb/InRelease" "deb/Release.gpg deb/Release" "rpm/repodata/repomd.xml.asc rpm/repodata/repomd.xml"; do
	set -- $s
	GNUPGHOME=$pubhome gpg --batch --quiet --verify "$work/site/$1" ${2:+"$work/site/$2"} 2>/dev/null ||
		die "$1 does not verify with $pubkey"
done
rpmkeys --dbpath "$rpmdb" --import "$pubkey"
for f in "$work"/site/rpm/*.rpm; do
	rpmkeys --dbpath "$rpmdb" --checksig "$f" >"$work/k.log" 2>&1 && grep -q ': digests signatures OK$' "$work/k.log" ||
		die "$(basename "$f") is not signed by $pubkey: $(cat "$work/k.log")"
done

# --- the rest of the site ---
cp "$pubkey" "$work/site/vmchamp.asc"
site_files "$work/site" "$url" "$fpr" "$picked"

# --- GitHub Pages' limits: 100 MB a file, 1 GB a site ---
big=$(find "$work/site" -type f -size +100M)
[ -z "$big" ] || die "over GitHub Pages' 100 MB a file: $big"
total=$(du -sk "$work/site" | cut -f1)
[ "$total" -lt 1000000 ] || die "the site is $((total / 1024)) MB, GitHub Pages takes 1 GB"

rm -rf "$out"
mv "$work/site" "$out"
echo "the site in $out ($((total / 1024)) MB; GitHub Pages: 1 GB a site, 100 MB a file):"
(cd "$out" && find . -type f | LC_ALL=C sort | sed 's|^\./|  |')
