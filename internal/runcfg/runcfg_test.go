package runcfg

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestParseMemory(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "4096": 4096 << 20, "512m": 512 << 20, "4g": 4 << 30, "4G": 4 << 30, "8 GiB": 8 << 30, "9.5 GiB": 9728 << 20, "512 MiB": 512 << 20, "4gb": 4 << 30} {
		if got, err := ParseMemory(in); err != nil || got != want {
			t.Errorf("ParseMemory(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"x", "-1", "4t", "0", "0.1m", "NaN", "Inf g"} {
		if _, err := ParseMemory(bad); err == nil {
			t.Errorf("ParseMemory(%q): expected error", bad)
		}
	}
}

// The one reader of MemTotal.
func TestMemTotal(t *testing.T) {
	if n := parseMemTotal(strings.NewReader("MemFree: 1 kB\nMemTotal:       32617348 kB\n")); n != 32617348<<10 {
		t.Errorf("MemTotal %d", n)
	}
	if n := parseMemTotal(strings.NewReader("garbage")); n != 0 {
		t.Errorf("garbage: %d", n)
	}
	if _, err := os.Stat("/proc/meminfo"); err == nil && HostMemory() <= 0 {
		t.Errorf("HostMemory = %d", HostMemory())
	}
}

func TestSSHConfig(t *testing.T) {
	c := SSHConfig(SSHHost{Name: "proj-dev", User: "dev", Port: 2222, IdentityFile: "~/.ssh/id_ed25519"})
	for _, want := range []string{"Host proj-dev.vmchamp\n", "Port 2222\n", "User dev\n", "IdentityFile \"~/.ssh/id_ed25519\"\n", "UserKnownHostsFile /dev/null\n"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q in:\n%s", want, c)
		}
	}
	if !HasInclude("", "Host *\nInclude ~/.ssh/vmchamp/*.conf\n", IncludeLine) || HasInclude("", "Include ~/.ssh/other/*\n", IncludeLine) {
		t.Error("HasInclude wrong")
	}
}

// Every host of the entry ends in .vmchamp, none is the bare project
// name: a project never shadows a real host of that name.
func TestSSHConfigAliasSuffix(t *testing.T) {
	if Alias("", "proj") != "proj.vmchamp" {
		t.Errorf("Alias = %q", Alias("", "proj"))
	}
	c := SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", RootIdentityFile: "/r"})
	var hosts []string
	for _, l := range strings.Split(c, "\n") {
		if h, ok := strings.CutPrefix(l, "Host "); ok {
			hosts = append(hosts, h)
		}
	}
	if want := []string{"proj.vmchamp", "open.proj.vmchamp", "root.proj.vmchamp"}; !slices.Equal(hosts, want) {
		t.Errorf("hosts %q, want %q:\n%s", hosts, want, c)
	}
	// ssh itself: the bare name is not the machine.
	dir := t.TempDir()
	conf := filepath.Join(dir, "proj.conf")
	os.WriteFile(conf, []byte(c), 0o600)
	out, err := exec.Command("ssh", "-G", "-F", conf, "proj").Output()
	if err != nil {
		t.Skipf("ssh -G: %v", err)
	}
	if strings.Contains(string(out), "\nport 2222\n") {
		t.Errorf("ssh -G proj takes the machine's entry:\n%s", out)
	}
}

