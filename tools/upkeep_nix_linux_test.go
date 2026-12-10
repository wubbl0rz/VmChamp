package tools

// tools/upkeep.sh --only nix against fixtures (file:// URLs instead of
// releases.nixos.org and nixos.org): the sums of the pinned Nix and the
// 7-day rule for a newer one.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const (
	nixSumX86 = "1111111111111111111111111111111111111111111111111111111111111111"
	nixSumArm = "2222222222222222222222222222222222222222222222222222222222222222"
)

type nixFix struct {
	x86, arm   string // the release's .sha256 files of the pinned 2.36.0
	inst       string // its install script
	latest     string // the version nixos.org's installer names
	latestDays int    // how old the latest's install script is
}

func nixInstall(v, x86, arm string) string {
	return "case \"$(uname -s).$(uname -m)\" in\n    Linux.x86_64)\n        hash=" + x86 +
		"\n        path=aaaa/nix-" + v + "-x86_64-linux.tar.xz\n        ;;\n    Linux.aarch64)\n        hash=" + arm +
		"\n        path=bbbb/nix-" + v + "-aarch64-linux.tar.xz\n        ;;\nesac\n"
}

func runUpkeepNix(t *testing.T, f nixFix) string {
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
	write(t, filepath.Join(r, "internal/guest/features/nix.toml"), "[script]\ndefault = '''\nV=2.36.0\ncase $(uname -m) in\n"+
		"  x86_64) sys=x86_64-linux sum="+nixSumX86+" ;;\n  aarch64) sys=aarch64-linux sum="+nixSumArm+" ;;\nesac\n'''\n", 0o644)
	rel := filepath.Join(d, "fx/releases")
	write(t, filepath.Join(rel, "nix-2.36.0/nix-2.36.0-x86_64-linux.tar.xz.sha256"), f.x86, 0o644)
	write(t, filepath.Join(rel, "nix-2.36.0/nix-2.36.0-aarch64-linux.tar.xz.sha256"), f.arm, 0o644)
	write(t, filepath.Join(rel, "nix-2.36.0/install"), f.inst, 0o644)
	li := filepath.Join(rel, "nix-"+f.latest, "install")
	if f.latest != "2.36.0" {
		write(t, li, nixInstall(f.latest, "3333", "4444"), 0o644)
	}
	old := time.Now().AddDate(0, 0, -f.latestDays)
	if err := os.Chtimes(li, old, old); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "fx/install"), nixInstall(f.latest, "5555", "6666"), 0o644)
	cmd := exec.Command(filepath.Join(r, "tools/upkeep.sh"), "--only", "nix")
	cmd.Env = append(os.Environ(), "UPKEEP_DIR="+filepath.Join(d, "work"),
		"UPKEEP_NIX_RELEASES=file://"+rel, "UPKEEP_NIX_INSTALL=file://"+d+"/fx/install")
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func nixCurrent() nixFix {
	return nixFix{x86: nixSumX86 + "\n", arm: nixSumArm, inst: nixInstall("2.36.0", nixSumX86, nixSumArm), latest: "2.36.0", latestDays: 20}
}

func TestUpkeepNixCurrent(t *testing.T) {
	out := runUpkeepNix(t, nixCurrent())
	wantLines(t, out,
		"OK    nix         Nix 2.36.0 x86_64: the sum is the release's (.sha256 and install script)",
		"OK    nix         Nix 2.36.0 aarch64: the sum is the release's (.sha256 and install script)",
		"OK    nix         Nix: 2.36.0 is the newest",
		"== summary: 3 OK, 0 NEW, 0 CHECK, 0 FAIL")
}

// A newer Nix: NEW from 7 days on, before that OK with the day.
func TestUpkeepNixNewer(t *testing.T) {
	f := nixCurrent()
	f.latest, f.latestDays = "2.37.1", 8
	wantLines(t, runUpkeepNix(t, f),
		"NEW   nix         Nix: 2.37.1 is out (8 days old), pinned 2.36.0: V= and both sum=")
	f.latestDays = 3
	wantLines(t, runUpkeepNix(t, f),
		"OK    nix         Nix: 2.37.1 is out but 3 day(s) old, pinned 2.36.0: not before "+time.Now().AddDate(0, 0, 4).Format("2006-01-02"))
}

// A sum the .sha256 file or the install script does not have.
func TestUpkeepNixBadSum(t *testing.T) {
	f := nixCurrent()
	f.x86 = "9999"
	f.inst = nixInstall("2.36.0", nixSumX86, "8888")
	wantLines(t, runUpkeepNix(t, f),
		"FAIL  nix         Nix 2.36.0 x86_64: the pinned sum 111111111111…, the .sha256 file says 9999",
		"FAIL  nix         Nix 2.36.0 aarch64: the pinned sum 222222222222… is not in the release's install script",
		"0 NEW, 0 CHECK, 2 FAIL")
}
