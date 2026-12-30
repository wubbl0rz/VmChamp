package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/openshift/imagebuilder"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func TestBaseDockerfile(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}
	df, hash := BaseDockerfile(p, Debian, Host{}, false)
	for _, want := range []string{
		"FROM " + Debian.From + "\n",
		// docker-clean would delete the package cache bash completes apt install's package names from.
		"RUN echo '::vmchamp::step base packages' && echo '::vmchamp::phase apt update' && rm -f /etc/apt/apt.conf.d/docker-clean && " + aptGet + " update && echo '::vmchamp::phase install' && " + aptGet + " install -y",
		"&& echo '::vmchamp::phase clean up' && apt-get clean && apt-cache gencaches >/dev/null",
		"install -y --no-install-recommends systemd dbus sudo ",
		" libatomic1 xauth && echo '::vmchamp::phase clean up'",
		"RUN echo '::vmchamp::step user champ' && { getent group 1000 >/dev/null || groupadd -g 1000 champ; } && useradd",
		"systemctl mask systemd-networkd-wait-online.service NetworkManager-wait-online.service",
		"useradd -m -u 1000 -g 1000 -N -s /bin/bash champ && mkdir -p /work && chown champ:1000 /work\n",
		"RUN set -e; echo '::vmchamp::step ssh and boot'; umask 022;",
		"'AuthorizedKeysFile /etc/ssh/authorized_keys/%u' 'X11Forwarding yes' 'AddressFamily inet' 'AcceptEnv VMCHAMP_THEME' 'SetEnv GIT_OPTIONAL_LOCKS=0' > /etc/ssh/sshd_config.d/10-vmchamp.conf;",
		// Filtered mode's script, run only by Setup in that mode: Debian has nothing to pin.
		"printf '%s\\n' '#!/bin/sh' '# vmchamp: network mode filtered, run by Setup' 'set -e' > /opt/vmchamp/pin-repos; chmod 755 /opt/vmchamp/pin-repos;",
		"rm -f /etc/ssh/ssh_host_*; rm -f /usr/sbin/policy-rc.d;",
		"'ExecStart=/usr/bin/ssh-keygen -A'",
		"'ExecStart=/opt/vmchamp/set-hostname'",
		"systemctl enable ssh.service vmchamp-host-keys.service vmchamp-hostname.service;",
		// How it was shut down, for the host (ShutdownFile).
		"'Before=reboot.target' '[Service]' 'Type=oneshot' 'ExecStart=/bin/sh -c '\\''mkdir -p /var/lib/vmchamp && echo reboot > /var/lib/vmchamp/shutdown'\\''' '[Install]' 'WantedBy=reboot.target' > /etc/systemd/system/vmchamp-shutdown-reboot.service;",
		"'WantedBy=poweroff.target' > /etc/systemd/system/vmchamp-shutdown-poweroff.service;",
		"'WantedBy=halt.target' > /etc/systemd/system/vmchamp-shutdown-halt.service;",
		"printf '%s\\n' 'r /var/lib/vmchamp/shutdown' > /etc/tmpfiles.d/vmchamp-shutdown.conf;",
		"systemctl enable vmchamp-shutdown-reboot.service vmchamp-shutdown-poweroff.service vmchamp-shutdown-halt.service\n",
		"ENTRYPOINT []\nCMD [\"/sbin/init\"]\nSTOPSIGNAL SIGRTMIN+3\n",
		"\nLABEL " + BaseUserLabel + "=champ:1000:1000 " + BaseDistroLabel + "=debian " + BaseVariantLabel + "=" + BaseVariant(Host{}) + " " + HashLabel + "=" + hash + "\n",
	} {
		if !strings.Contains(df, want) {
			t.Errorf("missing %q in:\n%s", want, df)
		}
	}
	// What differs between machines is not in the image.
	for _, not := range []string{"NOPASSWD", "sudoers", "authorized_keys/$u\"", "git config", "/opt/vmchamp/home", "USER max", "vmchamp-seed-home", "vmchamp-script"} {
		if strings.Contains(df, not) {
			t.Errorf("%q in:\n%s", not, df)
		}
	}
	if _, err := imagebuilder.ParseDockerfile(strings.NewReader(df)); err != nil {
		t.Errorf("does not parse: %v\n%s", err, df)
	}
	// The vm step's apt-get clean deletes the package cache too: it is made again.
	if vm, _ := BaseDockerfile(p, Debian, Host{}, true); !strings.Contains(vm, VMKernelPath) ||
		strings.Count(vm, "apt-get clean && apt-cache gencaches >/dev/null") != 2 {
		t.Errorf("the vm base does not make apt's package cache again after each apt-get clean:\n%s", vm)
	}
	// The same for every project of the user, not for another user.
	other := *p
	other.Dir, other.Name = "/q", "q"
	if _, h := BaseDockerfile(&other, Debian, Host{}, false); h != hash {
		t.Error("base hash must not depend on the project")
	}
	if _, h := BaseDockerfile(&other, Debian, Host{GitName: "x", GitEmail: "y"}, false); h != hash {
		t.Error("base hash must not depend on the git identity")
	}
	other.UID = 1001
	if _, h := BaseDockerfile(&other, Debian, Host{}, false); h == hash {
		t.Error("base hash must change with the uid")
	}
	other.UID = 1000
	other.GID = 1001
	if _, h := BaseDockerfile(&other, Debian, Host{}, false); h == hash {
		t.Error("base hash must change with the gid")
	}

	// The variant follows timezone and locale only, not the git identity.
	v := BaseVariant(Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"})
	if BaseVariant(Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8", GitName: "x"}) != v || len(v) != 8 {
		t.Errorf("variant %q", v)
	}
	for _, h := range []Host{{}, {Timezone: "Pacific/Fiji", Locale: "de_DE.UTF-8"}, {Timezone: "Europe/Berlin", Locale: "C.UTF-8"}, {Timezone: "Europe/Berlin"}} {
		if BaseVariant(h) == v {
			t.Errorf("%+v: the same variant as Europe/Berlin de_DE.UTF-8", h)
		}
	}

	under := *p
	under.Name = "my_proj"
	if got := Hostname(&under); got != "my-proj" {
		t.Errorf("Hostname(my_proj) = %q, want my-proj", got)
	}
}

