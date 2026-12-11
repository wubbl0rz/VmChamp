package tools

// tools/upkeep.sh --only release against fixtures (file:// URLs and a
// digest table instead of go.dev, GitHub and Docker Hub): the 7-day rule,
// the sums and digests it checks.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	upkDebian = "debian:trixie-20261123-slim@sha256:aaaa"
	upkArch   = "archlinux:base-20261129.0.632636@sha256:bbbb"
	upkSyntax = "docker/dockerfile:1.29.0@sha256:cccc"
)

type upkeepFix struct {
	goNewest, goNewestDate string // go.dev: the newest stable and its release date
	goSum                  string // go.dev's sha256 of the pinned Go
	nfpmNewest, nfpmDate   string
	nfpmSum                string // in the pinned nfpm's checksums.txt
	debianNewest           string // a trixie-YYYYMMDD-slim tag, pushed then
	archNewest             string
	dfNewest, dfDate       string // moby/buildkit's dockerfile/X release
	digests                string // "REF DIGEST" lines
}

func day(n int) string { return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02") } // upkeep.sh runs in UTC

func runUpkeep(t *testing.T, f upkeepFix) string {
	t.Helper()
	for _, n := range []string{"bash", "curl", "git", "jq", "go", "gpg", "tar", "sha256sum"} {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	d := t.TempDir()
	r := filepath.Join(d, "repo")
	script, err := os.ReadFile("upkeep.sh")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r, "tools/upkeep.sh"), string(script), 0o755)
	write(t, filepath.Join(r, "go.mod"), "module x\n\ngo 1.27\n\ntoolchain go1.27.5\n", 0o644)
	write(t, filepath.Join(r, "tools/release/Dockerfile"), "# syntax="+upkSyntax+"\nARG DEBIAN="+upkDebian+"\nARG ARCH="+upkArch+
		"\nARG GO_VERSION=1.27.5\nARG GO_SHA256=1111\nARG NFPM_VERSION=2.49.0\nARG NFPM_SHA256=2222\n", 0o644)
	fx := filepath.Join(d, "fx")
	write(t, filepath.Join(fx, "go.json"), fmt.Sprintf(`[{"version":"%s","stable":true,"files":[]},
{"version":"go1.27.5","stable":true,"files":[{"filename":"go1.27.5.linux-amd64.tar.gz","sha256":"%s"}]}]`, f.goNewest, f.goSum), 0o644)
	write(t, filepath.Join(fx, "release.html"), fmt.Sprintf("<p id=\"%s\">\n\t\t%s\n\t\t(released %s)\n", f.goNewest, f.goNewest, f.goNewestDate), 0o644)
	write(t, filepath.Join(fx, "dl/goreleaser/nfpm/releases/download/v2.49.0/checksums.txt"), f.nfpmSum+"  nfpm_2.49.0_Linux_x86_64.tar.gz\n", 0o644)
	write(t, filepath.Join(fx, "api/repos/goreleaser/nfpm/releases/latest"), fmt.Sprintf(`{"tag_name":"v%s","published_at":"%sT02:16:02Z"}`, f.nfpmNewest, f.nfpmDate), 0o644)
	write(t, filepath.Join(fx, "api/repos/moby/buildkit/releases"), fmt.Sprintf(`[{"tag_name":"dockerfile/%s-labs","prerelease":false,"published_at":"%sT00:00:00Z"},
{"tag_name":"dockerfile/%s","prerelease":false,"published_at":"%sT00:00:00Z"},{"tag_name":"v0.99.0","prerelease":false,"published_at":"2026-01-01T00:00:00Z"}]`, f.dfNewest, f.dfDate, f.dfNewest, f.dfDate), 0o644)
	hub := func(tags ...string) string {
		var b strings.Builder
		b.WriteString(`{"results":[`)
		for i := 0; i+1 < len(tags); i += 2 {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":%q,"last_updated":"%sT05:28:27Z"}`, tags[i], tags[i+1])
		}
		return b.String() + "]}"
	}
	write(t, filepath.Join(fx, "hub/v2/repositories/library/debian/tags"), hub("trixie-20261123-slim", "2026-11-24", "trixie", day(0), f.debianNewest, day(10)), 0o644)
	write(t, filepath.Join(fx, "hub/v2/repositories/library/archlinux/tags"), hub("base-20261129.0.632636", "2026-11-30", f.archNewest, day(2)), 0o644)
	write(t, filepath.Join(fx, "digests"), f.digests, 0o644)
	cmd := exec.Command(filepath.Join(r, "tools/upkeep.sh"), "--only", "release")
	cmd.Env = append(os.Environ(), "UPKEEP_DIR="+filepath.Join(d, "work"),
		"UPKEEP_GO_JSON=file://"+fx+"/go.json", "UPKEEP_GO_HISTORY=file://"+fx+"/release.html",
		"UPKEEP_GITHUB_API=file://"+fx+"/api", "UPKEEP_GITHUB_DL=file://"+fx+"/dl", "UPKEEP_HUB_API=file://"+fx+"/hub",
		"UPKEEP_DIGESTS="+filepath.Join(fx, "digests"))
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// The pinned digests: each tag still at it, each digest pulls.
const upkDigests = "debian:trixie-20261123-slim sha256:aaaa\ndebian@sha256:aaaa sha256:aaaa\n" +
	"archlinux:base-20261129.0.632636 sha256:bbbb\narchlinux@sha256:bbbb sha256:bbbb\n" +
	"docker/dockerfile:1.29.0 sha256:cccc\ndocker/dockerfile@sha256:cccc sha256:cccc\n"

func current() upkeepFix {
	return upkeepFix{goNewest: "go1.27.5", goNewestDate: "2026-12-08", goSum: "1111", nfpmNewest: "2.49.0", nfpmDate: "2026-11-12",
		nfpmSum: "2222", debianNewest: "trixie-20261123-slim", archNewest: "base-20261129.0.632636", dfNewest: "1.29.0", dfDate: "2026-11-11", digests: upkDigests}
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l) {
			t.Errorf("lacks %q:\n%s", l, out)
		}
	}
}

