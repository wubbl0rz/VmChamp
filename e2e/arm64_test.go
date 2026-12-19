//go:build e2e

package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

const envArm64 = "VMCHAMP_LIVE_ARM64" // 1: TestArm64Emulated (slow: an emulated base)

// TestArm64Emulated: arch=arm64 on an amd64 Linux host (experimental):
// the base is built in the builder vm under qemu-user, the machine boots
// under TCG; it is aarch64, has /work and the internet, status says so.
// Slow (the first start builds the base emulated, ~10 minutes), so only
// with VMCHAMP_LIVE_ARM64=1, and only with a vmchamp built with
// VMCHAMP_ARM64=1 ./build.sh (VMCHAMP_LIVE_BIN).
func TestArm64Emulated(t *testing.T) {
	if os.Getenv(envArm64) != "1" {
		t.Skipf("slow: with %s=1 and a vmchamp of VMCHAMP_ARM64=1 ./build.sh", envArm64)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("emulated arm64 is for amd64 Linux hosts")
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "a64"})
	if out, err := m.run(t, cmdTimeout, "setup", "arch=arm64"); err != nil {
		if strings.Contains(out, "no emulator") {
			t.Skipf("this vmchamp has no emulator: %s", strings.TrimSpace(out))
		}
		t.Fatalf("setup arch=arm64: %v\n%s", err, indent(out))
	}
	// A container cannot be arm64 here.
	if out, err := m.run(t, cmdTimeout, "setup", "backend=container"); err == nil || !strings.Contains(out, "only with backend vm") {
		t.Errorf("backend=container with arch=arm64: %v\n%s", err, indent(out))
	}
	t0 := time.Now()
	m.start(t, 2*buildTimeout)
	t.Logf("first start (emulated base) %v", time.Since(t0).Round(time.Second))
	if got := m.sh(t, "uname -m; test -d /work && echo work"); !strings.Contains(got, "aarch64") || !strings.Contains(got, "work") {
		t.Errorf("uname -m, /work:\n%s", indent(got))
	}
	if got := m.sh(t, "curl -sS -o /dev/null -w '%{http_code}' https://deb.debian.org/"); !strings.Contains(got, "200") {
		t.Errorf("internet: %s", got)
	}
	if out := m.must(t, cmdTimeout, "status"); !strings.Contains(out, "arm64 emulated") {
		t.Errorf("status:\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "stop")
	t0 = time.Now()
	m.start(t, startTimeout)
	t.Logf("second start %v", time.Since(t0).Round(time.Second))
}