// The machine user's primary group is the host gid even when it differs
// from the uid (LDAP, openSUSE's users 100): virtiofsd refuses any other
// gid, and containers would write another group's files.
func TestBaseUserGroup(t *testing.T) {
	for _, gid := range []int{1001, 100} {
		g := strconv.Itoa(gid)
		p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: gid}
		for _, d := range slices.Concat(Distros, MoreDistros) {
			for _, vm := range []bool{false, true} {
				df, _ := BaseDockerfile(p, d, Host{}, vm)
				step := userStep(t, df)
				for _, want := range []string{
					"{ getent group " + g + " >/dev/null || groupadd -g " + g + " champ; }",
					"useradd -m -u 1000 -g " + g + " -N -s /bin/bash champ",
					"chown champ:" + g + " /work",
				} {
					if !strings.Contains(step, want) {
						t.Errorf("gid %d, %s vm %v: no %q in %q", gid, d.Name, vm, want, step)
					}
				}
				if strings.Contains(step, " -U ") {
					t.Errorf("gid %d, %s: a group of the uid (-U): %q", gid, d.Name, step)
				}
				if !strings.Contains(df, BaseUserLabel+"=champ:1000:"+g+" ") {
					t.Errorf("gid %d, %s: label without the gid", gid, d.Name)
				}
			}
		}
	}

	// An existing group with the gid is kept, else one is made.
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 100}
	df, _ := BaseDockerfile(p, Debian, Host{}, false)
	step := userStep(t, df)
	for _, tc := range []struct {
		groups string // getent's groups
		want   string
	}{
		{"100", "useradd -m -u 1000 -g 100 -N -s /bin/bash champ\nmkdir -p /work\nchown champ:100 /work\n"},
		{"", "groupadd -g 100 champ\nuseradd -m -u 1000 -g 100 -N -s /bin/bash champ\nmkdir -p /work\nchown champ:100 /work\n"},
	} {
		bin := t.TempDir()
		log := filepath.Join(bin, "log")
		stub := func(name, body string) {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		stub("getent", `for g in `+tc.groups+`; do [ "$2" = "$g" ] && exit 0; done; exit 2`)
		for _, c := range []string{"groupadd", "useradd", "mkdir", "chown"} {
			stub(c, `echo "`+c+` $*" >> `+log)
		}
		cmd := exec.Command("/bin/sh", "-c", step)
		cmd.Env = []string{"PATH=" + bin}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("groups %q: %v\n%s", tc.groups, err, out)
		}
		b, _ := os.ReadFile(log)
		if string(b) != tc.want {
			t.Errorf("groups %q: ran\n%s\nwant\n%s", tc.groups, b, tc.want)
		}
	}
}

// userStep is the user's RUN step of df, without RUN.
func userStep(t *testing.T, df string) string {
	t.Helper()
	for _, l := range strings.Split(df, "\n") {
		if s, ok := strings.CutPrefix(l, "RUN "+stepMark("user champ")); ok {
			return "true" + s
		}
	}
	t.Fatalf("no user step in:\n%s", df)
	return ""
}

// The machine hash follows the user's base choices, not the project, git
// identity or base instructions (MachineRev covers those).
func TestMachineHash(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	h := Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}
	a := MachineHash(p, Debian, h, true, nil)
	q := *p
	q.Dir, q.Name = "/q", "q"
	if MachineHash(p, Debian, h, true, nil) != a || MachineHash(&q, Debian, h, true, nil) != a ||
		MachineHash(p, Debian, Host{Timezone: h.Timezone, Locale: h.Locale, GitName: "x"}, true, nil) != a {
		t.Error("hash must not change without a change")
	}
	uid := *p
	uid.UID = 1001
	gid := *p
	gid.GID = 100
	tz, loc := h, h
	tz.Timezone, loc.Locale = "Pacific/Fiji", "C.UTF-8"
	for name, other := range map[string]string{
		"distro":    MachineHash(p, Ubuntu, h, true, nil),
		"container": MachineHash(p, Debian, h, false, nil),
		"uid":       MachineHash(&uid, Debian, h, true, nil),
		"gid":       MachineHash(&gid, Debian, h, true, nil),
		"timezone":  MachineHash(p, Debian, tz, true, nil),
		"locale":    MachineHash(p, Debian, loc, true, nil),
	} {
		if other == a {
			t.Errorf("hash must change with the %s", name)
		}
	}
}

// Pins every base's instructions: a change fails until someone decides
// whether to bump MachineRev, then updates baseGolden.
func TestMachineRev(t *testing.T) {
	const rev, baseGolden = 43, "0e752267e18bc8be"
	if runtime.GOARCH != "amd64" {
		t.Skip("the golden hash is amd64's (the kernel packages)")
	}
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}
	sum := sha256.New()
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			df, _ := BaseDockerfile(p, d, Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}, vm)
			sum.Write([]byte(df))
		}
	}
	got := hex.EncodeToString(sum.Sum(nil))[:16]
	switch {
	case MachineRev != rev:
		t.Errorf("MachineRev is %d: set rev to it and baseGolden to %q", MachineRev, got)
	case got != baseGolden:
		t.Errorf("the base instructions changed (%s, was %s). Do the machines made by the old ones lack "+
			"something this vmchamp needs in them? Then bump MachineRev (every machine is replaced) "+
			"and rev here; either way set baseGolden to %q", got, baseGolden, got)
	}
}

// setupMachine runs Setup in a temp dir with logging stubs for git and
// hostname. RepairFile is stubbed too: on a host that is itself a vmchamp
// machine the real one would change the host's newuidmap.
type setupMachine struct {
	t        *testing.T
	dir, log string
	env      []string
}

