#!/bin/sh
# Makes a vmchamp release of HEAD into build/release/v1.4.2/:
#
#   tools/release.sh [--dry-run] [--install-tools] [--yes] [--key-wait S] [v1.4.2]
#   tools/release.sh --sources-only <version>   only the sources tarball
#
#   --dry-run, -n      stop after the overview; changes nothing
#   --install-tools    download missing tools without asking
#   --yes, -y          answer "go on?" with yes
#   --key-wait S       wait at most S seconds for the key (default 1800)
#
# Missing minisign 2 and Go (go.mod's) can be downloaded into
# ~/.cache/vmchamp-release, checked against SHA256s pinned below. A
# preflight checks everything (version, clean tree, key folder, vmassets,
# sources, space) before anything slow, prints all problems at once,
# then asks "go on?". A question without a terminal is an error naming
# its flag.
#
# The secret key is never kept here: after the build, right before
# signing, release.sh waits for it at
# $XDG_RUNTIME_DIR/vmchamp-release/minisign.key (RAM, tmpfs; it says
# where and how to copy it), signs (minisign asks the password) and
# deletes it at once, and on every exit, success, failure or signal.
#
# The version: the tag at HEAD, else the one given, else picked from
# suggestions. A new tag is local and annotated, made after CHANGELOG.md's
# "## Unreleased" is committed as its section (the release notes).
# Nothing is pushed: the end prints the commands to publish.
#
# Built: vmchamp-linux-amd64 (vmassets embedded), vmassets-amd64.tar.xz,
# the GPL/LGPL sources tarball, THIRD-PARTY-GO.txt (the Go modules'
# licence texts), the packages vmchamp_<version>_amd64.deb and
# vmchamp-<version>-1.x86_64.rpm (nfpm, tools/nfpm.yaml; tools/repo.sh
# makes the apt and dnf repos of them), SHA256SUMS and SHA256SUMS.minisig2,
# signed with the offline release key (SLH-DSA) that self upgrade checks:
# run it on your own machine, never in CI. docs/dev/release.md has the steps.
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
usage="usage: tools/release.sh [--dry-run] [--install-tools] [--yes] [--key-wait S] [v1.2.3]
       tools/release.sh --sources-only <version>

  --dry-run, -n      only the tools check and the preflight overview; changes nothing
  --install-tools    download missing tools (minisign 2, Go) into ~/.cache/vmchamp-release without asking
  --yes, -y          answer \"go on?\" (before the tag and the build) with yes
  --key-wait S       wait at most S seconds for the signing key (default 1800)

Before signing it waits for the secret key at
\${XDG_RUNTIME_DIR:-/run/user/<uid>}/vmchamp-release/minisign.key (tmpfs)
and deletes it right after.

