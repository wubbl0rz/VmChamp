# shellcheck shell=sh
# Sourced by tools/repo.sh and tools/pages-check.sh: what both must
# agree on. repo.sh writes the site's plain files with site_files; the
# Pages workflow's check (pages-check.sh, from the tag's checkout)
# writes them again and wants them byte for byte in the site.

# Where the site is served.
default_url=https://wubbl0rz.github.io/VmChamp
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
# pkgs <version>: the package file names of that release.
pkgs() { echo "vmchamp_$1_amd64.deb vmchamp-$1-1.x86_64.rpm"; }
# esc: text for HTML.
esc() { sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g'; }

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

# site_files <dir> <url> <repo key fingerprint> <versions, newest first>:
# vmchamp.sources, vmchamp.repo and index.html into dir.
site_files() {
	sf_d=$1 sf_url=$2 sf_fpr=$3 sf_vs=$4
	cat >"$sf_d/vmchamp.sources" <<EOF
Types: deb
URIs: $sf_url/deb/
Suites: ./
Signed-By: /etc/apt/keyrings/vmchamp.asc
EOF
	cat >"$sf_d/vmchamp.repo" <<EOF
[vmchamp]
name=vmchamp
baseurl=$sf_url/rpm/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=$sf_url/vmchamp.asc
EOF
	sf_fprspaced=$(echo "$sf_fpr" | sed 's/..../& /g; s/ $//')
	sf_newest=$(echo "$sf_vs" | awk '{ print $1 }')
	sf_rows=
	for sf_v in $sf_vs; do
		set -- $(pkgs "$sf_v")
		sf_rows="$sf_rows      <li>$sf_v: <a href=\"deb/$1\">$1</a> · <a href=\"rpm/$2\">$2</a> · <a href=\"https://github.com/wubbl0rz/VmChamp/releases/tag/v$sf_v\">release</a></li>
"
	done
	# The install steps: index.html shows them; the install test runs them.
	sf_apt=$(esc <<EOF
sudo apt update && sudo apt install ca-certificates curl
sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSLo /etc/apt/keyrings/vmchamp.asc $sf_url/vmchamp.asc
sudo curl -fsSLo /etc/apt/sources.list.d/vmchamp.sources $sf_url/vmchamp.sources
sudo apt update && sudo apt install vmchamp
EOF
	)
	sf_dnf=$(esc <<EOF
sudo curl -fsSLo /etc/yum.repos.d/vmchamp.repo $sf_url/vmchamp.repo
sudo dnf install vmchamp
EOF
	)
	cat >"$sf_d/index.html" <<EOF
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
  <p class="lead">apt and dnf repositories of <a href="https://github.com/wubbl0rz/VmChamp">vmchamp</a>, for x86-64. Newest: $sf_newest.</p>

  <h2>Debian, Ubuntu (apt)</h2>
  <p>Debian 12 and newer, Ubuntu 24.04 and newer:</p>
<pre id="apt"><code>$sf_apt</code></pre>
  <p>Updates come with <code>sudo apt update &amp;&amp; sudo apt upgrade</code>.</p>

  <h2>Fedora, RHEL, AlmaLinux, Rocky Linux (dnf)</h2>
  <p>Fedora, and RHEL and its rebuilds 9 and newer:</p>
<pre id="dnf"><code>$sf_dnf</code></pre>
  <p>dnf asks once to import the key: its fingerprint must be the one below. Updates come with <code>sudo dnf upgrade --refresh</code>.</p>

  <h2>The key</h2>
  <p>Both repositories are signed with this OpenPGP key (<a href="vmchamp.asc">vmchamp.asc</a>), used for nothing else:</p>
<pre><code>$sf_fprspaced</code></pre>
  <p class="muted">The packages are those of the GitHub releases: their SHA256SUMS are signed with vmchamp's release key (minisign). <code>vmchamp self upgrade</code> does not update a vmchamp from these packages: apt or dnf do.</p>

  <h2>Versions here</h2>
  <ul>
$sf_rows  </ul>
</main>
</body>
</html>
EOF
}