func newSetupMachine(t *testing.T) *setupMachine {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	m := &setupMachine{t: t, dir: dir, log: filepath.Join(dir, "log")}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{
		"git":      "#!/bin/sh\necho \"git $*\" >> " + m.log + "\n",
		"hostname": "#!/bin/sh\necho \"hostname $*\" >> " + m.log + "\n",
		"gpasswd":  "#!/bin/sh\necho \"gpasswd $*\" >> " + m.log + "\n",
		// The user is in groups sudo and docker, and others.
		"id":     "#!/bin/sh\necho \"$3 sudo users docker\"\n",
		"repair": "#!/bin/sh\necho \"repair $*\" >> " + m.log + "\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.env = []string{"PATH=" + bin + ":" + os.Getenv("PATH")}
	return m
}

// run runs Setup(mc) with its paths moved.
func (m *setupMachine) run(mc Machine) {
	m.t.Helper()
	s := Setup(mc)
	for _, r := range [][2]string{
		{"/etc/ssh/authorized_keys", filepath.Join(m.dir, "keys")},
		{hostnameFile, filepath.Join(m.dir, "vmchamp", "hostname")},
		{path0(hostnameFile), filepath.Join(m.dir, "vmchamp")},
		{"/etc/hostname", filepath.Join(m.dir, "hostname")},
		{"/etc/hosts", filepath.Join(m.dir, "hosts")},
		{path0(podmanConfFile), filepath.Join(m.dir, "containers")},
		{GuestUSBRule, filepath.Join(m.dir, "rules.d", "70-vmchamp-guest-usb.rules")},
		{oldUSBRule, filepath.Join(m.dir, "rules.d", "70-vmchamp-usb.rules")},
		{"/etc/sudoers.d", filepath.Join(m.dir, "sudoers.d")},
		{"/usr/share/vmchamp", filepath.Join(m.dir, "share")},
		{setuidOffFile, filepath.Join(m.dir, "setuid-off")},
		// Never a real user's home; the test user stands in for the user.
		{`h=$(awk -F: -v u="$u" '$1==u{print $6}' /etc/passwd)`, "h=" + filepath.Join(m.dir, "home")},
		{seedAs, ""},
		{RepairFile, filepath.Join(m.dir, "bin", "repair")},
		{`chown "$u" ` + ThemeFile + ";", ""}, {ThemeFile, filepath.Join(m.dir, "theme")},
	} {
		if !strings.Contains(s, r[0]) {
			m.t.Fatalf("Setup has no %q", r[0])
		}
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	// NoSudo's setuid scan sees only the test dir, never the real programs.
	moved := make([]string, len(SetuidKeep))
	for i, f := range SetuidKeep {
		moved[i] = m.dir + f
	}
	ids := strconv.Itoa(os.Getuid() + 1)
	s = strings.ReplaceAll(s, `case "$f" in `+strings.Join(SetuidKeep, "|")+")", `case "$f" in `+strings.Join(moved, "|")+")")
	s = strings.ReplaceAll(s, "find "+setuidRoot+" -xdev -path "+PodmanStorageDir+" ", "find "+m.dir+" -xdev -path "+m.dir+PodmanStorageDir+" ")
	s = strings.ReplaceAll(s, " -uid -"+setuidSysIDs+" ", " -uid -"+ids+" ")
	s = strings.ReplaceAll(s, " -gid -"+setuidSysIDs+" ", " -gid -"+strconv.Itoa(os.Getgid()+1)+" ")
	s = strings.ReplaceAll(s, "mkdir -p "+path0(setuidOffFile)+";", "mkdir -p "+m.dir+";")
	if strings.Contains(s, "find / ") || strings.Contains(s, "-uid -"+setuidSysIDs+" ") {
		m.t.Fatal("Setup's setuid programs not moved")
	}
	cmd := exec.Command("sh", "-c", s)
	cmd.Env = m.env
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		m.t.Fatalf("setup: %v %s", err, out)
	}
	if !strings.Contains(m.read("log"), "repair --start\n") {
		m.t.Fatal("setup did not run the repair script")
	}
}

func (m *setupMachine) read(name string) string {
	b, err := os.ReadFile(filepath.Join(m.dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func path0(p string) string { return filepath.Dir(p) }

// Setup installs key, git identity and hostname idempotently, and removes an unset git identity.
func TestSetup(t *testing.T) {
	linuxTools(t)
	m := newSetupMachine(t)
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA it's me\n", Hostname: "my-proj", GitName: "Max O'Neil", GitEmail: "max@example.org"}
	m.run(mc)
	m.run(mc)
	if got := m.read("keys/vmchamp-nobody"); got != "ssh-ed25519 AAAA it's me\n" {
		t.Errorf("key: %q", got)
	}
	if fi, err := os.Stat(filepath.Join(m.dir, "keys", "vmchamp-nobody")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("key mode: %v %v", fi, err)
	}
	if m.read("hostname") != "my-proj\n" || m.read("vmchamp/hostname") != "my-proj\n" {
		t.Errorf("hostname: %q %q", m.read("hostname"), m.read("vmchamp/hostname"))
	}
	if got := m.read("hosts"); got != "127.0.1.1\tmy-proj\n" {
		t.Errorf("hosts, once: %q", got)
	}
	log := m.read("log")
	for _, want := range []string{"git config --system user.name Max O'Neil\n", "git config --system user.email max@example.org\n", "hostname my-proj\n"} {
		if strings.Count(log, want) != 2 {
			t.Errorf("want %q twice in:\n%s", want, log)
		}
	}
	os.Remove(m.log)
	mc.GitName, mc.GitEmail, mc.PubKey = "", "", "ssh-ed25519 BBBB new"
	m.run(mc)
	if got := m.read("keys/vmchamp-nobody"); got != "ssh-ed25519 BBBB new\n" {
		t.Errorf("new key: %q", got)
	}
	if log := m.read("log"); !strings.Contains(log, "git config --system --unset-all user.name\n") || !strings.Contains(log, "git config --system --unset-all user.email\n") {
		t.Errorf("git identity not removed:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "keys", "root")); err == nil {
		t.Error("a root key without RootPubKey")
	}
	// Root's key (ssh root.NAME.vmchamp), 0644 like the user's; gone without one.
	mc.RootPubKey = "ssh-ed25519 RRRR vmchamp root\n"
	m.run(mc)
	if got := m.read("keys/root"); got != "ssh-ed25519 RRRR vmchamp root\n" {
		t.Errorf("root key: %q", got)
	}
	if fi, err := os.Stat(filepath.Join(m.dir, "keys", "root")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("root key mode: %v %v", fi, err)
	}
	mc.RootPubKey = ""
	m.run(mc)
	if _, err := os.Stat(filepath.Join(m.dir, "keys", "root")); err == nil {
		t.Error("root key stays without RootPubKey")
	}
}

// sshd allows only the user and root, root with a key only.
func TestBootStepSSHD(t *testing.T) {
	for _, d := range slices.Concat(Distros, MoreDistros) {
		s := bootStep(d, "max")
		for _, want := range []string{"'PermitRootLogin prohibit-password'", `"AllowUsers $u root"`, "'PasswordAuthentication no'", "'AuthorizedKeysFile /etc/ssh/authorized_keys/%u'"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: bootStep lacks %s", d.Name, want)
			}
		}
		if strings.Contains(s, "PermitRootLogin no") || strings.Contains(s, "PermitRootLogin yes") {
			t.Errorf("%s: other PermitRootLogin", d.Name)
		}
		if !strings.Contains(s, `s/^root:![^:]*:/root:*:/`) {
			t.Errorf("%s: root's password stays locked", d.Name)
		}
	}
}

// The boot script sets the hostname Setup recorded, if any.
func TestHostnameScript(t *testing.T) {
	linuxTools(t)
	m := newSetupMachine(t)
	s := strings.Join(hostnameScript, "\n")
	for _, r := range [][2]string{
		{hostnameFile, filepath.Join(m.dir, "recorded")},
		{"/etc/hostname", filepath.Join(m.dir, "hostname")},
		{"/etc/hosts", filepath.Join(m.dir, "hosts")},
	} {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	run := func() {
		t.Helper()
		cmd := exec.Command("sh", "-c", s)
		cmd.Env = m.env
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("%v %s", err, out)
		}
	}
	run()
	if m.read("hostname") != "<missing>" || m.read("log") != "<missing>" {
		t.Error("no recorded name: nothing to do")
	}
	os.WriteFile(filepath.Join(m.dir, "recorded"), []byte("box\n"), 0o644)
	run()
	if m.read("hostname") != "box\n" || m.read("log") != "hostname box\n" || m.read("hosts") != "127.0.1.1\tbox\n" {
		t.Errorf("%q %q %q", m.read("hostname"), m.read("log"), m.read("hosts"))
	}
}

// seedHome seeds a mounted home once and leaves the user's changes and deletions alone.
func TestSeedHome(t *testing.T) {
	linuxTools(t)
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	skel, home := filepath.Join(dir, "skel"), filepath.Join(dir, "home")
	write := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			return "<missing>"
		}
		return string(b)
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Join(seedHome, "\n")
	for old, repl := range map[string]string{
		`h=$(awk -F: -v u="$u" '$1==u{print $6}' /etc/passwd)`: "h=" + home,
		`mountpoint -q "$h"`: "true",
		seedAs:               "",
		"/etc/skel/.":        skel + "/.",
	} {
		if !strings.Contains(script, old) {
			t.Fatalf("seedHome has no %q", old)
		}
		script = strings.ReplaceAll(script, old, repl)
	}
	run := func() {
		t.Helper()
		cmd := exec.Command("sh", "-c", "u="+me.Username+"\n"+script)
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("seedHome: %v %s", err, out)
		}
	}

	write(filepath.Join(skel, ".bashrc"), "skel bashrc")
	write(filepath.Join(skel, ".profile"), "skel profile")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".profile"), "my profile")
	run()
	if read(filepath.Join(home, ".bashrc")) != "skel bashrc" || read(filepath.Join(home, ".profile")) != "my profile" {
		t.Fatal("first start: skeleton not added, or the user's file overwritten")
	}
	if read(filepath.Join(home, HomeSeedMark)) == "<missing>" {
		t.Fatal("no seed mark")
	}

	// The user deletes a file: the next start does not bring it back.
	os.Remove(filepath.Join(home, ".bashrc"))
	run()
	if read(filepath.Join(home, ".bashrc")) != "<missing>" {
		t.Error("the next start must not touch a seeded home")
	}
}

