package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Package guest reads what plan writes: the same paths and names.
func TestInfoMatchesGuest(t *testing.T) {
	for _, c := range [][2]string{
		{InfoFile, guest.InfoFile},
		{CustomFile, guest.CustomFile},
		{CustomStateFile, guest.CustomStateFile},
		{InfoKindVM, guest.KindVM},
		{InfoKindContainer, guest.KindContainer},
		{kernelText(true), guest.InfoKernelOwn},
		{kernelText(false), guest.InfoKernelHost},
		{hostnameFile, guest.HostnameFile},
		{ThemeFile, guest.ThemeFile},
	} {
		if c[0] != c[1] {
			t.Errorf("plan %q, guest %q", c[0], c[1])
		}
	}
	for _, k := range []string{guest.InfoName, guest.InfoSSH, guest.InfoUser, guest.InfoKind, guest.InfoKernel, guest.InfoNetwork, guest.InfoHostAlias, guest.InfoSudo, guest.InfoMountKey} {
		found := false
		for _, l := range infoSetup(Machine{Mounts: []InfoMount{{}}}) {
			found = found || strings.Contains(l, "'"+k+"=")
		}
		if !found {
			t.Errorf("infoSetup writes no %s=", k)
		}
	}
}

// Every base (container and vm) installs vmchamp-info.
func TestInfoStep(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			df, _ := BaseDockerfile(p, d, Host{}, vm)
			if strings.Count(df, infoStep()) != 1 {
				t.Errorf("%s (vm %v): no single vmchamp-info step", d.Name, vm)
			}
		}
	}
	dir := t.TempDir()
	line := strings.TrimPrefix(strings.TrimSuffix(infoStep(), "\n"), "RUN ")
	line = strings.ReplaceAll(line, "chown root:root "+InfoCommand+"; ", "")
	line = strings.ReplaceAll(line, filepath.Dir(InfoCompletion), filepath.Join(dir, "completions"))
	line = strings.ReplaceAll(line, filepath.Dir(InfoCommand), dir)
	if out, err := exec.Command("sh", "-c", line).CombinedOutput(); err != nil {
		t.Fatalf("step: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "vmchamp-info"))
	if err != nil || string(b) != strings.ReplaceAll(infoScript, "@GUESTBIN@", GuestBin) {
		t.Fatalf("installed script differs (%v)", err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "vmchamp-info")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("mode: %v %v", fi, err)
	}
	c, err := os.ReadFile(filepath.Join(dir, "completions", "vmchamp-info"))
	if err != nil || string(c) != infoCompletion {
		t.Errorf("installed completion differs (%v)", err)
	}
}

// vmchamp-info completes filter, its subcommands, then their options.
func TestInfoCompletion(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for _, c := range []struct{ words, want string }{
		{"vmchamp-info ''", "filter -v --json --help"},
		{"vmchamp-info f", "filter"},
		{"vmchamp-info filter ''", "test blocked ask --json --help"},
		{"vmchamp-info filter ask --", "--why --wait --status --json --help"},
		{"vmchamp-info filter ask ''", ""},
		{"vmchamp-info filter b", "blocked"},
		{"vmchamp-info filter test --", "--udp --json --help"},
		{"vmchamp-info filter test -", "--udp -v --json --help"},
		{"vmchamp-info filter test ''", ""},
		{"vmchamp-info filter blocked ''", "-v --json --help"},
	} {
		script := infoCompletion + "COMP_WORDS=(" + c.words + "); COMP_CWORD=$((${#COMP_WORDS[@]}-1)); _vmchamp_info; echo \"${COMPREPLY[*]}\"\n"
		out, err := exec.Command("bash", "-c", script).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%s: %q (%v), want %q", c.words, got, err, c.want)
		}
	}
}

// vmchamp-info runs "guest info"; without the guest binary it says it is not in a vmchamp machine.
func TestInfoScript(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "vmchamp")
	script := filepath.Join(dir, "vmchamp-info")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(script, strings.ReplaceAll(infoScript, "@GUESTBIN@", bin))
	run := func(args ...string) (string, int) {
		out, err := exec.Command(script, args...).CombinedOutput()
		code := 0
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	if out, code := run(); code != 1 || out != "error: not in a vmchamp machine (no "+bin+")\n" {
		t.Errorf("without the guest binary: %d %q", code, out)
	}
	if out, code := run("--help"); code != 0 || !strings.HasPrefix(out, "usage: vmchamp-info [-v] [--json]\n") {
		t.Errorf("--help: %d %q", code, out)
	}
	write(bin, "#!/bin/sh\necho \"$*\"\n")
	if out, code := run("--json"); code != 0 || out != "internal guest info --json\n" {
		t.Errorf("with the guest binary: %d %q", code, out)
	}
}

// Setup records the machine in InfoFile, anew at every start.
func TestSetupInfo(t *testing.T) {
	m := newSetupMachine(t)
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA", Hostname: "my-proj",
		Name: "my_proj", SSH: "my_proj.1a2b.vmchamp", Kind: InfoKindVM, OwnKernel: true, CanNest: true, Linux: "debian-oldstable", Network: "all", HostAlias: "10.0.2.254",
		Mounts: []InfoMount{{Guest: "/work"}, {Guest: "/home/vmchamp-nobody"}}}
	m.run(mc)
	want := "name=my_proj\nssh=my_proj.1a2b.vmchamp\nuser=vmchamp-nobody\nkind=vm\nkernel=own\nlinux=debian-oldstable\nnetwork=all\nhost_alias=10.0.2.254\nsudo=yes\ntheme=\nnested=no\nmount=/work\nmount=/home/vmchamp-nobody\n"
	if got := m.read("vmchamp/machine"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	no := false
	mc.Kind, mc.OwnKernel, mc.CanNest, mc.UserNS = InfoKindContainer, false, false, &no
	mc.Network, mc.HostAlias, mc.Name, mc.SSH, mc.Mounts, mc.NoSudo, mc.Theme = "filtered", "", "a\nb", "ab.vmchamp", nil, true, "light"
	m.run(mc)
	want = "name=ab\nssh=ab.vmchamp\nuser=vmchamp-nobody\nkind=container\nkernel=host\nlinux=debian-oldstable\nnetwork=filtered\nhost_alias=\nsudo=no\ntheme=light\nuserns=no\n"
	if got := m.read("vmchamp/machine"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	yes := true
	mc.UserNS = &yes
	m.run(mc)
	want = strings.Replace(want, "userns=no", "userns=yes", 1)
	if got := m.read("vmchamp/machine"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "vmchamp", "machine.new")); err == nil {
		t.Error("machine.new left behind")
	}
}
