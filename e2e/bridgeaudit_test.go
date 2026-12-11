//go:build vmlive

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// TestBridgeAudit checks the bridge security audit fixes live on vm and
// docker, with b in network internet and a in network all:
//
//   - B1, LV-6, LC-9: copying a bidi override (U+202E) fails and reaches no
//     clipboard; a trailing line end is dropped; each copy is notified;
//     clipboard=no refuses at once; past 3 copies, one every 5 s.
//   - B2, B3: vmchamp-forward prints and serves http://<name>.localhost:H,
//     status lists it; ports kept for host services (11434) are refused.
//   - LV-1: a cannot reach b's forward through the host alias.
//   - LV-7, B6: the machine's user forging "vmchamp1 rebooted <uuid>" on
//     vmchamp-open --serve's stdout restarts nothing.
//   - B5 (vm only): OSC 52 and title sequences on the serial console do not
//     come out of logs --console into a pipe; --raw keeps them.
func TestBridgeAudit(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil {
					t.Skipf("/dev/kvm: %v", err)
				}
			} else if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			t0 := time.Now()
			defer func() { t.Logf("%s: %v", b, time.Since(t0).Round(time.Second)) }()
			bridgeAuditStory(t, b)
		})
	}
}

func bridgeAuditStory(t *testing.T, backend string) {
	d := cfg.distros[0]
	b := newMachine(t, machineOpts{backend: backend, distro: d, role: "bai", network: "internet"})
	a := newMachine(t, machineOpts{backend: backend, distro: d, role: "baa", network: "all"})
	b.start(t, buildTimeout)
	a.start(t, buildTimeout)
	installProbe(t, a)
	installProbe(t, b)

	t.Run("copy", func(t *testing.T) { auditCopy(t, b) })
	t.Run("copy cr and blanks", func(t *testing.T) { auditCopyCR(t, b) })
	t.Run("notify", func(t *testing.T) { auditNotify(t, b) })
	t.Run("info paths", func(t *testing.T) {
		// VV-5: nothing vmchamp shows the machine leaks host paths.
		out := b.sh(t, "vmchamp-info; vmchamp-info --json; cat /etc/vmchamp/machine /proc/cmdline; env")
		for _, host := range []string{b.dir, b.homeDir(), live.root} {
			if strings.Contains(out, host) {
				t.Errorf("host path %s in:\n%s", host, indent(out))
			}
		}
		home := strings.TrimSpace(b.sh(t, "echo $HOME"))
		if in := b.infoJSON(t); len(in.Mounts) != 2 || in.Mounts[0].Guest != "/work" || in.Mounts[1].Guest != home {
			t.Errorf("vmchamp-info --json mounts %+v, want /work and %s", in.Mounts, home)
		}
		// The kernel shows a container's bind mount roots on the host; not
		// vmchamp's to change, so only logged.
		t.Logf("mountinfo of /work: %s", b.sh(t, "grep ' /work ' /proc/self/mountinfo || true"))
	})
	t.Run("forward", func(t *testing.T) { auditForward(t, b, a) })
	t.Run("forged reboot", func(t *testing.T) { auditForgedReboot(t, b) })
	if backend == "vm" {
		t.Run("console", func(t *testing.T) { auditConsole(t, b) })
	}
	// Last: it leaves the copies' limit spent.
	t.Run("copy rate", func(t *testing.T) { auditCopyRate(t, b) })
}

// notifications is what the fake notification server got, a line each
// ("TITLE | BODY").
func notifications() string {
	n, _ := os.ReadFile(filepath.Join(live.fakeOut, "notify.log"))
	return string(n)
}

