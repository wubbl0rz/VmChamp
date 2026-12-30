#!/bin/sh
# Makes a vmchamp release of HEAD into build/release/v1.4.2/:
#
#   tools/release.sh [--dry-run] [--yes] [--sig-wait S] [--no-repo] [v1.4.2]
#   tools/release.sh --test
#
# On the workvm, which needs only git, docker with buildx, and curl.
# Everything that builds is a stage of tools/release/Dockerfile, run by
# one docker buildx build with the tag as its context (git archive): the
# vmassets and viewer bundles (the recorded ones; built only when no
# release has them),
# the sources tarball, the binary, the .deb and .rpm, the macOS binary
# (with the recorded macOS bundle, which only a Mac builds:
# tools/vmassets-darwin), the arm64 emulator bundle (the recorded one,
# built here first when no release has it: tools/vmassets.sh get --build
# tcg-arm64), SHA256SUMS and the AUR files. A preflight checks everything (version, changelog, release
# notes, clean
# tree, release key, Go of go.mod, the bundle, tools/gpuview as the
# viewer and macOS bundles record it, THIRD-PARTY files in the build
# container) before anything is tagged, prints all problems at
# once, then asks "go on?". A question without a terminal is an error
# naming its flag.
#
# minisign signs on your own machine: release.sh prints the command
# (SHA256SUMS by name over ssh through $VMCHAMP_RELEASE_VIA, default
# <this host>.vmchamp, into a fresh temp folder, its sha256 checked,
# signed there; never in a folder this workvm can write),
# waits for SHA256SUMS.minisig2 and checks it with vmchamp's own code
# (minisig, in the repotools image: the release key compiled in, the
# trusted comment exactly "vmchamp <version>"); a bad one is moved aside
# and it waits on. Then the apt and dnf repos (tools/repo.sh): the older
# releases' packages fetched here, the repos built in a container
# without network, the repo key signing on your machine too (two
# rounds, printed the same way; checked in the container with the
# public key alone); the container is removed on every exit; the site
# packed as the asset vmchamp-repo-vX.tar.gz, which the Pages workflow
# checks and publishes when the release is published. No key, password
# or other secret is ever on this workvm.
# Nothing is pushed: the end prints the commands to publish (git, gh
# release, AUR). docs/dev/release.md has the steps.
#
#   VMCHAMP_RELEASE_VIA          the ssh name of this workvm, for the
#                                commands printed for your machine
#   VMCHAMP_RELEASE_BUILD_FLAGS  more flags for docker buildx build
#                                (--no-cache: Q4's second build)
set -eu
cd "$(dirname "$0")/.."

die() {
	printf 'error: %s\n' "$1" >&2
	shift
	for l; do printf '  %s\n' "$l" >&2; done
	exit 1
}

