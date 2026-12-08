//go:build vmlive

package e2e

import (
	"fmt"
	"os"
	"slices"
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
			// Applied live: the same boot and netd (below), the machine's
			// mode is n and nothing is left for the next start.
			if st := m.statusJSON(t); st.Network != n || len(st.Resize) != 0 || len(st.Outdated) != 0 {
				t.Errorf("unattended status after the switch %s → %s: network %q, resize %q, outdated %q\n%s", prev, n, st.Network, st.Resize, st.Outdated, indent(out))
			}
			if got := strings.TrimSpace(m.sh(t, "cat /proc/sys/kernel/random/boot_id")); got != boot {
				t.Errorf("the machine booted again (boot id %s, was %s)", got, boot)
			}
			if got := netdPid(m); got != pid {
				t.Errorf("netd %d, was %d: started anew", got, pid)
			}
			if in := m.infoJSON(t); in.Network.Mode != n {
				t.Errorf("vmchamp-info --json in %s: mode %q", n, in.Network.Mode)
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
		ps := prompts(t, m, m.alias(), `printf 'P:%s\n' "${PS1@P}"`+"\n")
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
		m.must(t, cmdTimeout, "network", "internet", "--for", "1m")
		t.Logf("network internet --for 1m: %v", time.Since(t0).Round(100*time.Millisecond))
		same(t, "timed internet")
		setting(t, "filtered")
		until := timedUntil(t, m.statusJSON(t), "internet", "filtered")
		if d := time.Until(until); d < 30*time.Second || d > 70*time.Second {
			t.Errorf("the timed switch ends at %v, in %v: want about 1m", until, d)
		}
		hm := until.Local().Format("15:04") // the machine's zone is the host's
		if in := m.infoJSON(t); in.Network.Mode != "internet" || in.Network.Then != "filtered" || in.Network.Until == "" {
			t.Errorf("vmchamp-info --json during the switch: %+v", in.Network)
		}
		if p := userPrompt(t); !strings.HasPrefix(p, promptInternet) || !hasWords(p, "@"+m.name, "internet", hm) {
			t.Errorf("the prompt during the switch (until %s): %q", hm, p)
		}
		reaches(t, true, "timed internet")

		// The end: netd's own, nobody tells it.
		waitUntil(t, 3*time.Minute, "the end of the timed switch", func() (bool, string) {
			st := m.statusJSON(t)
			return st.NetworkTimed == nil && st.Network == "filtered", fmt.Sprintf("network %q, timed %+v", st.Network, st.NetworkTimed)
		})
		t.Logf("back to filtered after %v", time.Since(t0).Round(time.Second))
		if time.Since(t0) < 50*time.Second {
			t.Errorf("back to filtered after %v, asked for 1m", time.Since(t0))
		}
		same(t, "after the end")
		setting(t, "filtered")
		// The machine goes by its own clock (it may lag the host's by a
		// second or two: the RTC's whole seconds at boot, no NTP in
		// filtered): give it 5 s.
		waitUntil(t, 5*time.Second, "vmchamp-info and the prompt past the end", func() (bool, string) {
			in := m.infoJSON(t)
			p := userPrompt(t)
			ok := in.Network.Mode == "filtered" && in.Network.Until == "" && strings.HasPrefix(p, promptFiltered) && !hasWords(p, "until")
			return ok, fmt.Sprintf("vmchamp-info --json network %+v\nprompt %q", in.Network, p)
		})
		reaches(t, false, "after the end")
	})

	t.Run("ended-early", func(t *testing.T) {
		m.must(t, cmdTimeout, "network", "internet", "--for", "10m")
		reaches(t, true, "timed internet")
		timedUntil(t, m.statusJSON(t), "internet", "filtered")
		m.must(t, cmdTimeout, "network", "filtered")
		if st := m.statusJSON(t); st.NetworkTimed != nil || st.Network != "filtered" {
			t.Errorf("unattended status after the early end: network %q, timed %+v", st.Network, st.NetworkTimed)
		}
		if in := m.infoJSON(t); in.Network.Mode != "filtered" || in.Network.Until != "" {
			t.Errorf("vmchamp-info --json after the early end: %+v", in.Network)
		}
		same(t, "after the early end")
		setting(t, "filtered")
		reaches(t, false, "after the early end")
	})

	t.Run("permanent", func(t *testing.T) {
		m.must(t, cmdTimeout, "network", "internet")
		m.network = "internet"
		setting(t, "internet")
		// Applied now: the machine's mode, nothing left for the next start.
		if st := m.statusJSON(t); st.Network != "internet" || st.NetworkTimed != nil || len(st.Resize) != 0 {
			t.Errorf("unattended status after network internet: network %q, timed %+v, resize %q", st.Network, st.NetworkTimed, st.Resize)
		}
		reaches(t, true, "internet")
		same(t, "permanent internet")
		// closed: saved for the next start, the running machine keeps its mode.
		m.must(t, cmdTimeout, "network", "closed")
		setting(t, "closed")
		// Saved for the next start: the machine keeps internet, the
		// change waits (resize).
		if st := m.statusJSON(t); st.Network != "internet" || !slices.ContainsFunc(st.Resize, func(r string) bool { return hasWords(r, "network", "closed") }) {
			t.Errorf("unattended status with closed saved: network %q (want the machine's internet), resize %q (want the change to closed)", st.Network, st.Resize)
		}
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

// timedUntil is the end of st's timed switch to mode, then then; the
// test fails (fatally) without one.
func timedUntil(t testing.TB, st machineState, mode, then string) time.Time {
	t.Helper()
	tm := st.NetworkTimed
	if tm == nil || tm.Mode != mode || tm.Then != then {
		t.Fatalf("unattended status: network_timed %+v, want %s then %s", tm, mode, then)
	}
	until, err := time.Parse(time.RFC3339, tm.Until)
	if err != nil {
		t.Fatalf("unattended status: network_timed until %q: %v", tm.Until, err)
	}
	return until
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
