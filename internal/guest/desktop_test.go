package guest

import (
	"bytes"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The session is valid sh for every shell a machine may run it with.
func TestDesktopSessionParses(t *testing.T) {
	for _, sh := range []string{"sh", "dash", "bash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		c := exec.Command(sh, "-n")
		c.Stdin = strings.NewReader(desktopSession)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v\n%s", sh, err, out)
		}
	}
	if strings.Contains(desktopResources, `"`) || strings.Contains(desktopResources, "'") {
		t.Error("the X resources have a quote")
	}
}

// Security: Xvnc listens on a Unix socket of the user's only (0600),
// never on TCP: no VNC port, no X11 over TCP. -SecurityTypes None is
// only safe so. Fails if a TCP listener comes back.
func TestDesktopNoTCP(t *testing.T) {
	xvnc := desktopSession[strings.Index(desktopSession, "Xvnc :"):]
	xvnc = xvnc[:strings.Index(xvnc, "&\n")]
	for _, want := range []string{"Xvnc :20 ", "-rfbport -1", "-nolisten tcp", `-rfbunixpath "$sock"`, "-rfbunixmode 0600", "-SecurityTypes None"} {
		if !strings.Contains(xvnc, want) {
			t.Errorf("Xvnc's line has no %q:\n%s", want, xvnc)
		}
	}
	for _, bad := range []string{"-localhost", "-listen tcp", "-rfbunixmode 0666", "-rfbunixmode 0660"} {
		if strings.Contains(xvnc, bad) {
			t.Errorf("Xvnc's line has %q:\n%s", bad, xvnc)
		}
	}
	if m := regexp.MustCompile(`-rfbport +[0-9]`).FindString(xvnc); m != "" {
		t.Errorf("Xvnc gets a TCP port: %q", m)
	}
	if !slices.Equal(desktopTCPPorts, []int{5920, 6020}) {
		t.Errorf("guarded ports %v", desktopTCPPorts)
	}
}

// Security (DSK-5): only the user's programs may use the display: Xvnc
// gets a fresh cookie (-auth, a 0600 file made under umask 077), the
// session's programs get it in XAUTHORITY, the user's uid is let in
// without it (xhost si:localuser), and every family installs xhost.
func TestDesktopSessionAuth(t *testing.T) {
	xvnc := desktopSession[strings.Index(desktopSession, "Xvnc :"):]
	xvnc = xvnc[:strings.Index(xvnc, "&\n")]
	if !strings.Contains(xvnc, `-auth "$auth"`) {
		t.Errorf("Xvnc's line has no -auth:\n%s", xvnc)
	}
	pre := desktopSession[:strings.Index(desktopSession, "Xvnc :")]
	for _, want := range []string{"auth=$dir/" + DesktopAuthName, `rm -f "$auth"`, "umask 077", "xauth -q -f \"$auth\" add :20 MIT-MAGIC-COOKIE-1 ", "/dev/urandom", `export XAUTHORITY="$auth"`} {
		if !strings.Contains(pre, want) {
			t.Errorf("no %q before Xvnc:\n%s", want, pre)
		}
	}
	post := desktopSession[strings.Index(desktopSession, "export DISPLAY="):]
	if !strings.Contains(post, `xhost "+si:localuser:$(id -un)"`) || strings.Contains(desktopSession, "xhost +\n") || strings.Contains(desktopSession, "xhost + ") {
		t.Errorf("xhost:\n%s", post)
	}
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for fam, pkg := range map[string]string{"debian": "x11-xserver-utils", "fedora": "xhost", "rhel": "xorg-x11-server-utils", "arch": "xorg-xhost"} {
		if !slices.Contains(c["desktop"].Packages[fam], pkg) {
			t.Errorf("%s: no %s (xhost) in %q", fam, pkg, c["desktop"].Packages[fam])
		}
	}
}

