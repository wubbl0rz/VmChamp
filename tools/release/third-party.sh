#!/bin/sh
# The licence texts of a Linux bundle (tools/release/Dockerfile): its
# THIRD-PARTY.txt, as tools/vmassets-darwin/build.sh writes the macOS
# bundle's. Each build stage writes the part of what it links, from the
# sources and packages it builds from; the pack stages join them and check
# the result; the release's build stages check the bundles they embed.
#
#   third-party.sh section NAME SPDX FILE...      each file's text under a heading
#   third-party.sh comment NAME SPDX FILE...      the copyright comment of source files
#   third-party.sh xmlcopyright NAME SPDX FILE... the <copyright> of protocol XML files
#   third-party.sh alpine DIR ORIGIN:PACKAGE...   the texts in DIR/ORIGIN
#                                                 (tools/qemu-static/licences) of
#                                                 installed Alpine packages
#   third-party.sh note NAME SPDX TEXT            a heading with a note, no file
#   third-party.sh crates WHAT TARGET ROOT [PKG]  every crate cargo links into PKG (in
#                                                 the project's folder, after the build)
#   third-party.sh rust                           the Rust standard library's
#   third-party.sh check FILE NAME...             FILE has a text for each NAME
#   third-party.sh check-bundle BUNDLE.tar.xz     the bundle's THIRD-PARTY.txt has a
#                                                 text for each of its parts
#
# Headings are "==== NAME[ more]: FILE, SPDX"; check looks for "==== NAME"
# followed by a space or a colon, and text after it.
set -eu
die() {
	echo "third-party.sh: $*" >&2
	exit 1
}
head1() { # NAME FILE SPDX
	printf '\n==== %s: %s, %s\n\n' "$1" "$2" "$3"
}