usage="usage: tools/release.sh [--dry-run] [--yes] [--sig-wait S] [--no-repo] [v1.2.3]
       tools/release.sh --test

  --dry-run, -n    only the preflight overview; tags and builds nothing
  --yes, -y        answer \"go on?\" (before the tag and the build) with yes
  --sig-wait S     wait at most S seconds for each signature from your
                   machine (SHA256SUMS.minisig2, the repos' rounds; default 1800)
  --no-repo        no apt and dnf repos now (docs/dev/release.md: later)
  --test           the release tools' tests in the release's build
                   container (the Dockerfile's stage test), of HEAD

docs/dev/release.md has the steps."
dry=
yes=
test_only=
no_repo=
want_tag=
sig_wait=1800
next=
for a; do
	if [ "$next" = sig-wait ]; then
		next=
		case $a in '' | *[!0-9]*) die "--sig-wait takes seconds, not \"$a\"" ;; esac
		sig_wait=$a
		continue
	fi
	case $a in
	--help | -h)
		echo "$usage"
		exit 0
		;;
	--dry-run | -n) dry=1 ;;
	--yes | -y) yes=1 ;;
	--test) test_only=1 ;;
	--no-repo) no_repo=1 ;;
	--sig-wait) next=sig-wait ;;
	--sig-wait=*)
		sig_wait=${a#*=}
		case $sig_wait in '' | *[!0-9]*) die "--sig-wait takes seconds, not \"$sig_wait\"" ;; esac
		;;
	-*) die "unknown option $a" "$(echo "$usage" | head -1) (--help)" ;;
	*)
		[ -z "$want_tag" ] || die "one version only" "$(echo "$usage" | head -1)"
		want_tag=v${a#v}
		;;
	esac
done
[ -z "$next" ] || die "--sig-wait needs seconds" "$(echo "$usage" | head -1)"

arch=amd64
dockerfile=tools/release/Dockerfile
image=vmchamp-release-repotools
ctr=vmchamp-release-sign
via=${VMCHAMP_RELEASE_VIA:-$(hostname 2>/dev/null || uname -n).vmchamp}
# Extra buildx flags (word-split on purpose).
bflags=${VMCHAMP_RELEASE_BUILD_FLAGS:-}

# --- tools: git, docker with buildx, curl; nothing else here ---
missing=
for t in git docker curl; do
	command -v "$t" >/dev/null || missing="$missing $t"
done
[ -z "$missing" ] || die "missing:$missing (a release needs git, docker with buildx and curl here; nothing done)" \
	"docs/dev/release.md, \"Making a release\""
dver=$(docker version --format '{{.Server.Version}}' 2>/dev/null) ||
	die "docker does not answer (docker version; DOCKER_HOST=${DOCKER_HOST:-unset}): nothing done" "start it, or set DOCKER_HOST"
bxver=$(docker buildx version 2>/dev/null | awk '{ print $2; exit }') ||
	die "no docker buildx (docker buildx version): nothing done" "install Docker's buildx plugin (docker-buildx-plugin)"
[ -n "$bxver" ] || die "no docker buildx (docker buildx version): nothing done" "install Docker's buildx plugin (docker-buildx-plugin)"
[ -f "$dockerfile" ] || die "no $dockerfile"

# build <target> <rev> [flags...]: git archive of rev as the context of
# the Dockerfile's target. A tag's tree, never the working tree.
build() {
	b_target=$1 b_rev=$2
	shift 2
	# buildx refuses --no-cache with --no-cache-filter: --no-cache in
	# VMCHAMP_RELEASE_BUILD_FLAGS takes in all stages anyway.
	case " $bflags " in
	*" --no-cache "*)
		for b_a; do
			shift
			case $b_a in
			--no-cache-filter) b_skip=1 ;;
			*) [ -n "${b_skip:-}" ] && b_skip= || set -- "$@" "$b_a" ;;
			esac
		done
		;;
	esac
	git archive --format=tar "$b_rev" |
		docker buildx build -f "$dockerfile" --target "$b_target" $bflags "$@" -
}

if [ -n "$test_only" ]; then
	echo "the release tools' tests (stage test of $dockerfile) at HEAD ($(git rev-parse --short HEAD)) …"
	build test HEAD --no-cache-filter test --output type=cacheonly || die "the tests failed (above)"
	echo "the tests passed"
	exit 0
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

# --- the release notes ---
# The release's text on GitHub: RELEASE-NOTES.md, one file for all
# versions (newest first), written by hand (before you update, try it).
# A new tag takes its "## Unreleased" like the changelog's; a tag made
# already needs its section. NOTES.md is the section plus a link to the
# whole CHANGELOG.md.
notes() { CHANGELOG=RELEASE-NOTES.md tools/changelog.sh "$@"; }
if [ -n "$tag_new" ] || [ -z "$tag" ]; then
	if notes notes Unreleased >/dev/null 2>&1; then
		notesline="RELEASE-NOTES.md: Unreleased, becomes ${tag:-the new version} (in the changelog's commit)"
	else
		err "RELEASE-NOTES.md has no \"## Unreleased\" with text" \
			"write the release's notes there (before you update, try it), commit it"
		notesline="RELEASE-NOTES.md: no Unreleased"
	fi
