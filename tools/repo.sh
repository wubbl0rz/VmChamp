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
#
# The site: deb/ (an apt flat repo: Packages, Packages.gz, Release,
# InRelease, Release.gpg), rpm/ (a dnf repo: the rpms signed, repodata/
# with repomd.xml.asc), vmchamp.asc (the repo key's public half, from
# tools/repo-key.pub.asc), vmchamp.sources (apt, deb822), vmchamp.repo
# (dnf) and index.html with the install steps. Nothing is pushed:
# release.sh prints the commands to publish. docs/dev/release.md has the
# steps.
#
#   VMCHAMP_RELEASES      where the releases are downloaded from (tests)
#   VMCHAMP_REPO_KEYDIR   the key's folder (on tmpfs; tests)
#   VMCHAMP_REPO_KEY_HINT the line that copies the key in, printed while
#                         it waits (release.sh's, for the user's machine)
set -eu
cd "$(dirname "$0")/.."

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/repo.sh --fetch [--dry-run] [--keep N]
       tools/repo.sh --sign [--url URL] [--key-wait S]

  --fetch         the releases' packages into build/repo/ (the workvm)
  --sign          check and sign them into build/pages/ (the signing container)
  --dry-run, -n   --fetch: only the overview; changes nothing
  --keep N        the newest N releases with packages (default 3)
  --url URL       where the site is served (default https://wubbl0rz.github.io/VmChamp)
  --key-wait S    wait at most S seconds for the repo key (default 1800)

docs/dev/release.md has the steps."
mode=
dry=
keep=3
url=https://wubbl0rz.github.io/VmChamp
key_wait=1800
next=
num() { case $2 in '' | *[!0-9]*) die "$1 takes a number, not \"$2\"" ;; esac; }
for a; do
	if [ -n "$next" ]; then
		case $next in
		keep) num --keep "$a" && keep=$a ;;
		key-wait) num --key-wait "$a" && key_wait=$a ;;
		url) url=$a ;;
		esac
		next=
		continue
	fi
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--fetch | --sign)
		[ -z "$mode" ] || die "--fetch or --sign, not both" "$(echo "$usage" | head -1) (--help)"
		mode=${a#--}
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
[ -n "$mode" ] || die "--fetch or --sign?" "$(echo "$usage" | head -1) (--help)"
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
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
# pkgs <version>: the package file names of that release.
pkgs() { echo "vmchamp_$1_amd64.deb vmchamp-$1-1.x86_64.rpm"; }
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
if [ "$mode" = fetch ]; then
	missing=
	for t in git curl sha256sum; do
		command -v "$t" >/dev/null || missing="$missing $t"
	done
	[ -z "$missing" ] || die "missing:$missing"

	# semsort: the versions on stdin (no v) in semver order, oldest first
	# (as in tools/release.sh).
	semsort() {
		awk '
		function num(x, y) { x += 0; y += 0; return x < y ? -1 : x > y }
		function id(x, y,   xn, yn) {
			xn = x ~ /^[0-9]+$/; yn = y ~ /^[0-9]+$/
			if (xn && yn) return num(x, y)
			if (xn) return -1
			if (yn) return 1
			return x < y ? -1 : x > y
		}
		function cmp(a, b,   pa, pb, i, c, A, B, na, nb) {
			pa = pb = ""
			if ((i = index(a, "-"))) { pa = substr(a, i + 1); a = substr(a, 1, i - 1) }
			if ((i = index(b, "-"))) { pb = substr(b, i + 1); b = substr(b, 1, i - 1) }
			split(a, A, "."); split(b, B, ".")
			for (i = 1; i <= 3; i++) if ((c = num(A[i], B[i]))) return c
			if (pa == "" || pb == "") return (pa == "") - (pb == "")
			na = split(pa, A, "."); nb = split(pb, B, ".")
			for (i = 1; i <= na && i <= nb; i++) if ((c = id(A[i], B[i]))) return c
			return num(na, nb)
		}
		{ v[n++] = $0 }
		END {
			for (i = 1; i < n; i++)
				for (j = i; j > 0 && cmp(v[j - 1], v[j]) > 0; j--) { t = v[j]; v[j] = v[j - 1]; v[j - 1] = t }
			for (i = 0; i < n; i++) print v[i]
		}'
	}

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
cat >"$work/site/vmchamp.sources" <<EOF
Types: deb
URIs: $url/deb/
Suites: ./
Signed-By: /etc/apt/keyrings/vmchamp.asc
EOF
cat >"$work/site/vmchamp.repo" <<EOF
[vmchamp]
name=vmchamp
baseurl=$url/rpm/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=$url/vmchamp.asc
EOF
: >"$work/site/.nojekyll"
# esc: text for HTML.
esc() { sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g'; }
fprspaced=$(echo "$fpr" | sed 's/..../& /g; s/ $//')
newest=$(echo "$picked" | awk '{ print $1 }')
rows=
for v in $picked; do
	set -- $(pkgs "$v")
	rows="$rows      <li>$v: <a href=\"deb/$1\">$1</a> · <a href=\"rpm/$2\">$2</a> · <a href=\"https://github.com/wubbl0rz/VmChamp/releases/tag/v$v\">release</a></li>
"
done
# The install steps: index.html shows them; the install test runs them.
apt_html=$(esc <<EOF
sudo apt update && sudo apt install ca-certificates curl
sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSLo /etc/apt/keyrings/vmchamp.asc $url/vmchamp.asc
sudo curl -fsSLo /etc/apt/sources.list.d/vmchamp.sources $url/vmchamp.sources
sudo apt update && sudo apt install vmchamp
EOF
)
dnf_html=$(esc <<EOF
sudo curl -fsSLo /etc/yum.repos.d/vmchamp.repo $url/vmchamp.repo
sudo dnf install vmchamp
EOF
)
{
	cat <<EOF
<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>vmchamp packages: apt and dnf</title>
<style>
  :root { color-scheme: light dark; --fg: #1f2328; --bg: #fff; --muted: #59636e; --code: #f6f8fa; --line: #d1d9e0; --accent: #0969da; }
  @media (prefers-color-scheme: dark) { :root { --fg: #e6edf3; --bg: #0d1117; --muted: #9198a1; --code: #151b23; --line: #3d444d; --accent: #4493f8; } }
  body { margin: 0; background: var(--bg); color: var(--fg); font: 16px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; }
  main { max-width: 46rem; margin: 0 auto; padding: 2.5rem 1.25rem 4rem; }
  h1 { font-size: 1.7rem; margin: 0 0 .25rem; }
  h2 { font-size: 1.2rem; margin: 2.2rem 0 .5rem; padding-bottom: .3rem; border-bottom: 1px solid var(--line); }
  p.lead, .muted { color: var(--muted); }
  pre { background: var(--code); border: 1px solid var(--line); border-radius: 6px; padding: .9rem 1rem; overflow-x: auto; font-size: .88rem; line-height: 1.5; }
  code { font-family: ui-monospace, SFMono-Regular, "Cascadia Mono", Menlo, monospace; }
  p code, li code { background: var(--code); padding: .1rem .3rem; border-radius: 4px; font-size: .88em; }
  a { color: var(--accent); }
  ul { padding-left: 1.2rem; }
</style>
</head>
<body>
<main>
  <h1>vmchamp packages</h1>
  <p class="lead">apt and dnf repositories of <a href="https://github.com/wubbl0rz/VmChamp">vmchamp</a>, for x86-64. Newest: $newest.</p>

  <h2>Debian, Ubuntu (apt)</h2>
  <p>Debian 12 and newer, Ubuntu 24.04 and newer:</p>
<pre id="apt"><code>$apt_html</code></pre>
  <p>Updates come with <code>sudo apt update &amp;&amp; sudo apt upgrade</code>.</p>

  <h2>Fedora, RHEL, AlmaLinux, Rocky Linux (dnf)</h2>
  <p>Fedora, and RHEL and its rebuilds 9 and newer:</p>
<pre id="dnf"><code>$dnf_html</code></pre>
  <p>dnf asks once to import the key: its fingerprint must be the one below. Updates come with <code>sudo dnf upgrade --refresh</code>.</p>

  <h2>The key</h2>
  <p>Both repositories are signed with this OpenPGP key (<a href="vmchamp.asc">vmchamp.asc</a>), used for nothing else:</p>
<pre><code>$fprspaced</code></pre>
  <p class="muted">The packages are those of the GitHub releases: their SHA256SUMS are signed with vmchamp's release key (minisign). <code>vmchamp self upgrade</code> does not update a vmchamp from these packages: apt or dnf do.</p>

  <h2>Versions here</h2>
  <ul>
$rows  </ul>
</main>
</body>
</html>
EOF
} >"$work/site/index.html"

# --- GitHub Pages' limits: 100 MB a file, 1 GB a site ---
big=$(find "$work/site" -type f -size +100M)
[ -z "$big" ] || die "over GitHub Pages' 100 MB a file: $big"
total=$(du -sk "$work/site" | cut -f1)
[ "$total" -lt 1000000 ] || die "the site is $((total / 1024)) MB, GitHub Pages takes 1 GB"

rm -rf "$out"
mv "$work/site" "$out"
echo "the site in $out ($((total / 1024)) MB; GitHub Pages: 1 GB a site, 100 MB a file):"
(cd "$out" && find . -type f ! -name .nojekyll | sort | sed 's|^\./|  |')
