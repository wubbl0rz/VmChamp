#!/bin/sh
# Makes a vmchamp release of HEAD into build/release/v1.4.2/, in one go:
#
#   tools/release.sh [--dry-run] [--install-tools] [--yes] [v1.4.2]
#
# First the tools: git, xz, curl, tar and sha256sum must be there (else
# it names the distribution's install line); minisign 2 and the Go that
# go.mod names (its toolchain line, else its go line) it can download
# into ~/.cache/vmchamp-release, each checked against a SHA256 pinned below: it asks
# once, listing what is missing ("install them into ~/.cache/vmchamp-release? [y/N]").
# Its bin and go/bin come first in PATH, so tools
# installed by an earlier run are taken (build.sh removes build/).
# Then a preflight, before anything slow and before the key's password:
# the version and its tag, a clean tree, the secret key (and that it is
# the release key compiled in, where that can be told without the
# password), where the vmassets bundle comes from, what tools/sources.sh
# needs (docker or podman, its hosts), free space. It prints an overview
# and every problem at once, then asks "go on?".
#
#   --dry-run, -n      stop after the overview; changes nothing (missing
#                      tools are a problem of the overview then, unless
#                      --install-tools)
#   --install-tools    install missing tools without asking
#   --yes, -y          answer "go on?" with yes
#
# A question without a terminal is an error naming its flag.
#
# The version: the tag at HEAD, else the one given, else one to pick
# from suggestions after the newest tag (v0.1.0-beta: v0.1.0-beta.1,
# v0.1.0-rc.1, v0.1.0; v1.4.2: v1.4.3, v1.5.0, v2.0.0). A new tag is
# made, annotated and local only, after the preflight passed and you said
# yes (`git tag -a v1.4.2 -m "vmchamp 1.4.2"`); before it, CHANGELOG.md's
# "## Unreleased" becomes "## v1.4.2 — <date>" (tools/changelog.sh), in a
# commit of its own; that section is the release's notes (NOTES.md, for
# gh release create --notes-file). Unreleased without entries is a
# problem of the preflight. Without a terminal and
# without a version it refuses. Nothing is pushed: the end prints the
# commands to publish.
#
# Then: the recorded vmassets bundle (tools/vmassets.sh: the cache, else
# downloaded from the release that has it, else cut out of a release's
# binary, else built), vmchamp-linux-amd64 (with it embedded; no arm64
# release), vmassets-amd64.tar.xz (that bundle), vmchamp-1.4.2-sources.tar.xz
# (tools/sources.sh: the source the GPL and LGPL of the programs embedded
# ask for), SHA256SUMS of these three and SHA256SUMS.minisig2, the
# signature with the release key (minisign 2, SLH-DSA; trusted comment
# "vmchamp 1.4.2"), which vmchamp self upgrade checks. The key is offline
# and has a password: run it on your own machine, never in CI.
# docs/dev/release.md has the steps.
#
#   VMCHAMP_RELEASE_SECKEY  the secret key (default: minisign 2's own,
#                           ~/.minisign/minisign2.key)
#
# tools/release.sh --sources-only <version> builds only the sources
# tarball, into build/release/v<version>/ (no tag, key or minisign needed).
set -eu
cd "$(dirname "$0")/.."

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

