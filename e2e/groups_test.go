//go:build vmlive

package e2e

import (
	"encoding/json"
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

// envGroups opts in to TestLiveGroups: it reaches the real registries
// and forges, and takes a while (about 10 min).
const envGroups = "VMCHAMP_LIVE_GROUPS"

// groupCase is a client of vmchamp's name groups: its script runs in a
// machine whose rules allow only the groups (name/https), and must
// work without a block.
type groupCase struct {
	name   string
	groups []string
	script string
}

// groupCases: one typical client per shipped forge or package group,
// whose hosts were verified in a filtered machine on 2026-12-04.
var groupCases = []groupCase{
	{"pypi", []string{"@pypi"}, `
python3 -m venv $d/v
$d/v/bin/pip install --no-cache-dir --disable-pip-version-check -q six numpy
$d/v/bin/python -c 'import six, numpy'`},
	{"npm", []string{"@npm"}, `
export npm_config_cache=$d/cache
npm init -y >/dev/null
npm install --no-audit --no-fund --loglevel=error express
npm install --no-audit --no-fund --loglevel=error --prefix $d/tools yarn@1 pnpm@9 >/dev/null
mkdir y && (cd y && echo '{"name":"y","version":"1.0.0"}' >package.json && $d/tools/node_modules/.bin/yarn add --cache-folder $d/yc --silent left-pad)
mkdir p && (cd p && echo '{"name":"p","version":"1.0.0"}' >package.json && $d/tools/node_modules/.bin/pnpm add --store-dir $d/ps is-odd)`},
	{"nodejs", []string{"@nodejs"}, `
curl -fsSL -o index.json https://nodejs.org/dist/index.json
v=$(python3 -c 'import json;print(next(r["version"] for r in json.load(open("index.json")) if r["lts"]))')
curl -fsSLO https://nodejs.org/dist/$v/SHASUMS256.txt
curl -fsSLO https://nodejs.org/dist/$v/node-$v-linux-x64.tar.xz
grep " node-$v-linux-x64.tar.xz\$" SHASUMS256.txt | sha256sum -c -`},
	{"go", []string{"@go"}, `
export GOTOOLCHAIN=local GOPATH=$d/gp GOMODCACHE=$d/gp/mod GOCACHE=$d/gc GOFLAGS=-modcacherw
go mod init example.com/x
go get github.com/google/uuid@v1.6.0 golang.org/x/text@v0.21.0
go mod download golang.org/x/sync@v0.10.0`},
	{"crates", []string{"@crates"}, `
export CARGO_HOME=$d/ch
cargo new -q x && cd x
printf 'serde = { version = "1", features = ["derive"] }\nrand = "0.8"\n' >>Cargo.toml
cargo fetch -q
cargo search --limit 1 serde`},
	{"rustup", []string{"@rustup"}, `
export RUSTUP_HOME=$d/rh CARGO_HOME=$d/ch
curl -fsSL https://sh.rustup.rs -o rustup.sh
sh rustup.sh -y -q --no-modify-path --profile minimal --default-toolchain stable
$d/ch/bin/rustc --version`},
	{"rubygems", []string{"@rubygems"}, `
export GEM_HOME=$d/gems GEM_PATH=$d/gems HOME=$d
gem install --no-document rake
printf 'source "https://rubygems.org"\ngem "rack"\n' >Gemfile
bundle config set --local path $d/vendor
bundle install --quiet`},
	{"maven", []string{"@maven"}, `
mvn -B -q -Dmaven.repo.local=$d/m2 dependency:get -Dartifact=org.apache.commons:commons-lang3:3.17.0
test -s $d/m2/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.jar
curl -fsSL -o x.pom https://repo1.maven.org/maven2/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.pom`},
	// The wrapper of a project (its jar and script from GitHub): gradlew
	// downloads the distribution (services.gradle.org sends it on to
	// GitHub releases), a plugin from the portal, a dependency.
	{"gradle", []string{"@gradle", "@github", "@maven"}, `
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
	{"github", []string{"@github"}, `
git clone -q --depth 1 https://github.com/octocat/Hello-World.git
curl -fsSL -o api.json https://api.github.com/repos/cli/cli/releases/latest
tag=$(python3 -c 'import json;print(json.load(open("api.json"))["tag_name"])')
curl -fsSL -o src.tar.gz https://github.com/cli/cli/archive/refs/tags/$tag.tar.gz
curl -fsSL -o sums.txt https://github.com/cli/cli/releases/download/$tag/gh_${tag#v}_checksums.txt
curl -fsSL -o readme https://raw.githubusercontent.com/octocat/Hello-World/master/README
tar tzf src.tar.gz >/dev/null`},
	{"gitlab", []string{"@gitlab"}, `
git clone -q --depth 1 https://gitlab.com/gitlab-org/gitlab-test.git
curl -fsSL -o src.tar.gz https://gitlab.com/gitlab-org/gitlab-test/-/archive/master/gitlab-test-master.tar.gz
curl -fsSL -o readme https://gitlab.com/gitlab-org/gitlab-test/-/raw/master/README.md
curl -fsSL -o rel.json 'https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/releases?per_page=1'
u=$(python3 -c 'import json;r=json.load(open("rel.json"))[0];print(next(l["url"] for l in r["assets"]["links"] if "checksums" in l["name"]))')
curl -fsSL -o sums.txt "$u"
tar tzf src.tar.gz >/dev/null`},
	// Codeberg answers 504 now and then: retries.
	{"codeberg", []string{"@codeberg"}, `
for i in 1 2 3; do git clone -q --depth 1 https://codeberg.org/Codeberg/pages-server.git && break; rm -rf pages-server; sleep 5; done
test -d pages-server
c="curl -fsSL --retry 3 --retry-all-errors"
$c -o src.tar.gz https://codeberg.org/Codeberg/pages-server/archive/main.tar.gz
$c -o readme https://codeberg.org/Codeberg/pages-server/raw/branch/main/README.md
$c -o rel.json 'https://codeberg.org/api/v1/repos/forgejo/forgejo/releases?limit=1'
u=$(python3 -c 'import json;r=json.load(open("rel.json"))[0];print(next(a["browser_download_url"] for a in r["assets"] if a["name"].endswith(".sha256")))')
$c -o sum "$u"
tar tzf src.tar.gz >/dev/null`},
	{"gcr", []string{"@gcr"}, `
podman pull -q gcr.io/distroless/static-debian12:nonroot
podman rmi gcr.io/distroless/static-debian12:nonroot`},
	{"mcr", []string{"@mcr"}, `
podman pull -q mcr.microsoft.com/dotnet/runtime-deps:8.0-alpine
podman rmi mcr.microsoft.com/dotnet/runtime-deps:8.0-alpine`},
}

// serviceDown is a client's message for a gateway error of the service.
var serviceDown = regexp.MustCompile(`(error|HTTP)[: ]+50[234]\b`)

// groupTools are what the clients of groupCases need, from Debian.
const groupTools = "python3-pip python3-venv npm golang-go cargo ruby ruby-bundler git curl ca-certificates maven default-jdk-headless xz-utils"

// TestLiveGroups checks vmchamp's forge and package groups against the
// real services (opt in: VMCHAMP_LIVE_GROUPS=1): a Debian vm machine
// with features=podman in network filtered gets its tools with only
// @debian allowed; then, per group, the rules allow only that group
// (and what its note says it needs), a typical client runs (pip, npm,
// yarn, pnpm, node's download, go, cargo, rustup, gem and bundler, mvn,
// the gradle wrapper, git and curl on the forges, podman pull) and
// nothing may be blocked: a block means the provider moved and the
// group lacks a host. Each case logs how long it took.
func TestLiveGroups(t *testing.T) {
	if os.Getenv(envGroups) != "1" {
		t.Skipf("%s=1 runs it (reaches the real registries and forges)", envGroups)
	}
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "grp", network: "filtered"})
	m.setSetting(t, "features", "podman")
	setRules(t, m, "allow name/http @debian:@http", "allow name/https @debian:@https")
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("start with features=podman: %v", time.Since(t0).Round(time.Second))
	t0 = time.Now()
	if out, err := m.ssh(t, 15*time.Minute, "sudo DEBIAN_FRONTEND=noninteractive apt-get update -q >/dev/null && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends "+groupTools+" >/dev/null 2>/tmp/apt.err || { cat /tmp/apt.err; exit 1; }"); err != nil {
		t.Fatalf("apt-get install: %v\n%s", err, indent(out))
	}
	t.Logf("apt-get install of the tools: %v", time.Since(t0).Round(time.Second))
	if err := os.MkdirAll(filepath.Join(m.dir, "groups"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range groupCases {
		t.Run(c.name, func(t *testing.T) { groupCheck(t, m, c) })
	}
	rmAndCheck(t, m)
}

// setRules makes the project's rules file the lines, which netd goes by
// at once.
func setRules(t testing.TB, m *machine, lines ...string) {
	t.Helper()
	if err := os.WriteFile(m.rulesFile(), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// groupCheck runs c in m with only c's groups allowed: the script must
// work, and the record of blocks must stay empty.
func groupCheck(t *testing.T, m *machine, c groupCase) {
	var rules []string
	for _, g := range c.groups {
		rules = append(rules, "allow name/https "+g+":@https")
	}
	setRules(t, m, rules...)
	m.must(t, cmdTimeout, "filter", "blocked", "--clear")
	script := "set -e\nd=$(mktemp -d)\ncd $d\n" + strings.TrimSpace(c.script) + "\n"
	if err := os.WriteFile(filepath.Join(m.dir, "groups", c.name+".sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	out, err := m.ssh(t, 10*time.Minute, "bash /work/groups/"+c.name+".sh 2>&1")
	took := time.Since(t0).Round(100 * time.Millisecond)
	var rec struct {
		Targets []struct {
			Target  string   `json:"target"`
			Kinds   []string `json:"kinds"`
			Count   int      `json:"count"`
			Suggest string   `json:"suggest"`
		} `json:"targets"`
	}
	bout, berr := m.run(t, cmdTimeout, "unattended", "blocked")
	if berr != nil || json.Unmarshal([]byte(bout), &rec) != nil {
		t.Fatalf("unattended blocked: %v\n%s", berr, indent(bout))
	}
	var blocked []string
	for _, tg := range rec.Targets {
		blocked = append(blocked, tg.Target+" ("+strings.Join(tg.Kinds, ",")+"): "+tg.Suggest)
	}
	t.Logf("%s with %s: %v, err %v", c.name, strings.Join(c.groups, " "), took, err)
	if len(blocked) > 0 {
		t.Errorf("%s needs what %s lack:\n%s\nits output:\n%s", c.name, strings.Join(c.groups, " "), indent(strings.Join(blocked, "\n")), indent(tail(out, 30)))
	} else if err != nil && serviceDown.MatchString(out) {
		// Nothing blocked, the service answered 502-504 (Codeberg does
		// now and then): not the group's fault.
		t.Skipf("%s: the service failed (nothing blocked): %v\n%s", c.name, err, indent(tail(out, 10)))
	} else if err != nil {
		t.Errorf("%s failed (nothing blocked: the service, or the script?): %v\n%s", c.name, err, indent(tail(out, 30)))
	}
}
