# shellcheck shell=sh
# Sourced by tools/repo.sh and tools/pages-check.sh: what both must
# agree on. The site holds deb/, rpm/ and vmchamp.asc, nothing else; the
# install steps are in the README (install_steps writes them, the
# install test runs them, a test compares them with the README).

# Where the site is served.
default_url=https://wubbl0rz.github.io/VmChamp
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
# pkgs <version>: the package file names of that release.
pkgs() { echo "vmchamp_$1_amd64.deb vmchamp-$1-1.x86_64.rpm"; }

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

# install_steps apt|dnf <url>: the install steps for the site at url,
# as the README shows them (url https://wubbl0rz.github.io/VmChamp).
install_steps() {
	case $1 in
	apt)
		cat <<STEPS
sudo apt update && sudo apt install ca-certificates curl
sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSLo /etc/apt/keyrings/vmchamp.asc $2/vmchamp.asc
sudo tee /etc/apt/sources.list.d/vmchamp.sources >/dev/null <<'EOF'
Types: deb
URIs: $2/deb/
Suites: ./
Signed-By: /etc/apt/keyrings/vmchamp.asc
EOF
sudo apt update && sudo apt install vmchamp
STEPS
		;;
	dnf)
		cat <<STEPS
sudo tee /etc/yum.repos.d/vmchamp.repo >/dev/null <<'EOF'
[vmchamp]
name=vmchamp
baseurl=$2/rpm/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=$2/vmchamp.asc
EOF
sudo dnf install vmchamp
STEPS
		;;
	*) return 1 ;;
	esac
}