// Host timezone and locale go into the base (quoted) and its hash; none: no step.
func TestDockerfileHost(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	plainBase, plainBaseHash := BaseDockerfile(p, Debian, Host{}, false)
	if strings.Contains(plainBase, "git config") || strings.Contains(plainBase, "locale-gen") || strings.Contains(plainBase, "zoneinfo") {
		t.Errorf("no host settings, but:\n%s", plainBase)
	}
	h := Host{GitName: "Max O'Neil", GitEmail: "max@example.org", Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}
	base, baseHash := BaseDockerfile(p, Debian, h, false)
	if baseHash == plainBaseHash {
		t.Error("hash must change with the host settings")
	}
	for _, want := range []string{
		"\nRUN set -e; echo '::vmchamp::step timezone, locale'; if [ -f '/usr/share/zoneinfo/Europe/Berlin' ]; then ln -sf '/usr/share/zoneinfo/Europe/Berlin' /etc/localtime",
		"grep -qxF 'de_DE.UTF-8 UTF-8' /usr/share/i18n/SUPPORTED",
		"locale-gen && update-locale LANG='de_DE.UTF-8'",
	} {
		if !strings.Contains(base, want) {
			t.Errorf("missing %q in the base:\n%s", want, base)
		}
	}
	if strings.Contains(base, "git config") {
		t.Errorf("the git identity belongs in Setup:\n%s", base)
	}
	if _, err := imagebuilder.ParseDockerfile(strings.NewReader(base)); err != nil {
		t.Errorf("does not parse: %v\n%s", err, base)
	}
	if base, _ := BaseDockerfile(p, Debian, Host{Locale: "C.UTF-8"}, false); !strings.Contains(base, "RUN set -e; echo '::vmchamp::step timezone, locale'; update-locale LANG=C.UTF-8\n") {
		t.Errorf("C.UTF-8 needs no locale-gen:\n%s", base)
	}
}

// vmchamp's vim settings are the file each distro's system vimrc sources
// (a plugin where it sources none), not a ~/.vimrc from /etc/skel.
func TestVimDefaults(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	files := map[string]string{
		"debian": "/etc/vim/vimrc.local", "debian-oldstable": "/etc/vim/vimrc.local",
		"debian-testing": "/etc/vim/vimrc.local", "debian-sid": "/etc/vim/vimrc.local",
		"ubuntu": "/etc/vim/vimrc.local", "ubuntu24": "/etc/vim/vimrc.local", "ubuntu22": "/etc/vim/vimrc.local",
		"fedora": "/etc/vimrc.local", "fedora-rawhide": "/etc/vimrc.local",
		"alma10": "/etc/vimrc.local", "alma9": "/etc/vimrc.local",
		"alma8":   "/usr/share/vim/vimfiles/plugin/vmchamp.vim",
		"arch":    "/usr/share/vim/vimfiles/after/archlinux.vim",
		"cachyos": "/usr/share/vim/vimfiles/after/archlinux.vim",
	}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		want, ok := files[d.Name]
		if !ok {
			t.Errorf("%s: no vim file expected here, add it", d.Name)
			continue
		}
		file, lines := vimDefaults(d)
		if file != want {
			t.Errorf("%s: vim settings in %s, want %s", d.Name, file, want)
		}
		base, _ := BaseDockerfile(p, d, Host{}, false)
		if w := " && mkdir -p " + path.Dir(want) + " && printf '%s\\n' " + quoteAll(lines) + " > " + want + " && "; !strings.Contains(base, w) {
			t.Errorf("%s: missing %q in the base:\n%s", d.Name, w, base)
		}
		if strings.Contains(base, ".vimrc'") || strings.Contains(base, "/etc/skel/.vimrc") {
			t.Errorf("%s: a .vimrc in /etc/skel:\n%s", d.Name, base)
		}
		text := strings.Join(lines, "\n")
		for _, w := range []string{
			"set mouse=\n", "set noswapfile\n",
			"if has('persistent_undo')",
			"call mkdir($HOME . '/.vim/undo', 'p', 0700)", "set undodir=~/.vim/undo// undofile\n",
			"call mkdir($HOME . '/.vim/backup', 'p', 0700)", "set backupdir=~/.vim/backup//\n",
		} {
			if !strings.Contains(text, w) {
				t.Errorf("%s: missing %q in:\n%s", d.Name, w, text)
			}
		}
		// Hooked: defaults.vim first, then skipped, so vim's own load of it
		// (after the system vimrc, without a ~/.vimrc) cannot set mouse=a.
		// A plugin comes after the vimrcs: only what no vimrc set.
		src, skip := strings.Index(text, "source $VIMRUNTIME/defaults.vim"), strings.Index(text, "let g:skip_defaults_vim = 1")
		if plugin := file == vimPlugin; plugin {
			if src >= 0 || skip >= 0 || !strings.Contains(text, "if s:Free('swapfile')") {
				t.Errorf("%s: a plugin sets only what no vimrc set:\n%s", d.Name, text)
			}
		} else if src < 0 || skip < src || strings.Index(text, "set mouse=") < skip || strings.Contains(text, "s:Free") {
			t.Errorf("%s: defaults.vim not sourced before mouse=:\n%s", d.Name, text)
		}
	}
}

// A timezone the base lacks warns with WarnMarker on stderr (shown on the
// host as a warning that stays), and the step goes on.
func TestLocaleStepWarns(t *testing.T) {
	step := localeStep(Debian, Host{Timezone: "Mars/Olympus"})
	script, ok := strings.CutPrefix(strings.TrimSpace(step), "RUN ")
	if !ok {
		t.Fatalf("no RUN step: %q", step)
	}
	var stdout, stderr strings.Builder
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if want := WarnMarker + Debian.Title + " has no timezone Mars/Olympus: the machine keeps UTC\n"; stderr.String() != want {
		t.Errorf("stderr %q, want %q", stderr.String(), want)
	}
}

// No WORKDIR: imagebuilder would archive it and / after every later step.
func TestNoWorkdir(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	base, _ := BaseDockerfile(p, Debian, Host{Timezone: "UTC"}, false)
	if strings.Contains(base, "\nWORKDIR ") {
		t.Errorf("WORKDIR in:\n%s", base)
	}
}

