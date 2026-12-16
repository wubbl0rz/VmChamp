#!/bin/sh
# The apt and dnf repos of vmchamp's packages, a static site for GitHub
# Pages, in build/pages/. Three steps, which tools/release.sh runs:
#
#   tools/repo.sh --fetch [--dry-run] [--keep N]
#       on the workvm (git, curl, sha256sum): the newest N releases'
#       (default 3) SHA256SUMS, SHA256SUMS.minisig2, .deb and .rpm into
#       build/repo/v<version>/, from build/release/<tag>/ where
#       tools/release.sh left them, else downloaded from the GitHub
#       release; build/repo/versions lists them, newest first.
#   tools/repo.sh --sign [--url URL] [--sig-wait S]
#       in the signing container (release.sh starts it: --network none,
#       the image of the release Dockerfile's stage repotools, build/
#       mounted): each release's SHA256SUMS must verify with the release
#       key (minisig, vmchamp's own check, the key compiled in) and name
#       exactly its version, each package its sum. The repo key never
#       comes here: it signs on your own machine, in two rounds whose
#       command lines this prints (the files of build/repo-sign/1 and 2
#       by name, no glob, into a fresh temp folder there, their sha256
#       checked against the ones printed, gpg in the key's own home,
#       the signatures back by name): 1. the rpm headers (rpmsign
#       through this script as its gpg, VMCHAMP_RPMSIG below), 2.
#       Release (InRelease) and repomd.xml (repomd.xml.asc), which
#       depend on the signed rpms. A name in build/repo-sign it did not
#       write stops it. It waits for each round (bounded), checks
#       every signature with
#       tools/repo-key.pub.asc alone (gpgv: that key, SHA-256 or
#       stronger, InRelease's text exactly Release, or Release and one
#       more newline as GnuPG 2.4.9 gives it); a bad one is moved
#       aside and it waits on.
#   tools/repo.sh --pack vX
#       on the workvm (tar, gzip, git): build/pages as
#       build/release/vX/vmchamp-repo-vX.tar.gz, the same bytes for the
#       same site (sorted, mtime SOURCE_DATE_EPOCH or the tag's commit
#       time, owner 0, gzip -n). A release asset: the Pages workflow
#       (.github/workflows/pages.yml) checks it (tools/pages-check.sh)
#       and publishes it on "release published".
#
# The site: deb/ (an apt flat repo: Packages, Packages.gz, Release,
# InRelease), rpm/ (a dnf repo: the rpms signed, repodata/ with
# repomd.xml.asc), vmchamp.asc (the repo key's public half, from
# tools/repo-key.pub.asc); nothing else. The install steps are in the
# README (tools/repo-site.sh's install_steps).
# Nothing is pushed: release.sh prints the commands to publish.
# docs/dev/release.md has the steps.
#
#   VMCHAMP_RELEASES      where the releases are downloaded from (tests)
#   VMCHAMP_REPO_VIA      the ssh name of the workvm, in the commands
#                         for your machine (release.sh sets it)
#   VMCHAMP_REPO_DIR      the project folder on the workvm (default: here)

# rpmsign runs this as its gpg (%__gpg) in --sign, VMCHAMP_RPMSIG the
# file of the rpm's header: without a signature beside it
# ($VMCHAMP_RPMSIG.sig) it keeps the header there and fails; with one
# (made on your machine, checked) it hands it back if the header is the
# one signed.
if [ -n "${VMCHAMP_RPMSIG:-}" ]; then
	[ "${1:-}" != --version ] || exec gpg --version
	o=
	while [ $# -gt 0 ]; do
		case $1 in -sbo) o=${2:-} && shift ;; esac
		shift
	done
	cat >"$VMCHAMP_RPMSIG.in" || exit 1
	if [ -f "$VMCHAMP_RPMSIG.sig" ]; then
		[ -n "$o" ] && cmp -s "$VMCHAMP_RPMSIG.in" "$VMCHAMP_RPMSIG" && cp "$VMCHAMP_RPMSIG.sig" "$o"
		exit
	fi
	mv "$VMCHAMP_RPMSIG.in" "$VMCHAMP_RPMSIG"
	exit 1
