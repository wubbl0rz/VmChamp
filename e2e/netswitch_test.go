//go:build vmlive

package e2e

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// networkLive: m (filtered, running) goes to internet, all and back to
// filtered while it runs, each by the setting and start: start switches
// netd at once ("network filtered → internet, applied now"), without a
// boot or a new netd; a new shell's vmchamp-info says the new mode; and
// what gets through is the new mode's each time: the DNS of a name
// without a rule, a URL without a rule, ICMP, the host's localhost at
// the host alias and its LAN address (all only). h listens on the host.
func networkLive(t *testing.T, m *machine, h *hostListener) {
	// The rules: the internet URL only (earlier checks left others).
	saveRules(t, m, []string{allowedRule() + " # the internet URL"})
	boot := strings.TrimSpace(m.sh(t, "cat /proc/sys/kernel/random/boot_id"))
	pid := netdPid(m)
	if pid == 0 {
		t.Fatal("no netd runs")
	}
	_, alias := netdNet(t, m)
	lan := hostLANAddr()
	ip := firstIPv4(m.sh(t, "getent ahostsv4 "+hostOf(allowedURL())+" || true"))
	for _, n := range []string{"internet", "all", "filtered"} {
		t.Run(n, func(t *testing.T) {
			prev := m.network
			m.setSetting(t, "network", n)
			m.network = n
			t0 := time.Now()
			out := m.start(t, startTimeout)
			t.Logf("start switching %s → %s: %v", prev, n, time.Since(t0).Round(100*time.Millisecond))
			if !strings.Contains(out, "network "+prev+" → "+n+", applied now") ||
				strings.Contains(out, "starting the machine") || strings.Contains(out, "resizing") || strings.Contains(out, "creating the machine") {
				t.Errorf("start after the change to %s:\n%s", n, indent(out))
			}
			if got := strings.TrimSpace(m.sh(t, "cat /proc/sys/kernel/random/boot_id")); got != boot {
				t.Errorf("the machine booted again (boot id %s, was %s)", got, boot)
			}
			if got := netdPid(m); got != pid {
				t.Errorf("netd %d, was %d: started anew", got, pid)
			}
			if info := m.sh(t, "vmchamp-info"); !strings.Contains(firstLineWith(info, "network"), n) {
				t.Errorf("vmchamp-info in %s:\n%s", n, indent(info))
			}
			if st := m.must(t, cmdTimeout, "status"); strings.Contains(st, "applied at the next start") || strings.Contains(st, "outdated") {
				t.Errorf("status after the switch to %s:\n%s", n, indent(st))
			}
			copyNow(t, m)

			hits := h.hits.Load()
			out, ok := probeTCP(t, m, alias+":"+h.port())
			if ok != (n == "all") {
				t.Errorf("the host's localhost at %s in %s: %v %s", alias, n, ok, out)
			}
			if lan != "" {
				if out, ok := probeTCP(t, m, lan+":"+h.port()); ok != (n == "all") {
					t.Errorf("the host's LAN address %s in %s: %v %s", lan, n, ok, out)
				}
			}
			if n != "all" && h.hits.Load() != hits {
				t.Errorf("the host's listener got a connection in %s", n)
			}
			needInternet(t)
			denied := hostOf(cfg.denied)
			_, err := m.ssh(t, sshTimeout, "getent hosts "+denied)
			if (err == nil) != (n != "filtered") {
				t.Errorf("DNS of %s in %s: %v", denied, n, err)
			}
			if code, cout := curl(t, m, "", cfg.denied); okCode(code) != (n != "filtered") {
				t.Errorf("%s in %s: %s", cfg.denied, n, cout)
			}
			if code, cout := curl(t, m, "", allowedURL()); !okCode(code) {
				t.Errorf("%s in %s: %s", allowedURL(), n, cout)
			}
			if ip != "" && hostPings(ip) {
				if ok, pout := pings(t, m, ip); ok != (n != "filtered") {
					t.Errorf("ping %s in %s: %v %s", ip, n, ok, pout)
				}
			}
		})
	}
}