if [ "${1:-}" = --sources-only ]; then
	[ $# -eq 2 ] || die "usage: tools/release.sh --sources-only <version>"
	exec tools/sources.sh "$2"
fi
usage="usage: tools/release.sh [--dry-run] [--install-tools] [--yes] [v1.2.3]
       tools/release.sh --sources-only <version>

  --dry-run, -n      only the tools check and the preflight overview; changes nothing
  --install-tools    download missing tools (minisign 2, Go) into ~/.cache/vmchamp-release without asking
  --yes, -y          answer \"go on?\" (before the tag and the build) with yes

docs/dev/release.md has the steps."
dry=
install_tools=
yes=
want_tag=
for a; do
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--dry-run | -n) dry=1 ;;
	--install-tools) install_tools=1 ;;
	--yes | -y) yes=1 ;;
	-*) die "unknown option $a" "$(echo "$usage" | head -1) (--help)" ;;
	*)
		[ -z "$want_tag" ] || die "one version only" "$(echo "$usage" | head -1)"
		want_tag=v${a#v}
		;;
	esac
done

arch=amd64
key=${VMCHAMP_RELEASE_SECKEY:-$HOME/.minisign/minisign2.key}
# The version as vmchamp reads it (internal/version.Parse): x.y.z[-pre].
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
is_version() { echo "$1" | grep -Eq "$semver"; }
tilde() { case $1 in "$HOME"/*) echo "~${1#"$HOME"}" ;; *) echo "$1" ;; esac; }

# The problems found, said all at once: err <message> <fix>.
errs=
err() {
	errs="${errs}error: $1
  $2
"
}

# semsort: the versions on stdin (no v) in semver order, oldest first.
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

# suggest <newest version or "">: the next versions, most likely first.
suggest() {
	case $1 in
	"") echo "0.1.0 1.0.0" ;;
	*-*)
		core=${1%%-*}
		pre=${1#*-}
		stage=$(echo "$pre" | sed 's/\.[0-9]*$//')
		n=$(echo "$pre" | sed -n 's/^.*\.\([0-9][0-9]*\)$/\1/p')
		s="$core-$stage.$((${n:-0} + 1))"
		later=
		case $stage in
		alpha) later="beta rc" ;;
		beta) later=rc ;;
		esac
		for l in $later; do s="$s $core-$l.1"; done
		echo "$s $core"
		;;
	*)
		ma=${1%%.*}
		r=${1#*.}
		mi=${r%%.*}
		pa=${r#*.}
		echo "$ma.$mi.$((pa + 1)) $ma.$((mi + 1)).0 $((ma + 1)).0.0"
		;;
	esac
}

# --- tools ---
# What a release needs that a distribution has is named with its install
# line; minisign 2 and the Go of go.mod can be downloaded into
# ~/.cache/vmchamp-release, checked against these pins (no checksum is fetched at run
# time). Update them in the monthly check (docs/dev/recurring.md) and
# whenever go.mod's toolchain changes.
#
# minisign 2.0.1: one tarball for x86_64 and aarch64. Its SHA256 is the
# digest GitHub lists for the asset, computed again from the download
# (2026-12-09), whose minisign signature (.minisig) verified with
# jedisct1's key RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3
# (https://jedisct1.github.io/minisign/).
minisign_version=2.0.1
minisign_url=https://github.com/jedisct1/minisign/releases/download/$minisign_version/minisign-$minisign_version-linux.tar.gz
minisign_sha256=a6e6f0eb5affcd13b730fcd04acc0537c9260ef03eee0b510af2c35255c4273d
# Go, "<version> <GOARCH> <sha256>": the official tarballs of
# https://go.dev/dl/, sums from https://go.dev/dl/?mode=json&include=all
# (2026-12-09), the amd64 one computed again from the download.
go_pins='
1.27.4 amd64 7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840
1.27.4 arm64 3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92
'
# Outside build/: ./build.sh empties that, and Go is 67 MB.
tools_dir=${XDG_CACHE_HOME:-$HOME/.cache}/vmchamp-release
tools_show=$(tilde "$tools_dir")
PATH=$tools_dir/bin:$tools_dir/go/bin:$PATH
export PATH

# The ones a distribution has: no download, its install line.
missing=
debs=
rpms=
for t in git xz curl tar sha256sum; do
	command -v "$t" >/dev/null && continue
	missing="$missing $t"
	case $t in
	xz) debs="$debs xz-utils" rpms="$rpms xz" ;;
	sha256sum) debs="$debs coreutils" rpms="$rpms coreutils" ;;
	*) debs="$debs $t" rpms="$rpms $t" ;;
	esac
done
if [ -n "$missing" ]; then
	os=$( (. /etc/os-release && echo "${ID:-} ${ID_LIKE:-}") 2>/dev/null) || os=
	case " $os " in
	*" debian "* | *" ubuntu "*) how="sudo apt install$debs" ;;
	*" fedora "* | *" rhel "* | *" centos "* | *" almalinux "* | *" rocky "*) how="sudo dnf install$rpms" ;;
	*) how="install them with your distribution's package manager (Debian: xz-utils, coreutils; Fedora: xz, coreutils)" ;;
	esac
	die "missing:$missing (a release needs them; nothing done)" "$how"
fi

case $(uname -m) in
x86_64 | amd64) goarch=amd64 march=x86_64 ;;
aarch64 | arm64) goarch=arm64 march=aarch64 ;;
*) goarch= march= ;;
esac
go_want=$(sed -n 's/^toolchain go//p' go.mod)
[ -n "$go_want" ] || go_want=$(sed -n 's/^go //p' go.mod)
need=
need_text=
mver=
if command -v minisign >/dev/null; then
	mver=$(minisign -v 2>/dev/null | sed -n '1s/^minisign //p')
fi
case $mver in
[2-9].* | [1-9][0-9]*) ;;
"") need="$need minisign" need_text="$need_text, minisign 2" ;;
*) need="$need minisign" need_text="$need_text, minisign 2 (have $mver)" ;;
esac
go_have=
if command -v go >/dev/null; then
	go_have=$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null) || go_have=
fi
if [ "$go_have" != "go$go_want" ]; then
	need="$need go"
	need_text="$need_text, go $go_want${go_have:+ (have $go_have)}"
fi
need_text=${need_text#, }
go_sha256=$(echo "$go_pins" | awk -v v="$go_want" -v a="$goarch" '$1 == v && $2 == a { print $3 }')

# fetch <url> <sha256> <file>: downloads it and checks the sum; a wrong
# one removes the file and stops.
fetch() {
	echo "downloading $1"
	curl -fsSL --connect-timeout 20 --max-time 900 -o "$3" "$1" || die "cannot download $1 (not installed)"
	got=$(sha256sum "$3" | cut -d' ' -f1)
	if [ "$got" != "$2" ]; then
		rm -f "$3"
		die "$1 has sha256 $got, tools/release.sh pins $2: not installed" \
			"a changed upstream file is not taken; check it and update the pin"
	fi
}

install_missing() {
	dl=$tools_dir/dl
	rm -rf "$dl"
	mkdir -p "$dl" "$tools_dir/bin"
	case $need in
	*" minisign"*)
		fetch "$minisign_url" "$minisign_sha256" "$dl/minisign.tar.gz"
		# Only the binary (the tarball has macOS ._ files besides).
		m=minisign-linux/$march/minisign
		tar -xzf "$dl/minisign.tar.gz" -C "$dl" "$m" 2>"$dl/tar.err" || die "cannot unpack $m: $(cat "$dl/tar.err")"
		mv "$dl/$m" "$tools_dir/bin/minisign"
		chmod 755 "$tools_dir/bin/minisign"
		echo "installed $(minisign -v | head -1) into $tools_show/bin"
		;;
	esac
	case $need in
	*" go"*)
		fetch "https://go.dev/dl/go$go_want.linux-$goarch.tar.gz" "$go_sha256" "$dl/go.tar.gz"
		tar -xzf "$dl/go.tar.gz" -C "$dl"
		rm -rf "$tools_dir/go"
		mv "$dl/go" "$tools_dir/go"
		[ "$(GOTOOLCHAIN=local go env GOVERSION)" = "go$go_want" ] || die "$tools_show/go is not go $go_want"
		echo "installed go $go_want into $tools_show/go"
		;;
	esac
	rm -rf "$dl"
}

if [ -n "$need" ]; then
	if [ -z "$march" ]; then
		die "missing: $need_text · no download for $(uname -m) (only x86_64 and aarch64)" \
			"install minisign 2 (https://github.com/jedisct1/minisign/releases) and go $go_want (https://go.dev/dl/)"
	fi
	case $need in
	*" go"*)
		[ -n "$go_sha256" ] || die "missing: $need_text · go.mod wants go $go_want, tools/release.sh pins go$(echo "$go_pins" | awk -v a="$goarch" '$2 == a { printf " %s", $1 }') for $goarch" \
			"add go $go_want to go_pins in tools/release.sh (sums: https://go.dev/dl/?mode=json&include=all), or install it yourself"
		;;
	esac
	if [ -n "$install_tools" ]; then
		echo "missing: $need_text · installing them into $tools_show (--install-tools)"
		install_missing
	elif [ -n "$dry" ]; then
		err "missing: $need_text" "tools/release.sh --install-tools downloads them into $tools_show (also with --dry-run)"
	elif [ -t 0 ]; then
		echo "missing: $need_text"
		printf 'install them into %s (downloads, checked against pinned SHA256)? [y/N] ' "$tools_show"
		read -r a || a=
		case $a in y | Y | yes) install_missing ;; *) die "stopped: nothing done" ;; esac
	else
		err "missing: $need_text · no terminal to answer: pass --install-tools" \
			"tools/release.sh --install-tools downloads them into $tools_show (checked against pinned SHA256)"
	fi
fi

# --- the version and its tag ---
releases=https://github.com/wubbl0rz/VmChamp/releases
latest=$(curl -fsS --connect-timeout 10 --max-time 20 -o /dev/null -w '%{redirect_url}' "$releases/latest" 2>/dev/null) || latest=
case $latest in */releases/tag/*) latest=${latest##*/releases/tag/} ;; *) latest= ;; esac
all_tags=$(git tag -l 'v*' | sed 's/^v//' | while read -r t; do is_version "$t" && echo "$t"; done)
known=$all_tags
if [ -n "$latest" ] && ! git rev-parse -q --verify "refs/tags/$latest" >/dev/null; then
	echo "note: GitHub's latest release $latest has no tag here (git fetch --tags <github remote>); counted for the suggestions"
	known=$(printf '%s\n%s\n' "$all_tags" "${latest#v}")