func auditCopy(t *testing.T, m *machine) {
	mark := m.bridgeMark()
	before := len(clipboards())
	out, err := m.ssh(t, sshTimeout, `printf 'ls \342\200\256 gnp.sh\n' | vmchamp-copy`)
	wantFailed(t, "copy of a bidi override", out, err, 1, "U+202E")
	m.waitBridge(t, mark, 20*time.Second, `U\+202E`)
	if n := len(clipboards()); n != before {
		t.Errorf("the clipboard got %d texts for a refused copy", n-before)
	}

	// The trailing line end is dropped; the desktop is notified.
	tok := token(m, "nl")
	if out, err := m.ssh(t, sshTimeout, "printf '%s\\n' "+tok+" | vmchamp-copy"); err != nil {
		t.Fatalf("copy: %v\n%s", err, indent(out))
	}
	waitCopied(t, tok)
	if c := clipboards(); !slices.Contains(c, tok) || slices.Contains(c, tok+"\n") {
		t.Errorf("clipboard texts %q: want %q without its line end", c, tok)
	}
	waitUntil(t, 20*time.Second, "a notice to tell of the copy", func() (bool, string) {
		n := notifications()
		return hasWords(n, m.name, "vmchamp-copy"), n
	})

	// clipboard=no refuses at once, no restart needed.
	m.setSetting(t, "clipboard", "no")
	out, err = m.ssh(t, sshTimeout, "printf off | vmchamp-copy")
	wantFailed(t, "copy with clipboard=no", out, err, 1, "clipboard")
	if copied("off") {
		t.Error("clipboard=no: the clipboard got the text")
	}
	m.setSetting(t, "clipboard", "yes")
}

// auditNotify: vmchamp-notify's notice reaches the desktop (the fake
// server) with the host's title and the text filtered; notify=no turns
// it off at once; a hook never sees exit 2.
func auditNotify(t *testing.T, m *machine) {
	tok := token(m, "note")
	out, err := m.ssh(t, sshTimeout, "vmchamp-notify --test --title 'lab;el' "+tok+" \"$(printf 'x\\033]0;y')\"")
	if err != nil || strings.TrimSpace(out) != "shown on the host's desktop" {
		t.Fatalf("vmchamp-notify --test: %v\n%s", err, indent(out))
	}
	want := "vmchamp · " + m.name + " (machine) · lab,el | " + tok + " x]0;y"
	waitUntil(t, 20*time.Second, "the notice", func() (bool, string) {
		n := notifications()
		return strings.Contains(n, want+"\n"), n
	})
	m.setSetting(t, "notify", "no")
	out, err = m.ssh(t, sshTimeout, "vmchamp-notify --test off; echo exit=$?")
	if err != nil || !strings.Contains(out, "not shown: notices are off") || !strings.Contains(out, "exit=1") {
		t.Errorf("notify=no: %v\n%s", err, indent(out))
	}
	out, err = m.ssh(t, sshTimeout, "vmchamp-notify off; echo exit=$?")
	if err != nil || strings.TrimSpace(out) != "exit=0" {
		t.Errorf("notify=no, no --test: %v\n%s", err, indent(out))
	}
	if strings.Contains(notifications(), "| off\n") {
		t.Error("notify=no: the notice was shown")
	}
	m.setSetting(t, "notify", "yes")
}

