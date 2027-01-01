//go:build e2e

package e2e

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// 1: the kernel story's fallback on every distro, not only the host's (~7 minutes each)
const envFallback = "VMCHAMP_LIVE_KERNEL_FALLBACK"

// kernelStory: another kernel installed in a vm runs after stop and start,
// with its modules; on fallback also a kernel that does not boot, which must
// not keep the machine from starting.
func kernelStory(t *testing.T, d *plan.Distro, deadline time.Time, fallback bool) {
	if d.KernelHeld {
		t.Skipf("%s keeps the kernel of its base", d.Name)
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: "kern", network: "internet"})
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start", func(t *testing.T) { m.start(t, startTimeout) }) {
		return
	}
	other := ""
	if !st.step("other-kernel", func(t *testing.T) { other = otherKernel(t, m, 10*time.Minute) }) || other == "" {
		return
	}
	if !st.step("stop-start", func(t *testing.T) {
		m.must(t, cmdTimeout, "stop")
		out := m.start(t, startTimeout)
		wantKernel(t, m, other, out)
		if !strings.Contains(out, "→ "+other) {
			t.Errorf("start does not name the new kernel:\n%s", indent(out))
		}
		loadModule(t, m)
	}) || !fallback {
		return
	}
	st.step("fallback", func(t *testing.T) {
		bad := brokenKernel(t, m)
		// Out of time twice: only then is it given up.
		for i, want := range []string{"once more", "did not get to a login, the machine keeps " + other} {
			m.must(t, cmdTimeout, "stop")
			out := m.start(t, startTimeout)
			wantKernel(t, m, other, out)
			if !strings.Contains(out, bad) || !strings.Contains(out, want) {
				t.Errorf("start %d with a broken kernel: no %q of %s:\n%s", i+1, want, bad, indent(out))
			}
		}
		if out, _ := m.run(t, cmdTimeout, "status"); !strings.Contains(out, bad+" did not get to a login") {
			t.Errorf("status does not name the broken kernel:\n%s", indent(out))
		}
		if _, err := os.Stat(filepath.Join(m.vmDir(), "console.kernel.log")); err != nil {
			t.Errorf("the console of the broken kernel: %v", err)
		}
		m.must(t, cmdTimeout, "stop")
		t0 := time.Now()
		wantKernel(t, m, other, m.start(t, startTimeout))
		if took := time.Since(t0); took > 100*time.Second {
			t.Errorf("a kernel given up still holds the start up: %s", took)
		}
	})
	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })
}

func wantKernel(t *testing.T, m *machine, want, out string) {
	t.Helper()
	if got := strings.TrimSpace(m.sh(t, "uname -r")); got != want {
		t.Fatalf("%s runs the kernel %s, want %s:\n%s", m.name, got, want, indent(out))
	}
}

// rootScript runs script as root in m, from a file: it may be long.
func rootScript(t *testing.T, m *machine, timeout time.Duration, script string) string {
	t.Helper()
	b := base64.StdEncoding.EncodeToString([]byte(script))
	out, err := m.ssh(t, timeout, "echo "+b+" | base64 -d > /tmp/k.sh && sudo sh /tmp/k.sh")
	if err != nil {
		t.Fatalf("%s: %v\n%s", m.name, err, indent(tail(out, 30)))
	}
	return out
}

