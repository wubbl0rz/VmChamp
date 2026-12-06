//go:build vmlive

package e2e

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestBashrcRepair is vmchamp's bashrc and repair script on each distro
// of VMCHAMP_LIVE_DISTROS on vm (features=mise, network internet): a
// non-login interactive bash has the prompt and mise; the package
// manager's hook runs the repair script (dpkg and pacman also before,
// --pre); on Debian, Ubuntu and Arch the marked line in /etc/bash.bashrc
// is there once, and back after a reinstall of bash when it was gone;
// a bash update that changes /etc/bash.bashrc (bashUpdate) goes in
// without a question, its new content and the line once; on Arch a
// transaction that does not touch the file runs no --pre; on Fedora and
// AlmaLinux /etc/bashrc is not vmchamp's business (the setup package's
// file as it shipped, /etc/profile.d/vmchamp.sh no package's). The
// prompt again after it all.
func TestBashrcRepair(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	sem := make(chan struct{}, cfg.parallel)
	for _, d := range cfg.distros {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			repairStory(t, d)
		})
	}
}

// bashrcLine is plan's: vmchamp's line in /etc/bash.bashrc.
const bashrcLine = `if [ -r /etc/vmchamp/bashrc ]; then . /etc/vmchamp/bashrc; fi # vmchamp`

// repairLog wraps the repair script: each run logs its arguments to
// /var/tmp/repair.log ("run --pre", "run "); repairRuns reads the log
// and empties it.
const repairLog = `sudo cp -p /opt/vmchamp/repair /opt/vmchamp/repair.orig && printf '#!/bin/sh\necho "run $*" >> /var/tmp/repair.log\nexec /opt/vmchamp/repair.orig "$@"\n' | sudo tee /opt/vmchamp/repair >/dev/null`

func repairRuns(t testing.TB, m *machine) string {
	t.Helper()
	return m.sh(t, "cat /var/tmp/repair.log 2>/dev/null; sudo rm -f /var/tmp/repair.log")
}

// preThenPost tells whether log is one or more pairs of "run --pre" and
// "run " (dpkg's hooks around each of its runs: apt runs dpkg more than
// once).
func preThenPost(log string) bool {
	if log == "" {
		return false
	}
	ls := strings.Split(strings.TrimSuffix(log, "\n"), "\n")
	if len(ls)%2 != 0 {
		return false
	}
	for i := 0; i < len(ls); i += 2 {
		if ls[i] != "run --pre" || ls[i+1] != "run " {
			return false
		}
	}
	return true
}

