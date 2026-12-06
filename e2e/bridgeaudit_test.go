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

// TestBridgeAudit shows the fixes of the bridge's security audit
// (findings B*, LV-*, LC-*) live, on vm and docker (the first distro): a machine in network
// internet (b) and one in network all (a).
//
//   - B1, LV-6, LC-9: vmchamp-copy of a bidi override (U+202E) fails,
//     nothing reaches the fake wl-copy, the bridge log names U+202E; a
//     text's line end at its end does not reach the clipboard; each
//     copy is told by notify-send (faked); the setting clipboard=false
//     refuses copies at once, without a new start; past 3 copies, one
//     every 5 s ("too many copies").
//   - B2, B3: vmchamp-forward prints http://<name>.localhost:H, the
//     host reaches the machine's server on 127.0.0.1:H, vmchamp status
//     lists the forward at that URL; a host port kept for a host
//     service (Ollama's 11434) is refused.
//   - LV-1: a in network all does not reach b's forward through the
//     host alias (its netd logs the refusal), the host still does.
//   - LV-7, B6: root writing "vmchamp1 rebooted <uuid>" into the
//     stdout of b's vmchamp-open --serve restarts nothing: the bridge
//     log says the boot id is unchanged, no start runs, copies work.
//   - B5 (vm only, the console is a vm's): an OSC 52 and a title
//     sequence written to the serial console do not come out of
//     vmchamp logs --console into a pipe; --raw keeps them.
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
	t.Run("info paths", func(t *testing.T) {
		// VV-5: vmchamp-info names the mounts by their paths in the
		// machine; nothing the machine reads of vmchamp's has the host's.
		out := b.sh(t, "vmchamp-info; vmchamp-info --json; cat /etc/vmchamp/machine /proc/cmdline; env")
		for _, host := range []string{b.dir, b.homeDir(), live.root} {
			if strings.Contains(out, host) {
				t.Errorf("host path %s in:\n%s", host, indent(out))
			}
		}
		if !regexp.MustCompile(`(?m)^ *mounts +/work$`).MatchString(out) {
			t.Errorf("vmchamp-info's mounts:\n%s", indent(out))
		}
		// What the kernel shows of a container's bind mounts (their root
		// in the host's file system) is not vmchamp's to change: logged.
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

// notifications is what the fake notify-send got, a line each.
func notifications() string {
	n, _ := os.ReadFile(filepath.Join(live.fakeOut, "notify.log"))
	return string(n)
}

func auditCopy(t *testing.T, m *machine) {
	mark := m.bridgeMark()
	before := len(clipboards())
	out, err := m.ssh(t, sshTimeout, `printf 'ls \342\200\256 gnp.sh\n' | vmchamp-copy`)
	if err == nil || !strings.Contains(out, "invisible format character (U+202E at byte 3)") {
		t.Errorf("copy of a bidi override: %v\n%s", err, indent(out))
	}
	m.waitBridge(t, mark, 20*time.Second, `invisible character U\+202E at byte 3`)
	if n := len(clipboards()); n != before {
		t.Errorf("the clipboard got %d texts for a refused copy", n-before)
	}

	// The line end at the end does not reach the clipboard; the desktop
	// is told.
	tok := token(m, "nl")
	if out, err := m.ssh(t, sshTimeout, "printf '%s\\n' "+tok+" | vmchamp-copy"); err != nil {
		t.Fatalf("copy: %v\n%s", err, indent(out))
	}
	waitCopied(t, tok)
	if c := clipboards(); !slices.Contains(c, tok) || slices.Contains(c, tok+"\n") {
		t.Errorf("clipboard texts %q: want %q without its line end", c, tok)
	}
	waitUntil(t, 20*time.Second, "notify-send to tell of the copy", func() (bool, string) {
		n := notifications()
		return strings.Contains(n, m.name+" set the clipboard") && strings.Contains(n, "by vmchamp-copy in the machine "+m.name), n
	})

	// Turned off: refused at once, no start needed; on again.
	m.setSetting(t, "clipboard", "false")
	out, err = m.ssh(t, sshTimeout, "printf off | vmchamp-copy")
	if err == nil || !strings.Contains(out, "copying into the host's clipboard is off for this project") {
		t.Errorf("copy with clipboard=false: %v\n%s", err, indent(out))
	}
	if copied("off") {
		t.Error("clipboard=false: the clipboard got the text")
	}
	m.setSetting(t, "clipboard", "true")
}

// auditCopyCR (VV-3): a lone carriage return (Enter in a terminal
// without bracketed paste) and a blank letter outside Cf (U+3164) are
// refused, nothing reaches the clipboard; \r\n is one line break in the
// notification. A second between the requests (their own rate), and the
// copies' rate back to where it was at the end.
func auditCopyCR(t *testing.T, m *machine) {
	before := len(clipboards())
	for _, c := range []struct{ text, want, log string }{
		{`echo one\rls x`, "carriage return without a line feed (at byte 8)", `a lone carriage return at byte 8`},
		{`ls\343\205\244-la`, "invisible character (U+3164 at byte 2)", `invisible character U\+3164 at byte 2`},
	} {
		time.Sleep(1100 * time.Millisecond)
		mark := m.bridgeMark()
		out, err := m.ssh(t, sshTimeout, "printf '"+c.text+"' | vmchamp-copy")
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("copy of %q: %v\n%s", c.text, err, indent(out))
		}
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
	want := fmt.Sprintf("%d bytes, 2 lines, by vmchamp-copy in the machine %s", len(tok)+3, m.name)
	waitUntil(t, 20*time.Second, "notify-send with 2 lines", func() (bool, string) {
		n := notifications()
		return strings.Contains(n, want), n
	})
	// The copy spent one of the copies' burst: back after 1/CopyRate.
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
	if err == nil || !strings.Contains(out, "localhost:11434 is kept for a host service (Ollama)") {
		t.Errorf("forward to 11434: %v\n%s", err, indent(out))
	}

	// B2: printed at the machine's own *.localhost.
	h := hostFree(t)
	url := "http://" + bridge.LocalHost(b.name) + ":" + h
	out, err = b.ssh(t, sshTimeout, "vmchamp-forward "+h+":8080")
	if err != nil || out != url+" -> 8080\n" {
		t.Fatalf("vmchamp-forward %s:8080: %v %q, want %q", h, err, out, url+" -> 8080\n")
	}
	defer b.ssh(t, sshTimeout, "vmchamp-forward --stop "+h)
	if l := reach(h); l != "port 8080" {
		t.Errorf("the host's 127.0.0.1:%s: %q, want port 8080", h, l)
	}
	if out, err := b.ssh(t, sshTimeout, "vmchamp-forward"); err != nil || out != url+" -> 8080\n" {
		t.Errorf("list: %v %q", err, out)
	}
	// B3: status lists it.
	if out := b.must(t, cmdTimeout, "status"); !strings.Contains(out, url+" → 8080") {
		t.Errorf("status lacks the forward %s:\n%s", url, indent(out))
	}

	// LV-1: a, in network all, does not reach it through the host
	// alias; its netd says why.
	_, alias := netdNet(t, a)
	target := alias + ":" + h
	mark := a.bridgeMark()
	if out, ok := probeTCP(t, a, target); ok {
		t.Errorf("%s reaches %s's forward %s through the host alias: %s", a.name, b.name, target, out)
	}
	a.waitBridge(t, mark, 30*time.Second, "deny tcp "+strings.ReplaceAll(target, ".", `\.`)+": a forward of a vmchamp machine on the host")
	if l := reach(h); l != "port 8080" {
		t.Errorf("the host's 127.0.0.1:%s after: %q", h, l)
	}
}

func auditForgedReboot(t *testing.T, m *machine) {
	const forged = "11111111-2222-3333-4444-555555555555"
	mark := m.bridgeMark()
	// As the machine's user, as any of its processes could, into the
	// stdout of the bridge's --serve (a process of the user's).
	out, err := m.ssh(t, sshTimeout, `p=$(pgrep -u "$(id -u)" -f '^/bin/sh /usr/local/bin/vmchamp-open --serve' | head -1) && [ -n "$p" ] &&
printf 'vmchamp1 rebooted `+forged+`\nvmchamp1 ready `+forged+`\n' > /proc/$p/fd/1 && echo written`)
	if err != nil || !strings.Contains(out, "written") {
		t.Fatalf("writing the forged lines: %v\n%s", err, indent(out))
	}
	m.waitBridge(t, mark, 30*time.Second, `machine says it rebooted \(boot 11111111\), but its boot id is still [0-9a-f]{8}: ignored`,
		`machine says it rebooted \(boot 11111111\), but its boot id is still [0-9a-f]{8}: ignored`)
	// The 10 s a restart would wait, and some.
	time.Sleep(15 * time.Second)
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
	// Its bytes as they come (m.run takes escapes out itself).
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
	// A copy a second passes the fetches' limit (3, then 1 a second):
	// the copies' own (3, then one every 5 s) refuses one.
	out, _ := m.ssh(t, 2*sshTimeout, `for i in 1 2 3 4 5 6; do printf rate$i | vmchamp-copy || echo "copy $i failed"; sleep 1.2; done`)
	if !strings.Contains(out, "too many copies, one every 5s at most") {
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