elif notes notes "$tag" >/dev/null 2>&1; then
	notesline="RELEASE-NOTES.md: section $tag"
else
	err "RELEASE-NOTES.md has no section $tag" "add \"## $tag — <date>\" with its notes, or release a new version"
	notesline="RELEASE-NOTES.md: no section $tag"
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

# rpm takes no "-" in a version: 1.0.0-rc.1 is 1.0.0~rc.1, 1.0.0-rc-1 has none.
case $version in *-*-*)
	err "$tag has a \"-\" in its pre-release: no rpm version can say it" "use dots: v${version%%-*}-$(echo "${version#*-}" | tr - .)"
	;;
esac

# --- the release key ---
# hexof <base64 line>: its bytes as hex, no spaces.
hexof() { echo "$1" | base64 -d 2>/dev/null | od -An -tx1 -v | tr -d ' \n'; }
# keyid <16 hex>: the key ID as minisign shows it (little endian).
keyid() { echo "$1" | sed 's/../& /g' | awk '{ for (i = NF; i > 0; i--) printf "%s", toupper($i); print "" }'; }
pub=$(sed -n 's/^var releaseKey = "\(.*\)"$/\1/p' internal/upgrade/release.go)
pubid=
if [ -z "$pub" ]; then
	err "no release key in internal/upgrade/release.go: a release without one cannot upgrade itself" \
		"put the public key in (docs/dev/release.md, \"The release key\")"
	keyline="none"
else
	pubhex=$(hexof "$pub")
	if [ "$(echo "$pubhex" | cut -c1-4)" = 534c ]; then
		pubid=$(keyid "$(echo "$pubhex" | cut -c5-20)")
		keyline="release key $pubid (internal/upgrade/release.go), signed on your machine"
	else
		err "the release key in internal/upgrade/release.go is no minisign 2 (SLH-DSA) key" \
			"put the second line of minisign2.pub in (docs/dev/release.md)"
		keyline="no minisign 2 key"
	fi
fi

# --- Go of go.mod is the Dockerfile's ---
go_want=$(sed -n 's/^toolchain go//p' go.mod)
[ -n "$go_want" ] || go_want=$(sed -n 's/^go //p' go.mod)
go_df=$(sed -n 's/^ARG GO_VERSION=//p' "$dockerfile")
if [ "$go_want" != "$go_df" ]; then
	err "go.mod wants go $go_want, $dockerfile has GO_VERSION=$go_df" \
		"set GO_VERSION and GO_SHA256 there (sums: https://go.dev/dl/?mode=json&include=all; at least 7 days old)"
fi

# --- the bundle: recorded (cache, a release) or built ---
vm=$(tools/vmassets.sh plan "$arch" 2>&1) || err "tools/vmassets.sh plan failed: $vm" "see above"
vm_how=${vm%% *}
vm_text=${vm#* }
case $vm_how in
build) bundle_from=built vm_text="$vm_text (stages qemu … of $dockerfile)" ;;
offline) err "cannot reach GitHub's releases to fetch the vmassets bundle" "check the network" ;;
*) bundle_from=recorded ;;
esac
vw=$(tools/vmassets.sh --viewer plan "$arch" 2>&1) || err "tools/vmassets.sh --viewer plan failed: $vw" "see above"
vw_how=${vw%% *}
vw_text=${vw#* }
case $vw_how in
build) viewer_from=built vw_text="$vw_text (stages viewer … of $dockerfile)" ;;
offline) err "cannot reach GitHub's releases to fetch the viewer bundle" "check the network" ;;
*) viewer_from=recorded ;;
esac
# The macOS bundle only a Mac builds: a release never builds it, it has to
# be here (cache, an earlier release, VMASSETS_URL).
dw=$(tools/vmassets.sh plan darwin-arm64 2>&1) || err "tools/vmassets.sh plan darwin-arm64 failed: $dw" "see above"
dw_how=${dw%% *}
dw_text=${dw#* }
case $dw_how in
build) err "the macOS bundle $(cut -c1-8 tools/vmassets-darwin/vmassets-darwin-arm64.sha256)… is not here and no release has it" \
	"build it on a Mac (tools/vmassets-darwin/build.sh), then here: VMASSETS_URL=file://<its out folder> tools/vmassets.sh get darwin-arm64" ;;