// Every Distro makes a parsable base with its own image, sshd unit, locale handling and hash.
func TestDistros(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	hashes := map[string]string{}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		h := Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}
		base, hash := BaseDockerfile(p, d, h, false)
		if prev, ok := hashes[hash]; ok {
			t.Errorf("%s and %s share the base hash", prev, d.Name)
		}
		hashes[hash] = d.Name
		for _, want := range []string{
			"FROM " + d.From + "\n",
			"> /etc/profile.d/vmchamp-fastfetch.sh",
			"> /etc/profile.d/vmchamp-colorterm.sh",
			"> /etc/skel/.tmux.conf",
			d.locale("de_DE.UTF-8"),
			BaseDistroLabel + "=" + d.Name + " ",
			"systemctl enable " + d.sshUnit + " vmchamp-host-keys.service",
		} {
			if !strings.Contains(base, want) {
				t.Errorf("%s: missing %q in the base:\n%s", d.Name, want, base)
			}
		}
		// No Docker: a project that wants it installs it in its script.
		if pkgs := strings.ReplaceAll(strings.Split(base, "\n")[1], aptDockerClean, ""); strings.Contains(pkgs, "docker") || strings.Contains(pkgs, "moby") {
			t.Errorf("%s: Docker in the base:\n%s", d.Name, base)
		}
		install, _, _ := strings.Cut(base, " && printf ")
		if ff := strings.Contains(install, " fastfetch "); ff == d.noFastfetch {
			t.Errorf("%s: fastfetch installed: %v", d.Name, ff)
		}
		if old := strings.Contains(base, "ChallengeResponseAuthentication no") && strings.Contains(base, "> /tmp/sshd_config"); old != d.oldSSH {
			t.Errorf("%s: old sshd config: %v", d.Name, old)
		}
		if _, err := imagebuilder.ParseDockerfile(strings.NewReader(base)); err != nil {
			t.Errorf("%s: does not parse: %v\n%s", d.Name, err, base)
		}
		if DistroByName(d.Name) != d {
			t.Errorf("DistroByName(%s)", d.Name)
		}
	}
	// iptables-nft where iptables may be legacy, which the machine's kernel
	// cannot run (Docker fails); the other distros are nft already.
	nft := map[*Distro]string{
		Fedora: "/usr/bin/iptables-nft", FedoraRawhide: "/usr/bin/iptables-nft",
		Alma9: "/usr/sbin/iptables-nft", Alma10: "/usr/sbin/iptables-nft",
	}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		base, _ := BaseDockerfile(p, d, Host{}, false)
		pkgs := strings.Split(base, "\n")[1]
		set := " && alternatives --set iptables " + nft[d] + " && "
		if nft[d] == "" {
			if strings.Contains(base, "iptables") {
				t.Errorf("%s: iptables in the base:\n%s", d.Name, pkgs)
			}
			continue
		}
		if !strings.Contains(pkgs, " iptables-nft && ") || !strings.Contains(pkgs, set) {
			t.Errorf("%s: no iptables-nft set as iptables (%q):\n%s", d.Name, set, pkgs)
		}
		if strings.Index(pkgs, set) < strings.Index(pkgs, " install ") {
			t.Errorf("%s: alternatives set before the install:\n%s", d.Name, pkgs)
		}
	}
	// Every boot step: logind unmasked (AlmaLinux masks it) for
	// XDG_RUNTIME_DIR; an empty machine ID so each machine gets its own;
	// no systemd-firstboot (fails without a terminal). After the package
	// steps, which could write a machine ID.
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			base, _ := BaseDockerfile(p, d, Host{}, vm)
			boot := base[strings.Index(base, "::vmchamp::step ssh and boot"):]
			boot = boot[:strings.Index(boot, "\n")]
			want := "; systemctl unmask systemd-logind.service; : > /etc/machine-id; rm -f /var/lib/dbus/machine-id; systemctl mask systemd-firstboot.service;"
			if !strings.Contains(boot, want) {
				t.Errorf("%s (vm %v): boot step without %q:\n%s", d.Name, vm, want, boot)
			}
			if n := strings.Count(base, "systemd-firstboot"); n != 1 {
				t.Errorf("%s (vm %v): systemd-firstboot %d times", d.Name, vm, n)
			}
			if strings.Contains(base, "systemd-logind.service getty") {
				t.Errorf("%s (vm %v): vmStep unmasks logind again", d.Name, vm)
			}
		}
	}
	if DistroByName("windows") != nil {
		t.Error("unknown distro found")
	}
	if !strings.Contains(Fedora.locale("de_DE.UTF-8"), "glibc-langpack-'de'") {
		t.Errorf("fedora locale: %s", Fedora.locale("de_DE.UTF-8"))
	}
}

// Only a cloned machine gets /work as a repo of its own.
func TestSetupClone(t *testing.T) {
	m := Machine{User: "dev", PubKey: "ssh-ed25519 AAAA k", Hostname: "h"}
	if s := Setup(m); strings.Contains(s, "git init") {
		t.Errorf("not cloned, but:\n%s", s)
	}
	m.Clone = true
	s := Setup(m)
	for _, want := range []string{
		`if [ ! -e /work/.git ]; then runuser -u "$u" -- git init -q /work; fi`,
		`runuser -u "$u" -- git -C /work config receive.denyCurrentBranch updateInstead`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("cloned Setup lacks %q:\n%s", want, s)
		}
	}
}