// The editors' alias never forwards the agent, also where the user's own
// alias does, and also against a "Host *" in the user's config after the
// Include (ssh takes the first value it finds).
func TestSSHConfigOpenAliasNoAgent(t *testing.T) {
	for _, agent := range []bool{true, false} {
		c := SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", AgentSocket: sockIf(agent)})
		blocks := strings.Split(c, "\nHost ")
		if len(blocks) != 3 || !strings.HasPrefix(blocks[1], "proj.vmchamp\n") || !strings.HasPrefix(blocks[2], "open.proj.vmchamp\n") {
			t.Fatalf("agent %v: want blocks proj and open.proj.vmchamp:\n%s", agent, c)
		}
		if got := strings.Contains(blocks[1], "ForwardAgent \"/run/a/m-proj.sock\"\n"); got != agent {
			t.Errorf("agent %v: proj forwards: %v\n%s", agent, got, c)
		}
		if !strings.Contains(blocks[2], "  ForwardAgent no\n") || strings.Contains(blocks[2], "ForwardAgent yes") {
			t.Errorf("agent %v: open.proj.vmchamp:\n%s", agent, c)
		}
		for _, want := range []string{"Port 2222\n", "User dev\n", "IdentityFile \"/k\"\n"} {
			if !strings.Contains(blocks[2], want) {
				t.Errorf("open.proj.vmchamp lacks %q", want)
			}
		}
	}
	if OpenAlias("", "proj") != "open.proj.vmchamp" {
		t.Errorf("OpenAlias = %q", OpenAlias("", "proj"))
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "proj.conf"), []byte(SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, AgentSocket: sockIf(true)})), 0o600)
	user := filepath.Join(dir, "config")
	os.WriteFile(user, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  ForwardAgent yes\n"), 0o600)
	for alias, want := range map[string]string{"proj.vmchamp": "/run/a/m-proj.sock", "open.proj.vmchamp": "no"} {
		out, err := exec.Command("ssh", "-G", "-F", user, alias).Output()
		if err != nil {
			t.Fatalf("ssh -G %s: %v", alias, err)
		}
		if !strings.Contains(string(out), "\nforwardagent "+want+"\n") {
			t.Errorf("ssh -G %s: want forwardagent %s:\n%s", alias, want, out)
		}
		if !strings.Contains(string(out), "\nport 2222\n") {
			t.Errorf("ssh -G %s: port:\n%s", alias, out)
		}
	}
}