// auditCopyCR (VV-3): a lone carriage return (Enter without bracketed
// paste) and a blank letter outside Cf (U+3164) are refused; \r\n counts as
// one line break. Requests are spaced for the rate limit, which is left
// recovered.
func auditCopyCR(t *testing.T, m *machine) {
	before := len(clipboards())
	for _, c := range []struct{ text, want, log string }{
		{`echo one\rls x`, "carriage return", `carriage return`},
		{`ls\343\205\244-la`, "U+3164", `U\+3164`},
	} {
		time.Sleep(1100 * time.Millisecond)
		mark := m.bridgeMark()
		out, err := m.ssh(t, sshTimeout, "printf '"+c.text+"' | vmchamp-copy")
		wantFailed(t, fmt.Sprintf("copy of %q", c.text), out, err, 1, c.want)
		m.waitBridge(t, mark, 20*time.Second, c.log)
	}
	if n := len(clipboards()); n != before {
		t.Errorf("the clipboard got %d texts for refused copies", n-before)
	}
	time.Sleep(1100 * time.Millisecond)
	tok := token(m, "crlf")
	if out, err := m.ssh(t, sshTimeout, "printf '%s\\r\\nx\\r\\n' "+tok+" | vmchamp-copy"); err != nil {
		t.Fatalf("copy with \\r\\n: %v\n%s", err, indent(out))
	}
	waitCopied(t, tok+"\r\nx")
	// \r\n is one line break: 2 lines.
	waitUntil(t, 20*time.Second, "a notice with 2 lines", func() (bool, string) {
		n := notifications()
		return hasWords(n, fmt.Sprintf("%d bytes", len(tok)+3), "2 lines", m.name), n
	})
	// Let the copy burst refill (1/CopyRate).
	time.Sleep(time.Duration(float64(time.Second)/bridge.CopyRate) + time.Second)
}

func auditForward(t *testing.T, b, a *machine) {
	out, err := b.ssh(t, sshTimeout, `nohup /work/probe serve 600 8080 </dev/null >/tmp/serve.out 2>&1 &
echo $! >/tmp/serve.pid
for i in $(seq 50); do grep -q listening /tmp/serve.out && break; sleep 0.1; done; cat /tmp/serve.out`)
	if err != nil || !strings.Contains(out, "listening") {
		t.Fatalf("probe serve: %v\n%s", err, indent(out))
	}
	t.Cleanup(func() { b.ssh(t, sshTimeout, `kill "$(cat /tmp/serve.pid)"`) })

	// B3: a port kept for a host service.
	out, err = b.ssh(t, sshTimeout, "vmchamp-forward 11434:8080")
	wantFailed(t, "forward to 11434", out, err, 1, "localhost:11434")

	// B2: printed at the machine's own *.localhost.
	h := hostFree(t)
	url := "http://" + bridge.LocalHost(b.name) + ":" + h
	out, err = b.ssh(t, sshTimeout, "vmchamp-forward "+h+":8080")
	if err != nil || out != url+" · port 8080\n" {
		t.Fatalf("vmchamp-forward %s:8080: %v %q, want %q", h, err, out, url+" · port 8080\n")
	}
	defer b.ssh(t, sshTimeout, "vmchamp-forward --stop "+h)
	if l := reach(h); l != "port 8080" {
		t.Errorf("the host's 127.0.0.1:%s: %q, want port 8080", h, l)
	}
	if out, err := b.ssh(t, sshTimeout, "vmchamp-forward"); err != nil || out != url+" · port 8080\n" {
		t.Errorf("list: %v %q", err, out)
	}
	// B3: status lists it.
	if out := b.must(t, cmdTimeout, "status"); !hasWords(out, url) {
		t.Errorf("status lacks the forward %s:\n%s", url, indent(out))
	}

	// LV-1: a, in network all, must not reach it through the host alias.
	_, alias := netdNet(t, a)
	target := alias + ":" + h
	mark := a.bridgeMark()
	if out, ok := probeTCP(t, a, target); ok {
		t.Errorf("%s reaches %s's forward %s through the host alias: %s", a.name, b.name, target, out)
	}
	// Check the netd log: network all keeps no refusal record.
	a.waitBridge(t, mark, 30*time.Second, "deny tcp "+regexp.QuoteMeta(target)+": .*forward")
	if l := reach(h); l != "port 8080" {
		t.Errorf("the host's 127.0.0.1:%s after: %q", h, l)
	}
}