// writeFile writes s to name, making its dir.
func writeFile(t *testing.T, name, s string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(name string) string {
	b, err := os.ReadFile(name)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// inRoot runs sh script s with /etc moved into root and bin first on PATH.
func inRoot(t *testing.T, s, root, bin string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(s, "/etc/", root+"/etc/"))
	cmd.Env = append([]string{"PATH=" + bin + ":" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Only a machine of network mode filtered pins its repositories.
func TestSetupFiltered(t *testing.T) {
	m := Machine{User: "dev", PubKey: "ssh-ed25519 AAAA k", Hostname: "h"}
	if plain := Setup(m); strings.Contains(plain, pinReposFile) || strings.Contains(strings.ToLower(plain), "proxy") {
		t.Errorf("not filtered, but pins or a proxy:\n%s", plain)
	}
	m.Filtered = true
	if s := Setup(m); !strings.HasSuffix(s, "\n"+pinSetup+"\n") {
		t.Errorf("Setup filtered lacks pinSetup:\n%s", s)
	}
}

// Each distro's repoPins pin its repositories to fixed hosts, idempotently.
func TestRepoPins(t *testing.T) {
	linuxTools(t)
	for _, c := range []string{"sh", "sed"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip("no " + c)
		}
	}
	type file struct{ name, before, after string }
	// dnf.conf is left alone.
	dnfConf := file{"dnf/dnf.conf", "# see `man dnf.conf`\n\n[main]\ntsflags=nodocs\n", "# see `man dnf.conf`\n\n[main]\ntsflags=nodocs\n"}
	for _, tc := range []struct {
		d     *Distro
		files []file
	}{
		{Debian, nil},
		{Ubuntu22, nil},
		{Fedora, []file{dnfConf, {"dnf/repos.override.d/80-vmchamp-pins.repo", "", "# vmchamp: network mode filtered, one fixed host per repository\n" +
			"[fedora]\nmetalink=\nbaseurl=https://dl.fedoraproject.org/pub/fedora/linux/releases/$releasever/Everything/$basearch/os/\n" +
			"[updates]\nmetalink=\nbaseurl=https://dl.fedoraproject.org/pub/fedora/linux/updates/$releasever/Everything/$basearch/\n" +
			"[updates-testing]\nmetalink=\nbaseurl=https://dl.fedoraproject.org/pub/fedora/linux/updates/testing/$releasever/Everything/$basearch/\n" +
			"[rawhide]\nmetalink=\nbaseurl=https://dl.fedoraproject.org/pub/fedora/linux/development/rawhide/Everything/$basearch/os/\n" +
			"[fedora-cisco-openh264]\nmetalink=\nbaseurl=https://codecs.fedoraproject.org/openh264/45/$basearch/\n"}}},
		{Alma9, []file{dnfConf,
			{"yum.repos.d/almalinux-baseos.repo",
				"[baseos]\nname=AlmaLinux $releasever - BaseOS\nmirrorlist=https://mirrors.almalinux.org/mirrorlist/$releasever/baseos\n# baseurl=https://repo.almalinux.org/almalinux/$releasever/BaseOS/$basearch/os/\nenabled=1\n\n" +
					"[baseos-source]\nmirrorlist=https://mirrors.almalinux.org/mirrorlist/$releasever/baseos-source\n# baseurl=https://vault.almalinux.org/$releasever/BaseOS/Source/\nenabled=0\n",
				"[baseos]\nname=AlmaLinux $releasever - BaseOS\n#mirrorlist=https://mirrors.almalinux.org/mirrorlist/$releasever/baseos\nbaseurl=https://repo.almalinux.org/almalinux/$releasever/BaseOS/$basearch/os/\nenabled=1\n\n" +
					"[baseos-source]\n#mirrorlist=https://mirrors.almalinux.org/mirrorlist/$releasever/baseos-source\nbaseurl=https://vault.almalinux.org/$releasever/BaseOS/Source/\nenabled=0\n"},
			{"yum.repos.d/epel.repo",
				"[epel]\n#baseurl=https://download.example/pub/epel/$releasever${stream:+s}/Everything/$basearch/\nmetalink=https://mirrors.fedoraproject.org/metalink?repo=epel-$releasever${stream:+s}&arch=$basearch\nenabled=1\n",
				"[epel]\nbaseurl=https://dl.fedoraproject.org/pub/epel/$releasever${stream:+s}/Everything/$basearch/\n#metalink=https://mirrors.fedoraproject.org/metalink?repo=epel-$releasever${stream:+s}&arch=$basearch\nenabled=1\n"},
			{"yum.repos.d/epel-cisco-openh264.repo",
				"[epel-cisco-openh264]\nmetalink=https://mirrors.fedoraproject.org/metalink?repo=epel-cisco-openh264-9&arch=$basearch\nenabled=1\n" +
					"[epel-cisco-openh264-debuginfo]\nmetalink=https://mirrors.fedoraproject.org/metalink?repo=epel-cisco-openh264-debug-9&arch=$basearch\nenabled=0\n",
				"[epel-cisco-openh264]\n#metalink=https://mirrors.fedoraproject.org/metalink?repo=epel-cisco-openh264-9&arch=$basearch\nbaseurl=https://codecs.fedoraproject.org/openh264/epel/9/$basearch/os/\nenabled=1\n" +
					"[epel-cisco-openh264-debuginfo]\n#metalink=https://mirrors.fedoraproject.org/metalink?repo=epel-cisco-openh264-debug-9&arch=$basearch\nenabled=0\n"},
			// A repository of the user's stays as it is.
			{"yum.repos.d/docker-ce.repo", "[docker-ce-stable]\nmirrorlist=https://example.org/m\n", "[docker-ce-stable]\nmirrorlist=https://example.org/m\n"},
		}},
		{Arch, []file{
			{"pacman.d/mirrorlist", "Server = https://fastly.mirror.pkgbuild.com/$repo/os/$arch\nServer = https://geo.mirror.pkgbuild.com/$repo/os/$arch\n", "# vmchamp: network mode filtered\nServer = https://geo.mirror.pkgbuild.com/$repo/os/$arch\n"},
		}},
		{CachyOS, []file{
			{"pacman.d/cachyos-mirrorlist", "Server = https://a.example/repo/$arch/$repo\nServer = https://b.example/repo/$arch/$repo\n", "# vmchamp: network mode filtered\nServer = https://cdn77.cachyos.org/repo/$arch/$repo\n"},
			{"pacman.d/cachyos-v3-mirrorlist", "", "# vmchamp: network mode filtered\nServer = https://cdn77.cachyos.org/repo/$arch_v3/$repo\n"},
			{"pacman.d/cachyos-v4-mirrorlist", "", "# vmchamp: network mode filtered\nServer = https://cdn77.cachyos.org/repo/$arch_v4/$repo\n"},
			{"pacman.d/mirrorlist", "Server = https://fastly.mirror.pkgbuild.com/$repo/os/$arch\n", "# vmchamp: network mode filtered\nServer = https://geo.mirror.pkgbuild.com/$repo/os/$arch\n"},
		}},
	} {
		t.Run(tc.d.Name, func(t *testing.T) {
			dir := t.TempDir()
			root, bin := filepath.Join(dir, "root"), filepath.Join(dir, "bin")
			writeFile(t, filepath.Join(bin, "rpm"), "#!/bin/sh\n[ \"$*\" = '-E %fedora' ] && echo 45\n", 0o755)
			for _, d := range []string{"apt/apt.conf.d", "dnf", "yum.repos.d", "pacman.d"} {
				if err := os.MkdirAll(filepath.Join(root, "etc", d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range tc.files {
				if f.before != "" {
					writeFile(t, filepath.Join(root, "etc", f.name), f.before, 0o644)
				}
			}
			s := strings.Join(pinRepos(tc.d), "\n")
			if !strings.HasPrefix(s, "#!/bin/sh\n") {
				t.Errorf("no #! line:\n%s", s)
			}
			for run := 1; run <= 2; run++ {
				if out, err := inRoot(t, s, root, bin); err != nil || out != "" {
					t.Fatalf("run %d: %v %s", run, err, out)
				}
				for _, f := range tc.files {
					if got := readFile(filepath.Join(root, "etc", f.name)); got != f.after {
						t.Errorf("run %d: %s:\n%s\nwant\n%s", run, f.name, got, f.after)
					}
				}
			}
		})
	}
}

// RepoHostsFor are the hosts the pins name.
func TestRepoHosts(t *testing.T) {
	ubuntu := []string{"archive.ubuntu.com", "security.ubuntu.com"}
	if runtime.GOARCH != "amd64" {
		ubuntu = []string{"ports.ubuntu.com"}
	}
	el := []string{"repo.almalinux.org", "dl.fedoraproject.org", "codecs.fedoraproject.org"}
	want := map[string][]string{
		"debian": {"deb.debian.org"}, "debian-oldstable": {"deb.debian.org"}, "debian-testing": {"deb.debian.org"}, "debian-sid": {"deb.debian.org"},
		"ubuntu": ubuntu, "ubuntu24": ubuntu, "ubuntu22": ubuntu,
		"fedora":         {"dl.fedoraproject.org", "codecs.fedoraproject.org"},
		"fedora-rawhide": {"dl.fedoraproject.org", "codecs.fedoraproject.org"},
		"alma8":          el, "alma9": el, "alma10": el,
		"arch":    {"geo.mirror.pkgbuild.com"},
		"cachyos": {"cdn77.cachyos.org", "geo.mirror.pkgbuild.com"},
	}
	url := regexp.MustCompile(`https?://([a-z0-9.-]+)`)
	for _, d := range slices.Concat(Distros, MoreDistros) {
		got := d.RepoHostsFor(runtime.GOARCH)
		if !slices.Equal(got, want[d.Name]) {
			t.Errorf("%s: RepoHosts %v, want %v", d.Name, got, want[d.Name])
		}
		// Real host names, not sed patterns (escaped dots).
		for _, m := range url.FindAllStringSubmatch(strings.Join(d.repoPins, "\n"), -1) {
			if h := m[1]; strings.Contains(h, ".") && h != "127.0.0.1" && !slices.Contains(got, h) {
				t.Errorf("%s: pinned to %s, not in RepoHosts %v", d.Name, h, got)
			}
		}
		got[0] = "changed"
		if d.RepoHostsFor(runtime.GOARCH)[0] == "changed" {
			t.Errorf("%s: RepoHosts is no copy", d.Name)
		}
	}
	// Ubuntu's hosts depend on the architecture, the others' do not.
	u := DistroByName("ubuntu24")
	if got := u.RepoHostsFor("amd64"); !slices.Equal(got, []string{"archive.ubuntu.com", "security.ubuntu.com"}) {
		t.Errorf("ubuntu24 amd64: %v", got)
	}
	if got := u.RepoHostsFor("arm64"); !slices.Equal(got, []string{"ports.ubuntu.com"}) {
		t.Errorf("ubuntu24 arm64: %v", got)
	}
	if got := DistroByName("debian").RepoHostsFor("arm64"); !slices.Equal(got, []string{"deb.debian.org"}) {
		t.Errorf("debian arm64: %v", got)
	}
}

// EgressProbe passes only if every direct attempt fails or times out,
// and names the ones that did not.
func TestEgressProbe(t *testing.T) {
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	bin := t.TempDir()
	for name, s := range map[string]string{
		// timeout 3 bash -c SCRIPT: bash fails SCRIPTs matching FAIL, timeout those matching SLOW.
		"timeout": "#!/bin/sh\n[ \"$1\" = 3 ] || exit 99\nshift\nIFS='|'\nfor s in $SLOW; do case \"$3\" in *\"$s\"*) exit 124;; esac; done\nexec \"$@\"\n",
		"bash":    "#!/bin/sh\nIFS='|'\nfor s in $FAIL; do case \"$2\" in *\"$s\"*) exit 1;; esac; done\nexit 0\n",
		"getent":  "#!/bin/sh\n[ \"$*\" = 'hosts example.com' ] || exit 99\n[ -z \"$NODNS\" ]\n",
		// A container if CONTAINER; a vsock socket works if VSOCK.
		"systemd-detect-virt": "#!/bin/sh\n[ \"$*\" = -cq ] || exit 99\n[ -n \"$CONTAINER\" ]\n",
		"perl":                "#!/bin/sh\n[ \"$*\" = '-e socket(S,40,1,0)||exit(1)' ] || exit 99\n[ -n \"$VSOCK\" ]\n",
		"python3":             "#!/bin/sh\n[ \"$*\" = \"-c __import__('socket').socket(40,1)\" ] || exit 99\n[ -n \"$VSOCK\" ]\n",
	} {
		writeFile(t, filepath.Join(bin, name), s, 0o755)
	}
	v4, v6 := "/dev/tcp/1.1.1.1/443", "/dev/tcp/2606:4700:4700::1111/443"
	dns := "/dev/tcp/8.8.8.8/53|/dev/udp/8.8.8.8/53"
	run := func(env ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(shPath, "-c", EgressProbe)
		cmd.Env = append([]string{"PATH=" + bin}, env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if xe, ok := err.(*exec.ExitError); ok {
			code = xe.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	if out, code := run("FAIL="+v4+"|"+dns+"|"+v6, "NODNS=1"); code != 0 || out != "" {
		t.Errorf("no network: %d %q", code, out)
	}
	if out, code := run("FAIL="+v4+"|"+v6, "SLOW="+dns, "NODNS=1"); code != 0 || out != "" {
		t.Errorf("a timeout is a failure: %d %q", code, out)
	}
	if out, code := run("FAIL="+v4+"|"+dns, "NODNS=1"); code != 1 || out != "tcp [2606:4700:4700::1111]:443\n" {
		t.Errorf("IPv6 out: %d %q", code, out)
	}
	if out, code := run("FAIL=" + v4 + "|" + dns + "|" + v6); code != 1 || out != "dns example.com\n" {
		t.Errorf("DNS out: %d %q", code, out)
	}
	if out, code := run("FAIL="+v4+"|"+v6+"|/dev/tcp/8.8.8.8/53", "NODNS=1"); code != 1 || out != "dns udp 8.8.8.8:53\n" {
		t.Errorf("DNS over UDP out: %d %q", code, out)
	}
	out, code := run()
	if lines := strings.Split(strings.TrimSpace(out), "\n"); code != 1 || len(lines) != 5 || !slices.Contains(lines, "tcp 1.1.1.1:443") || !slices.Contains(lines, "dns tcp 8.8.8.8:53") {
		t.Errorf("all out: %d %q", code, out)
	}
	// vsock: only in a container, with perl, else python3.
	none := []string{"FAIL=" + v4 + "|" + dns + "|" + v6, "NODNS=1"}
	if out, code := run(append(none, "VSOCK=1")...); code != 0 || out != "" {
		t.Errorf("vsock in a VM: %d %q", code, out)
	}
	if out, code := run(append(none, "CONTAINER=1")...); code != 0 || out != "" {
		t.Errorf("container, no vsock: %d %q", code, out)
	}
	if out, code := run(append(none, "CONTAINER=1", "VSOCK=1")...); code != 1 || out != "vsock\n" {
		t.Errorf("container, vsock (perl): %d %q", code, out)
	}
	os.Remove(filepath.Join(bin, "perl"))
	if out, code := run(append(none, "CONTAINER=1", "VSOCK=1")...); code != 1 || out != "vsock\n" {
		t.Errorf("container, vsock (python3): %d %q", code, out)
	}
	os.Remove(filepath.Join(bin, "python3"))
	if out, code := run(append(none, "CONTAINER=1")...); code != 2 || out != "vmchamp: no perl or python3\n" {
		t.Errorf("container, no perl or python3: %d %q", code, out)
	}
	if out, code := run(none...); code != 0 || out != "" {
		t.Errorf("VM, no perl or python3: %d %q", code, out)
	}
	os.Remove(filepath.Join(bin, "systemd-detect-virt"))
	if out, code := run(); code != 2 || out != "vmchamp: no systemd-detect-virt\n" {
		t.Errorf("no systemd-detect-virt: %d %q", code, out)
	}
	os.Remove(filepath.Join(bin, "getent"))
	if out, code := run(); code != 2 || out != "vmchamp: no getent\n" {
		t.Errorf("no getent: %d %q", code, out)
	}
}

// unitConditions are the conditions of systemd.unit(5) the units use.
var unitConditions = []string{"ConditionVirtualization", "ConditionKernelCommandLine", "ConditionPathExists",
	"ConditionFileIsExecutable", "ConditionFirstBoot"}

// Every unit's Exec*= is an absolute path, its conditions are systemd's.
func TestUnits(t *testing.T) {
	units := map[string][]string{
		"vmchamp-host-keys":  hostKeysUnit,
		"vmchamp-hostname":   hostnameUnit,
		"vmchamp-boot":       VMBootUnit,
		"vmchamp-mounts":     mountsUnit,
		"vmchamp-growfs":     VMGrowfsUnit,
		"vmchamp-ssh-vsock":  vsockSocket,
		"vmchamp-ssh-vsock@": vsockService,
		"vmchamp-reclaimd":   reclaimdUnit,
		"vmchamp-inoded":     inodedUnit,
		"vmchamp-hostname.d": hostnameDropIn,
	}
	for _, tg := range shutdownTargets {
		units["vmchamp-shutdown-"+tg] = shutdownUnit(tg)
	}
	for name, lines := range units {
		for _, l := range lines {
			k, v, ok := strings.Cut(l, "=")
			if strings.HasPrefix(k, "Condition") && !slices.Contains(unitConditions, k) {
				t.Errorf("%s: %s: systemd ignores a condition it does not know", name, l)
			}
			// An empty ExecStart= of a drop-in resets the unit's.
			if !ok || !strings.HasPrefix(k, "Exec") || v == "" {
				continue
			}
			if !strings.HasPrefix(strings.TrimLeft(v, "-@+!:"), "/") {
				t.Errorf("%s: %s is no absolute path", name, l)
			}
		}
	}
}

// Setup writes the rootless Podman containers.conf drop-in in containers only.
func TestSetupPodmanConf(t *testing.T) {
	linuxTools(t)
	m := newSetupMachine(t)
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA", Hostname: "h", Kind: InfoKindContainer}
	m.run(mc)
	conf := "containers/" + filepath.Base(podmanConfFile)
	got := m.read(conf)
	for _, want := range []string{"\n[containers]\n", "\ndefault_sysctls = []\n", "\npidns = \"host\"\n", "\nkeyring = false\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("container: missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "utsns") {
		t.Errorf("container: the UTS namespace stays the inner container's own: %q", got)
	}
	mc.Kind, mc.OwnKernel = InfoKindVM, true
	m.run(mc)
	if got := m.read(conf); got != "<missing>" {
		t.Errorf("vm: %q", got)
	}
}

// A vm gets GuestUSBRule, a container none; the old path goes only
// while it holds exactly the old guest rule (then it was ours).
func TestSetupUSBRule(t *testing.T) {
	linuxTools(t) // a vm's Setup
	m := newSetupMachine(t)
	guest := filepath.Join("rules.d", filepath.Base(GuestUSBRule))
	old := filepath.Join(m.dir, "rules.d", filepath.Base(oldUSBRule))
	want := "# vmchamp: the USB devices the host passes (setting devices) are the user's.\n" +
		`SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", OWNER="vmchamp-nobody", MODE="0600"` + "\n"
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA", Hostname: "h", Kind: InfoKindVM, OwnKernel: true}
	for _, c := range []struct {
		name, old string
		kept      bool
	}{
		{"old guest rule", want, false},
		{"old guest rule, other user", strings.ReplaceAll(want, "vmchamp-nobody", "max"), true},
		{"host rules", "# vmchamp: USB access\n" + want, true},
		{"no newline at the end", strings.TrimSuffix(want, "\n"), true},
	} {
		if err := os.WriteFile(old, []byte(c.old), 0o644); err != nil {
			t.Fatal(err)
		}
		m.run(mc)
		if got := m.read(guest); got != want {
			t.Errorf("%s: guest rule %q", c.name, got)
		}
		got := m.read(filepath.Join("rules.d", filepath.Base(oldUSBRule)))
		if c.kept && got != c.old || !c.kept && got != "<missing>" {
			t.Errorf("%s: old file %q", c.name, got)
		}
	}
	os.Remove(old)
	mc.Kind, mc.OwnKernel = InfoKindContainer, false
	m.run(mc)
	if got := m.read(guest); got != "<missing>" {
		t.Errorf("container: %q", got)
	}
}

// The guest's rule is not the host's file: a machine that runs vmchamp
// itself writes usb.RuleFile for its own machines.
func TestGuestUSBRuleNotHostRule(t *testing.T) {
	if GuestUSBRule == usb.RuleFile {
		t.Errorf("GuestUSBRule is usb.RuleFile %s", usb.RuleFile)
	}
	if oldUSBRule != usb.RuleFile {
		t.Errorf("oldUSBRule %s is not usb.RuleFile %s", oldUSBRule, usb.RuleFile)
	}
}

// Every base line must start an instruction: a newline inside a RUN
// breaks the build ("Unterminated quoted string").
func TestBaseDockerfileLines(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			df, _ := BaseDockerfile(p, d, Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}, vm)
			for i, l := range strings.Split(strings.TrimSuffix(df, "\n"), "\n") {
				word, _, _ := strings.Cut(l, " ")
				switch word {
				case "FROM", "RUN", "ENV", "LABEL", "COPY", "ARG", "EXPOSE", "STOPSIGNAL", "CMD", "ENTRYPOINT", "WORKDIR", "USER", "SHELL", "VOLUME":
				default:
					t.Errorf("%s vm=%v line %d is no instruction: %.80q", d.Name, vm, i+1, l)
				}
			}
		}
	}
}

// Another setup's base is its own: the label, and a hash of its own so a
// build there never re-tags another setup's base. The default setup
// keeps the plain hash and no label.
func TestBaseDockerfileSetup(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(project.DirEnv, "")
	def, defHash := BaseDockerfile(p, Debian, Host{}, false)
	if strings.Contains(def, SetupLabel) {
		t.Errorf("default setup labelled:\n%s", def)
	}
	if want := Hash(strings.Split(def, "LABEL ")[0]); defHash != want {
		t.Errorf("default setup hash %s, want the plain %s", defHash, want)
	}
	hashes := map[string]bool{defHash: true}
	for _, dir := range []string{"/var/tmp/a", "/var/tmp/b"} {
		t.Setenv(project.DirEnv, dir)
		df, hash := BaseDockerfile(p, Debian, Host{}, false)
		if !strings.Contains(df, " "+SetupLabel+"="+SetupValue()+" ") || SetupValue() == "" {
			t.Errorf("%s: no %s=%s in:\n%s", dir, SetupLabel, SetupValue(), df)
		}
		if hashes[hash] {
			t.Errorf("%s: hash %s not its own", dir, hash)
		}
		hashes[hash] = true
		if !strings.HasSuffix(df, HashLabel+"="+hash+"\n") {
			t.Errorf("%s: hash label not %s", dir, hash)
		}
	}
}