offline) err "cannot reach GitHub's releases to fetch the macOS bundle" "check the network" ;;
esac

# The arm64 emulator bundle (arm64 vm machines, embedded in the Linux
# binary): recorded; the release build cannot build it (its qemu stage is
# another QARCH), so a new one is built here first, before the tag.
tc=$(tools/vmassets.sh plan tcg-arm64 2>&1) || err "tools/vmassets.sh plan tcg-arm64 failed: $tc" "see above"
tc_how=${tc%% *}
tc_text=${tc#* }
case $tc_how in
build) tc_text="$tc_text (tools/qemu-static/build.sh tcg-arm64, before the release build)" ;;
offline) err "cannot reach GitHub's releases to fetch the arm64 emulator bundle" "check the network" ;;
esac

# --- the viewer's sources: the recorded bundles are of tools/gpuview ---
# A changed tools/gpuview needs both bundles rebuilt: the viewer bundle's
# VERSIONS has a gpuview-src line per file (stage gpuview of $dockerfile:
# "for f in *", sha256sum), the macOS one the sum of
# tools/vmassets-darwin/source-sum.sh gpuview.
vw_rec=tools/viewer-static/viewer-$arch.versions
dw_rec=tools/vmassets-darwin/vmassets-darwin-arm64.versions
stale=
if [ "$(cd tools/gpuview && for f in *; do echo "gpuview-src $f sha256:$(sha256sum "$f" | cut -d' ' -f1)"; done | LC_ALL=C sort)" != \
	"$(grep '^gpuview-src ' "$vw_rec" | LC_ALL=C sort)" ]; then
	stale="the viewer bundle"
	err "tools/gpuview differs from what $vw_rec records: the viewer bundle is stale" \
		"VIEWER_UPDATE=1 tools/viewer-static/build.sh $arch, then commit $vw_rec and its .sha256"
fi
if [ "$(tools/vmassets-darwin/source-sum.sh gpuview)" != "$(sed -n 's/^vmchamp-gpuview source sha256://p' "$dw_rec")" ]; then
	stale="${stale:+$stale and }the macOS bundle"
	err "tools/gpuview differs from what $dw_rec records: the macOS bundle is stale" \
		"VMASSETS_UPDATE=1 tools/vmassets-darwin/build.sh on the Mac, then commit $dw_rec and its .sha256"