// root.NAME.vmchamp: root, the root key alone, never the agent, also
// against a user's "Host *" that forwards the agent and names other keys.
// No root key: no root alias.
func TestSSHConfigRootAlias(t *testing.T) {
	if RootAlias("", "proj") != "root.proj.vmchamp" {
		t.Errorf("RootAlias = %q", RootAlias("", "proj"))
	}
	if c := SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k"}); strings.Contains(c, "root.proj") {
		t.Errorf("no root key, yet:\n%s", c)
	}
	pc := ProxyCommand("/bin/vmchamp", "ssh-stdio", "vmchamp-proj")
	for _, h := range []SSHHost{
		{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", RootIdentityFile: "/r", AgentSocket: sockIf(true)},
		{Name: "proj", User: "dev", IdentityFile: "/k", RootIdentityFile: "/r", ProxyCommand: pc},
	} {
		c := SSHConfig(h)
		blocks := strings.Split(c, "\nHost ")
		if len(blocks) != 4 || !strings.HasPrefix(blocks[3], "root.proj.vmchamp\n") {
			t.Fatalf("want blocks proj, open.proj.vmchamp, root.proj.vmchamp:\n%s", c)
		}
		root := blocks[3]
		for _, want := range []string{"  User root\n", "  IdentityFile \"/r\"\n", "  IdentitiesOnly yes\n", "  ForwardAgent no\n"} {
			if !strings.Contains(root, want) {
				t.Errorf("root.proj.vmchamp lacks %q:\n%s", want, c)
			}
		}
		if strings.Contains(root, "/k\n") || strings.Contains(root, "User dev") || strings.Contains(blocks[1], "/r\n") || strings.Contains(blocks[2], "/r\n") {
			t.Errorf("keys or users mixed up:\n%s", c)
		}
		if h.ProxyCommand != "" && !strings.Contains(root, "  ProxyCommand "+pc+"\n") {
			t.Errorf("root.proj.vmchamp without the machine's route:\n%s", c)
		}
		if h.Port != 0 && !strings.Contains(root, "  Port 2222\n") {
			t.Errorf("root.proj.vmchamp without the port:\n%s", c)
		}
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "proj.conf"), []byte(SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", RootIdentityFile: "/r", AgentSocket: sockIf(true)})), 0o600)
	user := filepath.Join(dir, "config")
	os.WriteFile(user, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  ForwardAgent yes\n  IdentityFile /mine\n"), 0o600)
	out, err := exec.Command("ssh", "-G", "-F", user, "root.proj.vmchamp").Output()
	if err != nil {
		t.Fatalf("ssh -G: %v", err)
	}
	for _, want := range []string{"\nuser root\n", "\nforwardagent no\n", "\nidentitiesonly yes\n", "\nidentityfile /r\n", "\nport 2222\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("ssh -G root.proj.vmchamp: want %q:\n%s", want, out)
		}
	}
	// ssh adds the IdentityFile of "Host *" too; IdentitiesOnly keeps the agent's keys out, /r comes first.
	if i, j := strings.Index(string(out), "\nidentityfile /r\n"), strings.Index(string(out), "\nidentityfile /mine\n"); j >= 0 && j < i {
		t.Errorf("ssh -G root.proj.vmchamp: /mine before /r:\n%s", out)
	}
}

// X11: no entry forwards it, even against a "Host *" that does; -X stays
// untrusted (even with Debian's ForwardX11Trusted yes), -Y trusted.
func TestSSHConfigX11(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "proj.conf"), []byte(SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", RootIdentityFile: "/r"})), 0o600)
	user := filepath.Join(dir, "config")
	os.WriteFile(user, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  ForwardX11Trusted yes\n"), 0o600)
	userX := filepath.Join(dir, "configx")
	os.WriteFile(userX, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  ForwardX11 yes\n  ForwardX11Trusted yes\n"), 0o600)
	for _, c := range []struct {
		config, alias, flag, x11, trusted string
	}{
		{user, "proj.vmchamp", "", "no", "no"},
		{user, "proj.vmchamp", "-X", "yes", "no"},
		{user, "proj.vmchamp", "-Y", "yes", "yes"},
		{userX, "proj.vmchamp", "", "yes", "no"}, // the user's own choice
		{userX, "open.proj.vmchamp", "", "no", "no"},
		{userX, "root.proj.vmchamp", "", "no", "no"},
	} {
		args := []string{"-G", "-F", c.config}
		if c.flag != "" {
			args = append(args, c.flag)
		}
		out, err := exec.Command("ssh", append(args, c.alias)...).Output()
		if err != nil {
			t.Fatalf("ssh %v: %v", args, err)
		}
		if !strings.Contains(string(out), "\nforwardx11 "+c.x11+"\n") || !strings.Contains(string(out), "\nforwardx11trusted "+c.trusted+"\n") {
			t.Errorf("ssh %v %s: want forwardx11 %s, forwardx11trusted %s:\n%s", args, c.alias, c.x11, c.trusted, out)
		}
	}
}

func TestEnsureRootKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	home := t.TempDir()
	_, user, err := EnsureKey(home)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "vmchamp", "keys")
	priv, pub, err := EnsureRootKey(dir)
	if err != nil || priv != filepath.Join(dir, "root_ed25519") || !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " vmchamp root") || pub == user {
		t.Fatalf("EnsureRootKey = %q, %q, %v", priv, pub, err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir: %v %v", fi, err)
	}
	if fi, err := os.Stat(priv); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key: %v %v", fi, err)
	}
	if _, pub2, err := EnsureRootKey(dir); err != nil || pub2 != pub {
		t.Errorf("second call must reuse the key: %q, %v", pub2, err)
	}
}