fi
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
       tools/repo.sh --sign [--url URL] [--sig-wait S]
       tools/repo.sh --pack vX

  --fetch         the releases' packages into build/repo/ (the workvm)
  --sign          check them, have them signed on your machine, the site into build/pages/ (the signing container)
  --pack vX       build/pages as build/release/vX/vmchamp-repo-vX.tar.gz (the workvm)
  --dry-run, -n   --fetch: only the overview; changes nothing
  --keep N        the newest N releases with packages (default 3)
  --url URL       where the site is served (default https://wubbl0rz.github.io/VmChamp)
  --sig-wait S    wait at most S seconds for each round of signatures (default 1800)

docs/dev/release.md has the steps."
mode=
dry=
keep=3
url=$default_url
sig_wait=1800
pack_tag=
next=
num() { case $2 in '' | *[!0-9]*) die "$1 takes a number, not \"$2\"" ;; esac; }
for a; do
	if [ -n "$next" ]; then
		case $next in
		keep) num --keep "$a" && keep=$a ;;
		sig-wait) num --sig-wait "$a" && sig_wait=$a ;;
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
	--keep | --sig-wait | --url) next=${a#--} ;;
	--keep=*) num --keep "${a#*=}" && keep=${a#*=} ;;
	--sig-wait=*) num --sig-wait "${a#*=}" && sig_wait=${a#*=} ;;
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
# --sign: in the signing container (no network). No secret key and no
# password come here, ever: the repo key signs on your own machine, in
# two rounds; this side checks each signature with the public key alone
# (gpgv) and builds the site around them.
out=build/pages
work=$(pwd)/build/.pages-work
sign=build/repo-sign
dir=${VMCHAMP_REPO_DIR:-$(pwd)}
via=${VMCHAMP_REPO_VIA:-}
pubhome=
cleanup() {
	if [ -n "$pubhome" ] && [ -d "$pubhome" ]; then
		GNUPGHOME=$pubhome gpgconf --kill all 2>/dev/null || :
		GNUPGHOME=$pubhome gpgconf --remove-socketdir 2>/dev/null || :
	fi
	rm -rf "$work" "$sign"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

missing=
for t in gpg gpgv apt-ftparchive createrepo_c rpmsign rpmkeys minisig sha256sum gzip cmp; do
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
# The values in the commands printed for your machine: pasted into your
# shell, so only these characters, single-quoted (as release.sh).
safe() { case $1 in '' | -* | *[!A-Za-z0-9._/:@+=-]*) return 1 ;; esac; }
q() { printf "'%s'" "$1"; }
# okname <name>: a file name for the signing rounds, as this script
# picks them: no option (no - first), no glob, quote or slash.
okname() { case $1 in [A-Za-z0-9]*) case $1 in *[!A-Za-z0-9._+-]*) return 1 ;; esac ;; *) return 1 ;; esac; }
if [ -z "$via" ]; then
	err "no VMCHAMP_REPO_VIA: the ssh name of this workvm, for the commands printed for your machine" "tools/release.sh sets it"
elif ! safe "$via"; then
	err "VMCHAMP_REPO_VIA \"$via\" has characters a shell reads: the commands for your machine would run them" "use only letters, digits and ._/:@+=- (not first: -)"
fi
safe "$dir" || err "VMCHAMP_REPO_DIR \"$dir\" has characters a shell reads" "use only letters, digits and ._/:@+=- (not first: -)"
picked=
if [ -f "$repo/versions" ]; then
	picked=$(grep -E "$semver" "$repo/versions" | tr '\n' ' ')
fi
[ -n "$picked" ] || err "no releases in $repo/versions" "tools/repo.sh --fetch puts them there (tools/release.sh runs it)"

tools=
command -v gpgv >/dev/null && tools="gpgv $(gpgv --version | sed -n '1s/.* //p')"
command -v apt-ftparchive >/dev/null && tools="$tools, apt-ftparchive $(apt-ftparchive --version 2>/dev/null | sed -n '1s/^apt \([^ ]*\).*/\1/p')"
command -v createrepo_c >/dev/null && tools="$tools, createrepo_c $(createrepo_c --version | sed -n '1s/^Version: *\([^ ]*\).*/\1/p')"
command -v rpmsign >/dev/null && tools="$tools, rpm $(rpm --version 2>/dev/null | sed -n '1s/.* //p')"

