//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// envGroups runs TestGroupsLive outside the weekly run (it reaches the
// real registries and forges and takes about 15 min).
const envGroups = "VMCHAMP_LIVE_GROUPS"

// groupCase is a client of vmchamp's name groups: its script must work in
// a machine whose rules allow only those groups, and probe (a host of the
// first group) must be blocked while nothing is allowed.
type groupCase struct {
	name   string
	groups []string
	probe  string
	script string
}

// groupCases: one typical client per shipped forge, package or registry
// group, whose hosts were verified in a filtered machine on 2026-12-04
// (the registries and @claude-code added 2026-12-11, @codex and
// @antigravity 2026-12-12). Pinned, well-known
// targets; nothing fetched runs but the tool itself.
var groupCases = []groupCase{
	{"pypi", []string{"@pypi"}, "pypi.org", `
python3 -m venv $d/v
$d/v/bin/pip install --no-cache-dir --disable-pip-version-check -q six numpy
$d/v/bin/python -c 'import six, numpy'`},
	{"npm", []string{"@npm"}, "registry.npmjs.org", `
export npm_config_cache=$d/cache
npm init -y >/dev/null
npm install --no-audit --no-fund --loglevel=error express
npm install --no-audit --no-fund --loglevel=error --prefix $d/tools yarn@1 pnpm@9 >/dev/null
mkdir y && (cd y && echo '{"name":"y","version":"1.0.0"}' >package.json && $d/tools/node_modules/.bin/yarn add --cache-folder $d/yc --silent left-pad)
mkdir p && (cd p && echo '{"name":"p","version":"1.0.0"}' >package.json && $d/tools/node_modules/.bin/pnpm add --store-dir $d/ps is-odd)`},
	{"nodejs", []string{"@nodejs"}, "nodejs.org", `
curl -fsSL -o index.json https://nodejs.org/dist/index.json
v=$(python3 -c 'import json;print(next(r["version"] for r in json.load(open("index.json")) if r["lts"]))')
curl -fsSLO https://nodejs.org/dist/$v/SHASUMS256.txt
curl -fsSLO https://nodejs.org/dist/$v/node-$v-linux-x64.tar.xz
grep " node-$v-linux-x64.tar.xz\$" SHASUMS256.txt | sha256sum -c -`},
	{"go", []string{"@go"}, "proxy.golang.org", `
export GOTOOLCHAIN=local GOPATH=$d/gp GOMODCACHE=$d/gp/mod GOCACHE=$d/gc GOFLAGS=-modcacherw
go mod init example.com/x
go get github.com/google/uuid@v1.6.0 golang.org/x/text@v0.21.0
go mod download golang.org/x/sync@v0.10.0`},
	{"crates", []string{"@crates"}, "index.crates.io", `
export CARGO_HOME=$d/ch
cargo new -q x && cd x
printf 'serde = { version = "1", features = ["derive"] }\nrand = "0.8"\n' >>Cargo.toml
cargo fetch -q
cargo search --limit 1 serde`},
	{"rustup", []string{"@rustup"}, "static.rust-lang.org", `
export RUSTUP_HOME=$d/rh CARGO_HOME=$d/ch
curl -fsSL https://sh.rustup.rs -o rustup.sh
sh rustup.sh -y -q --no-modify-path --profile minimal --default-toolchain stable
$d/ch/bin/rustc --version`},
	{"rubygems", []string{"@rubygems"}, "rubygems.org", `
export GEM_HOME=$d/gems GEM_PATH=$d/gems HOME=$d
gem install --no-document rake
printf 'source "https://rubygems.org"\ngem "rack"\n' >Gemfile
bundle config set --local path $d/vendor
bundle install --quiet`},
	{"maven", []string{"@maven"}, "repo1.maven.org", `
mvn -B -q -Dmaven.repo.local=$d/m2 dependency:get -Dartifact=org.apache.commons:commons-lang3:3.17.0
test -s $d/m2/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.jar
curl -fsSL -o x.pom https://repo1.maven.org/maven2/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.pom`},
	// A project's gradle wrapper (from GitHub) fetches the distribution
	// (services.gradle.org redirects to GitHub releases), a plugin from
	// the portal and a dependency.
	{"gradle", []string{"@gradle", "@github", "@maven"}, "services.gradle.org", `
export GRADLE_USER_HOME=$d/gh
v=8.14.3
mkdir -p gradle/wrapper
curl -fsSL -o gradle/wrapper/gradle-wrapper.jar https://raw.githubusercontent.com/gradle/gradle/v$v/gradle/wrapper/gradle-wrapper.jar
curl -fsSL -o gradlew https://raw.githubusercontent.com/gradle/gradle/v$v/gradlew && chmod +x gradlew
printf 'distributionUrl=https\\://services.gradle.org/distributions/gradle-%s-bin.zip\n' $v >gradle/wrapper/gradle-wrapper.properties
echo "rootProject.name = 'x'" >settings.gradle
cat >build.gradle <<'G'
plugins {
    id 'java'
    id 'com.github.ben-manes.versions' version '0.51.0'
}
repositories { mavenCentral() }
dependencies { implementation 'org.apache.commons:commons-lang3:3.17.0' }
G
./gradlew -q --no-daemon dependencies --configuration compileClasspath`},
	{"github", []string{"@github"}, "github.com", `
git clone -q --depth 1 https://github.com/octocat/Hello-World.git
curl -fsSL -o api.json https://api.github.com/repos/cli/cli/releases/latest
tag=$(python3 -c 'import json;print(json.load(open("api.json"))["tag_name"])')
curl -fsSL -o src.tar.gz https://github.com/cli/cli/archive/refs/tags/$tag.tar.gz
curl -fsSL -o sums.txt https://github.com/cli/cli/releases/download/$tag/gh_${tag#v}_checksums.txt
curl -fsSL -o readme https://raw.githubusercontent.com/octocat/Hello-World/master/README
tar tzf src.tar.gz >/dev/null`},
	{"gitlab", []string{"@gitlab"}, "gitlab.com", `
git clone -q --depth 1 https://gitlab.com/gitlab-org/gitlab-test.git
curl -fsSL -o src.tar.gz https://gitlab.com/gitlab-org/gitlab-test/-/archive/master/gitlab-test-master.tar.gz
curl -fsSL -o readme https://gitlab.com/gitlab-org/gitlab-test/-/raw/master/README.md
curl -fsSL -o rel.json 'https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/releases?per_page=1'
u=$(python3 -c 'import json;r=json.load(open("rel.json"))[0];print(next(l["url"] for l in r["assets"]["links"] if "checksums" in l["name"]))')
curl -fsSL -o sums.txt "$u"
tar tzf src.tar.gz >/dev/null`},
	// Codeberg answers 504 now and then: retries.
	{"codeberg", []string{"@codeberg"}, "codeberg.org", `
for i in 1 2 3; do git clone -q --depth 1 https://codeberg.org/Codeberg/pages-server.git && break; rm -rf pages-server; sleep 5; done
test -d pages-server
c="curl -fsSL --retry 3 --retry-all-errors"
$c -o src.tar.gz https://codeberg.org/Codeberg/pages-server/archive/main.tar.gz
$c -o readme https://codeberg.org/Codeberg/pages-server/raw/branch/main/README.md
$c -o rel.json 'https://codeberg.org/api/v1/repos/forgejo/forgejo/releases?limit=1'
u=$(python3 -c 'import json;r=json.load(open("rel.json"))[0];print(next(a["browser_download_url"] for a in r["assets"] if a["name"].endswith(".sha256")))')
$c -o sum "$u"
tar tzf src.tar.gz >/dev/null`},
	// Claude Code's own install, download only, as its installer does
	// (claude.ai/install.sh: latest, the manifest, the checked binary),
	// then the binary's --version; the API answers (any HTTP status).
	{"claude-code", []string{"@claude-code"}, "downloads.claude.ai", `
b=https://downloads.claude.ai/claude-code-releases
curl -fsSL -o install.sh https://claude.ai/install.sh
grep -q "$b" install.sh
case $(uname -m) in x86_64) p=linux-x64 ;; aarch64) p=linux-arm64 ;; *) echo "arch $(uname -m)"; exit 1 ;; esac
v=$(curl -fsSL $b/latest)
curl -fsSL -o manifest.json $b/$v/manifest.json
sum=$(python3 -c 'import json,sys;print(json.load(open("manifest.json"))["platforms"][sys.argv[1]]["checksum"])' $p)
curl -fsSL -o claude $b/$v/$p/claude
echo "$sum  claude" | sha256sum -c - >/dev/null
chmod +x claude
HOME=$d DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 ./claude --version
c=$(curl -sS -o /dev/null -w '%{http_code}' https://api.anthropic.com/v1/messages)
test "$c" != 000`},
	// Codex: its installer (chatgpt.com redirects to releases.openai.com)
	// and the sign-in's issuer; the APIs answer (any HTTP status). Nothing
	// downloaded runs.
	{"codex", []string{"@codex"}, "releases.openai.com", `
curl -fsSL -o install.sh https://chatgpt.com/codex/install.sh
grep -q 'https://releases.openai.com/codex' install.sh
curl -fsSL -o oidc.json https://auth.openai.com/.well-known/openid-configuration
grep -q auth.openai.com oidc.json
for u in https://api.openai.com/v1/models https://chatgpt.com/backend-api/codex/models; do
  c=$(curl -sS -o /dev/null -w '%{http_code}' $u); test "$c" != 000
done`},
	// A machine that got its Codex login from vmchamp auth codex: the model
	// hosts answer (any HTTP status); no sign-in host in the group.
	{"codex-run", []string{"@codex-run"}, "chatgpt.com", `
for u in https://api.openai.com/v1/models https://chatgpt.com/backend-api/codex/models; do
  c=$(curl -sS -o /dev/null -w '%{http_code}' $u); test "$c" != 000
done`},
	// Antigravity CLI: its install script and update manifest (whose
	// binaries are on storage.googleapis.com, not in the group); Google's
	// token and model hosts answer. Nothing downloaded runs.
	{"antigravity", []string{"@antigravity"}, "antigravity.google", `
curl -fsSL -o install.sh https://antigravity.google/cli/install.sh
grep -q 'antigravity-cli-auto-updater' install.sh
case $(uname -m) in x86_64) a=amd64 ;; aarch64) a=arm64 ;; *) echo "arch $(uname -m)"; exit 1 ;; esac
curl -fsSL -o m.json https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_$a.json
grep -q 'storage.googleapis.com/antigravity-public' m.json
for u in https://oauth2.googleapis.com/token https://cloudcode-pa.googleapis.com/ https://daily-cloudcode-pa.googleapis.com/; do
  c=$(curl -sS -o /dev/null -w '%{http_code}' $u); test "$c" != 000
done`},
	{"docker-hub", []string{"@docker-hub"}, "registry-1.docker.io", `
podman pull -q docker.io/library/busybox:1.37
podman rmi docker.io/library/busybox:1.37`},
	{"ghcr", []string{"@ghcr"}, "ghcr.io", `
podman pull -q ghcr.io/containerd/busybox:1.36
podman rmi ghcr.io/containerd/busybox:1.36`},
	{"quay", []string{"@quay"}, "quay.io", `
podman pull -q quay.io/libpod/alpine:latest
podman rmi quay.io/libpod/alpine:latest`},
	{"gcr", []string{"@gcr"}, "gcr.io", `
podman pull -q gcr.io/distroless/static-debian12:nonroot
podman rmi gcr.io/distroless/static-debian12:nonroot`},
	{"mcr", []string{"@mcr"}, "mcr.microsoft.com", `
podman pull -q mcr.microsoft.com/dotnet/runtime-deps:8.0-alpine
podman rmi mcr.microsoft.com/dotnet/runtime-deps:8.0-alpine`},
}