// otherKernelScript makes another kernel than the running one the newest
// installed, as an update does: an older or another flavour's from the
// distro's archive, the running one's package gone. Its last line is
// "KERNEL <release>" of what is ready then, or "NONE".
const otherKernelScript = `set -e
r=$(uname -r)
. /etc/os-release
none() { echo NONE; exit 0; }
case " $ID ${ID_LIKE-} " in
*" debian "*)
	export DEBIAN_FRONTEND=noninteractive
	apt-get -qq update
	f=${r##*-}
	p=$(apt-cache pkgnames linux-image- | grep -E "^linux-image-[0-9].*-$f\$" | grep -vE "unsigned|dbg|-(rt|cloud)-" | grep -vxF "linux-image-$r" | sort -V | tail -n 1)
	[ -n "$p" ] || p=$(apt-cache pkgnames linux-image- | grep -E "^linux-image-[0-9].*-cloud-$f\$" | grep -v unsigned | sort -V | tail -n 1)
	[ -n "$p" ] || none
	apt-get -y -qq install --no-install-recommends "$p" >/dev/null
	apt-get -y -qq purge $(dpkg-query -W -f '${Package} ${db:Status-Status}\n' 'linux-image-*' | sed -n 's/ installed$//p' | grep -vxF "$p") >/dev/null
	;;
*" fedora "*|*" rhel "*)
	command -v dnf5 >/dev/null && all= || all=--showduplicates
	v=$(dnf -q repoquery $all --qf '%{version}-%{release}.%{arch}\n' kernel-core | sort -Vu | grep -vxF "$r" | tail -n 1)
	[ -n "$v" ] || none
	dnf -y -q install "kernel-core-$v" >/dev/null
	rpm -e --nodeps $(rpm -qa 'kernel*core*' | grep -F "$r")
	/opt/vmchamp/vm-kernel
	;;
*" cachyos "*)
	pacman --noconfirm -Sy linux-cachyos-lts >/dev/null
	pacman --noconfirm -R linux-cachyos >/dev/null
	;;
*" arch "*)
	a=https://archive.archlinux.org/packages/l/linux/
	now=$(pacman -Q linux | cut -d' ' -f2)
	p=$(curl -fsS "$a" | grep -oE 'linux-[0-9][0-9a-z.]*-[0-9]+-x86_64\.pkg\.tar\.zst"' | tr -d '"' | sort -Vu | grep -vF "linux-$now-" | tail -n 1)
	[ -n "$p" ] || none
	pacman --noconfirm -U "$a$p" >/dev/null
	;;
*) none ;;
esac
echo "KERNEL $(cut -d' ' -f2 /boot/vmchamp/id)"
`

func otherKernel(t *testing.T, m *machine, timeout time.Duration) string {
	running := strings.TrimSpace(m.sh(t, "uname -r"))
	out := strings.TrimSpace(rootScript(t, m, timeout, otherKernelScript))
	last := out[strings.LastIndexByte(out, '\n')+1:]
	if last == "NONE" {
		t.Skipf("the archive has no other kernel than %s", running)
	}
	other, ok := strings.CutPrefix(last, "KERNEL ")
	if !ok || other == running {
		t.Fatalf("%s runs, prepared is %q:\n%s", running, last, indent(tail(out, 30)))
	}
	if d := m.distro.Name; d == "arch" || d == "cachyos" {
		// pacman deleted the running kernel's modules: vmchamp kept them.
		loadModule(t, m)
	}
	t.Logf("%s: %s runs, %s is installed", m.distro.Name, running, other)
	return other
}

// loadModule loads a module of the running kernel that is not loaded yet.
func loadModule(t *testing.T, m *machine) {
	t.Helper()
	out := rootScript(t, m, sshTimeout, `for i in dummy veth macvlan nft_masq wireguard tun; do
	[ ! -e "/sys/module/$i" ] || continue
	case $(modinfo -n "$i" 2>/dev/null) in /*) ;; *) continue ;; esac
	modprobe "$i" && grep "^$i " /proc/modules && exit 0
	exit 1
done
echo "no module left to load"; exit 1
`)
	t.Logf("%s: loaded %s", m.name, strings.Fields(out)[0])
}

// brokenKernel puts a kernel in /boot/vmchamp whose header is right, so the
// host takes it, and whose code is zeros. It returns its release.
func brokenKernel(t *testing.T, m *machine) string {
	out := rootScript(t, m, sshTimeout, `set -e
cd /boot/vmchamp
v=$(uname -r); b=$(echo "$v" | sed 's/^\([0-9]*\)\.[0-9]/\1.9/')
[ "$b" != "$v" ] || b=$(echo "$v" | sed 's/^\([0-9]*\)\.[0-9]/\1.8/')
{ head -c 131072 vmlinuz | sed "s/$(echo "$v" | sed 's/[.]/\\&/g')/$b/g"; head -c 12000000 /dev/zero; } > k
mv k vmlinuz
echo "1 $b $(date +%s) $(stat -c %s vmlinuz) $(sha256sum vmlinuz | cut -d' ' -f1) $(stat -c %s initrd) $(sha256sum initrd | cut -d' ' -f1)" > id
echo "$b"
`)
	return strings.TrimSpace(out)
}
