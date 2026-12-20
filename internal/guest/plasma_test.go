package guest

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func plasmaFeature(t *testing.T) *Feature {
	t.Helper()
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	f := c[PlasmaFeature]
	if f == nil {
		t.Fatal("no built-in feature desktop-gpu")
	}
	return f
}

// desktop-gpu: vm only, CachyOS only (CachyOS's KDE, a Mesa with
// amdgpu-virtio); every other machine is refused with the hint.
func TestPlasmaRequires(t *testing.T) {
	r := plasmaFeature(t).Requires
	for _, tc := range []struct{ kind, distro, want string }{
		{KindVM, "cachyos", ""},
		{KindVM, "arch", "only on cachyos: "},
		{KindContainer, "cachyos", "vm only: it runs on the GPU screen of a vm (setting gpu)"},
		{KindVM, "debian", "only on cachyos: "},
		{KindVM, "ubuntu24", "only on cachyos: "},
		{KindVM, "fedora", "only on cachyos: "},
		{KindVM, "alma9", "only on cachyos: "},
	} {
		got := r.Fits(tc.kind, tc.distro)
		if tc.want == "" && got != "" || tc.want != "" && !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s %s: %q, want %q", tc.kind, tc.distro, got, tc.want)
		}
		if tc.want != "" && !strings.Contains(got, "as CachyOS's KDE desktop") {
			t.Errorf("%s %s: no hint in %q", tc.kind, tc.distro, got)
		}
	}
	// The GPU: without gpu native it is refused, with the way out.
	if got := r.Missing(Machine{Kind: KindVM, Distro: "cachyos"}, nil); got != "needs gpu=native (without a GPU: feature desktop)" {
		t.Errorf("without gpu: %q", got)
	}
	if got := r.Missing(Machine{Kind: KindVM, Distro: "cachyos", GPU: true}, nil); got != "" {
		t.Errorf("with gpu: %q", got)
	}
	if got := r.Text(); got != "vm; cachyos; gpu; not with desktop" {
		t.Errorf("Text %q", got)
	}
}

// The packages on CachyOS (the arch key), and the refusal inside other
// machines.
func TestPlasmaResolve(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	want := "plasma-desktop cachyos-kde-settings cachyos-wallpapers cachyos-emerald-kde-theme-git cachyos-nord-kde-theme-git char-white konsole dolphin kate ark gwenview spectacle kcalc filelight haruna kinfocenter kscreen kde-gtk-config breeze-gtk xsettingsd kdeplasma-addons plasma-systemmonitor plasma-pa ffmpegthumbs kdegraphics-thumbnailers kdialog kio-admin xdg-desktop-portal-kde xorg-xwayland noto-fonts mesa vulkan-radeon mesa-utils vulkan-tools glmark2 vkmark polkit kbd wl-clipboard xclip xorg-setxkbmap xorg-xrandr"
	for _, tg := range []Target{cachyos} {
		p, err := Resolve(c, []string{PlasmaFeature}, tg)
		if err != nil {
			t.Fatalf("%s: %v", tg, err)
		}
		if got := strings.Join(p.Packages, " "); got != want {
			t.Errorf("%s: packages %q, want %q", tg, got, want)
		}
	}
	for _, tg := range []Target{debian13, ubuntu24, fedora45, alma9} {
		_, err := Resolve(c, []string{PlasmaFeature}, tg)
		if err == nil || !strings.Contains(err.Error(), "it is CachyOS's KDE desktop") || !strings.Contains(err.Error(), "take cachyos") {
			t.Errorf("%s: %v", tg, err)
		}
	}
}

// heredoc is the text the script writes to path (cat > path <<'END').
func heredoc(t *testing.T, script, path string) string {
	t.Helper()
	start := "cat > " + path + " <<'END'\n"
	i := strings.Index(script, start)
	if i < 0 {
		t.Fatalf("the script writes no %s", path)
	}
	body := script[i+len(start):]
	return body[:strings.Index(body, "\nEND\n")+1]
}