// serviceDown is a client's message for a gateway error of the service.
var serviceDown = regexp.MustCompile(`(error|HTTP)[: ]+50[234]\b`)

// groupTools are the Debian packages the groupCases clients need.
const groupTools = "python3-pip python3-venv npm golang-go cargo ruby ruby-bundler git curl ca-certificates maven default-jdk-headless xz-utils"

// TestGroupsLive checks the shipped forge, package and registry groups
// against the real services, in the weekly run (or with
// VMCHAMP_LIVE_GROUPS=1), on one filtered Debian machine: a container on
// the run's first ready engine, else a vm. It installs its tools with
// only @debian allowed; then per group, with nothing allowed, a host of
// the group is blocked, and with only that group allowed a typical client
// runs and nothing may be blocked: a block means the provider moved and
// the group lacks a host.
func TestGroupsLive(t *testing.T) {
	if !cfg.weekly && os.Getenv(envGroups) != "1" { // VMCHAMP_LIVE_GROUPS=1
		t.Skipf("in the weekly run (%s=weekly) or with %s=1: reaches the real registries and forges", envMode, envGroups)
	}
	b, why := groupsBackend()
	if b == "" {
		t.Skip(why)
	}
	t.Parallel() // one machine for ~15 min: beside the others
	m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "grp", network: "filtered"})
	m.setSetting(t, "features", "podman")
	setRules(t, m, "allow name/http @debian:@http", "allow name/https @debian:@https")
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: start with features=podman: %v", b, time.Since(t0).Round(time.Second))
	t0 = time.Now()
	if out, err := m.ssh(t, 15*time.Minute, "sudo DEBIAN_FRONTEND=noninteractive apt-get update -q >/dev/null && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends "+groupTools+" >/dev/null 2>/tmp/apt.err || { cat /tmp/apt.err; exit 1; }"); err != nil {
		t.Fatalf("apt-get install: %v\n%s", err, indent(out))
	}
	t.Logf("apt-get install of the tools: %v", time.Since(t0).Round(time.Second))
	if err := os.MkdirAll(filepath.Join(m.dir, "groups"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range groupCases {
		t.Run(c.name, func(t *testing.T) {
			groupBlocked(t, m, c)
			groupCheck(t, m, c)
		})
	}
	rmAndCheck(t, m)
}

// groupsBackend is TestGroupsLive's backend: the run's first ready
// container engine (cheaper than a vm), else vm when /dev/kvm works; ""
// and why when none is.
func groupsBackend() (string, string) {
	var why []string
	for _, b := range []string{"docker", "podman"} {
		if !slices.Contains(cfg.backends, b) {
			continue
		}
		if w := engineReady(b); w != "" {
			why = append(why, b+": "+w)
			continue
		}
		return b, ""
	}
	if slices.Contains(cfg.backends, "vm") {
		if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
			why = append(why, "vm: /dev/kvm: "+err.Error())
		} else {
			return "vm", ""
		}
	}
	return "", fmt.Sprintf("no backend of %s is ready: %s", envBackends, strings.Join(why, "; "))
}