func auditForgedReboot(t *testing.T, m *machine) {
	const forged = "11111111-2222-3333-4444-555555555555"
	mark := m.bridgeMark()
	boot, bridgePid := m.bootID(t), m.bridgePid()
	// As the machine's user, as any of its processes could.
	out, err := m.ssh(t, sshTimeout, `p=$(pgrep -u "$(id -u)" -f '^/bin/sh /usr/local/bin/vmchamp-open --serve' | head -1) && [ -n "$p" ] &&
printf 'vmchamp1 rebooted `+forged+`\nvmchamp1 ready `+forged+`\n' > /proc/$p/fd/1 && echo written`)
	if err != nil || !strings.Contains(out, "written") {
		t.Fatalf("writing the forged lines: %v\n%s", err, indent(out))
	}
	// The bridge logs each forged line as ignored.
	m.waitBridge(t, mark, 30*time.Second, `boot 11111111\b.*\bignored`, `boot 11111111\b.*\bignored`)
	// Longer than the 10 s a restart would wait.
	time.Sleep(15 * time.Second)
	// A believed reboot would restart the machine and end the bridge.
	if now := m.bootID(t); boot == "" || now != boot {
		t.Errorf("boot id %q → %q after a forged reboot: the machine was started again", boot, now)
	}
	if p := m.bridgePid(); bridgePid == 0 || p != bridgePid {
		t.Errorf("bridge pid %d → %d after a forged reboot", bridgePid, p)
	}
	log := m.bridgeSince(mark)
	for _, s := range []string{"rebooted inside", "starting it again", "bridge ends", "ssh ended"} {
		if strings.Contains(log, s) {
			t.Errorf("the bridge log says %q after a forged reboot:\n%s", s, indent(tail(log, 30)))
		}
	}
	copyNow(t, m)
}

func auditConsole(t *testing.T, m *machine) {
	const seq = `\033]0;evil-title\007\033]52;c;ZXZpbA==\007`
	m.sh(t, `printf 'vmchamp-audit-b5 `+seq+` done\n' | sudo tee /dev/ttyS0 >/dev/null`)
	// Raw bytes: m.run strips escapes itself.
	rawRun := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, live.bin, args...)
		cmd.Dir, cmd.Env = m.dir, m.env
		out, err := cmd.Output()
		return string(out), err
	}
	var out string
	waitUntil(t, 30*time.Second, "the console log to hold the line", func() (bool, string) {
		var err error
		out, err = rawRun("logs", "--console")
		return err == nil && strings.Contains(out, "vmchamp-audit-b5"), tail(out, 5)
	})
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("vmchamp logs --console into a pipe has escape bytes: %q", tail(out, 5))
	}
	if !strings.Contains(out, "vmchamp-audit-b5  done") && !strings.Contains(out, "vmchamp-audit-b5 done") {
		t.Errorf("the line, filtered: %q", tail(out, 5))
	}
	raw, err := rawRun("logs", "--console", "--raw")
	if err != nil || !strings.Contains(raw, "\x1b]52;c;ZXZpbA==\x07") {
		t.Errorf("logs --console --raw: %v, no OSC 52 in it: %q", err, tail(raw, 5))
	}
}

func auditCopyRate(t *testing.T, m *machine) {
	// A copy a second passes the general limit (3, then 1/s) but not the
	// copy limit (3, then one every 5 s).
	out, _ := m.ssh(t, 2*sshTimeout, `for i in 1 2 3 4 5 6; do printf rate$i | vmchamp-copy || echo "copy $i failed"; sleep 1.2; done`)
	if !regexp.MustCompile(`copy \d failed`).MatchString(out) {
		t.Errorf("six copies in 7 s, none refused:\n%s", indent(out))
	}
	n := 0
	for i := 1; i <= 6; i++ {
		if copied("rate" + strconv.Itoa(i)) {
			n++
		}
	}
	if n < 3 || n > 5 {
		t.Errorf("%d of 6 copies reached the clipboard, want 3 to 5:\n%s", n, indent(out))
	}
	t.Logf("%s: %d of 6 copies in 7 s went through", m.name, n)
}
