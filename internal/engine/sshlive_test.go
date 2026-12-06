//go:build sshlive

// Live check of SSHRun, SSHWaitLogin and ServeSSHUnix against a real
// sshd with dockerd behind it (a docker:dind container with sshd): WP6_ADDR
// its ssh host:port, WP6_KEY the key, WP6_DIR a dir for the socket.
// The container: docker:dind plus openssh-server and sudo, a user vmchamp
// (in group docker, NOPASSWD sudo, the key authorized, its "!" password
// made "*"), AllowTcpForwarding local (Alpine's "no" denies streamlocal
// too); run --privileged -p 127.0.0.1::22.
//
//	go test -tags sshlive -count=1 -v -run Live ./internal/engine/
package engine

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveSSH(t *testing.T) {
	addr, key, dir := os.Getenv("WP6_ADDR"), os.Getenv("WP6_KEY"), os.Getenv("WP6_DIR")
	if addr == "" {
		t.Skip("no WP6_ADDR")
	}
	ctx := context.Background()
	dials := 0
	tg := &SSHTarget{User: "vmchamp", KeyFile: key, AnyHostKey: true, Dial: func(ctx context.Context) (net.Conn, error) {
		dials++
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	defer tg.Close()

	start := time.Now()
	if err := SSHWaitLogin(ctx, tg, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	t.Logf("SSHWaitLogin: ok after %s, %d dials", time.Since(start).Round(100*time.Millisecond), dials)

	run := func(o SSHRunOptions) (string, error) {
		var out bytes.Buffer
		if o.Stdout == nil {
			o.Stdout = &out
		}
		err := SSHRun(ctx, tg, o)
		return strings.TrimSpace(out.String()), err
	}
	cmd := func(argv ...string) ExecOptions { return ExecOptions{Command: argv} }
	before := dials
	out, err := run(SSHRunOptions{ExecOptions: cmd("id", "-un")})
	t.Logf("sudo id -un: %q %v", out, err)
	out, err = run(SSHRunOptions{ExecOptions: cmd("id", "-un"), NoSudo: true})
	t.Logf("no sudo id -un: %q %v", out, err)
	o := cmd("id", "-un")
	o.User = "vmchamp"
	out, err = run(SSHRunOptions{ExecOptions: o})
	t.Logf("sudo -u vmchamp id -un: %q %v", out, err)
	o = cmd("pwd")
	o.WorkDir = "/etc"
	out, err = run(SSHRunOptions{ExecOptions: o})
	t.Logf("pwd in /etc: %q %v", out, err)
	out, err = run(SSHRunOptions{ExecOptions: cmd("sh", "-c", "echo it's out; echo it's err >&2; exit 7")})
	var xe *ExecError
	t.Logf("exit 7, streamed: %q %v (ExecError %v)", out, err, errors.As(err, &xe) && xe.Code == 7)
	err = SSHRun(ctx, tg, SSHRunOptions{ExecOptions: cmd("sh", "-c", "echo collected >&2; exit 42")})
	t.Logf("exit 42, collected: %v (ExecError %v)", err, errors.As(err, &xe) && xe.Code == 42)
	err = SSHRun(ctx, tg, SSHRunOptions{ExecOptions: cmd("sh", "-c", "kill -9 $$")})
	t.Logf("killed: %v", err)
	out, err = run(SSHRunOptions{ExecOptions: cmd("tr", "a-z", "A-Z"), Stdin: strings.NewReader("stdin works\n")})
	t.Logf("stdin through tr: %q %v", out, err)
	err = SSHRun(ctx, tg, SSHRunOptions{ExecOptions: cmd("sudo", "-n", "-u", "nobody", "true"), NoSudo: true})
	t.Logf("nested sudo as vmchamp: %v", err)
	t.Logf("runs reused the client: %d new dials", dials-before)
	cctx, cancel := context.WithTimeout(ctx, time.Second)
	start = time.Now()
	err = SSHRun(cctx, tg, SSHRunOptions{ExecOptions: cmd("sleep", "30")})
	cancel()
	t.Logf("sleep 30 with a 1 s ctx: %v after %s", err, time.Since(start).Round(100*time.Millisecond))

	sock := filepath.Join(dir, "run", "docker.sock")
	stop, err := ServeSSHUnix(ctx, tg, "/var/run/docker.sock", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	fi, _ := os.Stat(sock)
	t.Logf("serving %s %v", sock, fi.Mode())
	dk := func(stdin string, args ...string) (string, error) {
		c := exec.Command("docker", append([]string{"-H", "unix://" + sock}, args...)...)
		c.Env = append(os.Environ(), "DOCKER_CONFIG="+filepath.Join(dir, "dockercfg"))
		c.Stdin = strings.NewReader(stdin)
		b, err := c.CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	for range 60 {
		if _, err = dk("", "version"); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	out, err = dk("", "version", "--format", "client {{.Client.Version}}, server {{.Server.Version}} {{.Server.Os}}/{{.Server.Arch}}")
	t.Logf("docker version: %s %v", out, err)
	out, err = dk("", "run", "--rm", "hello-world")
	t.Logf("docker run --rm hello-world: %v, says %q", err, hello(out))
	out, err = dk("line one\nline two\n", "run", "-i", "--rm", "alpine", "sh", "-c", "cat; echo stdin closed")
	t.Logf("run -i (attach hijack, half-close): %q %v", out, err)
	_, err = dk("", "run", "-d", "--name", "wp6-t", "alpine", "sleep", "300")
	t.Logf("run -d: %v", err)
	out, err = dk("to exec\n", "exec", "-i", "wp6-t", "sh", "-c", "tr a-z A-Z; echo exit next; exit 3")
	t.Logf("exec -i (exec hijack): %q %v", out, err)
	tty := exec.Command("script", "-qec", "docker -H unix://"+sock+" exec -it wp6-t sh -c 'tty; read l; echo got:$l'", "/dev/null")
	tty.Env = append(os.Environ(), "DOCKER_CONFIG="+filepath.Join(dir, "dockercfg"))
	tty.Stdin = strings.NewReader("typed\n")
	b, err := tty.CombinedOutput()
	t.Logf("exec -it via script: %q %v", strings.TrimSpace(string(b)), err)
	dk("", "rm", "-f", "wp6-t")

	// The ssh connection drops: the next Docker connection reconnects.
	tg.Close()
	out, err = dk("", "version", "--format", "{{.Server.Version}}")
	t.Logf("after dropping the ssh client: %s %v", out, err)
}

// hello is hello-world's greeting line in out.
func hello(out string) string {
	for l := range strings.Lines(out) {
		if strings.Contains(l, "Hello") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}