fi
newest=$(echo "$known" | grep . | semsort | tail -1) || newest=
head_tags=$(git tag --points-at HEAD -l 'v*' | sed 's/^v//' | while read -r t; do is_version "$t" && echo "$t"; done)
head_short=$(git rev-parse --short HEAD)
tag=
tag_new=
tag_line=
if [ -n "$want_tag" ]; then
	tag=$want_tag
	if ! is_version "${tag#v}"; then
		err "$tag is no version" "a version is v1.2.3 or v1.3.0-rc.1"
		tag_line="$tag: no version"
	elif git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
		if [ "$(git rev-parse "$tag^{commit}")" = "$(git rev-parse HEAD)" ]; then
			tag_line="$tag at HEAD ($head_short)"
		else
			err "tag $tag exists, at $(git rev-parse --short "$tag^{commit}"), not at HEAD ($head_short)" \
				"check out $tag to release it, or pick another version"
			tag_line="$tag: elsewhere"
		fi
	else
		tag_new=1
	fi
elif [ -n "$head_tags" ]; then
	tag=v$(echo "$head_tags" | semsort | tail -1)
	tag_line="$tag at HEAD ($head_short)"
else
	sugg=$(suggest "$newest")
	newest_s=none
	[ -z "$newest" ] || newest_s=v$newest
	if [ -n "$dry" ]; then
		tag_line="none at HEAD ($head_short); newest $newest_s; would suggest$(for s in $sugg; do printf ' v%s' "$s"; done)"
	elif [ -t 0 ]; then
		echo "HEAD ($head_short) has no tag; the newest is $newest_s. Release as:"
		i=0
		for s in $sugg; do
			i=$((i + 1))
			echo "  $i) v$s"
		done
		printf 'number or version [1]: '
		read -r pick || pick=
		case ${pick:-1} in
		[0-9]) tag=v$(echo "$sugg" | tr ' ' '\n' | sed -n "${pick:-1}p") ;;
		*) tag=v${pick#v} ;;
		esac
		[ "$tag" != v ] || die "no such choice: $pick"
		is_version "${tag#v}" || die "$tag is no version" "a version is v1.2.3 or v1.3.0-rc.1"
		if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
			die "tag $tag exists, at $(git rev-parse --short "$tag^{commit}")" "pick another version"
		fi
		tag_new=1
	else
		err "HEAD has no tag and there is no terminal to pick one" \
			"name it: tools/release.sh v$(echo "$sugg" | cut -d' ' -f1)"
		tag_line="none at HEAD ($head_short)"
	fi
fi
if [ -n "$tag_new" ]; then
	tag_line="$tag: new, made at HEAD ($head_short) after \"go on\""
	# Only a newer version is offered by self upgrade.
	if [ -n "$newest" ] && [ "$(printf '%s\n%s\n' "$newest" "${tag#v}" | semsort | tail -1)" != "${tag#v}" ]; then
		err "$tag is not newer than v$newest: self upgrade would not take it" \
			"pick a version after v$newest (e.g. v$(suggest "$newest" | cut -d' ' -f1))"
	fi
fi
version=${tag#v}

# --- the changelog ---
# A new tag takes CHANGELOG.md's "## Unreleased" (tools/changelog.sh):
# it becomes "## <tag> — <date>", committed before the tag; a tag made
# already needs its section. The section is the release's notes.
if [ -n "$tag_new" ] || [ -z "$tag" ]; then
	if ! entries=$(tools/changelog.sh count 2>&1); then
		err "${entries#error: }" "add a \"## Unreleased\" section to CHANGELOG.md"
		changelog="CHANGELOG.md: no Unreleased"
	elif [ "$entries" -eq 0 ]; then
		err "CHANGELOG.md's \"## Unreleased\" has no entries" \
			"write what changed since the last release there (\"- \" lines), commit it"
		changelog="CHANGELOG.md: Unreleased empty"
	else
		changelog="CHANGELOG.md: $entries entries under Unreleased, become ${tag:-the new version} (a commit before the tag)"
	fi
elif tools/changelog.sh notes "$tag" >/dev/null 2>&1; then
	changelog="CHANGELOG.md: section $tag"
else
	err "CHANGELOG.md has no section $tag" "add \"## $tag — <date>\" with its changes, or release a new version"
	changelog="CHANGELOG.md: no section $tag"
fi

# --- the tree ---
changes=$(git status --porcelain | wc -l)
if [ "$changes" -gt 0 ]; then
	err "the tree has $changes changed or untracked files: a release is of the tag alone" \
		"commit them (git status), or move them out of the way"
	tree="$changes changes"
else
	tree="tree clean"
fi

# --- the tools' line ---
tools=$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null) || tools=go
tools="$tools, git $(git --version | cut -d' ' -f3)"
tools="$tools, xz $(xz --version | sed -n '1s/.* //p')"
tools="$tools, curl"
mver=
command -v minisign >/dev/null && mver=$(minisign -v 2>/dev/null | sed -n '1s/^minisign //p')
case $mver in [2-9].* | [1-9][0-9]*) tools="$tools, minisign $mver" ;; esac

# --- the keys ---
# hexof <base64 line>: its bytes as hex, no spaces.
hexof() { echo "$1" | base64 -d 2>/dev/null | od -An -tx1 -v | tr -d ' \n'; }
# keyid <16 hex>: the key ID as minisign shows it (little endian).
keyid() { echo "$1" | sed 's/../& /g' | awk '{ for (i = NF; i > 0; i--) printf "%s", toupper($i); print "" }'; }
pub=$(sed -n 's/^var releaseKey = "\(.*\)"$/\1/p' internal/upgrade/release.go)
pubhex=
if [ -z "$pub" ]; then
	err "no release key in internal/upgrade/release.go: a release without one cannot upgrade itself" \
		"put the public key in (docs/dev/release.md, \"The release key\")"
else
	pubhex=$(hexof "$pub")
	[ "$(echo "$pubhex" | cut -c1-4)" = 534c ] || err "the release key in internal/upgrade/release.go is no minisign 2 (SLH-DSA) key" \
		"put the second line of minisign2.pub in (docs/dev/release.md)"
fi
pubid=$(keyid "$(echo "$pubhex" | cut -c5-20)")
keyline=$(tilde "$key")
if [ ! -e "$key" ]; then
	err "no secret key $(tilde "$key")" "VMCHAMP_RELEASE_SECKEY=<file> names another (docs/dev/release.md: the release key)"
	keyline="$keyline: missing"
elif [ ! -r "$key" ] || [ ! -f "$key" ]; then
	err "cannot read the secret key $(tilde "$key")" "check its owner and mode (ls -l $(tilde "$key"))"
	keyline="$keyline: unreadable"
else
	kh=$(hexof "$(sed -n 2p "$key")")
	case $(echo "$kh" | cut -c1-4) in
	534c) ;;
	4564)
		err "$(tilde "$key") is an Ed25519 key: vmchamp takes only minisign 2's SLH-DSA" \
			"make an SLH-DSA key (minisign 2: minisign -G) or name it with VMCHAMP_RELEASE_SECKEY"
		;;
	*) err "$(tilde "$key") is no minisign secret key" "name the right file with VMCHAMP_RELEASE_SECKEY" ;;
	esac
	if [ "$(echo "$kh" | cut -c5-8)" = 0000 ]; then
		# Not encrypted: the key ID follows sig alg, kdf alg, chk alg,
		# salt, opslimit and memlimit (54 bytes).
		kid=$(keyid "$(echo "$kh" | cut -c109-124)")
		if [ -n "$pubid" ] && [ "$kid" != "$pubid" ]; then
			err "$(tilde "$key") is key $kid, the release key compiled in is $pubid" \
				"name the release key with VMCHAMP_RELEASE_SECKEY, or put this key's public key into internal/upgrade/release.go"
		fi
		keyline="$keyline · key $kid, no password"
	else
		keyline="$keyline · encrypted: its key ID is checked after signing"
	fi