func repairStory(t *testing.T, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: "rep", network: "internet"})
	m.setSetting(t, "features", "mise")
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: start with features=mise %v", d.Name, time.Since(t0).Round(time.Second))

	// A non-login interactive bash: the prompt (after its first prompt)
	// and mise.
	promptCheck := func(when string) {
		out, err := sshRaw(t, m, []string{m.name, "exec bash -i"}, `printf 'P:%s\n' "${PS1@P}"; printf 'M:%s\n' "$MISE_SHELL"; exit`+"\n")
		if err != nil || !strings.Contains(out, "P:"+promptInternet) || !strings.Contains(out, "M:bash") {
			diag, _ := m.ssh(t, sshTimeout, "ls -la ~ /etc/vmchamp /etc/vmchamp/bash.d; tail -n 3 /etc/bash.bashrc /etc/bashrc; cat /etc/profile.d/vmchamp.sh")
			t.Errorf("bash -i (non-login) %s: prompt and mise: %v\n%q\n%s", when, err, out, indent(diag))
		}
	}
	promptCheck("after the start")

	deb := strings.HasPrefix(d.Name, "debian") || strings.HasPrefix(d.Name, "ubuntu")
	arch := d.Name == "arch" || d.Name == "cachyos"
	var reinstall string
	switch {
	case deb:
		reinstall = "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q --reinstall bash"
	case arch:
		reinstall = "sudo pacman -S --noconfirm bash"
	default:
		// A reinstall needs the installed version in the repos: on
		// rawhide it is often gone by then; distro-sync takes the
		// repos' one, also a transaction.
		reinstall = "sudo dnf -y -q reinstall bash 2>/dev/null || sudo dnf -y -q distro-sync bash"
	}
	if deb || arch {
		if got := m.sh(t, "grep -cxF '"+bashrcLine+"' /etc/bash.bashrc"); strings.TrimSpace(got) != "1" {
			t.Errorf("the line in /etc/bash.bashrc: %q times", got)
		}
		// Gone (by hand), back after the next transaction.
		m.sh(t, "sudo sed -i '/# vmchamp$/d' /etc/bash.bashrc")
	} else {
		// /etc/bashrc as the setup package shipped it (rpm -V does not
		// list it), /etc/profile.d/vmchamp.sh no package's: nothing for
		// a package update to ask about or to write an .rpmnew for.
		got := m.sh(t, "grep -c vmchamp /etc/bashrc; test -r /etc/profile.d/vmchamp.sh && echo profile.d; "+
			"rpm -qf --qf '%{NAME}\\n' /etc/bashrc; rpm -qf /etc/profile.d/vmchamp.sh 2>&1; rpm -V setup | grep -c ' /etc/bashrc$'; true")
		if !strings.HasPrefix(got, "0\nprofile.d\nsetup\n") || !strings.Contains(got, "is not owned by any package") || !strings.HasSuffix(got, "\n0\n") {
			t.Errorf("/etc/bashrc untouched (the setup package's), profile.d no package's:\n%s", indent(got))
		}
	}
	// The hook runs the repair script: a wrapper logs its arguments.
	m.sh(t, repairLog)
	t0 = time.Now()
	if out, err := m.ssh(t, buildTimeout, reinstall); err != nil {
		t.Errorf("%s: %v\n%s", reinstall, err, indent(tail(out, 20)))
	}
	t.Logf("%s: %s %v", d.Name, reinstall, time.Since(t0).Round(time.Second))
	switch log := repairRuns(t, m); {
	case deb && !preThenPost(log):
		t.Errorf("the repair script's runs by %s: %q, want --pre before each dpkg run and one after", reinstall, log)
	case arch && log != "run --pre\nrun \n":
		t.Errorf("the repair script's runs by %s: %q, want one --pre and one after", reinstall, log)
	case !deb && !arch && log != "run \n":
		t.Errorf("the repair script's runs by %s: %q, want one after", reinstall, log)
	}
	if deb || arch {
		if got := m.sh(t, "grep -cxF '"+bashrcLine+"' /etc/bash.bashrc; ls /etc/bash.bashrc.* 2>/dev/null; echo end"); got != "1\nend\n" {
			t.Errorf("after %s: the line %q (and no .dpkg-*/.pacnew)", reinstall, got)
		}
		bashUpdate(t, m, deb)
	}
	if arch {
		// A transaction that does not touch /etc/bash.bashrc: no --pre.
		if out, err := m.ssh(t, buildTimeout, "sudo pacman -S --noconfirm tree"); err != nil {
			t.Errorf("pacman -S tree: %v\n%s", err, indent(tail(out, 20)))
		}
		if log := repairRuns(t, m); log != "run \n" {
			t.Errorf("the repair script's runs by pacman -S tree: %q, want one after", log)
		}
	}
	m.sh(t, "sudo mv /opt/vmchamp/repair.orig /opt/vmchamp/repair")
	promptCheck("after the package updates")
	rmAndCheck(t, m)
}