docs/dev/release.md has the steps."
dry=
install_tools=
yes=
want_tag=
key_wait=1800
next=
for a; do
	if [ "$next" = key-wait ]; then
		next=
		case $a in '' | *[!0-9]*) die "--key-wait takes seconds, not \"$a\"" ;; esac
		key_wait=$a
		continue
	fi
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--dry-run | -n) dry=1 ;;
	--install-tools) install_tools=1 ;;
	--yes | -y) yes=1 ;;
	--key-wait) next=key-wait ;;
	--key-wait=*)
		key_wait=${a#*=}
		case $key_wait in '' | *[!0-9]*) die "--key-wait takes seconds, not \"$key_wait\"" ;; esac
		;;
	-*) die "unknown option $a" "$(echo "$usage" | head -1) (--help)" ;;
	*)
		[ -z "$want_tag" ] || die "one version only" "$(echo "$usage" | head -1)"
		want_tag=v${a#v}
		;;
	esac
done
[ -z "$next" ] || die "--key-wait needs seconds" "$(echo "$usage" | head -1)"

arch=amd64
# The secret key's place: the user's runtime folder, a tmpfs (RAM) that
# systemd-logind makes per user, mode 0700. The key is there only from
# the copy to the end of the signing: the trap deletes it on every exit.
rundir=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
keydir=$rundir/vmchamp-release
key=$keydir/minisign.key
# On tmpfs "rm -f" is enough: its pages never reach a disk (only swap
# could hold them; an encrypted key with its password is fine there),
# and shred cannot reach freed RAM pages anyway.
drop_key() {
	rm -f "$key"
	rmdir "$keydir" 2>/dev/null || :
}
if [ -z "$dry" ]; then
	trap drop_key EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
fi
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
# minisign 2 and go.mod's Go are downloaded only against these pins (no
# checksum is fetched at run time). Update them in the monthly check
# (docs/dev/recurring.md) and whenever go.mod's toolchain changes.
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
1.27.5 amd64 174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
1.27.5 arm64 6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb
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

# --- nfpm, for the .deb and the .rpm ---
# From mise (its registry: aqua:goreleaser/nfpm), not downloaded here.
nver=
if command -v nfpm >/dev/null; then
	nver=$(nfpm --version 2>/dev/null | sed -n 's/^GitVersion: *//p' | head -1)
	nver=${nver:-?}
else
	err "missing: nfpm (makes the .deb and the .rpm)" "mise use -g nfpm (https://nfpm.goreleaser.com)"
fi
# rpm takes no "-" in a version: 1.0.0-rc.1 is 1.0.0~rc.1, 1.0.0-rc-1 has none.
case $version in *-*-*)
	err "$tag has a \"-\" in its pre-release: no rpm version can say it" "use dots: v${version%%-*}-$(echo "${version#*-}" | tr - .)"
	;;
esac

# --- the tools' line ---
tools=$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null) || tools=go
tools="$tools, git $(git --version | cut -d' ' -f3)"
tools="$tools, xz $(xz --version | sed -n '1s/.* //p')"
tools="$tools, curl"
mver=
command -v minisign >/dev/null && mver=$(minisign -v 2>/dev/null | sed -n '1s/^minisign //p')
case $mver in [2-9].* | [1-9][0-9]*) tools="$tools, minisign $mver" ;; esac
[ -z "$nver" ] || tools="$tools, nfpm ${nver#v}"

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
# fstype <dir>: its file system (tmpfs, ext2/ext3, …).
fstype() { stat -f -c %T "$1" 2>/dev/null; }
inram() { case $(fstype "$1") in tmpfs | ramfs) return 0 ;; esac; return 1; }
keywhere=$keydir
[ -d "$keydir" ] || keywhere=$rundir
if [ ! -d "$rundir" ]; then
	err "no runtime folder $rundir for the signing key" \
		"set XDG_RUNTIME_DIR to a folder of yours on tmpfs (systemd-logind makes /run/user/$(id -u) at login)"
	keyline="$key: no $rundir"
elif [ -L "$keydir" ] || { [ -e "$keydir" ] && [ ! -d "$keydir" ]; }; then
	err "$keydir is no folder" "remove it; release.sh makes it (mode 0700)"
	keyline="$key: $keydir is no folder"
elif ! inram "$keywhere"; then
	err "$keywhere is on $(fstype "$keywhere" || echo "an unknown file system"), not in RAM (tmpfs): the signing key must not touch a disk" \
		"set XDG_RUNTIME_DIR to a folder of yours on tmpfs (systemd-logind makes /run/user/$(id -u) at login)"
	keyline="$key: not on tmpfs"
else
	keyline="$key (tmpfs) · waited for before signing, deleted right after"
	if [ -e "$key" ]; then
		if [ -n "$dry" ]; then
			keyline="$keyline; there now (a run deletes it on its exit)"
		else
			keyline="$keyline; there now"
		fi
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
# The sources of the bundle just embedded (its VERSIONS); it also checks
# that THIRD-PARTY-GO.txt is that of the binary.
tools/sources.sh "$version" "$out"
cp THIRD-PARTY-GO.txt "$out/"

