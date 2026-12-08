//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// Hosts that miss parts (no /dev/kvm, no container engine), simulated
// by a throwaway container on this host's Docker, a "box": vmchamp runs
// in it (docker exec, as the user's uid:gid), on the run's dirs, which
// are bind-mounted at the same paths as on the host (the root, the
// runtime dir, a kept cache), so that the paths vmchamp hands the
// host's engine (a container machine's project dir and home) are the
// host's. The box shares the host's network: a container machine's ssh
// port is published on the host's 127.0.0.1. Its image is
// debian:trixie-slim with the ssh client and git (hostBoxImage), built
// once and kept on the engine under a tag of its recipe.

// hostBoxDockerfile is the box's image.
const hostBoxDockerfile = `FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends openssh-client git ca-certificates && rm -rf /var/lib/apt/lists/*
`

// boxLabel marks a box with the root of its run, for the cleanup
// (removeContainersUnder, cleanStaleContainers).
const boxLabel = "vmchamp-e2e.box"

// boxPATH is the box's PATH: the fakes first, as on the host.
const boxPATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func TestHostParts(t *testing.T) {
	if why := engineReady("docker"); why != "" {
		t.Skipf("docker: %s", why)
	}
	img := hostBoxImage(t)
	t.Run("NoKVMNoEngine", func(t *testing.T) {
		t.Parallel()
		noMachinesStory(t, img)
	})
	t.Run("NoKVMDocker", func(t *testing.T) {
		t.Parallel()
		dockerOnlyStory(t, img)
	})
	t.Run("KVMNoEngine", func(t *testing.T) {
		t.Parallel()
		if !usable("/dev/kvm") {
			t.Skip("no usable /dev/kvm on this host to pass in")
		}
		builderOnlyStory(t, img)
	})
}

// noMachinesStory: no /dev/kvm, no engine socket, no DOCKER_HOST nor
// VMCHAMP_ENGINE. start fails at once with ErrNoMachines (exit code 1)
// and builds nothing; status says so too.
func noMachinesStory(t *testing.T, img string) {
	m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "hpa"})
	b := newBox(t, m, img, boxOpts{})
	t0 := time.Now()
	out, err := b.run(t, cmdTimeout, "start", "--detach")
	// ErrNoMachines is the product's own error (its text from there,
	// not written here again).
	wantRefused(t, "start", out, err)
	if !strings.Contains(out, engine.ErrNoMachines.Error()) {
		t.Errorf("start does not say %q:\n%s", engine.ErrNoMachines, indent(out))
	}
	t.Logf("start refused in %v", time.Since(t0).Round(100*time.Millisecond))

	// status: the machine's engine (a container's) is not there: an
	// error of the item "container engine".
	out, err = b.run(t, cmdTimeout, "status")
	if exitCode(err) == 0 || !hasTag(out, "error") || !hasWords(out, "container engine") {
		t.Errorf("status: %v, want an error that the container machine has no engine\n%s", err, indent(out))
	}
	// self status: the whole host, by its items: no machines can run
	// (an error), /dev/kvm missing, told as in a container.
	r := b.selfJSON(t)
	if it, ok := r.item("machines"); !ok || it.Status != "error" {
		t.Errorf("self status: machines %+v, want an error that no machines can run here", it)
	}
	if it, ok := r.item("/dev/kvm"); !ok || it.Status == "ok" || !hasWords(it.Detail, "container") {
		t.Errorf("self status: /dev/kvm %+v, want missing in this container", it)
	}
}

// selfJSON is vmchamp unattended self status in the box (its stdout).
func (b *box) selfJSON(t testing.TB) selfReport {
	t.Helper()
	out, err := b.exec(t, cmdTimeout, "sh", "-c", `exec "$0" unattended self status 2>/dev/null`, live.bin)
	if code := exitCode(err); code != 0 && code != 1 {
		t.Fatalf("(box) unattended self status: %v\n%s", err, indent(out))
	}
	return parseSelfReport(t, out)
}