func TestSSHConfigProxyCommand(t *testing.T) {
	pc := ProxyCommand("/opt/my tools/vmchamp", "ssh-stdio", "--engine", "unix:///run/docker.sock", "it's%")
	if want := `'/opt/my tools/vmchamp' ssh-stdio --engine unix:///run/docker.sock 'it'\''s%%'`; pc != want {
		t.Errorf("ProxyCommand = %s\nwant           %s", pc, want)
	}
	c := SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", ProxyCommand: pc})
	if !strings.Contains(c, "  ProxyCommand "+pc+"\n") || strings.Contains(c, "HostName") || strings.Contains(c, "Port ") {
		t.Errorf("entry:\n%s", c)
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	path := filepath.Join(t.TempDir(), "proj.conf")
	os.WriteFile(path, []byte(c), 0o600)
	out, err := exec.Command("ssh", "-G", "-F", path, "proj.vmchamp").Output()
	if err != nil {
		t.Fatalf("ssh -G: %v", err)
	}
	// ssh -G prints the command as ssh has it, %% not yet expanded.
	if !strings.Contains(string(out), "\nproxycommand "+pc+"\n") {
		t.Errorf("ssh -G:\n%s", out)
	}
}

func TestEnsureInclude(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".ssh", "config")
	// No ~/.ssh at all: it is made, with the line alone.
	if added, err := EnsureInclude(home, IncludeLine); err != nil || !added {
		t.Fatalf("new: %v, %v", added, err)
	}
	if b, _ := os.ReadFile(conf); !strings.HasSuffix(string(b), IncludeLine+"\n") {
		t.Errorf("new config: %q", b)
	}
	// There already: untouched.
	if added, err := EnsureInclude(home, IncludeLine); err != nil || added {
		t.Errorf("again: %v, %v", added, err)
	}
	// A config of its own behind a symlink: the line on top, the rest
	// kept, the link a link, the target's mode kept.
	target := filepath.Join(home, "dotfiles-config")
	os.WriteFile(target, []byte("Host x\n  User me\n"), 0o644)
	os.Remove(conf)
	os.Symlink(target, conf)
	if added, err := EnsureInclude(home, IncludeLine); err != nil || !added {
		t.Fatalf("symlink: %v, %v", added, err)
	}
	b, _ := os.ReadFile(target)
	if s := string(b); !strings.Contains(s, IncludeLine+"\n\nHost x\n  User me\n") || strings.Index(s, "Host x") < strings.Index(s, IncludeLine) {
		t.Errorf("symlinked config: %q", s)
	}
	if fi, err := os.Lstat(conf); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("not a link any more: %v", err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if es, _ := os.ReadDir(home); len(es) != 2 { // .ssh and the target, no temp left
		t.Errorf("left %v", es)
	}
}

func TestEnsureKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	home := t.TempDir()
	priv, pub, err := EnsureKey(home)
	if err != nil || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("EnsureKey = %q, %q, %v", priv, pub, err)
	}
	if _, pub2, err := EnsureKey(home); err != nil || pub2 != pub {
		t.Errorf("second call must reuse the key: %q, %v", pub2, err)
	}
}

// Two first starts at once: one key, made once, both get it.
func TestEnsureKeyConcurrent(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	home := t.TempDir()
	const n = 8
	pubs := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { _, pubs[i], errs[i] = EnsureKey(home) })
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || pubs[i] != pubs[0] {
			t.Errorf("call %d: %q, %v (first: %q)", i, pubs[i], errs[i], pubs[0])
		}
	}
}