// groupBlocked: with nothing allowed, c.probe is blocked (the group is
// what lets it through, not a rule left over or the network mode).
func groupBlocked(t *testing.T, m *machine, c groupCase) {
	t.Helper()
	setRules(t, m, "# TestGroupsLive: nothing allowed")
	t0 := time.Now()
	// groupCheck's --since reaches up to 1.5s back: out of its window.
	defer time.Sleep(2 * time.Second)
	out, err := m.ssh(t, cmdTimeout, "curl -sS -m 15 -o /dev/null https://"+c.probe+"/ 2>&1")
	if err == nil {
		t.Errorf("%s: https://%s/ answered with nothing allowed (filtered):\n%s", c.name, c.probe, indent(out))
		return
	}
	var rec blockedState
	m.unattended(t, &rec, "blocked", "--since", (time.Since(t0) + time.Second).Round(time.Second).String())
	var seen []string
	for _, tg := range rec.Targets {
		if strings.Contains(tg.Target, c.probe) {
			return
		}
		seen = append(seen, tg.Target)
	}
	t.Errorf("%s: %s failed with nothing allowed but is not among the blocked (%s):\n%s", c.name, c.probe, strings.Join(seen, ", "), indent(out))
}

// setRules writes lines as the project's rules file; netd applies it at
// once.
func setRules(t testing.TB, m *machine, lines ...string) {
	t.Helper()
	if err := os.WriteFile(m.rulesFile(), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// groupCheck runs c in m with only c's groups allowed: the script must
// work and nothing may be blocked.
func groupCheck(t *testing.T, m *machine, c groupCase) {
	var rules []string
	for _, g := range c.groups {
		rules = append(rules, "allow name/https "+g+":@https")
	}
	setRules(t, m, rules...)
	script := "set -e\nd=$(mktemp -d)\ncd $d\n" + strings.TrimSpace(c.script) + "\n"
	if err := os.WriteFile(filepath.Join(m.dir, "groups", c.name+".sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	out, err := m.ssh(t, 10*time.Minute, "bash /work/groups/"+c.name+".sh 2>&1")
	took := time.Since(t0).Round(100 * time.Millisecond)
	// Only what was refused during the script: targets seen since t0.
	var rec blockedState
	m.unattended(t, &rec, "blocked", "--since", (time.Since(t0) + time.Second).Round(time.Second).String())
	var blocked []string
	for _, tg := range rec.Targets {
		blocked = append(blocked, tg.Target+" ("+strings.Join(tg.Kinds, ",")+"): "+tg.Suggest)
	}
	t.Logf("%s with %s: %v, err %v", c.name, strings.Join(c.groups, " "), took, err)
	if len(blocked) > 0 {
		t.Errorf("%s needs what %s lack:\n%s\nits output:\n%s", c.name, strings.Join(c.groups, " "), indent(strings.Join(blocked, "\n")), indent(tail(out, 30)))
	} else if err != nil && serviceDown.MatchString(out) {
		// Nothing blocked but the service answered 502-504: not the
		// group's fault.
		t.Skipf("%s: the service failed (nothing blocked): %v\n%s", c.name, err, indent(tail(out, 10)))
	} else if err != nil {
		t.Errorf("%s failed (nothing blocked: the service, or the script?): %v\n%s", c.name, err, indent(tail(out, 30)))
	}
}