section() {
	name=$1 spdx=$2
	shift 2
	[ $# -gt 0 ] || die "$name: no licence file"
	for f; do
		[ -s "$f" ] || die "$name: no licence text $f"
		head1 "$name" "${f##*/}" "$spdx"
		cat "$f"
	done
}

comment() {
	name=$1 spdx=$2
	shift 2
	for f; do
		[ -s "$f" ] || die "$name: no $f"
		t=$(awk '/\/\*/ { b = ""; on = 1 } on { b = b $0 "\n" } on && /\*\// { on = 0; if (b ~ /Copyright/) { printf "%s", b; exit } }' "$f")
		[ -n "$t" ] || die "$name: no copyright comment in $f"
		head1 "$name" "${f##*/} (its licence comment)" "$spdx"
		printf '%s\n' "$t"
	done
}

note() {
	[ -n "$3" ] || die "$1: empty note"
	head1 "$1" "note" "$2"
	printf '%s\n' "$3"
}

xmlcopyright() {
	name=$1 spdx=$2
	shift 2
	for f; do
		[ -s "$f" ] || die "$name: no $f"
		t=$(sed -n '/<copyright>/,/<\/copyright>/p' "$f" | sed 's/.*<copyright>//; s/<\/copyright>.*//')
		[ -n "$(printf '%s' "$t" | tr -d ' \n')" ] || continue
		head1 "$name" "${f##*/} (its <copyright>)" "$spdx"
		printf '%s\n' "$t"
	done
}

alpine() {
	dir=$1
	shift
	[ -f "$dir/SOURCES" ] || die "no $dir/SOURCES"
	for spec; do
		origin=${spec%%:*} pkg=${spec#*:}
		have=$(apk info -v 2>/dev/null | sed -n "s/^$pkg-\([0-9].*\)-r[0-9]*\$/\1/p")
		[ -n "$have" ] || die "$pkg is not installed"
		want=$(awk -v o="$origin" '$1 == o { print $2 }' "$dir/SOURCES")
		spdx=$(awk -v o="$origin" '$1 == o { print $3 }' "$dir/SOURCES")
		[ "$have" = "$want" ] || die "$origin $have is linked, but $dir has the licence of ${want:-no version}: run tools/qemu-static/licences.sh, commit tools/qemu-static/licences"
		section "$origin $have (Alpine's $pkg)" "$spdx" "$dir/$origin"/*
	done
}

licence_files() { # DIR: its licence and notice files
	(cd "$1" && ls | grep -iE '^(licen[cs]e|copying|notice|unlicense|copyright)' | LC_ALL=C sort) || true
}

crates() {
	what=$1 target=$2 root=$3 pkg=${4:-}
	cargo tree --locked --offline -e normal --target "$target" ${pkg:+-p "$pkg"} --prefix none --no-dedupe -f '{p}|{l}' >/tmp/crates.txt ||
		die "$what: cargo tree failed"
	sed 's/ (proc-macro)//' /tmp/crates.txt | LC_ALL=C sort -u | while IFS='|' read -r p spdx; do
		set -- $p
		crate=$1 ver=$2
		case $p in
		*"(/"*) # a path crate of the project: its folder, else the project's
			dir=$(echo "$p" | sed 's/.*(\(\/[^)]*\)).*/\1/')
			[ -n "$(licence_files "$dir")" ] || dir=$root ;;
		*"(git+"* | *"(http"*) die "$what: $crate is a git crate: no rule for its licence files" ;;
		*) dir=$(ls -d "${CARGO_HOME:-$HOME/.cargo}"/registry/src/*/"$crate-${ver#v}" 2>/dev/null | head -1) ;;
		esac
		[ -n "$dir" ] && [ -d "$dir" ] || die "$what: no source of $crate $ver"
		files=$(licence_files "$dir")
		if [ -z "$files" ]; then
			# No text to ship: used under Apache-2.0 or MIT where its
			# Cargo.toml allows it (the Rust standard library's texts).
			case $spdx in
			*Apache-2.0*) use=Apache-2.0 ;;
			*MIT*) use=MIT ;;
			*) die "$what: $crate $ver has no licence file and names $spdx: no rule" ;;
			esac
			head1 "$crate $ver (crate, in $what)" "no licence file in the crate" "$spdx"
			echo "The crate ships no licence text; its Cargo.toml names $spdx. It is used"
			echo "under $use, whose text is under \"Rust standard library\" ($use.txt)."
			continue
		fi
		for f in $files; do
			[ -f "$dir/$f" ] || continue
			head1 "$crate $ver (crate, in $what)" "$f" "${spdx:-see the text}"
			cat "$dir/$f"
		done
	done
}

rust() {
	d=$(rustc --print sysroot)/share/doc/rust/licenses
	[ -d "$d" ] || die "no $d"
	v=$(rustc --version | cut -d' ' -f2)
	for f in $(cd "$d" && ls | LC_ALL=C sort); do
		head1 "Rust standard library $v" "$f" "${f%.txt}"
		cat "$d/$f"
	done
}

check() {
	file=$1
	shift
	[ -s "$file" ] || die "no $file"
	for name; do
		awk -v n="$name" '
			index($0, "==== " n) == 1 { c = substr($0, length("==== " n) + 1, 1); if (c == " " || c == ":") { on = 1; next } }
			on && /^==== / { on = 0 }
			on && NF { found = 1; exit }
			END { exit !found }' "$file" || die "${label:-$file}: no licence text of $name"
	done
}

check_bundle() {
	b=$1
	t=$(mktemp -d)
	trap 'rm -rf "$t"' EXIT
	tar -xJf "$b" -C "$t" VERSIONS 2>/dev/null || die "$b: no VERSIONS"
	tar -xJf "$b" -C "$t" THIRD-PARTY.txt 2>/dev/null || die "$b: no THIRD-PARTY.txt (rebuild the bundle)"
	v=$t/VERSIONS
	if grep -q '^qemu .* tcg' "$v"; then
		names="QEMU GLib musl pcre2 zlib libffi pixman libseccomp libusb" # the arm64 emulator
	elif grep -q '^qemu ' "$v"; then
		names="QEMU GLib musl pcre2 zlib libffi pixman libseccomp libusb libcap-ng virtiofsd vhost-device-vsock"
		grep -q '^virglrenderer ' "$v" && names="$names SeaBIOS virglrenderer libdrm libepoxy"
		names="$names Rust"
	elif grep -q '^libkrun ' "$v"; then
		names="libusb SDL3 LibVNCServer libkrun Rust Go"
	elif grep -q '^sdl3 ' "$v"; then
		names="SDL3 GLib LibVNCServer libffi PCRE2 zlib libwayland keycodemapdb"
	else
		die "$b: which bundle is this?"
	fi
	label="${b##*/}: THIRD-PARTY.txt"
	check "$t/THIRD-PARTY.txt" $names
	echo "third-party.sh: ${b##*/}: THIRD-PARTY.txt has $names"
}

[ $# -ge 1 ] || die "usage: see the head of $0"
cmd=$1
shift
case $cmd in
section | comment | note | xmlcopyright | alpine | crates | check) "$cmd" "$@" ;;
rust) rust ;;
check-bundle) check_bundle "$@" ;;
*) die "unknown command $cmd" ;;
esac