// LV-2: the main block pins ForwardAgent (no unless the setting says
// yes) and ProxyJump none, ahead of a user's "Host *" with ForwardAgent
// yes and a jump host, which ssh would otherwise take.
func TestSSHConfigPinned(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	for _, agent := range []bool{false, true} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "proj.conf"), []byte(SSHConfig(SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", AgentSocket: sockIf(agent)})), 0o600)
		user := filepath.Join(dir, "config")
		os.WriteFile(user, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  ForwardAgent yes\n  ProxyJump jump.example\n"), 0o600)
		out, err := exec.Command("ssh", "-G", "-F", user, "proj.vmchamp").Output()
		if err != nil {
			t.Fatalf("ssh -G: %v", err)
		}
		want := "\nforwardagent no\n"
		if agent {
			want = "\nforwardagent /run/a/m-proj.sock\n"
		}
		if !strings.Contains(string(out), want) {
			t.Errorf("agent %v: want %q:\n%s", agent, want, out)
		}
		if strings.Contains(string(out), "jump.example") {
			t.Errorf("agent %v: the user's jump host applies:\n%s", agent, out)
		}
	}
}

// HF-5: a key path with a space and % reads back as it is; what cannot be
// quoted is refused.
func TestSSHConfigPaths(t *testing.T) {
	key := "/home/a b/50%d/k"
	h := SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: key, RootIdentityFile: "/r x/k", HostKeyAlias: "vmchamp-proj", KnownHostsFile: "/home/a b/50%d/proj.known_hosts"}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	c := SSHConfig(h)
	if !strings.Contains(c, "  IdentityFile \"/home/a b/50%%d/k\"\n") || !strings.Contains(c, "  IdentityFile \"/r x/k\"\n") {
		t.Errorf("paths not quoted:\n%s", c)
	}
	if _, err := exec.LookPath("ssh"); err == nil {
		dir := t.TempDir()
		conf := filepath.Join(dir, "c")
		os.WriteFile(conf, []byte(c), 0o600)
		out, err := exec.Command("ssh", "-G", "-F", conf, "proj.vmchamp").Output()
		// ssh -G shows IdentityFile before % expansion (doubled), UserKnownHostsFile after it.
		if err != nil || !strings.Contains(string(out), "\nidentityfile /home/a b/50%%d/k\n") || !strings.Contains(string(out), "\nuserknownhostsfile /home/a b/50%d/proj.known_hosts\n") {
			t.Errorf("ssh -G: %v\n%s", err, out)
		}
	}
	for _, bad := range []string{"/a\nHost *\n ProxyCommand x", "/a\"b", "/a\\b", "/a/${HOME}/k", "/a\tb"} {
		ok := SSHHost{Name: "proj", User: "dev", IdentityFile: "/k", HostKeyAlias: "vmchamp-proj", KnownHostsFile: "/kh"}
		b := ok
		b.IdentityFile = bad
		if err := b.Check(); err == nil {
			t.Errorf("%q: no error", bad)
		}
		b = ok
		b.RootIdentityFile = bad
		if err := b.Check(); err == nil {
			t.Errorf("root %q: no error", bad)
		}
		b = ok
		b.KnownHostsFile = bad
		if err := b.Check(); err == nil {
			t.Errorf("known_hosts %q: no error", bad)
		}
	}
	ok := SSHHost{Name: "proj", User: "dev", IdentityFile: "/k", HostKeyAlias: "vmchamp-proj", KnownHostsFile: "/kh"}
	if err := ok.Check(); err != nil {
		t.Errorf("good: %v", err)
	}
	for _, bad := range []SSHHost{{IdentityFile: "/k", KnownHostsFile: "/kh"}, {IdentityFile: "/k", HostKeyAlias: "a b", KnownHostsFile: "/kh"}, {IdentityFile: "/k", HostKeyAlias: "a"},
		{IdentityFile: "/k", HostKeyAlias: "a", KnownHostsFile: "/kh", ProxyCommand: ProxyCommand("/opt/x\nHost *\n  ProxyCommand evil", "internal", "ssh-stdio")}} {
		if err := bad.Check(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	// audit2 SSH-1: Name and User go into the entry as they are; a
	// newline in either would add options (LocalCommand) of its own.
	for _, c := range []struct{ name, user string }{
		{"proj", "a\nProxyCommand x"}, {"proj", "a\n  PermitLocalCommand yes"}, {"proj", "a b"}, {"proj", `a"b`}, {"proj", ""},
		{"x\ny", "dev"}, {"x y", "dev"}, {"", "dev"}, {"Proj", "dev"},
	} {
		b := ok
		b.Name, b.User = c.name, c.user
		if err := b.Check(); err == nil {
			t.Errorf("name %q, user %q: no error", c.name, c.user)
		}
	}
}

// auth = ssh: the entry forwards the machine's proxy socket, never the
// editors' or root's alias; Check refuses a socket path ssh cannot hold.
func TestSSHConfigAgentSocket(t *testing.T) {
	h := SSHHost{Name: "proj", User: "dev", Port: 2222, IdentityFile: "/k", AgentSocket: "/run/user/1000/vmchamp/auth/ssh/m-proj.sock", RootIdentityFile: "/r"}
	c := SSHConfig(h)
	blocks := strings.Split(c, "\nHost ")
	if len(blocks) != 4 || !strings.Contains(blocks[1], "  ForwardAgent \"/run/user/1000/vmchamp/auth/ssh/m-proj.sock\"\n  IdentityAgent \"/run/user/1000/vmchamp/auth/ssh/m-proj.sock\"\n") {
		t.Fatalf("entry:\n%s", c)
	}
	for _, b := range blocks[2:] {
		if !strings.Contains(b, "  ForwardAgent no\n") || strings.Contains(b, "IdentityAgent") {
			t.Errorf("open/root forward:\n%s", b)
		}
	}
	h.HostKeyAlias, h.KnownHostsFile = "vmchamp-proj", "/kh"
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	h.AgentSocket = "/x/${HOME}/s"
	if err := h.Check(); err == nil {
		t.Error("${ in the socket path taken")
	}
}

// sockIf is a machine's proxy socket if agent, else none.
func sockIf(agent bool) string {
	if agent {
		return "/run/a/m-proj.sock"
	}
	return ""
}