fi
[ -z "$pubid" ] || keyline="$keyline; release key $pubid"

# --- vmassets, sources, space ---
vm=$(tools/vmassets.sh plan "$arch" 2>&1) || err "tools/vmassets.sh plan failed: $vm" "see above"
vm_how=${vm%% *}
vm_text=${vm#* }
engine=
if command -v docker >/dev/null && docker info >/dev/null 2>&1; then
	engine=docker
elif command -v podman >/dev/null; then
	engine=podman
fi
case $vm_how in
build) [ -n "$engine" ] || err "the vmassets bundle must be built, and there is no docker or podman" "install one (or start docker)" ;;
offline) err "cannot reach GitHub's releases to fetch the vmassets bundle" "check the network" ;;
esac
if src=$(tools/sources.sh --check "$version" 2>&1); then
	sources=$src
else
	sources="see the errors"
	errs="$errs$src
"
fi
out=build/release/$tag
mkdir_probe=.
[ -d build ] && mkdir_probe=build
free=$(df -Pk "$mkdir_probe" | awk 'NR == 2 { print $4 }')
space="$((free / 1024 / 1024)) GB free"
if [ "${free:-0}" -lt 2097152 ]; then
	err "only $space in $mkdir_probe: a release needs about 1 GB (the sources' work folder), 2 GB to be safe" "free some space"