// bashUpdate: updates of bash that change /etc/bash.bashrc (dpkg's
// conffile, pacman's backup file), made from the repos' bash: unpacked,
// a line added to the file, the version bumped, packed again. Debian
// and Ubuntu install one by apt-get from the file, then another by
// dpkg -i (stdin closed: a conffile question would fail it); Arch one by
// pacman -U, then the repos' bash again (a downgrade, the file as it
// shipped). Each: the hook's --pre before, a run after, the package's
// new file in place with vmchamp's line once (last), no .dpkg-*/.pacnew.
func bashUpdate(t *testing.T, m *machine, deb bool) {
	t0 := time.Now()
	type update struct {
		cmd     string
		changes int // the lines the package added to the file
	}
	var ups []update
	if deb {
		m.sh(t, `set -e; d=/var/tmp/bashpkg; rm -rf $d; mkdir $d; cd $d
sudo apt-get update -qq >/dev/null
apt-get download bash >/dev/null 2>&1
dpkg-deb -R bash_*.deb x
v=$(sed -n 's/^Version: //p' x/DEBIAN/control)
for n in 1 2; do
	echo "# vmchamp live: upstream change $n" >> x/etc/bash.bashrc
	sed -i "s/^Version: .*/Version: $v+vmchamp$n/" x/DEBIAN/control
	dpkg-deb --root-owner-group -b x new$n.deb >/dev/null 2>&1
done`)
		ups = []update{
			{"sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q /var/tmp/bashpkg/new1.deb", 1},
			{"sudo dpkg -i /var/tmp/bashpkg/new2.deb", 2},
		}
	} else {
		m.sh(t, `set -e; d=/var/tmp/bashpkg; rm -rf $d; mkdir $d; cd $d
sudo pacman -Sw --noconfirm --cachedir $d bash >/dev/null
mkdir x; bsdtar -xpf "$(ls bash-*.pkg.tar.* | grep -v '\.sig$')" -C x
echo "# vmchamp live: upstream change 1" >> x/etc/bash.bashrc
sed -i 's/^pkgver = .*/&.1/' x/.PKGINFO
cd x; bsdtar --zstd --uid 0 --gid 0 -cf ../new1.pkg.tar.zst .PKGINFO $(ls -A | grep -vxE '\.PKGINFO|\.MTREE')`)
		ups = []update{
			{"sudo pacman -U --noconfirm /var/tmp/bashpkg/new1.pkg.tar.zst", 1},
			{"sudo pacman -S --noconfirm bash", 0},
		}
	}
	for _, u := range ups {
		if out, err := m.ssh(t, buildTimeout, u.cmd); err != nil {
			t.Errorf("%s: %v\n%s", u.cmd, err, indent(tail(out, 20)))
		}
		if log := repairRuns(t, m); !preThenPost(log) {
			t.Errorf("the repair script's runs by %s: %q, want --pre before and one after", u.cmd, log)
		}
		// The line once and last, the package's lines before it.
		got := m.sh(t, "grep -cxF '"+bashrcLine+"' /etc/bash.bashrc; grep -c '^# vmchamp live: upstream change' /etc/bash.bashrc; "+
			"tail -n 2 /etc/bash.bashrc; ls /etc/bash.bashrc.* 2>/dev/null; echo end")
		want := "1\n" + strconv.Itoa(u.changes) + "\n"
		if u.changes > 0 {
			want += "# vmchamp live: upstream change " + strconv.Itoa(u.changes) + "\n" + bashrcLine + "\n"
		}
		if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, bashrcLine+"\nend\n") {
			t.Errorf("after %s: want the line once (last), the package's new file, no .dpkg-*/.pacnew:\n%s", u.cmd, indent(got))
		}
	}
	if deb {
		if got := m.sh(t, "dpkg-query -W -f '${Status} ${Version}\\n' bash"); !strings.HasPrefix(got, "install ok installed ") || !strings.HasSuffix(got, "+vmchamp2\n") {
			t.Errorf("bash after the updates: %q", got)
		}
	}
	t.Logf("%s: bash updates that change /etc/bash.bashrc %v", m.distro.Name, time.Since(t0).Round(time.Second))
}

// TestDockerFeature: the feature docker is refused for a container
// machine before anything is built, with why and what to take instead;
// in a vm (Debian) Docker's docker0 is 10.123.0.1/24 (its daemon.json)
// and a compose-style network is in 10.123.0.0/16.
func TestDockerFeature(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
				m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "dk"})
				m.setSetting(t, "features", "docker")
				t0 := time.Now()
				out, err := m.run(t, cmdTimeout, "start")
				if err == nil || !strings.Contains(out, "feature docker does not fit this machine") ||
					!strings.Contains(out, "vm only: in a container take podman (docker as its alias)") || strings.Contains(out, "building") {
					t.Errorf("features=docker on %s: %v\n%s", b, err, indent(out))
				}
				t.Logf("%s: docker refused in %v", b, time.Since(t0).Round(100*time.Millisecond))
				return
			}
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "dk", network: "internet"})
			m.setSetting(t, "features", "docker")
			t0 := time.Now()
			m.start(t, buildTimeout)
			t.Logf("vm: start with features=docker %v", time.Since(t0).Round(time.Second))
			// dockerd may start on first use (docker.socket): docker0 after.
			got := m.sh(t, "docker network create vmchamptest >/dev/null && docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}' vmchamptest; docker network rm vmchamptest >/dev/null; ip -4 -o addr show docker0; cat /etc/docker/daemon.json")
			if !strings.Contains(got, "inet 10.123.0.1/24") || !strings.Contains(got, `"base": "10.123.0.0/16"`) || !strings.HasPrefix(got, "10.123.") {
				t.Errorf("docker0 and networks in 10.123.0.0/16:\n%s", indent(got))
			}
			rmAndCheck(t, m)
		})
	}
}