echo "apt and dnf repos into $out"
echo "  versions   ${picked% }"
echo "  url        $url"
echo "  key        repo key ${fpr:-?}, signs on your machine (gpg, ssh, scp): 1. the rpm headers, 2. InRelease and repomd.xml.asc; checked here with $pubkey alone"
echo "  tools      ${tools#, }, minisig"
if [ -n "$errs" ]; then
	printf '%s' "$errs" >&2
	exit 1
fi

# --- the packages, checked ---
rm -rf "$work" "$sign"
mkdir -p "$work/site/deb" "$work/site/rpm" "$work/orig/1" "$work/orig/2" "$work/good" "$work/size" "$sign/1" "$sign/2"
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

# --- the public key, for gpgv ---
pubhome=$work/gnupg-pub
mkdir -m 700 "$pubhome"
keyring=$work/repo-key.gpg
GNUPGHOME=$pubhome gpg --batch --quiet --dearmor -o "$keyring" "$pubkey" || die "gpg cannot read $pubkey"

# good <kind> <sig> <data>: the signature verifies with the repo key
# alone (gpgv), by the key of $pubkey, over SHA-256 or stronger. kind
# bin: not armored (rpm takes the bytes as they are); clear: a clear
# signed <data>, its text exactly <data> (or <data> and one more "\n":
# GnuPG 2.4.9 puts an empty line before the signature, which gpgv
# --output gives as text; apt reads the text without that last line
# break, so it gets <data>); det: detached. Says why not.
good() {
	g_kind=$1 g_sig=$2 g_data=$3
	if [ "$g_kind" = bin ] && [ "$(head -c 5 "$g_sig")" = ----- ]; then
		echo "armored, rpm takes a binary signature (gpg --no-armor)"
		return 1
	fi
	rm -f "$work/clear.txt"
	if [ "$g_kind" = clear ]; then
		set -- --output "$work/clear.txt" "$g_sig"
	else
		set -- "$g_sig" "$g_data"
	fi
	g_st=$(GNUPGHOME=$pubhome gpgv --keyring "$keyring" --status-fd 1 "$@" 2>/dev/null) || {
		echo "not the repo key's signature of $(basename "$g_data")"
		return 1
	}
	echo "$g_st" | awk -v f="$fpr" '$2 == "VALIDSIG" && $12 == f && ($10 == 8 || $10 == 9 || $10 == 10) { ok = 1 } END { exit !ok }' || {
		echo "not over SHA-256 or stronger by the key $fpr (gpg --digest-algo SHA512 -u $fpr)"
		return 1
	}
	if [ "$g_kind" = clear ] && ! cmp -s "$work/clear.txt" "$g_data" &&
		! { cat "$g_data" && echo; } | cmp -s "$work/clear.txt" -; then
		echo "its text is not this $(basename "$g_data") (an old one?)"
		return 1
	fi
}