fi
outline=$out
[ -n "$tag" ] || outline="build/release/<version>"
[ -z "$tag" ] || [ ! -e "$out" ] || outline="$out (replaced)"

echo "release ${tag:-(no version yet)}"
echo "  tag        ${tag_line:-$tag}, $tree"
echo "  changelog  ${changelog#CHANGELOG.md: }"
echo "  vmassets   $vm_text"
echo "  key        $keyline"
echo "  sources    $sources"
echo "  tools      ${tools#, }"
echo "  out        $outline, $space"
if [ -n "$errs" ]; then
	printf '%s' "$errs" >&2
	exit 1
fi
[ -z "$dry" ] || exit 0
if [ -n "$yes" ]; then
	echo "go on: yes (--yes)"
elif [ -t 0 ]; then
	printf 'go on? [y/N] '
	read -r a || a=
	case $a in y | Y | yes) ;; *) die "stopped: nothing done" ;; esac
else
	die "go on? · no terminal to answer: pass --yes (nothing done)" \
		"tools/release.sh --yes${want_tag:+ $want_tag} goes on to the tag, the build and the signature"
fi

# --- go ---
if [ -n "$tag_new" ]; then
	tools/changelog.sh release "$tag"
	git add CHANGELOG.md
	git commit -q -m "changelog: $tag" -- CHANGELOG.md
	head_short=$(git rev-parse --short HEAD)
	echo "CHANGELOG.md: Unreleased is $tag now (commit $head_short, here only)"
	git tag -a "$tag" -m "vmchamp $version"
	echo "tagged $tag at HEAD ($head_short), here only"
