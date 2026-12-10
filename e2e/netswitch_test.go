//go:build vmlive

package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// networkLive: a running filtered m switches to internet, all and back by
// setting + start, applied at once without a boot or a new netd; each time
// exactly the new mode's traffic gets through. h listens on the host.
func networkLive(t *testing.T, m *machine, h *hostListener) {
	// Earlier checks left other rules.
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
			// Applied live: nothing left for the next start.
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

// networkUntilStop: setup network=internet-until-stop opens the network
// live without touching the setting; everything shows it and the mode
// after; setup network=filtered ends it early; setup network=internet saves
// and applies at once. restart: also a switch until stop, then stop and
// start: the setting's mode again.
func networkUntilStop(t *testing.T, m *machine, restart bool) {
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
	// reaches: whether an unruled name resolves and its URL loads.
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
		if got, text := m.savedSetting(t, "network"); got != want {
			t.Errorf("the setting: network %q, want %q:\n%s", got, want, text)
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

	untilStop := func(t *testing.T, st machineState, mode, then string) {
		t.Helper()
		if us := st.NetworkUntilStop; us == nil || us.Mode != mode || us.Then != then || st.Network != then {
			t.Errorf("unattended status: network %q, network_until_stop %+v, want %s until stop, then %s", st.Network, us, mode, then)
		}
	}

	t.Run("until-stop", func(t *testing.T) {
		m.must(t, cmdTimeout, "setup", "network=internet-until-stop")
		same(t, "internet until stop")
		setting(t, "filtered")
		untilStop(t, m.statusJSON(t), "internet", "filtered")
		if in := m.infoJSON(t); in.Network.Mode != "internet" || in.Network.Then != "filtered" || !in.Network.UntilStop {
			t.Errorf("vmchamp-info --json during the switch: %+v", in.Network)
		}
		if p := userPrompt(t); !strings.HasPrefix(p, promptInternet) || !hasWords(p, "@"+m.name, "internet", "until", "stop") {
			t.Errorf("the prompt during the switch: %q", p)
		}
		reaches(t, true, "internet until stop")
	})

	t.Run("ended-early", func(t *testing.T) {
		m.must(t, cmdTimeout, "setup", "network=filtered")
		if st := m.statusJSON(t); st.NetworkUntilStop != nil || st.Network != "filtered" {
			t.Errorf("unattended status after the early end: network %q, until stop %+v", st.Network, st.NetworkUntilStop)
		}
		if in := m.infoJSON(t); in.Network.Mode != "filtered" || in.Network.UntilStop {
			t.Errorf("vmchamp-info --json after the early end: %+v", in.Network)
		}
		if p := userPrompt(t); !strings.HasPrefix(p, promptFiltered) || hasWords(p, "until") {
			t.Errorf("the prompt after the early end: %q", p)
		}
		same(t, "after the early end")
		setting(t, "filtered")
		reaches(t, false, "after the early end")
	})

	t.Run("permanent", func(t *testing.T) {
		m.must(t, cmdTimeout, "setup", "network=internet")
		m.network = "internet"
		setting(t, "internet")
		// Applied now: the machine's mode, nothing left for the next start.
		if st := m.statusJSON(t); st.Network != "internet" || st.NetworkUntilStop != nil || len(st.Resize) != 0 {
			t.Errorf("unattended status after network internet: network %q, until stop %+v, resize %q", st.Network, st.NetworkUntilStop, st.Resize)
		}
		reaches(t, true, "internet")
		same(t, "permanent internet")
		// closed: saved for the next start, the running machine keeps its mode.
		m.must(t, cmdTimeout, "setup", "network=closed")
		setting(t, "closed")
		if st := m.statusJSON(t); st.Network != "internet" || !slices.ContainsFunc(st.Resize, func(r string) bool { return hasWords(r, "setup", "network=closed") }) {
			t.Errorf("unattended status with closed saved: network %q (want the machine's internet), resize %q (want the change to closed)", st.Network, st.Resize)
		}
		reaches(t, true, "closed saved, still internet")
		same(t, "closed saved")
		m.must(t, cmdTimeout, "setup", "network=filtered")
		m.network = "filtered"
		setting(t, "filtered")
		reaches(t, false, "filtered again")
	})

	t.Run("stop-ends-it", func(t *testing.T) {
		if !restart {
			t.Skip("stop and start after a switch until stop are checked live on the vm of " + hostSideDistro().Name + " only")
		}
		m.must(t, cmdTimeout, "setup", "network=internet-until-stop")
		untilStop(t, m.statusJSON(t), "internet", "filtered")
		reaches(t, true, "internet until stop")
		m.must(t, cmdTimeout, "stop")
		m.start(t, startTimeout)
		if st := m.statusJSON(t); st.NetworkUntilStop != nil || st.Network != "filtered" {
			t.Errorf("unattended status after stop and start: network %q, until stop %+v", st.Network, st.NetworkUntilStop)
		}
		if in := m.infoJSON(t); in.Network.Mode != "filtered" || in.Network.UntilStop {
			t.Errorf("vmchamp-info --json after stop and start: %+v", in.Network)
		}
		setting(t, "filtered")
		reaches(t, false, "after stop and start")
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

// firstLineWith is the first line of s starting with prefix, "" if none.
func firstLineWith(s, prefix string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			return strings.TrimLeft(l, " ")
		}
	}
	return ""
}