// stateJSON is vmchamp unattended status in the box (its stdout).
func (b *box) stateJSON(t testing.TB) machineState {
	t.Helper()
	out, err := b.exec(t, cmdTimeout, "sh", "-c", `exec "$0" unattended status 2>/dev/null`, live.bin)
	if code := exitCode(err); code != 0 && code != 1 {
		t.Fatalf("(box) unattended status: %v\n%s", err, indent(out))
	}
	return parseState(t, b.m, out)
}

// dockerOnlyStory: no /dev/kvm, the host's Docker socket (DOCKER_HOST).
// A debian container machine starts on the host's engine with the
// project dir at /work, ssh from the box reaches it, rm in the box (a
// terminal: it asks) removes it.
func dockerOnlyStory(t *testing.T, img string) {
	m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "hpb"})
	b := newBox(t, m, img, boxOpts{engine: true})
	mark := "hostparts " + live.id
	if err := os.WriteFile(filepath.Join(m.dir, "mark"), []byte(mark+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	out, err := b.run(t, buildTimeout, "start", "--detach", "--yes")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, indent(out))
	}
	t.Logf("start (container machine, base on the host's engine) %v", time.Since(t0).Round(time.Second))

	// On the host's engine, of this project dir (a host path).
	got, err := engineCmd("docker", time.Minute, "inspect", "-f", `{{.State.Running}} {{index .Config.Labels "vmchamp.project"}}`, m.vmName())
	if err != nil || got != "true "+m.dir {
		t.Errorf("the machine on the host's engine: %v %q, want %q", err, got, "true "+m.dir)
	}
	out, err = b.exec(t, sshTimeout, "ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.alias(), "cat /work/mark")
	if err != nil || strings.TrimSpace(out) != mark {
		t.Errorf("ssh from the box: %v, want %q\n%s", err, mark, indent(out))
	}
	if st := b.stateJSON(t); st.State != "running" || st.Backend != engine.BackendContainer {
		t.Errorf("unattended status in the box: %+v", st)
	}

	// Removed: the engine's check below.
	out, err = b.rmTerminal(t, 3*time.Minute, "rm", "--force", m.name)
	if err != nil {
		t.Fatalf("rm %s in the box: %v\n%s", m.name, err, indent(tail(out, 20)))
	}
	if got, err := engineCmd("docker", time.Minute, "ps", "-a", "-q", "--filter", "name=^"+m.vmName()+"$"); err != nil || got != "" {
		t.Errorf("after rm the host's engine still has %s: %v %q", m.vmName(), err, got)
	}
	m.mu.Lock()
	m.removed = true
	m.mu.Unlock()
}

// builderOnlyStory: /dev/kvm passed in, no engine socket. start takes
// the vm backend's way without an engine: it bootstraps the QEMU
// builder, boots it and starts building the base in it. The test stops
// there, removing the box (and with it vmchamp and QEMU): the rest takes
// minutes (about 4.5 here with a new builder), and the machine itself
// cannot boot in a box: virtiofsd's sandbox needs unshare, which
// Docker's seccomp profile refuses. The builder gets a cache of its own
// in the root, a kept cache stays out of it.
func builderOnlyStory(t *testing.T, img string) {
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "hpc"})
	b := newBox(t, m, img, boxOpts{kvm: true, cache: filepath.Join(live.root, "box", m.name, "cache")})
	// Machines can run (the vm backend's), none made yet.
	if it, ok := b.selfJSON(t).item("machines"); ok && it.Status == "error" {
		t.Errorf("self status with /dev/kvm and no engine: machines %+v", it)
	}
	if st := b.stateJSON(t); st.State != "none" || st.Error != nil {
		t.Errorf("unattended status with /dev/kvm and no engine: %+v", st)
	}
	t0 := time.Now()
	tm, err := b.term(t, buildTimeout, false, "start", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	defer tm.wait(time.Second)
	defer b.remove()
	// A terminal's screen: keywords only (the builder's name, its
	// phases' words), the wording is cmd/vmchamp's.
	tm.expect(t, time.Minute, `vmchamp-builder-vm`)
	tm.expect(t, 8*time.Minute, `vmchamp-builder-vm\s+started\b`)
	t.Logf("the builder runs after %v", time.Since(t0).Round(time.Second))
	tm.expect(t, 3*time.Minute, `\bbuilding\b`)
	t.Logf("the base build began after %v: stopping", time.Since(t0).Round(time.Second))
	if hasTag(tm.text(), "error") {
		t.Errorf("start said an error:\n%s", indent(tm.text()))
	}
}

