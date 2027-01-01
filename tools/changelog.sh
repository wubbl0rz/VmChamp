#!/bin/bash
# CHANGELOG.md's sections (and RELEASE-NOTES.md's, CHANGELOG=RELEASE-NOTES.md), for tools/release.sh:
#
#   tools/changelog.sh count            the entries ("- " lines and numbered
#                                       table rows) under "## Unreleased"
#   tools/changelog.sh notes VERSION    the section's text (VERSION v1.2.3,
#                                       or Unreleased), as release notes
#   tools/changelog.sh release VERSION [DATE]
#                                       "## Unreleased" becomes
#                                       "## VERSION — DATE" (today), under a
#                                       new empty "## Unreleased"
#
# A section runs from its "## " heading to the next "## " heading.
# CHANGELOG (environment) names another file, for the tests.
set -eu
cd "$(dirname "$0")/.."
file=${CHANGELOG:-CHANGELOG.md}

die() {
	printf 'error: %s\n' "$1" >&2
	exit 1
}

[ -f "$file" ] || die "no $file"

# section NAME: the lines between "## NAME" (alone, or followed by " — …")
# and the next "## ", the blank lines at both ends left out.
section() {
	awk -v name="$1" '
		/^## / {
			if (on) exit
			h = substr($0, 4)
			if (h == name || index(h, name " — ") == 1) { on = 1; next }
		}
		on { lines[++n] = $0 }
		END {
			if (!on) exit 3
			s = 1; while (s <= n && lines[s] ~ /^[ \t]*$/) s++
			e = n; while (e >= s && lines[e] ~ /^[ \t]*$/) e--
			for (i = s; i <= e; i++) print lines[i]
		}' "$file"
}

case ${1:-} in
count)
	text=$(section Unreleased) || die "$file has no \"## Unreleased\""
	printf '%s\n' "$text" | grep -c -E '^([[:space:]]*- |\| *[0-9]+ \|)' || true
	;;
notes)
	[ $# -eq 2 ] || die "usage: tools/changelog.sh notes VERSION"
	text=$(section "$2") || die "$file has no section $2"
	[ -n "$text" ] || die "$file's section $2 is empty"
	printf '%s\n' "$text"
	;;
release)
	[ $# -ge 2 ] && [ $# -le 3 ] || die "usage: tools/changelog.sh release VERSION [DATE]"
	version=$2
	date=${3:-$(date +%F)}
	section "$version" >/dev/null 2>&1 && die "$file has a section $version already"
	n=$("$0" count)
	[ "$n" -gt 0 ] || die "$file's \"## Unreleased\" has no entries"
	tmp=$(mktemp "$file.XXXXXX")
	awk -v head="## $version — $date" '
		!done && $0 == "## Unreleased" { print; print ""; print head; done = 1; next }
		{ print }' "$file" >"$tmp"
	mv "$tmp" "$file"
	;;
*)
	die "usage: tools/changelog.sh count | notes VERSION | release VERSION [DATE]"
	;;
esac