# --- the packages ---
# One nfpm config, run in a staging folder with the binary, the
# completions it prints and the licence files. The version inside is
# dpkg's and rpm's (0.1.0-beta.2: 0.1.0~beta.2, older than 0.1.0); the
# file names keep the release's, as GitHub changes a "~" in an asset name.
# The completions run the packaged /usr/bin/vmchamp (--path), not the
# binary in the staging folder that prints them.
deb=vmchamp_${version}_$arch.deb
rpm=vmchamp-$version-1.x86_64.rpm
stage=$out/.packages
nfpm_yaml=$(pwd)/tools/nfpm.yaml
rm -rf "$stage"
mkdir -p "$stage"
cp "$out/vmchamp-linux-$arch" "$stage/vmchamp"
"$stage/vmchamp" completion --path /usr/bin/vmchamp bash >"$stage/vmchamp.bash"
"$stage/vmchamp" completion --path /usr/bin/vmchamp zsh >"$stage/_vmchamp"
"$stage/vmchamp" completion --path /usr/bin/vmchamp fish >"$stage/vmchamp.fish"
cp LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt "$stage/"
(cd "$stage" && VMCHAMP_VERSION=$version nfpm package -f "$nfpm_yaml" -p deb -t "../$deb" &&
	VMCHAMP_VERSION=$version nfpm package -f "$nfpm_yaml" -p rpm -t "../$rpm") >"$out/nfpm.log" 2>&1 ||
	die "nfpm could not make the packages: $(cat "$out/nfpm.log")"
rm -rf "$stage" "$out/nfpm.log"
echo "built $out/$deb and $out/$rpm"
(cd "$out" && sha256sum "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" "vmchamp-$version-sources.tar.xz" THIRD-PARTY-GO.txt "$deb" "$rpm" >SHA256SUMS)

# --- the key and the signature ---
# Last, so the key is here as briefly as can be: everything that can
# fail before the signature has run. The same without a terminal; Ctrl+C
# or --key-wait ends the wait (the trap deletes what came).
mkdir -p "$keydir"
chmod 700 "$keydir"
inram "$keydir" || die "$keydir is on $(fstype "$keydir"), not in RAM (tmpfs): no key there"
if [ ! -f "$key" ]; then
	echo "waiting for the minisign key at $key (at most $key_wait s; Ctrl+C stops) …"
	echo "  copy it now, e.g.: scp ~/.minisign/minisign2.key $(uname -n):$key"
fi
# Complete: a readable file whose size stays the same for a second (a
# key is a few hundred bytes: one write).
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
kh=$(hexof "$(sed -n 2p "$key")")
case $(echo "$kh" | cut -c1-4) in
534c) ;;
4564) die "$key is an Ed25519 key: vmchamp takes only minisign 2's SLH-DSA" "copy the SLH-DSA key (minisign 2: minisign -G)" ;;
*) die "$key is no minisign secret key" "copy the secret key (minisign2.key), not the public one" ;;
esac
if [ "$(echo "$kh" | cut -c5-8)" = 0000 ]; then
	# Not encrypted: the key ID follows sig alg, kdf alg, chk alg, salt,
	# opslimit and memlimit (54 bytes). An encrypted key's ID is checked
	# by the verification below.
	kid=$(keyid "$(echo "$kh" | cut -c109-124)")
	[ "$kid" = "$pubid" ] || die "$key is key $kid, the release key compiled in is $pubid" \
		"copy the release key, or put this key's public key into internal/upgrade/release.go"
fi
# Asks for the key's password. minisign 2 writes SHA256SUMS.minisig2.
signed=0
minisign -S -s "$key" -m "$out/SHA256SUMS" -t "vmchamp $version" || signed=$?
drop_key
echo "deleted the key $key"
[ "$signed" -eq 0 ] || die "minisign could not sign (exit $signed)"
[ -f "$out/SHA256SUMS.minisig2" ] || die "no $out/SHA256SUMS.minisig2: was it an SLH-DSA (minisign 2) key?"
minisign -V -P "$pub" -m "$out/SHA256SUMS" -x "$out/SHA256SUMS.minisig2" ||
	die "the signature does not verify with the release key in internal/upgrade/release.go ($pubid)" \
		"sign with that key, or put this key's public key in"
tools/changelog.sh notes "$tag" >"$out/NOTES.md"
files=
echo "release $tag in $out (notes: $out/NOTES.md, from CHANGELOG.md):"
for f in "vmchamp-linux-$arch" "vmassets-$arch.tar.xz" SHA256SUMS SHA256SUMS.minisig2 "vmchamp-$version-sources.tar.xz" THIRD-PARTY-GO.txt "$deb" "$rpm"; do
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
echo "then the apt and dnf repos (GitHub Pages) with this release: tools/repo.sh (waits for the repo key)"