// hostBoxImage is the box's image on the host's Docker, built if
// missing: vmchamp-e2e-hostbox:<hash of its recipe>.
func hostBoxImage(t *testing.T) string {
	t.Helper()
	sum := sha256.Sum256([]byte(hostBoxDockerfile))
	img := "vmchamp-e2e-hostbox:" + hex.EncodeToString(sum[:6])
	if _, err := engineCmd("docker", time.Minute, "image", "inspect", "-f", "{{.Id}}", img); err == nil {
		return img
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "build", "-q", "-t", img, "-")
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+engineHost("docker"), "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
	cmd.Stdin = strings.NewReader(hostBoxDockerfile)
	t0 := time.Now()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building %s: %v\n%s", img, err, indent(string(out)))
	}
	t.Logf("built %s in %v", img, time.Since(t0).Round(time.Second))
	return img
}

// boxOpts is what a box has of the host.
type boxOpts struct {
	kvm    bool   // /dev/kvm (and vhost-vsock, vhost-net)
	engine bool   // the host's Docker socket, DOCKER_HOST
	cache  string // XDG_CACHE_HOME in the box; "": the run's
	// devHost: a dev container's own host name and network namespace
	// (not the host's): with engine, docker-outside-of-docker.
	devHost string
	// own are dirs of the run that are the box's own (a tmpfs there),
	// not the host's.
	own []string
}

// box is a throwaway container that stands for a host, for m.
type box struct {
	name string
	m    *machine
	env  []string // vmchamp's in the box
}

// newBox starts m's box (sleep infinity, under docker's init); the
// test's cleanup removes it, with all that runs in it.
func newBox(t *testing.T, m *machine, img string, o boxOpts) *box {
	t.Helper()
	b := &box{name: "vmchamp-e2e-box-" + m.name, m: m}
	dir := filepath.Join(live.root, "box", m.name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The user, by uid: ssh and ssh-keygen want a passwd entry.
	uid, gid := os.Getuid(), os.Getgid()
	passwd := fmt.Sprintf("root:x:0:0:root:/root:/bin/sh\nu%d:x:%d:%d::%s:/bin/sh\n", uid, uid, gid, live.home)
	group := fmt.Sprintf("root:x:0:\ng%d:x:%d:\n", gid, gid)
	for f, s := range map[string]string{"passwd": passwd, "group": group} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	network := []string{"--network", "host"}
	if o.devHost != "" {
		network = []string{"--hostname", o.devHost}
	}
	args := []string{"run", "-d", "--init", "--name", b.name, "--label", boxLabel + "=" + live.root}
	args = append(append(args, network...), "--user", fmt.Sprintf("%d:%d", uid, gid),
		"-v", filepath.Join(dir, "passwd")+":/etc/passwd:ro", "-v", filepath.Join(dir, "group")+":/etc/group:ro",
		"-v", live.root+":"+live.root, "-v", live.run+":"+live.run)
	if !strings.HasPrefix(live.cache+"/", live.root+"/") {
		args = append(args, "-v", live.cache+":"+live.cache)
	}
	for _, d := range o.own {
		args = append(args, "--tmpfs", fmt.Sprintf("%s:uid=%d,gid=%d,mode=0700", d, uid, gid))
	}
	// As on a host: the tun device is there (a container machine gets
	// vmchamp's network).
	if usable("/dev/net/tun") {
		args = append(args, "--device", "/dev/net/tun")
	}
	var env []string
	for _, kv := range m.env {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "DOCKER_HOST", k == "VMCHAMP_ENGINE", k == "PATH":
		case k == "XDG_CACHE_HOME" && o.cache != "":
		case k == "HOME", k == "EDITOR", k == "PAGER", k == "TERM", k == "WAYLAND_DISPLAY", k == "LANG",
			strings.HasPrefix(k, "XDG_"), strings.HasPrefix(k, "DOCKER_"), strings.HasPrefix(k, "VMCHAMP_"):
			env = append(env, kv)
		}
	}
	env = append(env, "PATH="+live.fakeBin+":"+boxPATH, "USER=u"+strconv.Itoa(uid))
	if o.cache != "" {
		if err := os.MkdirAll(o.cache, 0o755); err != nil {
			t.Fatal(err)
		}
		env = append(env, "XDG_CACHE_HOME="+o.cache)
	}
	if o.kvm {
		for _, dev := range []string{"/dev/kvm", "/dev/vhost-vsock", "/dev/vhost-net"} {
			if g, ok := fileGID(dev); ok {
				args = append(args, "--device", dev, "--group-add", strconv.Itoa(g))
			}
		}
	}
	if o.engine {
		sock, ok := strings.CutPrefix(engineHost("docker"), "unix://")
		g, found := fileGID(sock)
		if !ok || !found {
			t.Skipf("DOCKER_HOST %s is not a unix socket here", engineHost("docker"))
		}
		args = append(args, "-v", sock+":"+sock, "--group-add", strconv.Itoa(g))
		env = append(env, "DOCKER_HOST="+engineHost("docker"))
	}
	b.env = env
	args = append(args, img, "sleep", "infinity")
	if out, err := engineCmd("docker", time.Minute, args...); err != nil {
		t.Fatalf("starting the box %s: %v\n%s", b.name, err, indent(out))
	}
	t.Cleanup(b.remove)
	return b
}

