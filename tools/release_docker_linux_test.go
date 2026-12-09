package tools

// The release Dockerfile's own checks, with the real docker buildx
// (slow: downloads QEMU's tarball once; BuildKit caches it):
//
//	VMCHAMP_RELEASE_DOCKER=1 DOCKER_HOST=unix:///var/run/docker.sock \
//	  go test -count=1 -v -run TestReleaseDocker ./tools/
//
// The context is this working tree's Dockerfile and tools/qemu-static
// (as tools/qemu-static/build.sh sends it). BUILDX_BUILDER picks another
// builder. Nothing is exported (--output type=cacheonly).

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func needReleaseDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("VMCHAMP_RELEASE_DOCKER") == "" {
		t.Skip("VMCHAMP_RELEASE_DOCKER=1 runs it (docker buildx; downloads QEMU's tarball once)")
	}
	if out, err := exec.Command("docker", "buildx", "version").CombinedOutput(); err != nil {
		t.Skipf("no docker buildx: %v %s", err, out)
	}
}

// dockerBuild builds target of tools/release/Dockerfile with the
// Dockerfile and tools/qemu-static as the context.
func dockerBuild(t *testing.T, target string, args ...string) (string, error) {
	t.Helper()
	tarCmd := exec.Command("tar", "-C", "..", "-cf", "-", "--exclude=tools/qemu-static/dl", "--exclude=tools/qemu-static/out",
		"tools/release/Dockerfile", "tools/qemu-static")
	pipe, err := tarCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("docker", append(append([]string{"buildx", "build", "-f", "tools/release/Dockerfile", "--target", target,
		"--output", "type=cacheonly", "--progress", "plain"}, args...), "-")...)
	cmd.Stdin = pipe
	if err := tarCmd.Start(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	_ = tarCmd.Wait()
	return string(out), err
}

// The bundle from the named context must have the recorded sha256.
func TestReleaseDockerBundleChecked(t *testing.T) {
	needReleaseDocker(t)
	ctx := t.TempDir()
	write(t, filepath.Join(ctx, "vmassets-amd64.tar.xz"), "not the bundle", 0o644)
	out, err := dockerBuild(t, "bundle-recorded", "--build-context", "bundlectx="+ctx)
	mustFail(t, out, err, "vmassets-amd64.tar.xz: FAILED")

	rec, _ := os.ReadFile("qemu-static/vmassets-amd64.sha256")
	home, _ := os.UserHomeDir()
	cached := filepath.Join(home, ".cache/vmchamp-build/vmassets", strings.Fields(string(rec))[0]+".tar.xz")
	b, err := os.ReadFile(cached)
	if err != nil {
		t.Skip("no recorded bundle in the cache (tools/vmassets.sh get): the good case not run")
	}
	write(t, filepath.Join(ctx, "vmassets-amd64.tar.xz"), string(b), 0o644)
	if out, err := dockerBuild(t, "bundle-recorded", "--build-context", "bundlectx="+ctx); err != nil {
		t.Fatalf("the recorded bundle: %v\n%s", err, out)
	}
}

// QEMU's tarball must be signed by the pinned key (its sha256 is ADD's).
func TestReleaseDockerQemuSignature(t *testing.T) {
	needReleaseDocker(t)
	out, err := dockerBuild(t, "qemu-src", "--build-arg", "QEMU_SIGNER=0000000000000000000000000000000000000000")
	mustFail(t, out, err, "no good signature by 0000000000000000000000000000000000000000")
	if out, err := dockerBuild(t, "qemu-src"); err != nil {
		t.Fatalf("the pinned key: %v\n%s", err, out)
	}
}