func TestUpkeepReleaseCurrent(t *testing.T) {
	out := runUpkeep(t, current())
	wantLines(t, out,
		"OK    release     Go 1.27.5: GO_SHA256 is go.dev's",
		"OK    release     Go: 1.27.5 is the newest",
		"OK    release     nfpm 2.49.0: NFPM_SHA256 is its checksums.txt's",
		"OK    release     nfpm: 2.49.0 is the newest",
		"OK    release     debian: debian:trixie-20261123-slim still at the pinned digest",
		"OK    release     debian: trixie-20261123-slim is the newest",
		"OK    release     archlinux: base-20261129.0.632636 is the newest",
		"OK    release     docker/dockerfile: docker/dockerfile:1.29.0 still at the pinned digest",
		"OK    release     docker/dockerfile: 1.29.0 is the newest",
		"== summary: 10 OK, 0 NEW, 0 CHECK, 0 FAIL")
}

// Newer versions: NEW from 7 days on, before that OK with the day.
func TestUpkeepReleaseNewer(t *testing.T) {
	f := current()
	f.goNewest, f.goNewestDate = "go1.27.6", day(8)
	f.nfpmNewest, f.nfpmDate = "2.50.0", day(3)
	f.debianNewest = "trixie-20261207-slim" // pushed 10 days ago (the fixture)
	f.archNewest = "base-20261206.0.635019" // 2 days ago
	f.dfNewest, f.dfDate = "1.30.0", day(7)
	out := runUpkeep(t, f)
	wantLines(t, out,
		"NEW   release     Go: 1.27.6 is out (8 days old), pinned 1.27.5: go get toolchain@1.27.6",
		"OK    release     nfpm: 2.50.0 is out but 3 day(s) old, pinned 2.49.0: not before "+time.Now().UTC().AddDate(0, 0, 4).Format("2006-01-02"),
		"NEW   release     debian: trixie-20261207-slim is out (10 days old), pinned trixie-20261123-slim: ARG DEBIAN",
		"OK    release     archlinux: base-20261206.0.635019 is out but 2 day(s) old",
		"NEW   release     docker/dockerfile: 1.30.0 is out (7 days old), pinned 1.29.0",
		"3 NEW, 0 CHECK, 0 FAIL")
}

// A wrong sum, a tag moved to another digest, a digest gone.
func TestUpkeepReleaseBad(t *testing.T) {
	f := current()
	f.goSum = "9999"
	f.nfpmSum = "8888"
	f.digests = strings.Replace(strings.Replace(upkDigests, "debian:trixie-20261123-slim sha256:aaaa", "debian:trixie-20261123-slim sha256:dddd", 1),
		"docker/dockerfile@sha256:cccc sha256:cccc\n", "", 1)
	out := runUpkeep(t, f)
	wantLines(t, out,
		"FAIL  release     Go 1.27.5: GO_SHA256 1111…, go.dev says 9999",
		"FAIL  release     nfpm 2.49.0: NFPM_SHA256 2222… is not in its checksums.txt",
		"CHECK release     debian: debian:trixie-20261123-slim now is sha256:dddd…, pinned sha256:aaaa…",
		"FAIL  release     docker/dockerfile: the pinned digest sha256:cccc… no longer pulls")
}