// remove removes the box, killing what runs in it.
func (b *box) remove() {
	engineCmd("docker", time.Minute, "rm", "-f", b.name)
}

// execArgs is docker exec's argv for argv in the box, in m's dir.
func (b *box) execArgs(flags []string, env []string, argv ...string) []string {
	a := append([]string{"docker", "exec", "-w", b.m.dir}, flags...)
	for _, kv := range append(append([]string{}, b.env...), env...) {
		a = append(a, "-e", kv)
	}
	return append(append(a, b.name), argv...)
}

// hostEnv is the docker CLI's on the host.
func (b *box) hostEnv() []string {
	return append(os.Environ(), "DOCKER_HOST="+engineHost("docker"), "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
}

// exec runs argv in the box, stdin empty, and returns its output.
func (b *box) exec(t testing.TB, timeout time.Duration, argv ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	a := b.execArgs(nil, nil, argv...)
	cmd := exec.CommandContext(ctx, a[0], a[1:]...)
	cmd.Env = b.hostEnv()
	cmd.WaitDelay = 10 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	t0 := time.Now()
	err := cmd.Run()
	text := clean(out.String())
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %v: %w", timeout, err)
	}
	b.m.record(fmt.Sprintf("$ (box) %s (%v, err %v)\n%s", strings.Join(argv, " "), time.Since(t0).Round(100*time.Millisecond), err, text))
	t.Logf("%s: (box) %s: %v%s", b.m.name, strings.Join(argv, " "), time.Since(t0).Round(100*time.Millisecond), errText(err))
	return text, err
}

// run runs vmchamp args in the box.
func (b *box) run(t testing.TB, timeout time.Duration, args ...string) (string, error) {
	t.Helper()
	return b.exec(t, timeout, append([]string{live.bin}, args...)...)
}

// term runs vmchamp args in the box from a terminal of the host; tty:
// vmchamp's too (docker exec -it), else it has none (as run's).
func (b *box) term(t testing.TB, timeout time.Duration, tty bool, args ...string) (*term, error) {
	var flags, env []string
	if tty {
		flags, env = []string{"-it"}, []string{"TERM=xterm-256color"}
	}
	return newTermCmd(b.m, timeout, b.hostEnv(), b.execArgs(flags, env, append([]string{live.bin}, args...)...))
}

// rmTerminal is rmTerminal in the box.
func (b *box) rmTerminal(t testing.TB, timeout time.Duration, args ...string) (string, error) {
	tm, err := b.term(t, timeout, true, args...)
	if err != nil {
		return "", err
	}
	return tm.answerYes()
}

// usable tells whether the user may read and write the device dev.
func usable(dev string) bool {
	return syscall.Access(dev, 6) == nil // R_OK|W_OK
}

// fileGID is the group of the file p.
func fileGID(p string) (int, bool) {
	var st syscall.Stat_t
	if syscall.Stat(p, &st) != nil {
		return 0, false
	}
	return int(st.Gid), true
}