// The start check finds a listening TCP socket on a guarded port, in
// tcp and tcp6 tables, on any address, and ignores other states and
// ports.
func TestTCPListens(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1720 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1 0000000000000000 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2 1 0000000000000000 100 0 0 10 0
   2: 0100007F:1784 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 3 1 0000000000000000 20 4 30 10 -1
`
	// 0x1720 = 5920 listening; 0x1784 = 6020 only connected.
	if got := tcpListens(strings.NewReader(table), desktopTCPPorts); !slices.Equal(got, []int{5920}) {
		t.Errorf("got %v, want [5920]", got)
	}
	const tcp6 = `  sl  local_address                         remote_address                        st
   0: 00000000000000000000000000000000:1784 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000 0 4 1
`
	if got := tcpListens(strings.NewReader(tcp6), desktopTCPPorts); !slices.Equal(got, []int{6020}) {
		t.Errorf("tcp6: got %v, want [6020]", got)
	}
	if got := tcpListens(strings.NewReader("garbage\n\n"), desktopTCPPorts); got != nil {
		t.Errorf("garbage: %v", got)
	}
}

// The wallpaper is vmchamp's own, a small JPEG (the public repo keeps
// pictures small).
func TestDesktopWallpaper(t *testing.T) {
	if !bytes.HasPrefix(desktopWallpaper, []byte{0xff, 0xd8, 0xff}) || len(desktopWallpaper) > 200<<10 {
		t.Errorf("embedded wallpaper: %d bytes", len(desktopWallpaper))
	}
}

// The feature desktop: Xvnc, IceWM, xterm, xrdb and DejaVu on every
// family, EPEL on rhel, refused on alma10 (requires and notHere), and its
// script installs vmchamp-desktop as a call of the guest binary.
func TestDesktopFeature(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	f := c["desktop"]
	if f == nil {
		t.Fatal("no feature desktop")
	}
	for _, fam := range []string{"debian", "fedora", "rhel", "arch"} {
		pkgs := strings.Join(f.Packages[fam], " ")
		for _, want := range []string{"tigervnc", "icewm", "xterm", "dejavu"} {
			if !strings.Contains(pkgs, want) {
				t.Errorf("%s: no %s in %q", fam, want, pkgs)
			}
		}
	}
	if !slices.Equal(f.EnableRepos["rhel"], []string{"epel"}) {
		t.Errorf("rhel repos %v", f.EnableRepos["rhel"])
	}
	if f.NotHere["almalinux-10"] == "" {
		t.Error("alma10 not refused at install")
	}
	if f.Requires == nil || !slices.ContainsFunc(f.Requires.Unfit, func(u Unfit) bool { return slices.Contains(u.Linux, "alma10") }) {
		t.Error("alma10 not unfit")
	}
	for _, m := range [][2]string{{"vm", "debian"}, {"container", "debian"}, {"container", "alma9"}} {
		if why := f.Requires.Fits(m[0], m[1]); why != "" {
			t.Errorf("%v: %s", m, why)
		}
	}
	if why := f.Requires.Fits("vm", "alma10"); why == "" {
		t.Error("fits alma10")
	}
	s := f.Script["default"]
	if !strings.Contains(s, DesktopCommand) || !strings.Contains(s, `/.vmchamp/vmchamp internal guest desktop "$@"`) {
		t.Errorf("script:\n%s", s)
	}
}

// The feature writes vmchamp-desktop's bash completion: every action of
// its usage and --help complete as the first word, nothing after it.
func TestDesktopCompletion(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	script := c["desktop"].Script["default"]
	_, rest, ok := strings.Cut(script, "completions/vmchamp-desktop <<'END'\n")
	comp, _, ok2 := strings.Cut(rest, "\nEND\n")
	if !ok || !ok2 {
		t.Fatalf("no completion in the feature's script:\n%s", script)
	}
	run := func(words string) string {
		sh := comp + "\nCOMP_WORDS=(" + words + "); COMP_CWORD=$((${#COMP_WORDS[@]}-1)); _vmchamp_desktop; echo \"${COMPREPLY[*]}\"\n"
		out, err := exec.Command("bash", "--norc", "--noprofile", "-c", sh).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", words, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got, want := run("vmchamp-desktop ''"), "start stop status socket --help"; got != want {
		t.Errorf("first word: %q, want %q", got, want)
	}
	if got := run("vmchamp-desktop st"); got != "start stop status" {
		t.Errorf("st: %q", got)
	}
	if got := run("vmchamp-desktop start ''"); got != "" {
		t.Errorf("after start: %q", got)
	}
	// Every action the usage names completes.
	first, _, _ := strings.Cut(DesktopUsage, "\n")
	for _, a := range strings.Split(strings.TrimPrefix(first, "usage: vmchamp-desktop "), "|") {
		if !strings.Contains(" "+run("vmchamp-desktop ''")+" ", " "+a+" ") {
			t.Errorf("usage action %q does not complete", a)
		}
	}
}
