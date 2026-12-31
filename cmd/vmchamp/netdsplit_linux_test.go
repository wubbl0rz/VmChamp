package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// dnsFrame is a DNS question for name from the guest to netd, as a frame of
// QEMU's stream.
func dnsFrame(t *testing.T, name string) []byte {
	t.Helper()
	q, err := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
	if err != nil {
		t.Fatal(err)
	}
	udp := binary.BigEndian.AppendUint16(nil, 40000)
	udp = binary.BigEndian.AppendUint16(udp, 53)
	udp = binary.BigEndian.AppendUint16(udp, uint16(8+len(q)))
	udp = append(append(udp, 0, 0), q...) // no checksum
	ip := []byte{0x45, 0, 0, 0, 0, 1, 0, 0, 64, 17, 0, 0, 10, 0, 2, 15, 10, 0, 2, 1}
	binary.BigEndian.PutUint16(ip[2:], uint16(len(ip)+len(udp)))
	sum := uint32(0)
	for i := 0; i < len(ip); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(ip[i:]))
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	binary.BigEndian.PutUint16(ip[10:], ^uint16(sum))
	eth := append([]byte{0x5a, 0x94, 0xef, 0xe4, 0x0c, 0xdd, 0x52, 0x54, 0, 1, 2, 3, 8, 0}, append(ip, udp...)...)
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(eth))), eth...)
}

func awaitNetd(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out: " + what)
		}
	}
}

// netd's two processes as start runs them: filtered works, an edit of the
// rules counts at once, refusals land in the bridge log and the record,
// the half that sees the guest's frames is confined and knows nothing of
// the user's environment, and it ends with the other, even a killed one.
func TestNetdSplit(t *testing.T) {
	if !engine.HasLandlock() {
		t.Skip("no Landlock")
	}
	dir, err := os.MkdirTemp("", "ns") // short: unix sockets
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	conf, run := filepath.Join(dir, "conf"), filepath.Join(dir, "run")
	os.MkdirAll(filepath.Join(conf, "projects"), 0o700)
	os.MkdirAll(run, 0o700)
	rules, deny := filepath.Join(conf, "projects", "p.rules"), filepath.Join(dir, "p.bridge.log")
	os.WriteFile(rules, []byte("allow name/https github.com:443\n"), 0o600)
	ssh, port, err := netd.BindLoopback()
	if err != nil {
		t.Fatal(err)
	}
	defer ssh.Close()
	sock, ctl := filepath.Join(run, "net.sock"), filepath.Join(run, "netd.sock")
	cmd := exec.Command(os.Args[0], "internal", "netd", "--socket", sock, "--control", ctl, "--mode", "filtered",
		"--rules", rules, "--deny-log", deny, "--log", filepath.Join(dir, "netd.log"),
		"--forward-fd", fmt.Sprintf("3@127.0.0.1:%d=22", port))
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "VMCHAMP_DIR="+filepath.Join(dir, "v"), "SSH_AUTH_SOCK=/secret-agent")
	cmd.ExtraFiles = []*os.File{ssh}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { cmd.Wait(); close(gone) }()
	defer func() {
		cmd.Process.Kill()
		<-gone
		if t.Failed() {
			b, _ := os.ReadFile(filepath.Join(dir, "netd.log"))
			d, _ := os.ReadFile(deny)
			t.Logf("stderr: %s\nlog: %s\nbridge log: %s", errOut.String(), b, d)
		}
	}()
	awaitNetd(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })
	ctx := context.Background()
	if m, err := netd.QueryMode(ctx, ctl); m != "filtered" || err != nil {
		t.Fatalf("mode %q, %v", m, err)
	}

	// The caged half.
	kids, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", cmd.Process.Pid))
	child := 0
	for _, k := range kids {
		b, _ := os.ReadFile(k)
		if f := strings.Fields(string(b)); len(f) > 0 {
			child, _ = strconv.Atoi(f[0])
		}
	}
	if child == 0 {
		t.Fatal("no caged netd")
	}
	if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", child)); !bytes.Contains(b, []byte("\x00netd-caged\x00")) {
		t.Errorf("the child is %q", b)
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", child)); err != nil || bytes.Contains(b, []byte("SSH_AUTH_SOCK")) || bytes.Contains(b, []byte("HOME=")) {
		t.Errorf("its environment (%v): %q", err, b)
	}
	st, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", child))
	for _, w := range []string{"NoNewPrivs:\t1", "Seccomp:\t2", "Seccomp_filters:\t2"} {
		if !strings.Contains(string(st), w) {
			t.Errorf("its status lacks %q", w)
		}
	}

	// Refusals: the bridge log and the record, both the keeper's files.
	vm, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	go io.Copy(io.Discard, vm)
	vm.Write(dnsFrame(t, "evil.example.org."))
	awaitNetd(t, "the refusal in the bridge log", func() bool {
		b, _ := os.ReadFile(deny)
		return strings.Contains(string(b), "netd: deny dns evil.example.org")
	})
	awaitNetd(t, "the record", func() bool {
		s, err := blocks.Load(blocks.Path(rules))
		return err == nil && len(s.Targets) == 1 && s.Targets[0].Target == "evil.example.org"
	})

	// An edit counts from the next look on, by a rename too.
	tmp := rules + ".new"
	os.WriteFile(tmp, []byte("allow name/https github.com:443\nallow name/https gitlab.com:443\n"), 0o600)
	want := time.Now().Add(-time.Hour).Truncate(time.Second)
	os.Chtimes(tmp, want, want)
	os.Rename(tmp, rules)
	if fs, err := netd.QueryFiles(ctx, ctl); err != nil || !fs["rules"].Equal(want) {
		t.Errorf("files %v, %v; want the rules of %s", fs, err, want)
	}
	awaitNetd(t, "the reload in the bridge log, by the user's path", func() bool {
		b, _ := os.ReadFile(deny)
		return strings.Contains(string(b), "rules "+rules+": 2 rules") && !strings.Contains(string(b), run)
	})
	for _, m := range []string{"internet", "all", "filtered"} {
		if _, err := netd.Control(ctx, ctl, "mode "+m); err != nil {
			t.Errorf("mode %s: %v", m, err)
		}
	}
	if _, err := netd.Control(ctx, ctl, "blocked clear"); err != nil {
		t.Error(err)
	}
	awaitNetd(t, "the record cleared", func() bool { _, err := os.Stat(blocks.Path(rules)); return os.IsNotExist(err) })

	cmd.Process.Kill()
	<-gone
	awaitNetd(t, "the caged netd's end", func() bool { return syscall.Kill(child, 0) != nil })
}