// The unit: a logind session of the user (%i) on seat0 (tty1, PAM),
// in place of tty1's getty, running the guest binary's session.
func TestPlasmaUnit(t *testing.T) {
	unit := heredoc(t, plasmaFeature(t).Script["default"], PlasmaUnitFile)
	for _, want := range []string{
		"[Unit]\n", "[Service]\n", "Conflicts=getty@tty1.service\n",
		"User=%i\n", "PAMName=login\n", "TTYPath=/dev/tty1\n", "StandardInput=tty-fail\n",
		"XDG_SESSION_TYPE=wayland", "XDG_SESSION_CLASS=user",
		"ExecStartPre=+-/usr/bin/chvt 1\n",
		"ExecStart=/.vmchamp/vmchamp internal guest plasma session\n",
		"Restart=no\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("the unit has no %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "[Install]") {
		t.Error("the unit is enabled: it starts on demand only")
	}
	if u, err := PlasmaUnit("champ"); err != nil || u != "vmchamp-plasma@champ.service" {
		t.Errorf("PlasmaUnit: %q %v", u, err)
	}
	for _, bad := range []string{"", "Champ", "a b", "x/y", "a\\x2d", "-a", strings.Repeat("a", 33)} {
		if _, err := PlasmaUnit(bad); err == nil {
			t.Errorf("PlasmaUnit(%q): no error", bad)
		}
	}
}

// The rest of the script: the command the host runs, the polkit rule
// for the user's own instance only, no lock by itself; only vmchamp's
// files, nothing in a home; valid sh.
func TestPlasmaScript(t *testing.T) {
	s := plasmaFeature(t).Script["default"]
	if !strings.Contains(s, "> "+PlasmaCommand+"\n") || !strings.Contains(s, "exec /.vmchamp/vmchamp internal guest plasma \"$@\"") {
		t.Errorf("no %s wrapper:\n%s", PlasmaCommand, s)
	}
	rule := heredoc(t, s, "/etc/polkit-1/rules.d/50-vmchamp-plasma.rules")
	for _, want := range []string{
		`action.id == "org.freedesktop.systemd1.manage-units"`,
		`action.lookup("unit") == "vmchamp-plasma@" + subject.user + ".service"`,
		`verb == "start" || verb == "stop" || verb == "restart"`,
		`/^org\.freedesktop\.login1\.(suspend|hibernate|hybrid-sleep)/`,
		"polkit.Result.NO",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("the rule has no %q:\n%s", want, rule)
		}
	}
	if lock := heredoc(t, s, "/etc/xdg/kscreenlockerrc"); !strings.Contains(lock, "Autolock=false\n") {
		t.Errorf("kscreenlockerrc:\n%s", lock)
	}
	for _, bad := range []string{"/home", "/root", "~/", "$HOME", "systemctl enable", "sddm"} {
		if strings.Contains(s, bad) {
			t.Errorf("the script has %q", bad)
		}
	}
	for _, sh := range []string{"sh", "dash", "bash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		c := exec.Command(sh, "-n")
		c.Stdin = strings.NewReader(s)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v\n%s", sh, err, out)
		}
	}
}

func TestPlasmaTexts(t *testing.T) {
	m := systemdProps("ActiveState=failed\nResult=exit-code\n")
	if m["ActiveState"] != "failed" || m["Result"] != "exit-code" {
		t.Errorf("systemdProps %v", m)
	}
	var log strings.Builder
	for i := range 40 {
		log.WriteString("line " + strings.Repeat("x", i%3) + "\n")
	}
	got := plasmaFailText("the unit ended (exit-code)", "/run/user/1000/vmchamp-plasma.log", []byte(log.String()), "vmchamp-plasma@champ.service")
	if !strings.HasPrefix(got, "Plasma did not start: the unit ended (exit-code); the end of /run/user/1000/vmchamp-plasma.log:\n") ||
		strings.Count(got, "\n") != 30 {
		t.Errorf("fail text:\n%s", got)
	}
	got = plasmaFailText("x", "/l", nil, "vmchamp-plasma@champ.service")
	if !strings.HasSuffix(got, "no session log: as root, journalctl -b -u vmchamp-plasma@champ.service") {
		t.Errorf("fail text without a log: %q", got)
	}
	if !strings.Contains(plasmaStatusText(false, "/l"), "vmchamp-plasma start") || !strings.HasPrefix(plasmaStatusText(true, "/l"), "plasma: running") {
		t.Error("status texts")
	}
	if !slices.Contains(plasmaSession, "/usr/bin/startplasma-wayland") {
		t.Error("the session does not start Plasma")
	}
}