fi
# The same for the patches: a VERSIONS has a "patch NAME sha256:SUM" line
# per file (the macOS sum above covers libvncclient's).
patch_lines() { # DIR
	for f in "$1"/*.patch; do
		[ ! -f "$f" ] || echo "patch $(basename "$f") sha256:$(sha256sum "$f" | cut -d' ' -f1)"
	done | LC_ALL=C sort
}
for x in "tools/qemu-static vmassets-$arch VMASSETS_UPDATE" "tools/viewer-static viewer-$arch VIEWER_UPDATE"; do
	read -r pdir pname pvar <<-EOF
		$x
	EOF
	if [ "$(patch_lines "$pdir/patches")" != "$(grep -E '^patch [^ ]+ sha256:' "$pdir/$pname.versions" 2>/dev/null | LC_ALL=C sort)" ]; then
		err "$pdir/patches differs from what $pdir/$pname.versions records: the bundle is stale" \
			"$pvar=1 $pdir/build.sh $arch, then commit $pdir/$pname.versions and its .sha256"
	fi
done
gvline="tools/gpuview as the viewer and macOS bundles record"
[ -z "$stale" ] || gvline="tools/gpuview changed: $stale stale"

# --- the repos ---
if [ -n "$no_repo" ]; then
	repoline="not now (--no-repo): tools/repo.sh later (docs/dev/release.md)"
else
	repoline="apt and dnf, built in container $ctr (no network), signed on your machine (gpg: the rpm headers, then InRelease and repomd.xml.asc)"
fi

# --- the values in the commands printed for your machine ---
# They are pasted into your shell, where your keys are: a branch, remote,
# path or ssh name only of these characters (a branch name
# like x$(cmd) would run cmd there), and single-quoted in the commands
# (sh, bash, zsh and fish read '...' alike).
safe() { case $1 in '' | -* | *[!A-Za-z0-9._/:@+=-]*) return 1 ;; esac; }
q() { printf "'%s'" "$1"; }
remote=$(git remote -v | awk '$2 ~ /github\.com[:\/]wubbl0rz\/VmChamp(\.git)?$/ && $3 == "(push)" { print $1; exit }')
branch=$(git branch --show-current)
for v in "branch:$branch" "git remote:$remote" "folder:$(pwd)" "VMCHAMP_RELEASE_VIA:$via"; do
	[ -n "${v#*:}" ] || continue
	safe "${v#*:}" || err "the ${v%%:*} \"${v#*:}\" has characters a shell reads: the commands for your machine would run them" \
		"use only letters, digits and ._/:@+=- (not first: -)"
done
# --- space ---
out=build/release/$tag
mkdir_probe=.
[ -d build ] && mkdir_probe=build
free=$(df -Pk "$mkdir_probe" | awk 'NR == 2 { print $4 }')
space="$((free / 1024 / 1024)) GB free"
if [ "${free:-0}" -lt 2097152 ]; then
	err "only $space in $mkdir_probe: a release needs about 1 GB, 2 GB to be safe" "free some space"
fi
outline=$out
[ -n "$tag" ] || outline="build/release/<version>"
[ -z "$tag" ] || [ ! -e "$out" ] || outline="$out (replaced)"

# --- the checks in the build container, on HEAD ---
# THIRD-PARTY-GO.txt and THIRD-PARTY.md current, THIRD-PARTY.md naming
# the bundle's versions: before the tag, not after it.
log=$(mktemp "${TMPDIR:-/tmp}/vmchamp-release.XXXXXX")
if build check HEAD --output type=cacheonly >"$log" 2>&1; then
	checks="THIRD-PARTY.md, THIRD-PARTY-GO.txt current (stage check, at HEAD)"
else
	checks="failed (stage check)"
	err "the checks in the build container failed (stage check of $dockerfile):
$(grep -v '^#\|^ *$' "$log" | tail -15 | sed 's/^/    /')" \
		"fix what it says (go run ./tools/licences; THIRD-PARTY.md), commit"
fi
rm -f "$log"

tools="git $(git --version | cut -d' ' -f3), docker $dver, buildx ${bxver#v}, curl"

echo "release ${tag:-(no version yet)}"
echo "  tag        ${tag_line:-$tag}, $tree"
echo "  changelog  ${changelog#CHANGELOG.md: }"
echo "  notes      $notesline"
echo "  vmassets   $vm_text"
echo "  viewer     $vw_text"
echo "  macos      $dw_text"
echo "  emulator   $tc_text"
echo "  gpuview    $gvline"
echo "  key        $keyline"
echo "  checks     $checks"
echo "  repos      $repoline"
echo "  tools      $tools"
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
# On every exit: the bundle's context folder and the signing container
# go.
bundlectx=
cleanup() {
	[ -z "$bundlectx" ] || rm -rf "$bundlectx"
	docker rm -f "$ctr" >/dev/null 2>&1 || :
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

if [ -n "$tag_new" ]; then
	tools/changelog.sh release "$tag"
	notes release "$tag"
	git commit -q -m "changelog, release notes: $tag" -- CHANGELOG.md RELEASE-NOTES.md
	head_short=$(git rev-parse --short HEAD)
	echo "CHANGELOG.md: and RELEASE-NOTES.md: Unreleased is $tag now (commit $head_short, here only)"
	git tag -a "$tag" -m "vmchamp $version"
	echo "tagged $tag at HEAD ($head_short), here only"
fi

# The recorded bundles into the cache (checked there and again in the
# stage), and only they into the named context.
mkdir -p build
bundlectx=$(mktemp -d "$(pwd)/build/.bundlectx.XXXXXX")
if [ "$bundle_from" = recorded ]; then
	tools/vmassets.sh get "$arch" >/dev/null
	cp "$(tools/vmassets.sh cache)/$(cut -d' ' -f1 "tools/qemu-static/vmassets-$arch.sha256").tar.xz" "$bundlectx/vmassets-$arch.tar.xz"
fi
if [ "$viewer_from" = recorded ]; then
	tools/vmassets.sh --viewer get "$arch" >/dev/null
	cp "$(tools/vmassets.sh --viewer cache)/$(cut -d' ' -f1 "tools/viewer-static/viewer-$arch.sha256").tar.xz" "$bundlectx/viewer-$arch.tar.xz"
fi
tools/vmassets.sh get darwin-arm64 >/dev/null
cp "$(tools/vmassets.sh cache darwin-arm64)/$(cut -d' ' -f1 tools/vmassets-darwin/vmassets-darwin-arm64.sha256).tar.xz" "$bundlectx/vmassets-darwin-arm64.tar.xz"
[ "$tc_how" != build ] || echo "building the arm64 emulator bundle (tools/qemu-static/build.sh tcg-arm64) …"
tools/vmassets.sh get --build tcg-arm64 >/dev/null
cp "$(tools/vmassets.sh cache tcg-arm64)/$(cut -d' ' -f1 tools/qemu-static/vmassets-tcg-arm64.sha256).tar.xz" "$bundlectx/vmassets-tcg-arm64.tar.xz"
epoch=$(git log -1 --format=%ct "$tag^{commit}")
rm -rf "$out"
mkdir -p "$out"
t0=$(date +%s)
echo "building $tag in $dockerfile (bundle: $bundle_from, viewer: $viewer_from) …"
build out "$tag" --pull --no-cache-filter go,packages,repotools \
	--build-arg VERSION="$version" --build-arg SOURCE_DATE_EPOCH="$epoch" \
	--build-arg BUNDLE_FROM="$bundle_from" --build-arg VIEWER_FROM="$viewer_from" \
	--build-context bundlectx="$bundlectx" \
	--output type=local,dest="$out" || die "the build failed (above); the tag $tag stays: run it again"
build repotools "$tag" --no-cache-filter repotools --load -t "$image" --label "vmchamp.release=$tag" >/dev/null 2>&1 ||
	die "the repotools image did not build ($dockerfile, stage repotools)"
rm -rf "$bundlectx"
bundlectx=
echo "built in $(($(date +%s) - t0)) s"
{
	notes notes "$tag"
	printf '\n---\n\nAll changes: [CHANGELOG.md](https://github.com/wubbl0rz/VmChamp/blob/%s/CHANGELOG.md)\n' "$tag"
} >"$out/NOTES.md" || die "RELEASE-NOTES.md has no section $tag"
deb=vmchamp_${version}_$arch.deb
rpm=vmchamp-$version-1.x86_64.rpm
assets="vmchamp-linux-$arch vmassets-$arch.tar.xz viewer-$arch.tar.xz vmchamp-darwin-arm64 vmassets-darwin-arm64.tar.xz vmassets-tcg-arm64.tar.xz SHA256SUMS SHA256SUMS.minisig2 vmchamp-$version-sources.tar.xz THIRD-PARTY-GO.txt $deb $rpm"
for f in $assets aur/vmchamp-bin/PKGBUILD aur/vmchamp-bin/.SRCINFO; do
	[ "$f" = SHA256SUMS.minisig2 ] || [ -f "$out/$f" ] || die "the build made no $out/$f"
done

# --- the signature, on your machine ---
# The block for your machine (one step a line, set -e: it stops at the
# first failure; the temp folder goes on every exit): SHA256SUMS by name
# into a fresh temp folder there (scp over ssh: your machine never reads or writes
# this folder itself, even where it shares it), checked a plain file
# with exactly the sha256 printed here (sha256sum, or shasum -a 256 on
# macOS), signed there, the signature back by name, the temp folder
# removed on every outcome. No glob, no folder copied.
abs=$(pwd)/$out
[ -f "$out/SHA256SUMS" ] && [ ! -L "$out/SHA256SUMS" ] || die "$out/SHA256SUMS is no plain file"
sum=$(sha256sum -- "$out/SHA256SUMS" | cut -c1-64)
case $sum in *[!0-9a-f]* | '') die "no sha256 of $out/SHA256SUMS" ;; esac
[ ${#sum} -eq 64 ] || die "no sha256 of $out/SHA256SUMS"
echo
echo "sign SHA256SUMS on your machine with the release key $pubid (minisign 2, asks its password; scp from and to $via, VMCHAMP_RELEASE_VIA):"
echo
cat <<EOF
    ( set -e
      d=\$(mktemp -d); trap 'rm -rf "\$d"' EXIT; cd "\$d"
      scp -- $(q "$via:$abs/SHA256SUMS") ./SHA256SUMS
      [ -f SHA256SUMS ]
      [ ! -L SHA256SUMS ]
      h=\$( (sha256sum -- SHA256SUMS 2>/dev/null || shasum -a 256 -- SHA256SUMS) | cut -c1-64)
      [ "\$h" = $sum ] ||
        { echo 'SHA256SUMS is not the one release.sh built: not signed' >&2; exit 1; }
      minisign -S -s ~/.minisign/minisign2.key -m SHA256SUMS -t "vmchamp $version"
      scp -- SHA256SUMS.minisig2 $(q "$via:$abs/")
    )
EOF
echo
echo "waiting for $out/SHA256SUMS.minisig2 (at most $sig_wait s; Ctrl+C stops) …"
waited=0
last=
bad=0
while :; do
	s=$out/SHA256SUMS.minisig2
	if [ -f "$s" ] && [ -r "$s" ]; then
		size=$(wc -c <"$s")
		if [ "$size" -gt 0 ] && [ "$size" = "$last" ]; then
			# vmchamp's own check, the release key compiled in, no network.
			if said=$(docker run --rm --network none -v "$abs:/r:ro" "$image" \
				minisig verify -m /r/SHA256SUMS -x /r/SHA256SUMS.minisig2 -t "vmchamp $version" 2>&1); then
				echo "$said" | sed "s|/r/|$out/|"
				break
			fi
			bad=$((bad + 1))
			mv "$s" "$s.bad$bad"
			echo "$s does not verify, moved to $s.bad$bad; waiting on:" >&2
			echo "$said" | sed "s|/r/|$out/|g; s/^/  /" >&2
			last=
			continue
		fi
		last=$size
	fi
	[ "$waited" -lt "$sig_wait" ] || die "no good $s after $sig_wait s" \
		"sign it and run tools/release.sh $tag again (the build is cached), or --sig-wait <seconds>"
	sleep 1
	waited=$((waited + 1))
done
rm -f "$out"/SHA256SUMS.minisig2.bad*

# --- the apt and dnf repos ---
if [ -z "$no_repo" ]; then
	tools/repo.sh --fetch
	docker rm -f "$ctr" >/dev/null 2>&1 || :
	# No network, read-only, no capabilities, removed on every exit. No
	# key ever comes into it: the repo key signs on your machine, the
	# container checks with the public key alone.
	docker run -d --name "$ctr" --network none --read-only --cap-drop ALL --security-opt no-new-privileges \
		--tmpfs /tmp:mode=1777,noexec,nosuid,size=256m \
		--user "$(id -u):$(id -g)" -e HOME=/tmp -v "$(pwd)/build:/src/build" \
		--label "vmchamp.release=$tag" "$image" sleep infinity >/dev/null ||
		die "the signing container did not start"
	docker exec -e "VMCHAMP_REPO_VIA=$via" -e "VMCHAMP_REPO_DIR=$(pwd)" \
		"$ctr" tools/repo.sh --sign --sig-wait "$sig_wait" ||
		die "the repos were not signed (above); the release is ready: tools/release.sh --no-repo $tag goes on without them"
	docker rm -f "$ctr" >/dev/null 2>&1 || :
	echo "removed the signing container $ctr"
	# The site as one more release asset: the Pages workflow publishes it.
	SOURCE_DATE_EPOCH=$epoch tools/repo.sh --pack "$tag"
	[ -f "$out/vmchamp-repo-$tag.tar.gz" ] || die "no $out/vmchamp-repo-$tag.tar.gz (tools/repo.sh --pack $tag)"
	# The check the Pages workflow runs, before anything is published:
	# there it would fail after the release, and the repos stay old.
	docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges \
		--tmpfs /tmp:mode=1777,noexec,nosuid,size=1g --user "$(id -u):$(id -g)" -e HOME=/tmp \
		-v "$(pwd)/build/repo:/repo:ro" -v "$abs:/out:ro" "$image" sh -c '
			mkdir /tmp/rel && cp -rs /repo/. /tmp/rel/ &&
			ln -sf "/out/vmchamp-repo-$1.tar.gz" "/tmp/rel/$1/" &&
			tools/pages-check.sh "$1" /tmp/rel /tmp/site' sh "$tag" ||
		die "GitHub Pages would refuse the apt and dnf repos (above): nothing is published yet"
	assets="$assets vmchamp-repo-$tag.tar.gz"
fi

# --- publish, by hand ---
echo
echo "release $tag in $out (notes: $out/NOTES.md, from RELEASE-NOTES.md):"
for f in $assets; do
	echo "  $f ($(du -h "$out/$f" | cut -f1))"
done
pre=
case $version in *-*) pre=" (a pre-release: GitHub marks it \"latest\" unless you add --prerelease, and self upgrade takes only \"latest\")" ;; esac
echo "nothing is pushed. To publish$pre, on your machine (your GitHub login and keys stay there):"
head=$(git rev-parse HEAD)
bq=BRANCH
[ -z "$branch" ] || bq=$(q "$branch")
echo
echo "1. the tag, in the project folder (with the setting clone: vmchamp pull, git merge --ff-only <NAME-ID>/$bq, git tag -a $tag $head -m \"vmchamp $version\" first):"
echo
echo "    git push $(q "${remote:-origin}") ${branch:+$bq }$tag"
echo
echo "2. the release files on GitHub (scp from $via):"
echo
cat <<EOF
    ( set -e
      d=\$(mktemp -d); trap 'rm -rf "\$d"' EXIT
      scp -r $(q "$via:$abs") "\$d/"
      cd "\$d/$tag"
      gh release create $tag --repo wubbl0rz/VmChamp --verify-tag \\
        --title "vmchamp $version" --notes-file NOTES.md \\
EOF
last=${assets##* }
for f in $assets; do
	if [ "$f" = "$last" ]; then echo "        $f"; else echo "        $f \\"; fi
done
echo "    )"
echo
if [ -z "$no_repo" ]; then
	echo "the apt and dnf repos: GitHub Pages publishes vmchamp-repo-$tag.tar.gz itself on \"release published\" (.github/workflows/pages.yml; once: Settings, Pages, Source: GitHub Actions)"
	echo
fi
for p in vmchamp-bin; do
	echo "3. the AUR package $p, after step 2 (your AUR ssh key stays there; scp from $via; makepkg, pacman -U and namcap: TestAurInstall):"
	echo
	cat <<EOF
    ( set -e
      d=\$(mktemp -d); trap 'rm -rf "\$d"' EXIT
      git clone ssh://aur@aur.archlinux.org/$p.git "\$d"
      scp $(q "$via:$abs/aur/$p/PKGBUILD") \\
        $(q "$via:$abs/aur/$p/.SRCINFO") "\$d/"
      cd "\$d"
      git add PKGBUILD .SRCINFO
      git commit -m 'vmchamp $version'
      git push
    )
EOF
done