// The wire takes known messages of a bounded size only.
func TestNetdWire(t *testing.T) {
	var b bytes.Buffer
	w := &netdWire{w: &b}
	if err := w.send(netdMsgDeny, bytes.Repeat([]byte("x"), 100<<10)); err != nil {
		t.Fatal(err)
	}
	if typ, m, err := readNetdMsg(&b); typ != netdMsgDeny || len(m) != 64<<10 || err != nil {
		t.Errorf("%q, %d bytes, %v", typ, len(m), err)
	}
	for _, m := range []string{"x\x00\x00\x00\x00", "d\x7f\xff\xff\xff", "r\x00\x00\x00\x01a"} {
		if _, _, err := readNetdMsg(strings.NewReader(m)); err == nil {
			t.Errorf("%q taken", m)
		}
	}
	if got := oneLogLine("a\nb\x1b[31m\xc2\x9bz"); got != "a?b?[31m?z" {
		t.Errorf("log line %q", got)
	}
}

// The copies follow the originals: gone, unreadable, features added and
// removed; other files beside them are not copied.
func TestNetdCopies(t *testing.T) {
	conf, dir := t.TempDir(), filepath.Join(t.TempDir(), "c")
	put := func(name, s string) {
		p := filepath.Join(conf, name)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("projects/p.rules", "a")
	put("projects/p.toml", "secret")
	put("projects/q.rules", "other")
	put("ssh-keys/k", "secret")
	put("features/f.toml", "f")
	f, err := newNetdCopies(dir, filepath.Join(conf, "projects/p.rules"))
	if err != nil {
		t.Fatal(err)
	}
	tree := func() string {
		var out []string
		filepath.WalkDir(dir, func(p string, e os.DirEntry, _ error) error {
			if !e.IsDir() {
				b, err := os.ReadFile(p)
				if err != nil {
					b = []byte("!")
				}
				rel, _ := filepath.Rel(dir, p)
				out = append(out, rel+"="+string(b))
			}
			return nil
		})
		return strings.Join(out, " ")
	}
	check := func(want string) {
		t.Helper()
		f.sync()
		if got := tree(); got != want {
			t.Errorf("copies %q, want %q", got, want)
		}
	}
	check("features/f.toml=f projects/p.rules=a")
	put("projects/p.rules", "b") // the same size, at once
	put("groups", "g")
	put("features/h.toml", "h")
	check("features/f.toml=f features/h.toml=h groups=g projects/p.rules=b")
	os.Remove(filepath.Join(conf, "features/f.toml"))
	os.Remove(filepath.Join(conf, "groups"))
	os.Chmod(filepath.Join(conf, "projects/p.rules"), 0)
	check("features/h.toml=h projects/p.rules=!")
	os.Chmod(filepath.Join(conf, "projects/p.rules"), 0o600)
	check("features/h.toml=h projects/p.rules=b")
	f.remove()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the copies stay")
	}
}

// A rule the user took away does not live on in the caged netd's copy when
// that cannot be renewed; if it cannot be removed either, that netd ends.
func TestNetdCopiesStale(t *testing.T) {
	conf, run := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(conf, "projects"), 0o700)
	rules := filepath.Join(conf, "projects", "p.rules")
	write := func(s string) {
		if err := os.WriteFile(rules, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("allow github.com\n")
	f, err := newNetdCopies(filepath.Join(run, "netd-files"), rules)
	if err != nil {
		t.Fatal(err)
	}
	var log, back bytes.Buffer
	killed := false
	k := &netdKeeper{files: f, deny: io.Discard, log: func(s string) { log.WriteString(s + "\n") }, ready: make(chan struct{}), kill: func() { killed = true }}
	sync := func() {
		back.Reset()
		k.serve(io.NopCloser(bytes.NewReader([]byte{netdMsgSync, 0, 0, 0, 0})), &back)
	}

	// The new copy cannot be written (its temporary name is a dir): as ENOSPC.
	tmp := f.rules() + "~"
	os.MkdirAll(filepath.Join(tmp, "x"), 0o700)
	write("# nothing\n")
	sync()
	if b, err := os.ReadFile(f.rules()); err == nil || back.Len() != 1 || killed || !strings.Contains(log.String(), "nothing is allowed") {
		t.Fatalf("the old copy: %q, answered %q, killed %v, log %q", b, back.String(), killed, log.String())
	}
	os.RemoveAll(tmp)
	sync()
	if b, _ := os.ReadFile(f.rules()); string(b) != "# nothing\n" {
		t.Fatalf("not renewed once it could be: %q", b)
	}

	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	dir := filepath.Dir(f.rules())
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	write("deny github.com\n")
	sync()
	if !killed || back.Len() != 0 {
		t.Fatalf("killed %v, answered %q", killed, back.String())
	}
}