fi
rm -rf "$out"
mkdir -p "$out"
# The bundle released is the recorded one (build.sh's download is
# checked against it); a release builds it only when no release has it.
tools/vmassets.sh get --build "$arch"
cp "internal/engine/vmassets/vmassets-$arch.tar.xz" "$out/vmassets-$arch.tar.xz"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -tags vmassets \
	-ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=$version" \
	-o "$out/vmchamp-linux-$arch" ./cmd/vmchamp
echo "built $out/vmchamp-linux-$arch"
# The sources of the bundle just embedded (its VERSIONS).
tools/sources.sh "$version" "$out"
(cd "$out" && sha256sum "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" "vmchamp-$version-sources.tar.xz" >SHA256SUMS)
# Asks for the key's password. minisign 2 writes SHA256SUMS.minisig2.
minisign -S -s "$key" -m "$out/SHA256SUMS" -t "vmchamp $version"
[ -f "$out/SHA256SUMS.minisig2" ] || die "no $out/SHA256SUMS.minisig2: is $key an SLH-DSA (minisign 2) key?"
minisign -V -P "$pub" -m "$out/SHA256SUMS" -x "$out/SHA256SUMS.minisig2" ||
	die "the signature does not verify with the release key in internal/upgrade/release.go ($pubid)" \
		"sign with that key (VMCHAMP_RELEASE_SECKEY), or put this key's public key in"
tools/changelog.sh notes "$tag" >"$out/NOTES.md"
files=
echo "release $tag in $out (notes: $out/NOTES.md, from CHANGELOG.md):"
for f in "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" SHA256SUMS SHA256SUMS.minisig2 "vmchamp-$version-sources.tar.xz"; do
	[ -f "$out/$f" ] || die "no $out/$f"
	echo "  $f ($(du -h "$out/$f" | cut -f1))"
	files="$files $out/$f"
done
remote=$(git remote -v | awk '$2 ~ /github\.com[:\/]wubbl0rz\/VmChamp(\.git)?$/ && $3 == "(push)" { print $1; exit }')
pre=
case $version in *-*) pre=" (a pre-release: GitHub marks it \"latest\" unless you add --prerelease, and self upgrade takes only \"latest\")" ;; esac
echo "nothing is pushed. To publish$pre:"
branch=$(git branch --show-current)
echo "  git push ${remote:-origin} ${branch:+$branch }$tag"
echo "  gh release create $tag --repo wubbl0rz/VmChamp --verify-tag --title \"vmchamp $version\" \\"
echo "   --notes-file $out/NOTES.md \\"
echo "   $files"
