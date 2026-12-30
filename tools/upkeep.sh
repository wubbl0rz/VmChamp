#!/usr/bin/env bash
# tools/upkeep.sh: checks whether what vmchamp pins or depends on is
# still current, and reports; it changes nothing in the repository but
# tools/upkeep.state, and that only with --reviewed. Run it monthly and
# before a release.
#
# Each check prints one line per finding:
#   OK     nothing to do
#   NEW    something newer is out (a release, a module, a merged patch)
#   CHECK  look at it by hand (a review is due, a page changed, a patch
#          conflicts, a release ends soon)
#   FAIL   something is broken (a URL, a key, a host, a pin that went away)
# followed by "->" and where to look further. A summary ends it. Exit
# status: 0 all OK, 1 any NEW, CHECK or FAIL, 2 a usage error.
#
# Needs bash, curl, git, jq, go, gpg, tar, sha256sum; govulncheck and
# cargo-audit if installed (else a CHECK says how). No docker, no
# machines (--live starts some).
#
# The work dir (clones, downloads, a gpg home) is $UPKEEP_DIR, default
# /var/tmp/upkeep. State (review dates, the hash of the Claude Code
# network page) is tools/upkeep.state, committed.
set -uo pipefail

usage() {
	cat <<'EOF'
usage: tools/upkeep.sh [-q] [--only CHECK[,CHECK...]] [--live]
       tools/upkeep.sh --reviewed shared|groups|claude-code|advisories|upstream

checks: bundle viewer advisories patches distros urls groups claude-code go
release nix shared (and live, only with --live)

  -q              print only what is not OK (and the summary)
  --only LIST     run only these checks
  --live          also run the live group verification (starts machines)
  --reviewed WHAT record today as the date of a review by hand in
                  tools/upkeep.state: shared (the shared-hosts list),
                  groups (the shipped name groups), claude-code (stores
                  the hash of the Claude Code network table as reviewed),
                  advisories (accepts the RustSec findings of now: not
                  reaching vmchamp, or no fix yet), upstream (the commits
                  of virglrenderer's and libvncclient's code that
                  vmchamp ships are read up to the newest)
EOF
}

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
state=$repo/tools/upkeep.state
qs=$repo/tools/qemu-static
vs=$repo/tools/viewer-static
# The bundle's pins and images: ARG lines of the release Dockerfile.
release_df=$repo/tools/release/Dockerfile
W=${UPKEEP_DIR:-/var/tmp/upkeep}
UA=vmchamp-upkeep
# A review older than this many days is due again (monthly runs).
REVIEW_DAYS=28
# A release that ends within this many days is reported.
EOL_DAYS=120
# A key that expires within this many days is reported.
KEY_DAYS=90
# A rolling image not updated for this many days is reported.
ROLLING_DAYS=45
CLAUDE_NET_URL=https://code.claude.com/docs/en/network-config.md
# A new version is taken only this many days after its release
# (docs/dev/recurring.md, "Supply chain"; a security fix: 1 day, by hand).
AGE_DAYS=7
# Where the check release looks (tests point them at files).
GO_JSON_URL=${UPKEEP_GO_JSON:-https://go.dev/dl/?mode=json&include=all}
GO_HISTORY_URL=${UPKEEP_GO_HISTORY:-https://go.dev/doc/devel/release}
GITHUB_API=${UPKEEP_GITHUB_API:-https://api.github.com}
GITHUB_DL=${UPKEEP_GITHUB_DL:-https://github.com}
HUB_API=${UPKEEP_HUB_API:-https://hub.docker.com}
NIX_RELEASES=${UPKEEP_NIX_RELEASES:-https://releases.nixos.org/nix}
NIX_INSTALL_URL=${UPKEEP_NIX_INSTALL:-https://nixos.org/nix/install}
NIXPKGS_RELEASES=${UPKEEP_NIXPKGS_RELEASES:-https://releases.nixos.org/nixpkgs}
# The S3 listing behind releases.nixos.org (a query is added).
NIXPKGS_LIST=${UPKEEP_NIXPKGS_LIST:-https://nix-releases.s3.amazonaws.com/}

all_checks=(bundle viewer advisories patches distros urls groups claude-code go release nix shared live)
only="" live=0 quiet=0 reviewed=""
while [ $# -gt 0 ]; do
	case $1 in
	-q) quiet=1 ;;
	--live) live=1 ;;
	--only)
		[ $# -ge 2 ] || { usage >&2; exit 2; }
		only=$2
		shift
		;;
	--only=*) only=${1#--only=} ;;
	--reviewed)
		[ $# -ge 2 ] || { usage >&2; exit 2; }
		reviewed=$2
		shift
		;;
	-h | --help) usage; exit 0 ;;
	*) echo "upkeep: unknown argument $1" >&2; usage >&2; exit 2 ;;
	esac
	shift
done
for c in ${only//,/ }; do
	if [[ " ${all_checks[*]} " != *" $c "* ]]; then
		echo "upkeep: unknown check $c (${all_checks[*]})" >&2
		exit 2
	fi
done

for t in curl git jq go gpg tar sha256sum; do
	command -v "$t" >/dev/null || { echo "upkeep: needs $t" >&2; exit 2; }
done

mkdir -p "$W/tmp" "$W/dl" "$W/git" "$W/patches" "$W/keys" "$W/dump"
[ -d "$W/gnupg" ] || mkdir -m 700 "$W/gnupg"
# Never /tmp: go, git and gpg write their temp files here.
export TMPDIR=$W/tmp
export GNUPGHOME=$W/gnupg
# Days are UTC days: release dates, Last-Modified and listings are UTC;
# a local midnight would age them by a day shortly after midnight east
# of UTC.
export TZ=UTC

today=$(date +%F)
now=$(date +%s)

# days_until DATE: days from now until DATE (negative: past). A bare
# YYYY-MM-DD is a UTC day (TZ=UTC above).
days_until() {
	local s
	s=$(date -d "$1" +%s 2>/dev/null) || { echo 0; return; }
	echo $(((s - now) / 86400))
}

# --- state ---------------------------------------------------------------

state_get() {
	[ -f "$state" ] || return 0
	sed -n "s/^$1=//p" "$state" | tail -n 1
}

state_set() {
	local k=$1 v=$2 tmp=$state.new
	{
		echo "# tools/upkeep.sh's state: review dates and hashes (key=value)."
		echo "# Changed by tools/upkeep.sh --reviewed; commit it."
		{
			[ -f "$state" ] && grep -v -e '^#' -e "^$k=" -e '^$' "$state"
			printf '%s=%s\n' "$k" "$v"
		} | sort
	} >"$tmp" && mv "$tmp" "$state"
}

# --- output --------------------------------------------------------------

n_ok=0 n_new=0 n_check=0 n_fail=0
notok=()

# report STATUS CHECK MESSAGE [WHERE]: one line.
report() {
	local st=$1 ck=$2 msg=$3 more=${4:-} line
	line=$(printf '%-5s %-11s %s' "$st" "$ck" "$msg")
	[ -n "$more" ] && line+="  -> $more"
	case $st in
	OK) n_ok=$((n_ok + 1)) ;;
	NEW) n_new=$((n_new + 1)) ;;
	CHECK) n_check=$((n_check + 1)) ;;
	*) n_fail=$((n_fail + 1)) ;;
	esac
	[ "$st" = OK ] || notok+=("$line")
	if [ "$st" != OK ] || [ "$quiet" = 0 ]; then
		printf '%s\n' "$line"
	fi
}

# detail TEXT: an indented line under the last report (not with -q, unless
# force=1).
detail() {
	if [ "$quiet" = 0 ] || [ "${force:-0}" = 1 ]; then
		printf '      %s\n' "$1"
	fi
}

section() {
	[ "$quiet" = 1 ] || printf '\n== %s\n' "$1"
}

want() {
	if [ "$1" = live ]; then
		[ "$live" = 1 ] || return 1
	fi
	[ -z "$only" ] && return 0
	[[ ",$only," == *",$1,"* ]]
}

# --- network helpers -----------------------------------------------------

get() { curl -fsSL --retry 2 --connect-timeout 10 --max-time 180 -A "$UA" "$@"; }

host_of() {
	local u=${1#*://}
	u=${u%%/*}
	printf '%s' "${u%%:*}"
}

# probe URL: GETs its first byte, following redirects; sets P_CODE,
# P_FINAL (the URL it ended at) and P_ERR. Fails as curl does.
probe() {
	local out rc
	out=$(curl -sS -L -r 0-0 -o /dev/null -w '%{http_code} %{url_effective}' \
		--connect-timeout 10 --max-time 40 -A "$UA" "$1" 2>"$W/tmp/curl.err")
	rc=$?
	P_CODE=${out%% *}
	P_FINAL=${out#* }
	P_ERR=$(head -c 200 "$W/tmp/curl.err" | tr '\n' ' ')
	return $rc
}

# check_url CHECK LABEL URL: OK if it answers 2xx/3xx at its own host;
# CHECK if it ends at another host; FAIL else.
check_url() {
	local ck=$1 label=$2 url=$3
	if ! probe "$url" || [ "${P_CODE:-0}" -ge 400 ] || [ "${P_CODE:-0}" -lt 200 ]; then
		report FAIL "$ck" "$label: $url answers ${P_CODE:-nothing} ${P_ERR}" "curl -sIL '$url'"
		return 1
	fi
	if [ "$(host_of "$P_FINAL")" != "$(host_of "$url")" ]; then
		report CHECK "$ck" "$label: $url now ends at $(host_of "$P_FINAL") ($P_CODE): a rule for the old host may no longer suffice" "curl -sIL '$url'"
		return 0
	fi
	report OK "$ck" "$label: $url ($P_CODE)"
}

# eol_json PRODUCT: endoflife.date's cycles, cached per run.
eol_json() {
	local f=$W/dl/eol-$1.json
	if [ ! -s "$f" ] || [ "$(find "$f" -mmin +60 2>/dev/null)" ]; then
		get -o "$f" "https://endoflife.date/api/$1.json" || return 1
	fi
	cat "$f"
}

# image_split REF: sets I_NAME (library/debian), I_REF (tag or digest).
image_split() {
	local r=${1#docker.io/}
	if [[ $r == *@* ]]; then
		I_REF=${r#*@}
		r=${r%@*}
		r=${r%%:*}
	else
		I_REF=${r##*:}
		r=${r%:*}
	fi
	[[ $r == */* ]] || r=library/$r
	I_NAME=$r
}

# reg_digest REF: the digest Docker Hub serves for REF (a tag or a
# digest), by a manifest HEAD (no pull, no docker); fails if none.
reg_digest() {
	local token
	# Tests: "REF DIGEST" lines instead of the registry.
	if [ -n "${UPKEEP_DIGESTS:-}" ]; then
		awk -v r="${1#docker.io/}" '$1 == r { print $2; f = 1 } END { exit !f }' "$UPKEEP_DIGESTS"
		return
	fi
	image_split "$1"
	token=$(get "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$I_NAME:pull" | jq -r .token) || return 1
	curl -fsSI --connect-timeout 10 --max-time 40 -A "$UA" -H "Authorization: Bearer $token" \
		-H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json' \
		"https://registry-1.docker.io/v2/$I_NAME/manifests/$I_REF" |
		tr -d '\r' | awk -F': ' 'tolower($1) == "docker-content-digest" { print $2 }' | grep .
}

# hub_updated REF: when Docker Hub's tag was last pushed (ISO date).
hub_updated() {
	image_split "$1"
	get "https://hub.docker.com/v2/repositories/$I_NAME/tags/$I_REF" | jq -r '.last_updated // empty' | cut -c1-10
}

# git_mirror NAME URL: a blobless bare clone in the work dir, fetched anew;
# prints its path.
git_mirror() {
	local d=$W/git/$1.git
	if [ ! -d "$d" ]; then
		git clone -q --bare --filter=blob:none "$2" "$d" >&2 || return 1
	fi
	git -C "$d" fetch -q --prune --filter=blob:none origin '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*' >&2 || return 1
	printf '%s' "$d"
}

# --- vmchamp's own data, from the Go code --------------------------------

# The Go code is the truth for distros, groups, features and the shared
# hosts: a small program prints them (tab-separated, "-" for empty). It
# is built with go's -overlay, so nothing lands in the repository.
dump=$W/dump/dump.tsv
dump_loaded=0
load_dump() {
	[ "$dump_loaded" = 1 ] && return 0
	local d=$W/dump
	cat >"$d/main.go" <<'EOF'
package main

import (
	"bufio"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func main() {
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	out := func(f ...string) {
		for i := range f {
			if f[i] == "" {
				f[i] = "-"
			}
		}
		fmt.Fprintln(w, strings.Join(f, "\t"))
	}
	// As cmd/vmchamp's distroGroups.
	hosts := map[string][]string{}
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		arches := d.Arches
		if arches == nil {
			arches = plan.Arches
		}
		out("distro", d.Name, d.From, d.Title, strings.Join(arches, ","))
		for _, u := range plan.UpkeepPinURLs(d) {
			out("pinurl", d.Name, u)
		}
		g, _, _ := strings.Cut(d.Name, "-")
		g = strings.TrimRight(g, "0123456789")
		for _, a := range arches {
			for _, h := range d.RepoHostsFor(a) {
				if !slices.Contains(hosts[g], h) {
					hosts[g] = append(hosts[g], h)
				}
			}
		}
	}
	cat, err := guest.Builtin()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, g := range append(egress.ShippedGroups(hosts, ""), guest.FilterGroups(cat)...) {
		if g.Kind != egress.GroupName {
			continue
		}
		for _, h := range g.Include {
			out("group", g.Name, h, g.Origin)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(cat)) {
		f := cat[n]
		for _, k := range slices.Sorted(maps.Keys(f.Repos)) {
			for _, r := range f.Repos[k] {
				out("repo", n, k, r.Name, r.URL, r.Suites, r.Key, r.Fingerprint)
			}
		}
		for _, k := range slices.Sorted(maps.Keys(f.Sources)) {
			for _, s := range f.Sources[k] {
				if s.Probe != "" {
					out("probe", n, k, s.Probe, s.Name)
				}
				for _, r := range s.Repos {
					out("repo", n, k, r.Name, r.URL, r.Suites, r.Key, r.Fingerprint)
				}
			}
		}
		for _, h := range f.Hosts {
			out("group", "feature "+n+" hosts", h, "feature "+n)
		}
	}
	for _, s := range egress.UpkeepSharedHosts() {
		out("shared", s[0], s[1])
	}
}
EOF
	cat >"$d/egress.go" <<'EOF'
package egress

// UpkeepSharedHosts are sharedHosts as (pattern, what): tools/upkeep.sh.
func UpkeepSharedHosts() [][2]string {
	var out [][2]string
	for _, s := range sharedHosts {
		out = append(out, [2]string{s.pat, s.what})
	}
	return out
}
EOF
	cat >"$d/plan.go" <<'EOF'
package plan

import (
	"regexp"
	"strings"
)

var (
	upkeepURL  = regexp.MustCompile(`https://[^\s'"]+`)
	upkeepPlain = regexp.MustCompile(`^https://[a-z0-9.-]+(/[A-Za-z0-9$._/-]*)?$`)
)

// UpkeepPinURLs are the plain URLs in d's repoPins: tools/upkeep.sh.
func UpkeepPinURLs(d *Distro) []string {
	var out []string
	for _, p := range d.repoPins {
		for _, u := range upkeepURL.FindAllString(p, -1) {
			u = strings.ReplaceAll(u, `\$`, `$`)
			if upkeepPlain.MatchString(u) {
				out = append(out, u)
			}
		}
	}
	return out
}
EOF
	jq -n --arg r "$repo" --arg d "$d" '{Replace: {
		($r + "/cmd/upkeepdump/main.go"): ($d + "/main.go"),
		($r + "/internal/egress/zz_upkeepdump.go"): ($d + "/egress.go"),
		($r + "/internal/plan/zz_upkeepdump.go"): ($d + "/plan.go")}}' >"$d/overlay.json"
	if ! (cd "$repo" && go run -overlay "$d/overlay.json" ./cmd/upkeepdump) >"$dump" 2>"$d/err.txt"; then
		report FAIL dump "cannot read vmchamp's distros, groups and features from the Go code: $(head -c 300 "$d/err.txt" | tr '\n' ' ')" "$d/err.txt"
		return 1
	fi
	dump_loaded=1
}

# dump_rows KIND: the dump's rows of KIND, without the kind.
dump_rows() { awk -F'\t' -v k="$1" '$1 == k { sub(/^[^\t]*\t/, ""); print }' "$dump"; }

# distro_field NAME N: field N (2 From, 3 Title, 4 arches) of distro NAME.
distro_field() { awk -F'\t' -v n="$1" -v f="$2" '$1 == "distro" && $2 == n { print $(f + 1) }' "$dump"; }

# The version in a title ("Debian 13 (trixie)" -> 13, "Ubuntu 26.04 LTS" -> 26.04).
title_version() { grep -oE ' [0-9]+(\.[0-9]+)?' <<<"$1" | head -n 1 | tr -d ' '; }
# The codename in a title ("(trixie)" -> trixie).
title_codename() { sed -nE 's/.*\(([a-z]+)\).*/\1/p' <<<"$1"; }

# --- 1. bundle -------------------------------------------------------------

pin() { sed -n "s/^ARG $1=//p" "$release_df" | head -n 1; }

check_bundle() {
	section "bundle: QEMU, virtiofsd, vhost-device-vsock, GLib, the GPU's libraries, build images (tools/qemu-static)"
	local qv qkey vtag vcommit kcommit tags stable rc series s newest
	qv=$(pin QEMU_VERSION)
	qkey=$(pin QEMU_SIGNER)
	vtag=$(pin VIRTIOFSD_TAG)
	vcommit=$(pin VIRTIOFSD_COMMIT)
	kcommit=$(pin VSOCK_COMMIT)

	# QEMU.
	if tags=$(git ls-remote --tags --refs https://gitlab.com/qemu-project/qemu.git 'v*' | awk '{ sub("refs/tags/", "", $2); print $2 }'); then
		stable=$(grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' <<<"$tags" | sort -V | tail -n 1)
		rc=$(grep -E '^v[0-9]+\.[0-9]+\.[0-9]+-rc[0-9]+$' <<<"$tags" | sort -V | tail -n 1)
		series=$(grep -E "^v${qv%.*}\.[0-9]+$" <<<"$tags" | sort -V | tail -n 1)
		s=""
		if [ -n "$rc" ] && [ "$(printf '%s\n%s\n' "${rc%-rc*}" "$stable" | sort -V | tail -n 1)" = "${rc%-rc*}" ] && [ "${rc%-rc*}" != "$stable" ]; then
			s=" (${rc#v} is out)"
		fi
		if [ "$stable" = "v$qv" ]; then
			report OK bundle "qemu $qv is the newest release$s" "https://download.qemu.org/"
		else
			report NEW bundle "qemu ${stable#v} is out, pinned $qv (newest of ${qv%.*}: ${series#v})$s: bump QEMU_VERSION and QEMU_SHA256 in tools/release/Dockerfile, check the patch" "https://wiki.qemu.org/ChangeLog/$(cut -d. -f1,2 <<<"${stable#v}")"
		fi
	else
		report FAIL bundle "qemu: git ls-remote of gitlab.com/qemu-project/qemu failed" "git ls-remote --tags https://gitlab.com/qemu-project/qemu.git"
	fi
	# The pinned tarball must stay there (GPL: the source of what we ship).
	if probe "https://download.qemu.org/qemu-$qv.tar.xz" && [ "$P_CODE" -lt 400 ]; then
		report OK bundle "qemu-$qv.tar.xz still on download.qemu.org"
	else
		report FAIL bundle "qemu-$qv.tar.xz: download.qemu.org answers ${P_CODE:-nothing} ${P_ERR}" "https://download.qemu.org/"
	fi
	check_key bundle "qemu release key (tools/qemu-static/qemu-release-key.asc)" "$qs/qemu-release-key.asc" "$qkey"

	# virtiofsd.
	if tags=$(git ls-remote --tags https://gitlab.com/virtio-fs/virtiofsd.git); then
		local newest at
		newest=$(awk '{ sub("refs/tags/", "", $2); print $2 }' <<<"$tags" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
		# The commit the tag names (peeled, if annotated).
		at=$(awk -v t="refs/tags/$vtag" '$2 == t || $2 == t "^{}" { c = $1 } END { print c }' <<<"$tags")
		if [ "$at" != "$vcommit" ]; then
			report FAIL bundle "virtiofsd tag $vtag is at ${at:-nothing}, pinned commit $vcommit: the tag moved or went" "https://gitlab.com/virtio-fs/virtiofsd/-/tags"
		elif [ "$newest" = "$vtag" ]; then
			report OK bundle "virtiofsd $vtag is the newest tag (at the pinned commit)" "https://gitlab.com/virtio-fs/virtiofsd/-/tags"
		else
			report NEW bundle "virtiofsd $newest is out, pinned $vtag: bump VIRTIOFSD_TAG and VIRTIOFSD_COMMIT in tools/release/Dockerfile" "https://gitlab.com/virtio-fs/virtiofsd/-/releases"
		fi
	else
		report FAIL bundle "virtiofsd: git ls-remote of gitlab.com/virtio-fs/virtiofsd failed" "git ls-remote --tags https://gitlab.com/virtio-fs/virtiofsd.git"
	fi

	# vhost-device-vsock: pinned at a commit of main; move to the first
	# release that contains it.
	local m rel n
	if m=$(git_mirror vhost-device https://github.com/rust-vmm/vhost-device.git); then
		rel=$(git -C "$m" tag -l 'vhost-device-vsock-v*' | sort -V | tail -n 1)
		if ! git -C "$m" cat-file -e "$kcommit^{commit}" 2>/dev/null; then
			report FAIL bundle "vhost-device: the pinned commit ${kcommit:0:7} is no longer in rust-vmm/vhost-device" "https://github.com/rust-vmm/vhost-device/commit/$kcommit"
		elif [ -n "$rel" ] && git -C "$m" merge-base --is-ancestor "$kcommit" "$rel"; then
			report NEW bundle "vhost-device-vsock: release $rel contains ${kcommit:0:7}: move to it (VSOCK_VERSION, VSOCK_COMMIT in tools/release/Dockerfile; check the patches)" "https://github.com/rust-vmm/vhost-device/releases/tag/$rel"
		else
			report OK bundle "vhost-device-vsock: no release contains ${kcommit:0:7} yet (newest ${rel:-none}): stay on main@${kcommit:0:7}" "https://github.com/rust-vmm/vhost-device/tags"
		fi
		n=$(git -C "$m" rev-list --count "$kcommit..main" -- vhost-device-vsock 2>/dev/null || echo 0)
		if [ "$n" -gt 0 ]; then
			report NEW bundle "vhost-device-vsock: main has $n commit(s) to vhost-device-vsock/ after ${kcommit:0:7}: look for fixes" "https://github.com/rust-vmm/vhost-device/compare/$kcommit...main"
			while read -r line; do detail "$line"; done < <(git -C "$m" log --format='%h %ad %s' --date=short "$kcommit..main" -- vhost-device-vsock | head -n 10)
		else
			report OK bundle "vhost-device-vsock: main has nothing new for vhost-device-vsock/ after ${kcommit:0:7}"
		fi
	else
		report FAIL bundle "vhost-device: cannot clone or fetch github.com/rust-vmm/vhost-device" "git ls-remote https://github.com/rust-vmm/vhost-device.git"
	fi

	# GLib (QEMU's, built from its tarball): the newest stable release
	# (even minor); the tarball must stay there (LGPL: sources.sh ships it).
	local gv list
	gv=$(pin GLIB_VERSION)
	if list=$(get https://download.gnome.org/sources/glib/cache.json | jq -r '.[2].glib[]' 2>/dev/null) && [ -n "$list" ]; then
		newest=$(grep -E '^2\.[0-9]*[02468]\.[0-9]+$' <<<"$list" | sort -V | tail -n 1)
		if [ "$newest" = "$gv" ]; then
			report OK bundle "glib $gv is the newest stable release" "https://download.gnome.org/sources/glib/"
		else
			report NEW bundle "glib $newest is out, pinned $gv: bump GLIB_VERSION and GLIB_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://download.gnome.org/sources/glib/${newest%.*}/glib-$newest.news"
		fi
	else
		report FAIL bundle "glib: no release list from download.gnome.org" "https://download.gnome.org/sources/glib/cache.json"
	fi
	if probe "https://download.gnome.org/sources/glib/${gv%.*}/glib-$gv.tar.xz" && [ "$P_CODE" -lt 400 ]; then
		report OK bundle "glib-$gv.tar.xz still on download.gnome.org"
	else
		report FAIL bundle "glib-$gv.tar.xz: download.gnome.org answers ${P_CODE:-nothing} ${P_ERR}" "https://download.gnome.org/sources/glib/"
	fi

	# The GPU's (amd64): virglrenderer (by the tag's commit), libdrm,
	# libepoxy.
	local vv vc at
	vv=$(pin VIRGLRENDERER_VERSION)
	vc=$(pin VIRGLRENDERER_COMMIT)
	if tags=$(git ls-remote --tags https://gitlab.freedesktop.org/virgl/virglrenderer.git); then
		newest=$(awk '{ sub("refs/tags/", "", $2); print $2 }' <<<"$tags" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
		at=$(awk -v t="refs/tags/$vv" '$2 == t || $2 == t "^{}" { c = $1 } END { print c }' <<<"$tags")
		if [ "$at" != "$vc" ]; then
			report FAIL bundle "virglrenderer tag $vv is at ${at:-nothing}, pinned commit $vc: the tag moved or went" "https://gitlab.freedesktop.org/virgl/virglrenderer/-/tags"
		elif [ "$newest" = "$vv" ]; then
			report OK bundle "virglrenderer $vv is the newest release (at the pinned commit)" "https://gitlab.freedesktop.org/virgl/virglrenderer/-/releases"
		else
			report NEW bundle "virglrenderer $newest is out, pinned $vv: bump VIRGLRENDERER_VERSION and VIRGLRENDERER_COMMIT in tools/release/Dockerfile once it is $AGE_DAYS days old, check patches/qemu-virtio-gpu-gl-without-opengl.patch and patches/virglrenderer-*.patch" "https://gitlab.freedesktop.org/virgl/virglrenderer/-/releases"
		fi
	else
		report FAIL bundle "virglrenderer: git ls-remote of gitlab.freedesktop.org/virgl/virglrenderer failed" "git ls-remote --tags https://gitlab.freedesktop.org/virgl/virglrenderer.git"
	fi
	check_upstream virglrenderer bundle tools/qemu-static/patches/virglrenderer-upstream-fixes.patch
	local lv
	lv=$(pin LIBDRM_VERSION)
	if list=$(get https://dri.freedesktop.org/libdrm/ | grep -oE 'libdrm-[0-9]+\.[0-9]+\.[0-9]+\.tar\.xz' | sort -u) && [ -n "$list" ]; then
		newest=$(sed -E 's/^libdrm-(.*)\.tar\.xz$/\1/' <<<"$list" | sort -V | tail -n 1)
		if [ "$newest" = "$lv" ]; then
			report OK bundle "libdrm $lv is the newest release" "https://dri.freedesktop.org/libdrm/"
		else
			report NEW bundle "libdrm $newest is out, pinned $lv: bump LIBDRM_VERSION and LIBDRM_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://dri.freedesktop.org/libdrm/"
		fi
	else
		report FAIL bundle "libdrm: no listing of the releases" "https://dri.freedesktop.org/libdrm/"
	fi
	lv=$(pin LIBEPOXY_VERSION)
	if tags=$(git ls-remote --tags --refs https://github.com/anholt/libepoxy.git); then
		newest=$(awk '{ sub("refs/tags/", "", $2); print $2 }' <<<"$tags" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
		if [ "$newest" = "$lv" ]; then
			report OK bundle "libepoxy $lv is the newest release" "https://github.com/anholt/libepoxy/releases"
		else
			report NEW bundle "libepoxy $newest is out, pinned $lv: bump LIBEPOXY_VERSION and LIBEPOXY_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://github.com/anholt/libepoxy/releases"
		fi
	else
		report FAIL bundle "libepoxy: git ls-remote of github.com/anholt/libepoxy failed" "git ls-remote --tags https://github.com/anholt/libepoxy.git"
	fi

	# The build images: pinned by tag and digest.
	local alpine rust
	alpine=$(sed -n 's/^ARG ALPINE=//p' "$release_df")
	rust=$(sed -n 's/^ARG RUST=//p' "$release_df")
	check_pinned_image alpine "$alpine"
	check_pinned_image rust "$rust"
	local atag rtag anew rnew acycle
	atag=${alpine%@*}
	atag=${atag#*:}
	rtag=${rust%@*}
	rtag=${rtag#*:}
	anew=$(eol_json alpine | jq -r --arg t "$today" '[.[] | select(.releaseDate <= $t)] | sort_by(.releaseDate) | last | .latest')
	if [ -z "$anew" ] || [ "$anew" = null ]; then
		report FAIL bundle "alpine: endoflife.date gave no newest release" "https://endoflife.date/alpine"
	elif [ "$anew" = "$atag" ]; then
		report OK bundle "alpine $atag is the newest release"
	else
		report NEW bundle "alpine $anew is out, pinned $atag: ARG ALPINE (tag and digest) in tools/release/Dockerfile, rebuild with VMASSETS_UPDATE=1" "https://alpinelinux.org/releases/"
	fi
	acycle=$(cut -d. -f1,2 <<<"$anew")
	rnew=$(eol_json rust | jq -r --arg t "$today" '[.[] | select(.releaseDate <= $t)] | sort_by(.releaseDate) | last | .latest')
	if [ "$rnew" = "${rtag%%-*}" ]; then
		report OK bundle "rust ${rtag%%-*} is the newest release"
	else
		local avail="no image rust:$rnew-alpine${atag%.*} or -alpine$acycle yet" c
		for c in "$acycle" "${atag%.*}"; do
			reg_digest "docker.io/library/rust:$rnew-alpine$c" >/dev/null 2>&1 && avail="rust:$rnew-alpine$c is on Docker Hub"
		done
		report NEW bundle "rust $rnew is out, pinned ${rtag%%-*} ($avail): ARG RUST in tools/release/Dockerfile" "https://blog.rust-lang.org/releases/"
	fi

	# The rust image may lag behind on an older Alpine branch: then each
	# stage's packages are checked against their own branch.
	local rbr=${rtag##*-alpine}
	if [ "$rbr" = "${atag%.*}" ]; then
		check_apk "${atag%.*}"
	else
		reg_digest "docker.io/library/rust:${rtag%%-*}-alpine${atag%.*}" >/dev/null 2>&1 &&
			report NEW bundle "rust:${rtag%%-*}-alpine${atag%.*} is on Docker Hub, pinned $rtag: ARG RUST (tag and digest) in tools/release/Dockerfile, rebuild with VMASSETS_UPDATE=1" "https://hub.docker.com/_/rust/tags"
		check_apk "${atag%.*}" "apk, qemu stage"
		check_apk "$rbr" "virtiofsd stage"
	fi
}

# --- 1b. viewer ------------------------------------------------------------

# check_viewer: the viewer bundle's pins (SDL3, meson, LibVNCServer;
# GLib is the bundle's pin) against upstream, the libvncserver archive
# still there, the Ubuntu image of its build. A new version is taken once
# it is AGE_DAYS old.
check_viewer() {
	section "viewer: SDL3, meson, LibVNCServer, Ubuntu image (tools/viewer-static)"
	local sv mv lv tags newest u
	sv=$(pin SDL3_VERSION)
	mv=$(pin MESON_VERSION)
	lv=$(pin LIBVNC_VERSION)

	# SDL3: an even minor is a stable series, an odd one previews.
	if tags=$(git ls-remote --tags --refs https://github.com/libsdl-org/SDL.git 'release-3.*' | awk '{ sub("refs/tags/release-", "", $2); print $2 }'); then
		newest=$(grep -E '^3\.[0-9]*[02468]\.[0-9]+$' <<<"$tags" | sort -V | tail -n 1)
		if [ "$newest" = "$sv" ]; then
			report OK viewer "sdl3 $sv is the newest release" "https://github.com/libsdl-org/SDL/releases"
		else
			report NEW viewer "sdl3 $newest is out, pinned $sv: bump SDL3_VERSION and SDL3_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://github.com/libsdl-org/SDL/releases/tag/release-$newest"
		fi
	else
		report FAIL viewer "sdl3: git ls-remote of github.com/libsdl-org/SDL failed" "git ls-remote --tags https://github.com/libsdl-org/SDL.git"
	fi

	if tags=$(git ls-remote --tags --refs https://github.com/mesonbuild/meson.git | awk '{ sub("refs/tags/", "", $2); print $2 }'); then
		newest=$(grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' <<<"$tags" | sort -V | tail -n 1)
		if [ "$newest" = "$mv" ]; then
			report OK viewer "meson $mv is the newest release" "https://github.com/mesonbuild/meson/releases"
		else
			report NEW viewer "meson $newest is out, pinned $mv: bump MESON_VERSION and MESON_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://github.com/mesonbuild/meson/releases/tag/$newest"
		fi
	else
		report FAIL viewer "meson: git ls-remote of github.com/mesonbuild/meson failed" "git ls-remote --tags https://github.com/mesonbuild/meson.git"
	fi

	if tags=$(git ls-remote --tags --refs https://github.com/LibVNC/libvncserver.git 'LibVNCServer-*' | awk '{ sub("refs/tags/LibVNCServer-", "", $2); print $2 }'); then
		newest=$(grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' <<<"$tags" | sort -V | tail -n 1)
		if [ "$newest" = "$lv" ]; then
			report OK viewer "libvncserver $lv is the newest release" "https://github.com/LibVNC/libvncserver/releases"
		else
			report NEW viewer "libvncserver $newest is out, pinned $lv: bump LIBVNC_VERSION and LIBVNC_SHA256 in tools/release/Dockerfile once it is $AGE_DAYS days old" "https://github.com/LibVNC/libvncserver/releases/tag/LibVNCServer-$newest"
		fi
	else
		report FAIL viewer "libvncserver: git ls-remote of github.com/LibVNC/libvncserver failed" "git ls-remote --tags https://github.com/LibVNC/libvncserver.git"
	fi
	u="$GITHUB_DL/LibVNC/libvncserver/archive/refs/tags/LibVNCServer-$lv.tar.gz"
	if probe "$u" && [ "$P_CODE" -lt 400 ]; then
		report OK viewer "libvncserver $lv's archive still on GitHub"
	else
		report FAIL viewer "libvncserver $lv's archive: GitHub answers ${P_CODE:-nothing} ${P_ERR}" "$u"
	fi

	check_upstream libvncclient viewer tools/viewer-static/patches/libvncclient-upstream-fixes.patch
	check_pinned_image ubuntu "$(pin UBUNTU)" viewer
}

# upstream_commits NAME: "SHA DATE TITLE" of the newest commits to the code
# of NAME that vmchamp ships, newest first. Both projects fix memory
# errors on their main branch long before a release (virglrenderer 1.3.0
# and LibVNCServer 0.9.15 missed theirs for months).
upstream_commits() {
	local url path d=$W/git/$1.git
	case $1 in
	virglrenderer) url=https://gitlab.freedesktop.org/virgl/virglrenderer.git path=src/drm ;;
	libvncclient) url=https://github.com/LibVNC/libvncserver.git path=src/libvncclient ;;
	esac
	if [ -d "$d" ]; then
		git -C "$d" fetch -q --filter=blob:none origin '+HEAD:refs/heads/upstream'
	else
		git init -q --bare "$d" && git -C "$d" remote add origin "$url" &&
			git -C "$d" fetch -q --filter=blob:none origin '+HEAD:refs/heads/upstream'
	fi || return 1
	git -C "$d" log -n 100 --format='%H %cs %s' upstream -- "$path"
}

# check_upstream NAME CHECK PATCH: the commits after the last review
# (tools/upkeep.state, NAME_commit).
check_upstream() {
	local name=$1 ck=$2 patch=$3 last list new n
	last=$(state_get "${name}_commit")
	if ! list=$(upstream_commits "$name") || [ -z "$list" ]; then
		report FAIL "$ck" "$name: no list of upstream's commits"
		return
	fi
	new=$(awk -v l="$last" '$1 == l { exit } { print }' <<<"$list")
	if [ -z "$new" ]; then
		report OK "$ck" "$name: upstream's commits read up to ${last:0:8}"
		return
	fi
	n=$(grep -c . <<<"$new")
	report CHECK "$ck" "$name: $n upstream commit(s) to the code we ship after ${last:-nothing read yet}: a security fix goes into $patch" "then: tools/upkeep.sh --reviewed upstream"
	while read -r l; do detail "${l:0:8} ${l:41}"; done <<<"$new"
}

# check_pinned_image NAME IMAGE@DIGEST [CHECK]: the tag still names the
# digest, the digest still pulls.
check_pinned_image() {
	local name=$1 ref=$2 ck=${3:-bundle} want got hub
	want=${ref#*@}
	hub=https://hub.docker.com/_/$name
	[[ $name == */* ]] && hub=https://hub.docker.com/r/$name
	if ! reg_digest "${ref%%:*}@$want" >/dev/null 2>&1; then
		report FAIL "$ck" "$name: the pinned digest ${want:0:19}… no longer pulls" "$hub"
		return
	fi
	got=$(reg_digest "${ref%@*}" 2>/dev/null)
	if [ "$got" = "$want" ]; then
		report OK "$ck" "$name: ${ref%@*} still at the pinned digest"
	else
		report CHECK "$ck" "$name: ${ref%@*} now is ${got:0:19}…, pinned ${want:0:19}… (rebuilt image: take the new digest for its fixes)" "$hub/tags"
	fi
}

# check_apk BRANCH (3.24) [SECTION] [VERSIONS] [CHECK]: the recorded
# Alpine packages (only SECTION's, if given; of the vmassets record, or
# VERSIONS) against the branch's index now. Alpine keeps only the newest
# build, so a newer one breaks the recorded build.
check_apk() {
	local br=$1 sec=${2:-} file=${3:-$qs/vmassets-amd64.versions} ck=${4:-bundle} idx=$W/dl/apkindex-$1.txt r
	local rebuild="VMASSETS_UPDATE=1 tools/qemu-static/build.sh" doc=docs/dev/qemu-static.md
	if [ "$ck" = viewer ]; then
		rebuild="VIEWER_UPDATE=1 tools/viewer-static/build.sh" doc=docs/dev/viewer-static.md
	fi
	: >"$idx"
	for r in main community; do
		get "https://dl-cdn.alpinelinux.org/alpine/v$br/$r/x86_64/APKINDEX.tar.gz" | tar -xzOf - APKINDEX 2>/dev/null |
			awk -F: '$1 == "P" { p = substr($0, 3) } $1 == "V" { print p "-" substr($0, 3) }' >>"$idx" ||
			{ report FAIL "$ck" "alpine v$br $r: no APKINDEX" "https://dl-cdn.alpinelinux.org/alpine/v$br/"; return; }
	done
	local recorded changed=() pkg name now_v
	recorded=$(awk -v sec="$sec" 'sec == "" { print; next } $0 == "# " sec { on = 1; next } /^$/ { on = 0 } on' "$file" |
		grep -E '^[a-z0-9][A-Za-z0-9._+-]*-[0-9][^-]*-r[0-9]+$' | sort -u)
	while read -r pkg; do
		name=$(sed -E 's/-[^-]+-r[0-9]+$//' <<<"$pkg")
		name=${name//./\\.}
		now_v=$(grep -E "^${name//+/\\+}-[^-]+-r[0-9]+$" "$idx" | head -n 1)
		[ "$now_v" = "$pkg" ] || changed+=("$pkg -> ${now_v:-gone}")
	done <<<"$recorded"
	if [ ${#changed[@]} -eq 0 ]; then
		report OK "$ck" "alpine v$br${sec:+ ($sec)}: the $(wc -l <<<"$recorded") recorded packages are still current"
	else
		report NEW "$ck" "alpine v$br${sec:+ ($sec)}: ${#changed[@]} of $(wc -l <<<"$recorded") recorded packages have newer builds: the next build fails until $rebuild" "$doc"
		local c
		for c in "${changed[@]:0:12}"; do detail "$c"; done
		[ ${#changed[@]} -gt 12 ] && detail "… and $((${#changed[@]} - 12)) more"
	fi
}

# check_key CHECK LABEL FILE FINGERPRINT: FILE holds the key with
# FINGERPRINT (spaces ignored), its signing keys not expiring soon.
check_key() {
	local ck=$1 label=$2 f=$3 want=${4// /} cols fprs exp=0 e k
	if ! cols=$(gpg --batch --with-colons --show-keys "$f" 2>/dev/null) || [ -z "$cols" ]; then
		report FAIL "$ck" "$label: not a key" "$f"
		return
	fi
	fprs=$(awk -F: '$1 == "fpr" { print $10 }' <<<"$cols")
	if ! grep -qx "$want" <<<"$fprs"; then
		report FAIL "$ck" "$label: fingerprint $want not in it (has $(head -n 1 <<<"$fprs")): the key changed" "gpg --show-keys $f"
		return
	fi
	# The last expiry of the valid signing keys (primary or sub), 0: never.
	while IFS=: read -r k _ _ _ _ _ e _ _ _ _ caps _; do
		case $k in pub | sub) ;; *) continue ;; esac
		[[ $caps == *s* ]] || continue
		[ -n "$e" ] || { exp=never; break; }
		[ "$e" -gt "$now" ] && [ "$exp" != never ] && [ "$e" -gt "$exp" ] && exp=$e
	done < <(awk -F: '$1 == "pub" || $1 == "sub"' <<<"$cols" | awk -F: '$2 != "r" && $2 != "e"')
	if [ "$exp" = never ]; then
		report OK "$ck" "$label: fingerprint matches, a signing key without expiry"
	elif [ "$exp" = 0 ]; then
		report FAIL "$ck" "$label: fingerprint matches, but every signing key expired: get the new key" "gpg --show-keys $f"
	elif [ $(((exp - now) / 86400)) -lt "$KEY_DAYS" ]; then
		report CHECK "$ck" "$label: its signing key expires $(date -d "@$exp" +%F): watch for a new key or an extended one" "gpg --show-keys $f"
	else
		report OK "$ck" "$label: fingerprint matches, signing key valid until $(date -d "@$exp" +%F)"
	fi
}

# --- 1b. advisories ---------------------------------------------------------

# QEMU's security fixes land in the point releases of a stable series
# (11.1.x); the Rust parts' crates have RustSec advisories, which cargo
# audit checks against the Cargo.lock each build takes (--locked) at
# the pinned commits. Accepted advisories (reviewed: not reaching us, or
# no fix yet) are tools/upkeep.state's advisories_accepted, recorded by
# --reviewed advisories.

RUSTSEC_DB_URL=https://github.com/rustsec/advisory-db.git

# rustsec_db: the RustSec advisory database in the work dir,
# $W/advisory-db, fetched anew; offline, the copy there (a CHECK says
# how old). Fails without one.
rustsec_db() {
	local d=$W/advisory-db
	if [ ! -d "$d/.git" ]; then
		rm -rf "$d"
		git clone -q --depth 1 "$RUSTSEC_DB_URL" "$d" >&2 || return 1
	elif ! { git -C "$d" fetch -q --depth 1 origin HEAD >&2 && git -C "$d" reset -q --hard FETCH_HEAD >&2; }; then
		report CHECK advisories "RustSec advisory database: fetch failed, using the copy from $(git -C "$d" log -1 --format=%cs)" "$RUSTSEC_DB_URL"
	fi
}

# audit_json LOCK: cargo audit's JSON report of LOCK, offline against
# $W/advisory-db, without the yanked check (it would ask crates.io).
# cargo audit exits 1 on findings, so only missing JSON is a failure.
# CARGO_HOME in the work dir keeps ~/.cargo untouched.
audit_json() {
	local dir=$W/cargo-audit out
	mkdir -p "$dir/.cargo"
	printf '[yanked]\nenabled = false\n' >"$dir/.cargo/audit.toml"
	out=$(cd "$dir" && CARGO_HOME=$dir/home cargo-audit audit --db "$W/advisory-db" --no-fetch --stale --file "$1" --json 2>"$dir/err.txt")
	jq -e .vulnerabilities >/dev/null 2>&1 <<<"$out" || return 1
	printf '%s' "$out"
}

# audit_rows LOCK [ROOT]: cargo audit's findings in LOCK (only those in
# ROOT's closure, if given), unique, a tab-separated line each: kind
# (vulnerability, unsound, unmaintained, ...), id, "name version",
# title, the fixed versions.
audit_rows() {
	local out keep=null
	out=$(audit_json "$1") || return 1
	if [ -n "${2:-}" ]; then
		keep=$(lock_closure "$1" "$2" | jq -R . | jq -s .) || return 1
	fi
	jq -r --argjson keep "$keep" '
		def kept: (.package.name + " " + .package.version) as $p | $keep == null or ($keep | index($p)) != null;
		([.vulnerabilities.list[] | select(kept) | ["vulnerability", .advisory.id, .package.name + " " + .package.version, .advisory.title, (.versions.patched | join(" or "))]]
		+ [.warnings[]?[] | select(kept) | [.kind, .advisory.id, .package.name + " " + .package.version, .advisory.title, ((.versions.patched // []) | join(" or "))]])
		| unique | sort_by(.[0] != "vulnerability", .[0] != "unsound")[] | @tsv' <<<"$out"
}

# cargo_lock NAME: the Cargo.lock the build of NAME (virtiofsd,
# vhost-device) takes, at its pinned commit, into the work dir (kept:
# a commit's lock does not change); prints its path.
cargo_lock() {
	local f c m
	case $1 in
	virtiofsd)
		c=$(pin VIRTIOFSD_COMMIT)
		f=$W/dl/virtiofsd-$c.Cargo.lock
		[ -s "$f" ] || get -o "$f" "https://gitlab.com/virtio-fs/virtiofsd/-/raw/$c/Cargo.lock" || { rm -f "$f"; return 1; }
		;;
	vhost-device)
		c=$(pin VSOCK_COMMIT)
		f=$W/dl/vhost-device-$c.Cargo.lock
		if [ ! -s "$f" ]; then
			m=$(git_mirror vhost-device https://github.com/rust-vmm/vhost-device.git) || return 1
			git -C "$m" show "$c:Cargo.lock" >"$f" 2>/dev/null || { rm -f "$f"; return 1; }
		fi
		;;
	esac
	printf '%s' "$f"
}

# lock_closure LOCK ROOT: "name version" of the package ROOT in the
# Cargo.lock LOCK and of every package it depends on (dev-dependencies
# too: the lock does not tell them apart), one per line.
lock_closure() {
	awk -v root="$2" '
	/^\[\[package\]\]/ { n++; ins = 0; next }
	/^name = / { v = $3; gsub(/"/, "", v); name[n] = v; next }
	/^version = / { v = $3; gsub(/"/, "", v); ver[n] = v; next }
	/^dependencies = \[/ { ins = 1; next }
	ins && /^\]/ { ins = 0; next }
	ins { d = $0; gsub(/^[ \t]*"|",?[ \t]*$/, "", d); nd[n]++; dep[n, nd[n]] = d; next }
	function find(s,   f, k, i) {
		k = split(s, f, " ")
		for (i = 1; i <= n; i++)
			if (name[i] == f[1] && (k < 2 || ver[i] == f[2]))
				return i
		return 0
	}
	END {
		q[1] = find(root); if (!q[1]) exit 1
		seen[q[1]] = 1; qn = 1
		for (h = 1; h <= qn; h++) {
			i = q[h]
			print name[i] " " ver[i]
			for (j = 1; j <= nd[i]; j++) {
				k = find(dep[i, j])
				if (k && !seen[k]) { seen[k] = 1; q[++qn] = k }
			}
		}
	}' "$1"
}

# cargo_audit LABEL LOCK [ROOT]: the RustSec findings of LOCK (ROOT's
# closure only, if given): vulnerabilities FAIL, unsound CHECK,
# unmaintained and others a detail; an advisory in advisories_accepted
# only counts.
cargo_audit() {
	local label=$1 lock=$2 root=${3:-} rows accepted kind id pkg title fix n_v=0 n_u=0 n_acc=0 lines=() maint=()
	if ! rows=$(audit_rows "$lock" "$root"); then
		report FAIL advisories "$label: cargo audit failed: $(head -c 200 "$W/cargo-audit/err.txt" | tr '\n' ' ')" "$W/cargo-audit/err.txt"
		return
	fi
	accepted=",$(state_get advisories_accepted),"
	while IFS=$'\t' read -r kind id pkg title fix; do
		[ -n "$kind" ] || continue
		if [[ $accepted == *",$id,"* ]]; then
			n_acc=$((n_acc + 1))
			continue
		fi
		case $kind in
		vulnerability)
			n_v=$((n_v + 1))
			lines+=("$id $pkg: $title (fixed in ${fix:-none yet})")
			;;
		unsound)
			n_u=$((n_u + 1))
			lines+=("$id $pkg, unsound: $title${fix:+ (fixed in $fix)}")
			;;
		*) maint+=("$id $pkg, $kind: $title") ;;
		esac
	done <<<"$rows"
	local more=""
	[ "$n_u" -gt 0 ] && more+=", $n_u unsound"
	[ "$n_acc" -gt 0 ] && more+=", $n_acc accepted (advisories_accepted)"
	if [ "$n_v" -gt 0 ]; then
		report FAIL advisories "$label: $n_v RustSec vulnerability(ies) in its Cargo.lock$more: does it reach us? Bump to upstream's fix, or accept it" "https://rustsec.org/advisories/ ; then: tools/upkeep.sh --reviewed advisories"
	elif [ "$n_u" -gt 0 ]; then
		report CHECK advisories "$label: no RustSec vulnerability in its Cargo.lock$more: does it reach us? Or accept it" "https://rustsec.org/advisories/ ; then: tools/upkeep.sh --reviewed advisories"
	else
		report OK advisories "$label: no open RustSec vulnerability in its Cargo.lock$more"
	fi
	local l
	for l in "${lines[@]}"; do force=1 detail "$l"; done
	for l in "${maint[@]:0:8}"; do detail "$l"; done
	[ ${#maint[@]} -gt 8 ] && detail "… and $((${#maint[@]} - 8)) more"
}

# advisory_locks: "LABEL<TAB>LOCK<TAB>ROOT" of the two Rust builds
# (vhost-device's lock covers its whole workspace, so ROOT narrows it);
# "-<TAB>WHAT" for a missing lock.
advisory_locks() {
	local lock
	if lock=$(cargo_lock virtiofsd); then
		printf 'virtiofsd %s\t%s\t\n' "$(pin VIRTIOFSD_TAG)" "$lock"
	else
		printf -- '-\tvirtiofsd: no Cargo.lock at %s\n' "$(pin VIRTIOFSD_COMMIT)"
	fi
	if lock=$(cargo_lock vhost-device); then
		printf 'vhost-device-vsock %s\t%s\tvhost-device-vsock\n' "$(pin VSOCK_VERSION)" "$lock"
	else
		printf -- '-\tvhost-device: no Cargo.lock at %s\n' "$(pin VSOCK_COMMIT)"
	fi
}

# review_advisories: --reviewed advisories: the vulnerabilities and
# unsound advisories found now become advisories_accepted.
review_advisories() {
	command -v cargo-audit >/dev/null || { echo "upkeep: needs cargo-audit (tools/upkeep.sh --only advisories says how)" >&2; exit 1; }
	rustsec_db || { echo "upkeep: cannot clone $RUSTSEC_DB_URL" >&2; exit 1; }
	local label lock root rows kind id ids=()
	while IFS=$'\t' read -r label lock root; do
		[ "$label" = - ] && { echo "upkeep: $lock" >&2; exit 1; }
		rows=$(audit_rows "$lock" "$root") || { echo "upkeep: $label: cargo audit failed (see $W/cargo-audit/err.txt)" >&2; exit 1; }
		while IFS=$'\t' read -r kind id _; do
			case $kind in vulnerability | unsound) ids+=("$id") ;; esac
		done <<<"$rows"
	done < <(advisory_locks)
	state_set advisories_accepted "$(printf '%s\n' "${ids[@]}" | grep . | sort -u | paste -sd, -)"
	state_set advisories_reviewed "$today"
	echo "upkeep: accepted: $(state_get advisories_accepted)"
}

check_advisories() {
	section "advisories: QEMU point releases, RustSec for virtiofsd and vhost-device-vsock"
	local qv series newer
	qv=$(pin QEMU_VERSION)
	# QEMU: the point releases of the pinned series after the pin.
	if series=$(git ls-remote --tags --refs https://gitlab.com/qemu-project/qemu.git "v${qv%.*}.*" | awk '{ sub("refs/tags/v", "", $2); print $2 }' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$'); then
		newer=$(printf '%s\n' "$series" "$qv" | sort -uV | awk -v q="$qv" 'f { print } $0 == q { f = 1 }' | paste -sd' ')
		if [ -n "$newer" ]; then
			report NEW advisories "qemu ${newer##* } is out, a point release of the pinned ${qv%.*} after $qv ($newer): security fixes land there; bump QEMU_VERSION and QEMU_SHA256 in tools/release/Dockerfile soon" "https://gitlab.com/qemu-project/qemu/-/commits/v${newer##* } ; https://www.qemu.org/contribute/security-process/"
		else
			report OK advisories "qemu $qv is the newest point release of ${qv%.*}" "https://www.qemu.org/contribute/security-process/"
		fi
	else
		report FAIL advisories "qemu: git ls-remote of gitlab.com/qemu-project/qemu failed" "git ls-remote --tags https://gitlab.com/qemu-project/qemu.git"
	fi

	# RustSec.
	if ! command -v cargo-audit >/dev/null; then
		report CHECK advisories "cargo-audit is not installed: no RustSec check of virtiofsd and vhost-device-vsock" "sudo apt-get install cargo && cargo install cargo-audit --locked (Debian 13's rustc 1.85: --version 0.22.1); on PATH: ~/.cargo/bin"
		return
	fi
	rustsec_db || { report FAIL advisories "RustSec advisory database: cannot clone $RUSTSEC_DB_URL" "$RUSTSEC_DB_URL"; return; }
	local label lock root
	while IFS=$'\t' read -r label lock root; do
		if [ "$label" = - ]; then
			report FAIL advisories "$lock" "tools/qemu-static/build.sh"
		else
			cargo_audit "$label" "$lock" "$root"
		fi
	done < <(advisory_locks)
	local last
	if [ -n "$(state_get advisories_accepted)" ]; then
		last=$(state_get advisories_reviewed)
		if [ -n "$last" ] && [ $((0 - $(days_until "$last"))) -gt "$REVIEW_DAYS" ]; then
			report CHECK advisories "accepted advisories reviewed $last: still not reaching us, still no fix? ($(state_get advisories_accepted))" "then: tools/upkeep.sh --reviewed advisories"
		else
			report OK advisories "accepted advisories reviewed ${last:-never}: $(state_get advisories_accepted)"
		fi
	fi
}

# --- 2. patches ------------------------------------------------------------

# fetch_tree PROJECT REF PATCH: the files PATCH changes, at REF, into a
# dir of their own; prints the dir.
fetch_tree() {
	local proj=$1 ref=$2 patch=$3 d p m
	d=$W/patches/$proj-${ref//\//_}-$(basename "$patch" .patch)
	rm -rf "$d"
	mkdir -p "$d"
	while read -r p; do
		mkdir -p "$d/$(dirname "$p")"
		case $proj in
		qemu) get -o "$d/$p" "https://gitlab.com/qemu-project/qemu/-/raw/$ref/$p" 2>/dev/null || rm -f "$d/$p" ;;
		virglrenderer) get -o "$d/$p" "https://gitlab.freedesktop.org/virgl/virglrenderer/-/raw/$ref/$p" 2>/dev/null || rm -f "$d/$p" ;;
		vhost-device)
			m=$W/git/vhost-device.git
			git -C "$m" show "$ref:$p" >"$d/$p" 2>/dev/null || rm -f "$d/$p"
			;;
		esac
	done < <(sed -nE 's|^--- a/([^[:space:]]+).*|\1|p' "$patch" | sort -u)
	printf '%s' "$d"
}

# patch_state DIR PATCH: applies, merged (reverse applies) or conflicts.
patch_state() {
	local d=$1 p=$2
	# No repository above DIR: git apply works on the plain files.
	if GIT_CEILING_DIRECTORIES=$(dirname "$d") git -C "$d" apply --check "$p" 2>/dev/null; then
		echo applies
	elif GIT_CEILING_DIRECTORIES=$(dirname "$d") git -C "$d" apply --check --reverse "$p" 2>/dev/null; then
		echo merged
	else
		echo conflicts
	fi
}

check_patches() {
	section "patches: tools/qemu-static/patches against upstream"
	local qv kcommit qrefs=() vrefs=() grefs=() stable rel m vc
	qv=$(pin QEMU_VERSION)
	# virglrenderer: the pinned commit, the newest release tag, main.
	vc=$(pin VIRGLRENDERER_COMMIT)
	grefs=("$vc")
	rel=$(git ls-remote --tags --refs https://gitlab.freedesktop.org/virgl/virglrenderer.git |
		awk '{ sub("refs/tags/", "", $2); print $2 }' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
	[ -n "$rel" ] && grefs+=("$rel")
	grefs+=(main)
	kcommit=$(pin VSOCK_COMMIT)
	stable=$(git ls-remote --tags --refs https://gitlab.com/qemu-project/qemu.git 'v*' |
		awk '{ sub("refs/tags/", "", $2); print $2 }' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
	qrefs=("v$qv")
	[ -n "$stable" ] && [ "$stable" != "v$qv" ] && qrefs+=("$stable")
	qrefs+=(master)
	vrefs=("$kcommit")
	if m=$(git_mirror vhost-device https://github.com/rust-vmm/vhost-device.git); then
		rel=$(git -C "$m" tag -l 'vhost-device-vsock-v*' | sort -V | tail -n 1)
		[ -n "$rel" ] && git -C "$m" merge-base --is-ancestor "$kcommit" "$rel" && vrefs+=("$rel")
		vrefs+=(main)
	else
		report FAIL patches "vhost-device: cannot clone or fetch github.com/rust-vmm/vhost-device"
		vrefs=()
	fi

	local p name proj refs ref d st out worst pinned_ok
	for p in "$qs"/patches/*.patch; do
		name=$(basename "$p")
		case $name in
		qemu-*) proj=qemu refs=("${qrefs[@]}") ;;
		vhost-device-*) proj=vhost-device refs=("${vrefs[@]}") ;;
		virglrenderer-*) proj=virglrenderer refs=("${grefs[@]}") ;;
		*) report CHECK patches "$name: which project? (qemu-*, vhost-device-* or virglrenderer-*)" "$p"; continue ;;
		esac
		[ ${#refs[@]} -gt 0 ] || continue
		out=() worst=OK pinned_ok=1
		for ref in "${refs[@]}"; do
			d=$(fetch_tree "$proj" "$ref" "$p")
			st=$(patch_state "$d" "$p")
			local r=$ref
			[ "$ref" = "$kcommit" ] && r=${kcommit:0:7}
			[ "$ref" = "$vc" ] && r=${vc:0:7}
			if [ "$ref" = "${refs[0]}" ]; then
				# The pinned version: the patch must apply there.
				[ "$st" = applies ] || pinned_ok=0
				out+=("$st to $r (pinned)")
				continue
			fi
			out+=("$st to $r")
			case $st in
			merged) worst=NEW ;;
			conflicts) [ "$worst" = OK ] && worst=CHECK ;;
			esac
		done
		local msg
		msg=$(IFS=,; echo "${out[*]}")
		msg=${msg//,/, }
		if [ "$pinned_ok" = 0 ]; then
			report FAIL patches "$name: does not apply to the pinned version: $msg" "$p"
		elif [ "$worst" = NEW ]; then
			report NEW patches "$name: $msg: looks merged upstream, drop it when moving there" "$p"
		elif [ "$worst" = CHECK ]; then
			report CHECK patches "$name: $msg: upstream changed the code it touches, rebase it before moving" "$p"
		else
			report OK patches "$name: $msg: still needed (not upstream)"
		fi
	done
}

# --- 3. distros ------------------------------------------------------------

# eol_line CHECK LABEL PRODUCT CYCLE: OK/CHECK by the cycle's EOL date.
eol_line() {
	local ck=$1 label=$2 prod=$3 cyc=$4 j eol latest lday days
	j=$(eol_json "$prod" | jq -c --arg c "$cyc" '.[] | select(.cycle == $c)')
	if [ -z "$j" ]; then
		report CHECK "$ck" "$label: endoflife.date knows no $prod $cyc" "https://endoflife.date/$prod"
		return
	fi
	eol=$(jq -r '.eol' <<<"$j")
	latest=$(jq -r '.latest' <<<"$j")
	lday=$(jq -r '.latestReleaseDate // empty' <<<"$j")
	if [ "$eol" = false ] || [ "$eol" = true ] || [ "$eol" = null ]; then
		report OK "$ck" "$label: $latest${lday:+ of $lday}, EOL $eol"
		return
	fi
	days=$(days_until "$eol")
	if [ "$days" -lt 0 ]; then
		report CHECK "$ck" "$label: EOL since $eol: drop or replace it (distro.go)" "https://endoflife.date/$prod"
	elif [ "$days" -lt "$EOL_DAYS" ]; then
		report CHECK "$ck" "$label: EOL on $eol (in $days days): plan its rotation (distro.go)" "https://endoflife.date/$prod"
	else
		report OK "$ck" "$label: $latest${lday:+ of $lday}, EOL $eol"
	fi
}

check_distros() {
	section "distros: the bases of internal/plan/distro.go"
	load_dump || return
	local name from title v newest second j

	# Newer releases (endoflife.date): what each pinned role should be.
	v=$(title_version "$(distro_field debian 3)")
	j=$(eol_json debian | jq -c --arg t "$today" '[.[] | select(.releaseDate <= $t and (.cycle | test("^[0-9]+$")))] | sort_by(.cycle | tonumber) | reverse')
	newest=$(jq -r '.[0].cycle' <<<"$j")
	second=$(jq -r '.[1].cycle' <<<"$j")
	if [ "$newest" = "$v" ]; then
		report OK distros "debian: Debian $v is stable"
	else
		report NEW distros "debian: Debian $newest ($(jq -r '.[0].codename' <<<"$j")) is stable, debian pins $v: rotate (debian -> $newest, debian-oldstable -> $v)" "https://endoflife.date/debian"
	fi
	v=$(title_version "$(distro_field debian-oldstable 3)")
	[ "$second" = "$v" ] || report NEW distros "debian-oldstable: Debian $second is oldstable, debian-oldstable pins $v" "https://endoflife.date/debian"
	for name in debian debian-oldstable; do
		eol_line distros "$name (Debian $(title_version "$(distro_field "$name" 3)"))" debian "$(title_version "$(distro_field "$name" 3)")"
	done

	v=$(title_version "$(distro_field ubuntu 3)")
	j=$(eol_json ubuntu | jq -c --arg t "$today" '[.[] | select(.lts == true and .releaseDate <= $t)] | sort_by(.releaseDate) | reverse')
	newest=$(jq -r '.[0].cycle' <<<"$j")
	if [ "$newest" = "$v" ]; then
		report OK distros "ubuntu: Ubuntu $v is the newest LTS"
	else
		report NEW distros "ubuntu: Ubuntu $newest LTS is out, ubuntu pins $v: rotate (ubuntu -> $newest, ubuntu${v%%.*} appears, the oldest goes)" "https://endoflife.date/ubuntu"
	fi
	for name in ubuntu ubuntu24 ubuntu22; do
		title=$(distro_field "$name" 3)
		[ -n "$title" ] && eol_line distros "$name (Ubuntu $(title_version "$title"))" ubuntu "$(title_version "$title")"
	done

	v=$(title_version "$(distro_field fedora 3)")
	newest=$(eol_json fedora | jq -r --arg t "$today" '[.[] | select(.releaseDate <= $t and (.cycle | test("^[0-9]+$")))] | sort_by(.cycle | tonumber) | last | .cycle')
	if [ "$newest" = "$v" ]; then
		report OK distros "fedora: Fedora $v is the newest release"
	else
		report NEW distros "fedora: Fedora $newest is out, fedora pins $v: bump (distro.go)" "https://endoflife.date/fedora"
	fi
	eol_line distros "fedora (Fedora $v)" fedora "$v"

	newest=$(eol_json almalinux | jq -r --arg t "$today" '[.[] | select(.releaseDate <= $t)] | sort_by(.cycle | tonumber) | last | .cycle')
	v=$(dump_rows distro | awk -F'\t' '$1 ~ /^alma[0-9]+$/ { sub("alma", "", $1); print $1 }' | sort -n | tail -n 1)
	if [ "$newest" = "$v" ]; then
		report OK distros "alma: AlmaLinux $v is the newest major"
	else
		report NEW distros "alma: AlmaLinux $newest is out, newest base alma$v: rotate (alma$newest, the oldest goes)" "https://endoflife.date/almalinux"
	fi
	for name in $(dump_rows distro | awk -F'\t' '$1 ~ /^alma[0-9]+$/ { print $1 }'); do
		eol_line distros "$name" almalinux "${name#alma}"
	done

	# Moving tags against the pins of the same role, as
	# internal/plan/rotation_test.go but without docker. Debian builds
	# stable and trixie as images of their own (other digests): its
	# archive says which codename stable and oldstable are.
	local pair moving role dm dp c want
	for pair in "stable debian" "oldstable debian-oldstable"; do
		read -r moving role <<<"$pair"
		want=$(title_codename "$(distro_field "$role" 3)")
		c=$(get "https://deb.debian.org/debian/dists/$moving/Release" 2>/dev/null | sed -n 's/^Codename: //p' | head -n 1)
		if [ -z "$c" ]; then
			report FAIL distros "$role: no Codename in deb.debian.org's dists/$moving/Release" "https://deb.debian.org/debian/dists/$moving/Release"
		elif [ "$c" = "$want" ]; then
			report OK distros "$role: Debian's $moving is $c"
		else
			report NEW distros "$role: Debian's $moving is $c now, $role pins $want: rotate (distro.go)" "https://deb.debian.org/debian/dists/$moving/Release"
		fi
	done
	for pair in "docker.io/library/ubuntu:latest ubuntu" "docker.io/library/fedora:latest fedora" \
		"docker.io/library/almalinux:latest alma$v"; do
		read -r moving role <<<"$pair"
		from=$(distro_field "$role" 2)
		dm=$(reg_digest "$moving" 2>/dev/null)
		dp=$(reg_digest "$from" 2>/dev/null)
		if [ -z "$dm" ] || [ -z "$dp" ]; then
			report FAIL distros "$role: no digest for $moving or $from" "https://hub.docker.com/_/$(basename "${moving%:*}")"
		elif [ "$dm" = "$dp" ]; then
			report OK distros "$role: ${moving#docker.io/library/} is ${from#docker.io/library/}"
		else
			report CHECK distros "$role: ${moving#docker.io/library/} is no longer ${from#docker.io/library/}: a rotation may be due (or the tags are mid-push)" "VMCHAMP_ROTATION=1 go test ./internal/plan -run TestRotation"
		fi
	done

	# Every base's image still answers; the rolling ones still move.
	local d up days
	while IFS=$'\t' read -r name from _ _; do
		if ! d=$(reg_digest "$from" 2>/dev/null); then
			report FAIL distros "$name: $from does not answer on Docker Hub" "https://hub.docker.com/"
			continue
		fi
		case $from in
		*:latest | *:testing-slim | *:sid-slim | *:rawhide)
			up=$(hub_updated "$from" 2>/dev/null)
			days=$((0 - $(days_until "${up:-1970-01-01}")))
			if [ -z "$up" ] || [ "$days" -gt "$ROLLING_DAYS" ]; then
				report CHECK distros "$name: $from pulls (${d:7:12}), but was last pushed ${up:-never} ($days days ago): is it still maintained?" "https://hub.docker.com/r/$(image_split "$from"; echo "${I_NAME#library/}")"
			else
				report OK distros "$name: $from pulls (${d:7:12}), pushed $up"
			fi
			;;
		*) report OK distros "$name: $from pulls (${d:7:12})" ;;
		esac
	done < <(dump_rows distro)
}

# --- 4. URLs and keys ------------------------------------------------------

# expand URL KEY: a manifest's or a pin's URL with the variables of the
# release KEY names (debian, ubuntu, fedora, rhel, …): what dnf, apt and
# Source.Probe would put in.
expand() {
	local u=$1 key=$2 codename="" version="" major=""
	case $key in
	debian* | ubuntu*)
		local n=debian
		[[ $key == ubuntu* ]] && n=ubuntu
		codename=$(title_codename "$(distro_field "$n" 3)")
		version=$(title_version "$(distro_field "$n" 3)")
		;;
	fedora*)
		version=$(title_version "$(distro_field fedora 3)")
		;;
	rhel* | alma*)
		version=$(dump_rows distro | awk -F'\t' '$1 ~ /^alma[0-9]+$/ { sub("alma", "", $1); print $1 }' | sort -n | tail -n 1)
		;;
	esac
	major=${version%%.*}
	u=${u//\$releasever/$version}
	u=${u//\$basearch/x86_64}
	u=${u//\$codename/$codename}
	u=${u//\$version_id/$version}
	u=${u//\$major/$major}
	u=${u//\$arch_v3/x86_64_v3}
	u=${u//\$arch_v4/x86_64_v4}
	u=${u//\$arch/x86_64}
	printf '%s' "$u"
}

check_urls() {
	section "urls: repositories, keys and probes (feature manifests, distro.go)"
	load_dump || return
	local f k rname url suites key fpr seen=" " u label kf
	# The features' repositories and their keys.
	while IFS=$'\t' read -r f k rname url suites key fpr; do
		[ "$suites" = - ] && suites=""
		u=$(expand "$url" "$k")
		case $k in
		debian* | ubuntu*)
			u=${u%/}/dists/${suites:-$(title_codename "$(distro_field "${k%%-*}" 3)")}/Release
			;;
		*) u=${u%/}/repodata/repomd.xml ;;
		esac
		if [[ $seen != *" $u "* ]]; then
			seen+="$u "
			check_url urls "feature $f ($k) repo $rname" "$u"
		fi
		if [[ $seen != *" $key "* ]]; then
			seen+="$key "
			kf=$W/keys/$(printf '%s' "$key" | sha256sum | cut -c1-16).asc
			if ! probe "$key" || [ "${P_CODE:-0}" -ge 400 ]; then
				report FAIL urls "feature $f key: $key answers ${P_CODE:-nothing} $P_ERR" "curl -sIL '$key'"
			elif ! get -o "$kf" "$key"; then
				report FAIL urls "feature $f key: $key: download failed" "curl -sIL '$key'"
			else
				[ "$(host_of "$P_FINAL")" = "$(host_of "$key")" ] ||
					report CHECK urls "feature $f key: $key now ends at $(host_of "$P_FINAL")" "curl -sIL '$key'"
				check_key urls "feature $f key $key" "$kf" "$fpr"
			fi
		fi
	done < <(dump_rows repo)
	# The features' probes: 200 takes that source, 404 the next one.
	local name
	while IFS=$'\t' read -r f k url name; do
		u=$(expand "$url" "$k")
		if probe "$u" && [ "$P_CODE" -lt 400 ]; then
			report OK urls "feature $f ($k) probe: $u ($P_CODE): $name"
		elif [ "${P_CODE:-0}" = 404 ]; then
			report CHECK urls "feature $f ($k) probe: $u is 404: \"$name\" not published for this release, the next source is taken" "$u"
		else
			report FAIL urls "feature $f ($k) probe: $u answers ${P_CODE:-nothing} $P_ERR: an error, not a fallback" "$u"
		fi
	done < <(dump_rows probe)

	# The distros' repositories, as pinned in network mode filtered.
	local d from title c v
	while IFS=$'\t' read -r d from title _; do
		c=$(title_codename "$title")
		v=$(title_version "$title")
		case $d in
		debian*) check_url urls "$d" "https://deb.debian.org/debian/dists/$c/Release" ;;
		ubuntu*)
			check_url urls "$d" "https://archive.ubuntu.com/ubuntu/dists/$c/Release"
			check_url urls "$d" "https://security.ubuntu.com/ubuntu/dists/$c-security/Release"
			check_url urls "$d" "https://ports.ubuntu.com/ubuntu-ports/dists/$c/Release"
			;;
		alma*)
			v=${d#alma}
			check_url urls "$d" "https://repo.almalinux.org/almalinux/$v/BaseOS/x86_64/os/repodata/repomd.xml"
			check_url urls "$d epel" "https://dl.fedoraproject.org/pub/epel/$v/Everything/x86_64/repodata/repomd.xml"
			;;
		esac
	done < <(dump_rows distro)
	# The URLs of the pins (repoPins: Fedora's and EPEL's baseurls,
	# Arch's and CachyOS's mirrorlists), each template once, with the
	# release's values and the index file the package manager reads.
	local p r
	while IFS=$'\t' read -r d p; do
		[[ $seen == *" $p "* ]] && continue
		seen+="$p "
		u=$(expand "$p" fedora)
		u=${u//\$v/$(title_version "$(distro_field fedora 3)")}
		case $u in
		*cachyos.org*\$repo*)
			# CachyOS: $arch/$repo, the repo by the arch level.
			r=cachyos
			[[ $u == *x86_64_v3* ]] && r=cachyos-v3
			[[ $u == *x86_64_v4* ]] && r=cachyos-v4
			u=${u//\$repo/$r}
			u=${u%/}/$r.db
			;;
		*\$repo*)
			# Arch: $repo/os/$arch.
			u=${u//\$repo/core}
			u=${u%/}/core.db
			;;
		*) u=${u%/}/repodata/repomd.xml ;;
		esac
		check_url urls "$d pin" "$u"
	done < <(dump_rows pinurl)
}

# --- groups ----------------------------------------------------------------

check_groups() {
	section "groups: every host of vmchamp's name groups (shipped, built-in features) resolves and answers HTTPS"
	load_dump || return
	local h groups out rc code
	while IFS=$'\t' read -r h groups; do
		if [[ $h == \** ]]; then
			report OK groups "$h ($groups): a wildcard, not checked"
			continue
		fi
		out=$(curl -sS -I -o /dev/null -w '%{http_code}' --connect-timeout 10 --max-time 20 -A "$UA" "https://$h/" 2>"$W/tmp/curl.err")
		rc=$?
		code=${out:-000}
		case $rc in
		0) report OK groups "$h ($groups): HTTPS $code" ;;
		6) report FAIL groups "$h ($groups): does not resolve: gone? remove or replace it (internal/egress/groups.go, distro.go or the feature)" "dig $h" ;;
		*) report FAIL groups "$h ($groups): no HTTPS answer (curl $rc: $(head -c 120 "$W/tmp/curl.err" | tr '\n' ' '))" "curl -vI https://$h/" ;;
		esac
	done < <(dump_rows group | awk -F'\t' '{ g[$2] = (g[$2] ? g[$2] " " : "") $1 } END { for (h in g) print h "\t" g[h] }' | sort)

	review_line groups groups_reviewed "the shipped groups (@claude-code, @docker-hub, @ghcr, @quay, the distros', the features'): providers move hosts, check their docs"
}

# review_line CHECK KEY WHAT: OK if the review KEY is recent, else CHECK.
review_line() {
	local ck=$1 key=$2 what=$3 last days
	last=$(state_get "$key")
	if [ -z "$last" ]; then
		report CHECK "$ck" "review by hand: $what; never reviewed" "then: tools/upkeep.sh --reviewed $ck"
		return 1
	fi
	days=$((0 - $(days_until "$last")))
	if [ "$days" -gt "$REVIEW_DAYS" ]; then
		report CHECK "$ck" "review by hand: $what; last review $last ($days days ago)" "then: tools/upkeep.sh --reviewed $ck"
		return 1
	fi
	report OK "$ck" "reviewed $last: $what"
}

# --- claude-code -------------------------------------------------------------

# claude_table: the table of "Network access requirements" of Claude
# Code's network page into $W/dl/claude-net-table.md; prints its sha256.
claude_table() {
	local page=$W/dl/claude-network-config.md t=$W/dl/claude-net-table.md
	get -o "$page" "$CLAUDE_NET_URL" || return 1
	awk '/^## / { on = ($0 ~ /^## Network access requirements/) } /^### / { on = 0 } on && /^\|/' "$page" >"$t"
	[ -s "$t" ] || return 1
	sha256sum <"$t" | cut -c1-64
}

# claude_hosts: the hosts of the table's first column, sorted, one line.
claude_hosts() {
	awk -F'|' 'NR > 2 { print $2 }' "$W/dl/claude-net-table.md" | grep -oE "\`[^\`]+\`" | tr -d "\`" | sort -u | paste -sd, -
}

check_claude_code() {
	section "claude-code: Claude Code's network requirements ($CLAUDE_NET_URL)"
	local h old oldhosts hosts add rm
	if ! h=$(claude_table); then
		report FAIL claude-code "the page or its table \"Network access requirements\" is gone" "$CLAUDE_NET_URL"
		return
	fi
	hosts=$(claude_hosts)
	old=$(state_get claude_code_table_sha256)
	oldhosts=$(state_get claude_code_hosts)
	if [ -z "$old" ]; then
		report CHECK claude-code "no reviewed hash in tools/upkeep.state: compare the table with @claude-code (internal/egress/groups.go)" "$CLAUDE_NET_URL; then: tools/upkeep.sh --reviewed claude-code"
	elif [ "$old" = "$h" ]; then
		report OK claude-code "the table is as reviewed on $(state_get claude_code_reviewed)"
	else
		add=$(comm -13 <(tr , '\n' <<<"$oldhosts" | sort) <(tr , '\n' <<<"$hosts" | sort) | paste -sd' ' -)
		rm=$(comm -23 <(tr , '\n' <<<"$oldhosts" | sort) <(tr , '\n' <<<"$hosts" | sort) | paste -sd' ' -)
		report CHECK claude-code "the table changed since the review of $(state_get claude_code_reviewed) (hosts new: ${add:-none}; gone: ${rm:-none}): update claudeCodeHosts in internal/egress/groups.go if needed" "$CLAUDE_NET_URL; then: tools/upkeep.sh --reviewed claude-code"
	fi
	# What @claude-code has must still be on the page.
	load_dump || return
	local g missing=()
	while read -r g; do
		[[ ",$hosts," == *",$g,"* ]] || missing+=("$g")
	done < <(dump_rows group | awk -F'\t' '$1 == "@claude-code" { print $2 }')
	if [ ${#missing[@]} -gt 0 ]; then
		report CHECK claude-code "@claude-code has ${missing[*]}, which the page no longer lists" "$CLAUDE_NET_URL"
	else
		report OK claude-code "every host of @claude-code is on the page"
	fi
}

# --- 5. go -------------------------------------------------------------------

check_go() {
	section "go: toolchain, go.mod, modules, vulnerabilities"
	local have newest gomod tc
	have=$(go env GOVERSION)
	newest=$(get 'https://go.dev/dl/?mode=json' | jq -r '[.[] | select(.stable)][0].version')
	if [ -z "$newest" ] || [ "$newest" = null ]; then
		report FAIL go "go.dev/dl gave no newest release" "https://go.dev/dl/"
	elif [ "$have" = "$newest" ]; then
		report OK go "go here is $have, the newest"
	else
		report NEW go "$newest is out, go here is $have: mise upgrade go (or your installer)" "https://go.dev/doc/devel/release"
	fi
	gomod=$(cd "$repo" && go mod edit -json | jq -r '.Go')
	tc=$(cd "$repo" && go mod edit -json | jq -r '.Toolchain // empty')
	if [ -n "$tc" ] && [ -n "$newest" ] && [ "$tc" != "$newest" ]; then
		report NEW go "go.mod: toolchain $tc, $newest is out: go get toolchain@${newest#go}" "go.mod"
	else
		report OK go "go.mod: toolchain ${tc:-none}"
	fi
	# The go directive is the oldest Go that builds vmchamp: one Go still
	# supported (the two newest minor releases).
	local supported
	supported=$(eol_json go | jq -r '[.[] | select(.eol == false)] | map(.cycle) | join(" ")')
	if [[ " $supported " == *" $(cut -d. -f1,2 <<<"$gomod") "* ]]; then
		report OK go "go.mod: go $gomod, a supported release ($supported)"
	else
		report CHECK go "go.mod: go $gomod is no supported release any more (supported: $supported): raise it" "https://endoflife.date/go"
	fi

	# Modules: those in go.mod; the direct ones each, the indirect ones as
	# a count.
	local listed upd direct=0 indirect=0 path cur next ind ilist=()
	listed=$(cd "$repo" && go mod edit -json | jq -r '.Require[].Path')
	if ! upd=$(cd "$repo" && go list -m -u -f '{{if .Update}}{{.Path}} {{.Version}} {{.Update.Version}} {{.Indirect}}{{end}}' all 2>"$W/tmp/golist.err"); then
		report FAIL go "go list -m -u all failed: $(head -c 200 "$W/tmp/golist.err")" "go list -m -u all"
	else
		while read -r path cur next ind; do
			[ -n "$path" ] || continue
			grep -qxF "$path" <<<"$listed" || continue
			if [ "$ind" = false ]; then
				direct=$((direct + 1))
				report NEW go "module $path $cur -> $next" "go get $path@$next && go mod tidy"
			else
				indirect=$((indirect + 1))
				ilist+=("$path $cur -> $next")
			fi
		done <<<"$upd"
		if [ "$indirect" -gt 0 ]; then
			report NEW go "$indirect indirect module(s) in go.mod have updates (they follow the direct ones)" "go list -m -u all | grep '\\['"
			local i
			for i in "${ilist[@]}"; do detail "$i"; done
		fi
		[ "$direct" -eq 0 ] && report OK go "every direct module is current"
	fi

	if command -v govulncheck >/dev/null; then
		local vo rc
		vo=$(cd "$repo" && govulncheck ./... 2>&1)
		rc=$?
		case $rc in
		0) report OK go "govulncheck ./...: no vulnerabilities reach vmchamp" ;;
		3)
			report FAIL go "govulncheck ./...: $(grep -c '^Vulnerability #' <<<"$vo") vulnerability(ies) reach vmchamp" "govulncheck ./..."
			while read -r line; do force=1 detail "$line"; done < <(grep -E '^Vulnerability #|Found in:|Fixed in:' <<<"$vo" | head -n 30)
			;;
		*)
			# Source mode can fail on a Go newer than govulncheck knows
			# ("internal error: package ... without types"): scan the
			# built binaries (linux and darwin) instead.
			local b bo brc=0 bins=()
			for b in linux/amd64 darwin/arm64; do
				bo=$W/govulncheck/vmchamp-${b/\//-}
				mkdir -p "$W/govulncheck"
				(cd "$repo" && GOOS=${b%/*} GOARCH=${b#*/} go build -o "$bo" ./cmd/vmchamp) || { brc=1; break; }
				bins+=("$bo")
			done
			if [ "$brc" -eq 0 ]; then
				vo=$(for b in "${bins[@]}"; do govulncheck -mode binary "$b" 2>&1 || exit $?; done)
				brc=$?
			fi
			case $brc in
			0) report OK go "govulncheck: no vulnerabilities in the linux and darwin binaries (source mode failed: $rc)" ;;
			3)
				report FAIL go "govulncheck -mode binary: $(grep -c '^Vulnerability #' <<<"$vo") vulnerability(ies) in vmchamp" "govulncheck -mode binary"
				while read -r line; do force=1 detail "$line"; done < <(grep -E '^Vulnerability #|Found in:|Fixed in:' <<<"$vo" | head -n 30)
				;;
			*) report FAIL go "govulncheck ./... failed ($rc), binary mode too ($brc): $(tail -n 1 <<<"$vo")" "govulncheck ./..." ;;
			esac
			;;
		esac
	else
		report CHECK go "govulncheck is not installed" "go install golang.org/x/vuln/cmd/govulncheck@latest"
	fi
}

# --- 5b. release ------------------------------------------------------------
# The pins of tools/release/Dockerfile outside the bundle: Go, nfpm, the
# Debian and Arch images, the Dockerfile frontend. A newer version is
# NEW once AGE_DAYS old; before, OK with the day it may be taken.

# newer_pin CHECK LABEL PINNED NEWEST DATE HOW [WHERE]: NEWEST released on
# DATE (YYYY-MM-DD) against PINNED.
newer_pin() {
	local ck=$1 label=$2 pinned=$3 newest=$4 date=$5 how=$6 where=${7:-} age
	if [ -z "$newest" ] || [ "$newest" = null ]; then
		report FAIL "$ck" "$label: no newest version found" "$where"
	elif [ "$newest" = "$pinned" ] || [ "$(printf '%s\n%s\n' "$newest" "$pinned" | sort -V | tail -n 1)" = "$pinned" ]; then
		report OK "$ck" "$label: $pinned is the newest"
	else
		age=$((-$(days_until "$date")))
		if [ "$age" -ge "$AGE_DAYS" ]; then
			report NEW "$ck" "$label: $newest is out ($age days old), pinned $pinned: $how" "$where"
		else
			report OK "$ck" "$label: $newest is out but $age day(s) old, pinned $pinned: not before $(date -d "$date + $AGE_DAYS days" +%F) (a security fix: after 1 day, by hand)" "$where"
		fi
	fi
}

# hub_newest REPO REGEX PREFIX: the newest tag of Docker Hub's REPO (library/
# debian) that matches REGEX, as "TAG DATE".
hub_newest() {
	local prefix=$3
	get "$HUB_API/v2/repositories/$1/tags?name=$prefix&page_size=100" |
		jq -r '.results[] | "\(.name) \(.last_updated)"' | grep -E "^$2 " | sort -V | tail -n 1 |
		awk '{ print $1, substr($2, 1, 10) }'
}

check_release() {
	section "release: the pins of tools/release/Dockerfile (Go, nfpm, images, frontend)"
	local gv gsum tc js have newest date hist
	gv=$(pin GO_VERSION)
	gsum=$(pin GO_SHA256)
	tc=$(cd "$repo" && go mod edit -json | jq -r '.Toolchain // empty')
	if [ "go$gv" != "$tc" ]; then
		report FAIL release "Go: GO_VERSION $gv, go.mod's toolchain ${tc:-none}: the same, or release.sh refuses" "tools/release/Dockerfile"
	fi
	if js=$(get "$GO_JSON_URL"); then
		have=$(jq -r --arg f "go$gv.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256' <<<"$js" | head -n 1)
		if [ "$have" = "$gsum" ]; then
			report OK release "Go $gv: GO_SHA256 is go.dev's"
		else
			report FAIL release "Go $gv: GO_SHA256 ${gsum:0:12}…, go.dev says ${have:-nothing}" "$GO_JSON_URL"
		fi
		newest=$(jq -r '[.[] | select(.stable)][0].version' <<<"$js")
		hist=$(get "$GO_HISTORY_URL" | tr -s ' \t\n' ' ')
		date=$(grep -oE "id=\"$newest\"> ?$newest ?\(released [0-9-]+\)" <<<"$hist" | grep -oE '[0-9]{4}-[0-9]{2}-[0-9]{2}' | head -n 1)
		[ -n "$date" ] || date=$today
		newer_pin release "Go" "$gv" "${newest#go}" "$date" \
			"go get toolchain@${newest#go}, GO_VERSION and GO_SHA256 (linux-amd64 of $GO_JSON_URL) in tools/release/Dockerfile" "$GO_HISTORY_URL"
	else
		report FAIL release "Go: $GO_JSON_URL failed" "$GO_JSON_URL"
	fi

	local nv nsum rel sums
	nv=$(pin NFPM_VERSION)
	nsum=$(pin NFPM_SHA256)
	if sums=$(get "$GITHUB_DL/goreleaser/nfpm/releases/download/v$nv/checksums.txt"); then
		if grep -qx "$nsum  nfpm_${nv}_Linux_x86_64.tar.gz" <<<"$sums"; then
			report OK release "nfpm $nv: NFPM_SHA256 is its checksums.txt's"
		else
			report FAIL release "nfpm $nv: NFPM_SHA256 ${nsum:0:12}… is not in its checksums.txt" "$GITHUB_DL/goreleaser/nfpm/releases/tag/v$nv"
		fi
	else
		report FAIL release "nfpm $nv: no checksums.txt" "$GITHUB_DL/goreleaser/nfpm/releases/tag/v$nv"
	fi
	if rel=$(get "$GITHUB_API/repos/goreleaser/nfpm/releases/latest"); then
		newer_pin release "nfpm" "$nv" "$(jq -r '.tag_name' <<<"$rel" | sed 's/^v//')" "$(jq -r '.published_at' <<<"$rel" | cut -c1-10)" \
			"NFPM_VERSION and NFPM_SHA256 (its checksums.txt, and GitHub's asset digest) in tools/release/Dockerfile" "https://github.com/goreleaser/nfpm/releases"
	else
		report FAIL release "nfpm: the GitHub API failed" "$GITHUB_API/repos/goreleaser/nfpm/releases/latest"
	fi

	# Images by dated tag and digest.
	local ref tag n
	for n in DEBIAN ARCH; do
		ref=$(pin "$n")
		tag=${ref%@*}
		tag=${tag#*:}
		local repo_ re prefix name
		case $n in
		DEBIAN) name=debian repo_=library/debian re="${tag%%-*}-[0-9]{8}-slim" prefix="${tag%%-*}-" ;;
		ARCH) name=archlinux repo_=library/archlinux re='base-[0-9]{8}\.0\.[0-9]+' prefix=base- ;;
		esac
		check_pinned_image "$name" "$ref" release
		local nt
		if nt=$(hub_newest "$repo_" "$re" "$prefix") && [ -n "$nt" ]; then
			newer_pin release "$name" "$tag" "${nt% *}" "${nt#* }" "ARG $n (tag and digest) in tools/release/Dockerfile" "https://hub.docker.com/_/$name/tags"
		else
			report FAIL release "$name: no tag like $re on Docker Hub" "https://hub.docker.com/_/$name/tags"
		fi
	done

	# The frontend: # syntax=docker/dockerfile:X@sha256:…, released as
	# moby/buildkit's dockerfile/X.
	local syn sv rels
	syn=$(sed -n '1s/^# syntax=//p' "$release_df")
	sv=${syn%@*}
	sv=${sv#*:}
	if [ -z "$syn" ] || [[ $syn != *@sha256:* ]]; then
		report FAIL release "the first line of tools/release/Dockerfile is no # syntax=docker/dockerfile:X@sha256:… pin" "$release_df"
	else
		check_pinned_image docker/dockerfile "$syn" release
		if rels=$(get "$GITHUB_API/repos/moby/buildkit/releases?per_page=100"); then
			nt=$(jq -r '.[] | select(.prerelease | not) | select(.tag_name | test("^dockerfile/[0-9]+\\.[0-9]+\\.[0-9]+$")) | "\(.tag_name | sub("dockerfile/"; "")) \(.published_at[0:10])"' <<<"$rels" | sort -V | tail -n 1)
			newer_pin release "docker/dockerfile" "$sv" "${nt% *}" "${nt#* }" "the # syntax= line (tag and digest) of tools/release/Dockerfile" "https://github.com/moby/buildkit/releases"
		else
			report FAIL release "docker/dockerfile: the GitHub API failed" "$GITHUB_API/repos/moby/buildkit/releases"
		fi
	fi
}

# --- 5c. nix ----------------------------------------------------------------

# The feature nix pins Nix's tarball (V= and a sha256 per arch in its
# script). The tarballs have no signature: the sums in the repo are the
# anchor, so they are checked against both of nixos.org's (the .sha256
# file and the release's install script) and a newer Nix is only reported.
check_nix() {
	section "nix: the Nix tarball and nixpkgs pinned by the feature nix"
	local f=$repo/internal/guest/features/nix.toml v arch sum have inst latest lm date np npsum list cut
	v=$(sed -n 's/^V=//p' "$f" | head -n 1)
	if [ -z "$v" ]; then
		report FAIL nix "no V= in the feature's script" "$f"
		return
	fi
	inst=$(get "$NIX_RELEASES/nix-$v/install") || inst=""
	[ -n "$inst" ] || report FAIL nix "Nix $v: no install script" "$NIX_RELEASES/nix-$v/install"
	for arch in x86_64 aarch64; do
		sum=$(sed -nE "s/^ *$arch\) .*sum=([0-9a-f]{64}).*/\1/p" "$f" | head -n 1)
		if [ -z "$sum" ]; then
			report FAIL nix "Nix $v $arch: no sum= in the feature's script" "$f"
			continue
		fi
		have=$(get "$NIX_RELEASES/nix-$v/nix-$v-$arch-linux.tar.xz.sha256" | tr -d ' \n') || have=""
		if [ "$have" != "$sum" ]; then
			report FAIL nix "Nix $v $arch: the pinned sum ${sum:0:12}…, the .sha256 file says ${have:-nothing}" "$NIX_RELEASES/nix-$v/"
		elif [ -n "$inst" ] && ! grep -qE "^ *hash=$sum\$" <<<"$inst"; then
			report FAIL nix "Nix $v $arch: the pinned sum ${sum:0:12}… is not in the release's install script" "$NIX_RELEASES/nix-$v/install"
		else
			report OK nix "Nix $v $arch: the sum is the release's (.sha256 and install script)"
		fi
	done
	# The newest: the version nixos.org's installer installs; its date: when
	# its install script was put up.
	latest=$(get "$NIX_INSTALL_URL" | grep -oE 'nix-[0-9]+\.[0-9]+\.[0-9]+-x86_64-linux' | head -n 1 | sed -E 's/^nix-//; s/-x86_64-linux$//')
	date=""
	if [ -n "$latest" ]; then
		lm=$(curl -sSI -L --connect-timeout 10 --max-time 40 -A "$UA" "$NIX_RELEASES/nix-$latest/install" | tr -d '\r' | sed -n 's/^[Ll]ast-[Mm]odified: //p' | tail -n 1)
		[ -z "$lm" ] || date=$(date -u -d "$lm" +%F 2>/dev/null)
	fi
	[ -n "$date" ] || date=$today
	newer_pin nix "Nix" "$v" "$latest" "$date" \
		"V= and both sum= (the .sha256 files under $NIX_RELEASES/nix-$latest/, the same as in its install script) in internal/guest/features/nix.toml; a live run of the feature" \
		"https://nix.dev/manual/nix/latest/release-notes/"

	# nixpkgs (devbox's): a release of the channel nixpkgs-unstable, NP=
	# its name, NPSUM= its nixexprs.tar.xz's sha256. Newer: the newest
	# release after it that is AGE_DAYS old (releases.nixos.org's listing).
	np=$(sed -n 's/^NP=//p' "$f" | head -n 1)
	npsum=$(sed -n 's/^NPSUM=//p' "$f" | head -n 1)
	if [ -z "$np" ] || [ -z "$npsum" ]; then
		report FAIL nix "no NP= or NPSUM= (nixpkgs) in the feature's script" "$f"
		return
	fi
	have=$(get "$NIXPKGS_RELEASES/$np/nixexprs.tar.xz.sha256" | awk '{ print $1; exit }') || have=""
	if [ "$have" = "$npsum" ]; then
		report OK nix "nixpkgs $np: the sum is the release's (nixexprs.tar.xz.sha256)"
	else
		report FAIL nix "nixpkgs $np: the pinned sum ${npsum:0:12}…, the release says ${have:-nothing}" "$NIXPKGS_RELEASES/$np/"
	fi
	if ! list=$(get "${NIXPKGS_LIST}?delimiter=/&prefix=nixpkgs/nixpkgs-&marker=nixpkgs/$np"); then
		report FAIL nix "nixpkgs: the list of releases failed" "$NIXPKGS_LIST"
		return
	fi
	cut=$(date -u -d "$today - $AGE_DAYS days" +%F)
	latest=$(grep -oE '<Key>nixpkgs/nixpkgs-[0-9.]+pre[0-9]+\.[0-9a-f]+</Key><LastModified>[0-9-]{10}' <<<"$list" |
		sed -E 's|<Key>nixpkgs/||; s|</Key><LastModified>| |' | awk -v cut="$cut" '$2 <= cut' | sort -k 2,2 | tail -n 1)
	if [ -z "$latest" ] || [ "${latest% *}" = "$np" ]; then
		report OK nix "nixpkgs: $np is the newest release at least $AGE_DAYS days old"
	else
		report NEW nix "nixpkgs: ${latest% *} is out ($((-$(days_until "${latest#* }"))) days old), pinned $np: NP= and NPSUM= (its nixexprs.tar.xz.sha256 under $NIXPKGS_RELEASES/${latest% *}/) in internal/guest/features/nix.toml; a live run of the feature" \
			"https://status.nixos.org/"
	fi
}

# --- 6. shared hosts -------------------------------------------------------

check_shared() {
	section "shared: the shared-hosts list (internal/egress/analyze.go, sharedHosts)"
	load_dump || return
	local due=0
	review_line shared shared_reviewed "is the list complete? (new file hosts, CDNs, buckets anyone can use)" || due=1
	local pat what
	while IFS=$'\t' read -r pat what; do
		force=$due detail "$(printf '%-38s %s' "$pat" "$what")"
	done < <(dump_rows shared)
}

# --- 7. live ---------------------------------------------------------------

check_live() {
	section "live: the opt-in e2e group verification (starts machines)"
	local f t log=$W/live.log
	f=$(grep -l VMCHAMP_LIVE_GROUPS "$repo"/e2e/*.go 2>/dev/null | head -n 1)
	if [ -z "$f" ]; then
		report CHECK live "not in this tree yet (VMCHAMP_LIVE_GROUPS in e2e/): skipped; once there: VMCHAMP_LIVE_GROUPS=1 go test -tags e2e -count=1 -timeout 60m -run <its test> ./e2e/" "docs/dev/testing.md"
		return
	fi
	t=$(awk '/^func Test/ { match($0, /Test[A-Za-z0-9_]+/); t = substr($0, RSTART, RLENGTH) } /VMCHAMP_LIVE_GROUPS/ && t != "" { print t; exit }' "$f")
	if (cd "$repo" && VMCHAMP_LIVE_GROUPS=1 go test -tags e2e -count=1 -timeout 60m -run "^${t:-.}\$" ./e2e/ </dev/null) >"$log" 2>&1; then
		report OK live "VMCHAMP_LIVE_GROUPS=1 ${t:-e2e}: passed" "$log"
	else
		report FAIL live "VMCHAMP_LIVE_GROUPS=1 ${t:-e2e}: failed" "$log"
	fi
}

# --- main ------------------------------------------------------------------

if [ -n "$reviewed" ]; then
	case $reviewed in
	shared) state_set shared_reviewed "$today" ;;
	groups) state_set groups_reviewed "$today" ;;
	advisories) review_advisories ;;
	upstream)
		for c in virglrenderer libvncclient; do
			h=$(upstream_commits "$c" | awk 'NR == 1 { print $1 }')
			[ -n "$h" ] || { echo "upkeep: no list of $c's commits" >&2; exit 1; }
			state_set "${c}_commit" "$h"
		done
		;;
	claude-code)
		h=$(claude_table) || { echo "upkeep: cannot read the table of $CLAUDE_NET_URL" >&2; exit 1; }
		state_set claude_code_table_sha256 "$h"
		state_set claude_code_hosts "$(claude_hosts)"
		state_set claude_code_reviewed "$today"
		;;
	*) echo "upkeep: --reviewed shared, groups, claude-code, advisories or upstream" >&2; exit 2 ;;
	esac
	echo "upkeep: recorded the review of $reviewed ($today) in tools/upkeep.state"
	exit 0
fi

[ "$quiet" = 1 ] || echo "upkeep $today (work dir $W)"
want bundle && check_bundle
want viewer && check_viewer
want advisories && check_advisories
want patches && check_patches
want distros && check_distros
want urls && check_urls
want groups && check_groups
want claude-code && check_claude_code
want go && check_go
want release && check_release
want nix && check_nix
want shared && check_shared
want live && check_live

echo
echo "== summary: $n_ok OK, $n_new NEW, $n_check CHECK, $n_fail FAIL"
if [ "$quiet" = 0 ] && [ ${#notok[@]} -gt 0 ]; then
	printf '%s\n' "${notok[@]}"
fi
[ $((n_new + n_check + n_fail)) -eq 0 ]