# await <round> <sig>:<data>:<kind>...: waits (at most --sig-wait s)
# until each signature is in $sign/<round> (a size that stayed the same
# for a second) and good against $work/orig/<round>/<data>; the good
# one is copied to $work/good/ first, so it cannot change after the
# check. A bad one is moved to <sig>.badN and it waits on.
bad=0
await() {
	a_r=$1
	shift
	a_waited=0
	while :; do
		strict "$a_r" "$@"
		a_left=0
		for a_e; do
			a_s=${a_e%%:*} a_d=${a_e#*:}
			a_k=${a_d#*:} a_d=${a_d%%:*}
			[ ! -f "$work/good/$a_s" ] || continue
			a_left=$((a_left + 1))
			a_f=$sign/$a_r/$a_s
			[ -f "$a_f" ] && [ ! -L "$a_f" ] || continue
			a_size=$(wc -c <"$a_f")
			a_last=$(cat "$work/size/$a_s" 2>/dev/null) || a_last=
			echo "$a_size" >"$work/size/$a_s"
			[ "$a_size" -gt 0 ] && [ "$a_size" = "$a_last" ] || continue
			cp "$a_f" "$work/try"
			if a_why=$(good "$a_k" "$work/try" "$work/orig/$a_r/$a_d"); then
				mv "$work/try" "$work/good/$a_s"
				a_left=$((a_left - 1))
				echo "  $a_s: good"
			else
				bad=$((bad + 1))
				mv "$a_f" "$a_f.bad$bad"
				rm -f "$work/size/$a_s" "$work/try"
				echo "$a_f: $a_why; moved to $a_s.bad$bad, waiting on" >&2
			fi
		done
		[ "$a_left" -gt 0 ] || break
		[ "$a_waited" -lt "$sig_wait" ] || die "no good signatures in $sign/$a_r after $sig_wait s (build/pages unchanged)" \
			"run it again; --sig-wait <seconds> waits longer"
		sleep 1
		a_waited=$((a_waited + 1))
	done
}

# strict <round> <sig>:<data>:<kind>...: $sign/<round> holds only the
# names this wrote (each <data>), the signatures it waits for and those
# it moved aside (<sig>.badN); anything else (something on this workvm
# writes there) stops it. The names shown made safe for a terminal.
strict() {
	t_dir=$sign/$1
	shift
	t_odd=
	for t_p in "$t_dir"/* "$t_dir"/.[!.]* "$t_dir"/..?*; do
		[ -e "$t_p" ] || [ -L "$t_p" ] || continue
		t_n=${t_p##*/}
		t_ok=
		for t_e; do
			t_s=${t_e%%:*} t_d=${t_e#*:}
			t_d=${t_d%%:*}
			case $t_n in
			"$t_s" | "$t_d") t_ok=1 ;;
			"$t_s".bad*) case ${t_n#"$t_s".bad} in '' | *[!0-9]*) ;; *) t_ok=1 ;; esac ;;
			esac
		done
		[ -n "$t_ok" ] || t_odd="$t_odd $(printf '%s' "$t_n" | tr -c 'A-Za-z0-9._+=-' '?')"
	done
	[ -z "$t_odd" ] || die "$t_dir holds names this did not write:$t_odd" \
		"something on this workvm writes there: find out what before you sign anything (build/pages unchanged)"
}

# say <round> <what> <gpg lines> <back> <name>...: the block for your
# machine (one step a line, set -e: it stops at the first failure; the
# temp folder goes on every exit): the named files (okname) by name into
# a fresh temp folder, their sha256 checked against this side's copies
# (exactly these files, exactly these bytes), gpg in the repo key's own
# home (docs/dev/release.md) asking its password, the files <back>
# (names apart by spaces) back; scp from and to this workvm. No glob, no
# folder copied: a name planted on this workvm never reaches your
# machine, and gpg gets each file after --. <gpg lines>: one a line.
say() {
	s_round=$1 s_what=$2 s_gpg=$3 s_back=
	for s_n in $4; do
		okname "$s_n" || die "an odd name to sign: $s_n"
		s_back="$s_back $(q "$s_n")"
	done
	shift 4
	s_dir=$sign/$s_round
	for s_n; do
		okname "$s_n" || die "an odd name to sign: $s_n"
	done
	echo
	s_pw="gpg, asks its password"
	[ "$s_round" = 1 ] || s_pw="gpg; asks its password again only when gpg-agent forgot it, by default after 10 min"
	echo "sign $s_what on your machine with the repo key $fpr ($s_pw; scp from and to $via, VMCHAMP_RELEASE_VIA):"
	echo
	echo "    ( set -e"
	echo "      d=\$(mktemp -d); trap 'rm -rf \"\$d\"' EXIT; cd \"\$d\""
	printf '      scp -- \\\n'
	for s_n; do
		printf '        %s \\\n' "$(q "$via:$dir/$s_dir/$s_n")"
	done
	echo "        ."
	printf "      printf '%%s\\\\n' \\\\\n"
	s_i=0
	for s_n; do
		s_i=$((s_i + 1))
		s_end=' \'
		[ "$s_i" -lt $# ] || s_end=' |'
		printf '        %s%s\n' "$(q "$(cd "$work/orig/$s_round" && sha256sum -- "$s_n")")" "$s_end"
	done
	echo "        sha256sum -c --quiet --strict -"
	echo "      export GNUPGHOME=\"\$HOME/.vmchamp-repo-gnupg\""
	printf '%s\n' "$s_gpg" | sed 's/^/      /'
	printf '      scp --%s \\\n' "$s_back"
	echo "        $(q "$via:$dir/$s_dir/")"
	echo "    )"
	echo
	echo "waiting for the signatures in $s_dir (at most $sig_wait s; Ctrl+C stops) …"
}
g="gpg --local-user $fpr --digest-algo SHA512"

# --- round 1: the rpm headers ---
# rpmsign signs an rpm's header through %__gpg: here this script as a
# shim (VMCHAMP_RPMSIG, at the top). The first time it only keeps the
# header and fails; once the header's signature from your machine is
# good, it hands exactly that back, for exactly that header.
rpmdb=$work/rpmdb
mkdir -p "$rpmdb"
rpmsig() { # rpmsig <rpm>
	VMCHAMP_RPMSIG=$work/orig/1/$(basename "$1").hdr rpmsign --define "_dbpath $rpmdb" --define "__gpg $(pwd)/tools/repo.sh" \
		--define "_gpg_name $fpr" --define "_gpg_digest_algo sha512" --addsign "$1" >"$work/rpmsign.log" 2>&1
}
r1=
hdrs=
for f in "$work"/site/rpm/*.rpm; do
	n=$(basename "$f")
	okname "$n.hdr" || die "an odd rpm name: $n"
	! rpmsig "$f" || die "rpmsign signed $n without a signature from your machine"
	[ -s "$work/orig/1/$n.hdr" ] || die "rpmsign gave no header of $n to sign: $(cat "$work/rpmsign.log")"
	cp "$work/orig/1/$n.hdr" "$sign/1/"
	r1="$r1 $n.hdr.sig:$n.hdr:bin"
	hdrs="$hdrs $n.hdr"
done
# The names: okname, quoted in the loop.
# shellcheck disable=SC2086
say 1 "the rpm headers ($(echo $r1 | wc -w))" \
	"$(printf 'for f in'
		for h in $hdrs; do printf ' \\\n  %s' "$(q "$h")"; done
		printf '\ndo\n  %s \\\n    --no-armor --output "$f.sig" --detach-sign -- "$f"\ndone' "$g")" \
	"$(for h in $hdrs; do printf ' %s' "$h.sig"; done)" $hdrs
await 1 $r1
for f in "$work"/site/rpm/*.rpm; do
	n=$(basename "$f")
	cp "$work/good/$n.hdr.sig" "$work/orig/1/$n.hdr.sig"
	rpmsig "$f" || die "rpmsign could not put the signature into $n: $(cat "$work/rpmsign.log")"
done
rpmkeys --dbpath "$rpmdb" --import "$pubkey"
for f in "$work"/site/rpm/*.rpm; do
	rpmkeys --dbpath "$rpmdb" --checksig "$f" >"$work/k.log" 2>&1 && grep -q ': digests signatures OK$' "$work/k.log" ||
		die "$(basename "$f") is not signed by $pubkey: $(cat "$work/k.log")"
done
echo "the rpms signed by the repo key"

# --- the metadata: apt's flat repo, dnf's repodata ---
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
createrepo_c --quiet --no-database --general-compress-type=gz "$work/site/rpm" >/dev/null

# --- round 2: InRelease (apt reads only it) and repomd.xml.asc ---
cp "$work/site/deb/Release" "$work/site/rpm/repodata/repomd.xml" "$work/orig/2/"
cp "$work/orig/2/Release" "$work/orig/2/repomd.xml" "$sign/2/"
say 2 "Release and repomd.xml" "$g \\
  --clearsign --output InRelease -- Release
$g \\
  --armor --output repomd.xml.asc --detach-sign -- repomd.xml" \
	"InRelease repomd.xml.asc" Release repomd.xml
await 2 InRelease:Release:clear repomd.xml.asc:repomd.xml:det
cp "$work/good/InRelease" "$work/site/deb/InRelease"
cp "$work/good/repomd.xml.asc" "$work/site/rpm/repodata/repomd.xml.asc"
echo "signed on your machine; checked here with $pubkey alone"

# --- the rest of the site ---
cp "$pubkey" "$work/site/vmchamp.asc"

# --- GitHub Pages' limits: 100 MB a file, 1 GB a site ---
big=$(find "$work/site" -type f -size +100M)
[ -z "$big" ] || die "over GitHub Pages' 100 MB a file: $big"
total=$(du -sk "$work/site" | cut -f1)
[ "$total" -lt 1000000 ] || die "the site is $((total / 1024)) MB, GitHub Pages takes 1 GB"

rm -rf "$out"
mv "$work/site" "$out"
echo "the site in $out ($((total / 1024)) MB; GitHub Pages: 1 GB a site, 100 MB a file):"
(cd "$out" && find . -type f | LC_ALL=C sort | sed 's|^\./|  |')