// networkTimed: on m (filtered, running) vmchamp network internet --for
// 1m opens the network for a while without a boot or a new netd and
// without touching the setting; vmchamp network, status, vmchamp-info
// and the prompt say until when; at the end netd goes back to filtered
// by itself (polled through vmchamp network), and the machine says
// filtered again without being told. Then vmchamp network filtered ends
// a timed switch early, and vmchamp network internet (no --for) changes
// the setting and applies at once; filtered again at the end. Without
// expiry the first part (the timed switch's end, a minute) is left out:
// live only on the vm of hostSideDistro.
func networkTimed(t *testing.T, m *machine, expiry bool) {
	boot := strings.TrimSpace(m.sh(t, "cat /proc/sys/kernel/random/boot_id"))
	pid := netdPid(m)
	if pid == 0 {
		t.Fatal("no netd runs")
	}
	same := func(t *testing.T, when string) {
		t.Helper()
		if got := strings.TrimSpace(m.sh(t, "cat /proc/sys/kernel/random/boot_id")); got != boot {
			t.Errorf("%s: the machine booted again", when)
		}
		if got := netdPid(m); got != pid {
			t.Errorf("%s: netd %d, was %d: started anew", when, got, pid)
		}
	}
	denied := hostOf(cfg.denied)
	// reaches: whether the machine gets a name without a rule (DNS) and
	// its URL.
	reaches := func(t *testing.T, want bool, when string) {
		t.Helper()
		if ok, _ := hostOnline(); !ok {
			return
		}
		if _, err := m.ssh(t, sshTimeout, "getent hosts "+denied); (err == nil) != want {
			t.Errorf("%s: DNS of %s: %v", when, denied, err)
		}
		if code, out := curl(t, m, "", cfg.denied); okCode(code) != want {
			t.Errorf("%s: %s: %s", when, cfg.denied, out)
		}
	}
	setting := func(t *testing.T, want string) {
		t.Helper()
		b, err := os.ReadFile(m.settingsFile())
		if err != nil || !strings.Contains(string(b), "\nnetwork="+want+"\n") {
			t.Errorf("the setting: want network=%s:\n%s", want, b)
		}
	}
	userPrompt := func(t *testing.T) string {
		t.Helper()
		ps := prompts(t, m, m.name, `printf 'P:%s\n' "${PS1@P}"`+"\n")
		if len(ps) != 1 {
			t.Fatalf("prompts %q", ps)
		}
		return ps[0]
	}

	t.Run("for", func(t *testing.T) {
		if !expiry {
			t.Skip("the end of a timed switch is checked live on the vm of " + hostSideDistro().Name + " only")
		}
		t0 := time.Now()
		out := m.must(t, cmdTimeout, "network", "internet", "--for", "1m")
		t.Logf("network internet --for 1m: %v", time.Since(t0).Round(100*time.Millisecond))
		if !strings.Contains(out, "network internet until ") || !strings.Contains(out, "then filtered again by itself") {
			t.Errorf("network internet --for 1m:\n%s", indent(out))
		}
		same(t, "timed internet")
		setting(t, "filtered")
		now := m.must(t, cmdTimeout, "network")
		hm := regexp.MustCompile(`^internet until (\d\d:\d\d) \(1 min left\), then filtered`).FindStringSubmatch(strings.TrimPrefix(strings.TrimSpace(now), m.name+"  "))
		if hm == nil {
			t.Fatalf("vmchamp network during the switch: %q", now)
		}
		if st := m.must(t, cmdTimeout, "status"); !strings.Contains(kvLine(st, "timed"), "internet until "+hm[1]) {
			t.Errorf("status during the switch:\n%s", indent(st))
		}
		if info := m.sh(t, "vmchamp-info"); firstLineWith(info, "network") != "network     internet until "+hm[1]+", then filtered" {
			t.Errorf("vmchamp-info during the switch:\n%s", indent(info))
		}
		if j := m.sh(t, "vmchamp-info --json"); !strings.Contains(j, `"then": "filtered"`) || !strings.Contains(j, `"until": "`) {
			t.Errorf("vmchamp-info --json during the switch:\n%s", indent(j))
		}
		if p := userPrompt(t); !strings.HasPrefix(p, promptInternet) || !strings.Contains(p, "@"+m.name+" (internet until "+hm[1]+")") {
			t.Errorf("the prompt during the switch: %q", p)
		}
		reaches(t, true, "timed internet")

		// The end: netd's own, nobody tells it.
		waitUntil(t, 3*time.Minute, "the end of the timed switch", func() (bool, string) {
			out, err := m.run(t, cmdTimeout, "network")
			return err == nil && strings.HasPrefix(strings.TrimSpace(out), m.name+"  filtered"), out
		})
		t.Logf("back to filtered after %v", time.Since(t0).Round(time.Second))
		if time.Since(t0) < 50*time.Second {
			t.Errorf("back to filtered after %v, asked for 1m", time.Since(t0))
		}
		same(t, "after the end")
		setting(t, "filtered")
		if st := m.must(t, cmdTimeout, "status"); kvLine(st, "timed") != "" {
			t.Errorf("status after the end:\n%s", indent(st))
		}
		// The machine goes by its own clock (it may lag the host's by a
		// second or two: the RTC's whole seconds at boot, no NTP in
		// filtered): give it 5 s.
		waitUntil(t, 5*time.Second, "vmchamp-info and the prompt past the end", func() (bool, string) {
			info := m.sh(t, "vmchamp-info")
			p := userPrompt(t)
			ok := strings.HasPrefix(firstLineWith(info, "network"), "network     filtered · ") && strings.HasPrefix(p, promptFiltered) && !strings.Contains(p, "until")
			return ok, fmt.Sprintf("vmchamp-info:\n%s\nprompt %q", indent(info), p)
		})
		reaches(t, false, "after the end")
	})

	t.Run("ended-early", func(t *testing.T) {
		m.must(t, cmdTimeout, "network", "internet", "--for", "10m")
		reaches(t, true, "timed internet")
		out := m.must(t, cmdTimeout, "network", "filtered")
		if !strings.Contains(out, "network internet → filtered now, the timed switch ended early") {
			t.Errorf("network filtered during a timed switch:\n%s", indent(out))
		}
		if out := m.must(t, cmdTimeout, "network"); strings.TrimSpace(out) != m.name+"  filtered" {
			t.Errorf("vmchamp network after the early end: %q", out)
		}
		if info := m.sh(t, "vmchamp-info"); !strings.HasPrefix(firstLineWith(info, "network"), "network     filtered · ") {
			t.Errorf("vmchamp-info after the early end:\n%s", indent(info))
		}
		same(t, "after the early end")
		setting(t, "filtered")
		reaches(t, false, "after the early end")
	})

	t.Run("permanent", func(t *testing.T) {
		out := m.must(t, cmdTimeout, "network", "internet")
		if !strings.Contains(out, "network filtered → internet, applied now") {
			t.Errorf("network internet:\n%s", indent(out))
		}
		m.network = "internet"
		setting(t, "internet")
		if out := m.must(t, cmdTimeout, "network"); strings.TrimSpace(out) != m.name+"  internet" {
			t.Errorf("vmchamp network after the change: %q", out)
		}
		reaches(t, true, "internet")
		same(t, "permanent internet")
		// closed: saved for the next start, the running machine keeps its mode.
		if out := m.must(t, cmdTimeout, "network", "closed"); !strings.Contains(out, "at the next start") {
			t.Errorf("network closed while running:\n%s", indent(out))
		}
		setting(t, "closed")
		reaches(t, true, "closed saved, still internet")
		same(t, "closed saved")
		m.must(t, cmdTimeout, "network", "filtered")
		m.network = "filtered"
		setting(t, "filtered")
		reaches(t, false, "filtered again")
	})
}

// netdPid is the pid of m's netd, 0 if none runs.
func netdPid(m *machine) int {
	if m.backend == "vm" {
		return m.pidOf("netd.pid")
	}
	pid, _ := m.netd()
	return pid
}

// kvLine is the first line of status s whose key is key, "" if none.
func kvLine(s, key string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == key {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// firstLineWith is the first line of s that starts with prefix, "" if
// none does.
func firstLineWith(s, prefix string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			return strings.TrimLeft(l, " ")
		}
	}
	return ""
}
