package engine

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeMeter is a meter on a clock that moves only by step.
func fakeMeter(what string) (*dlMeter, func(time.Duration)) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := newDLMeter(what)
	m.now = func() time.Time { return now }
	return m, func(d time.Duration) { now = now.Add(d) }
}

// feed gives m the lines and returns the warnings.
func feed(m *dlMeter, lines ...string) []string {
	var ws []string
	for _, l := range lines {
		if w := m.line(l); w != "" {
			ws = append(ws, w)
		}
	}
	return ws
}

func TestDLSize(t *testing.T) {
	for _, c := range []struct {
		num, prefix string
		kilo        float64
		want        int64
	}{
		{"9679", "k", 1000, 9_679_000},
		{"45.2", "M", 1000, 45_200_000},
		{"1108", "", 1000, 1108},
		{"8,792", "k", 1000, 8_792_000},
		{"1.7", "Mi", 1000, 1782579},
		{"345", "k", 1024, 353280},
		{"123.45", "Mi", 1024, 129446707},
		{"0", "", 1000, 0},
	} {
		if got, ok := size(c.num, c.prefix, c.kilo); !ok || got != c.want {
			t.Errorf("size(%q, %q, %v) = %d, %v; want %d", c.num, c.prefix, c.kilo, got, ok, c.want)
		}
	}
}

func TestDLDurations(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0s": 0, "20s": 20 * time.Second, "3min 35s": 215 * time.Second,
		"1h 2min 3s": time.Hour + 2*time.Minute + 3*time.Second, "2d 1h": 49 * time.Hour,
	} {
		if got, ok := aptDuration(in); !ok || got != want {
			t.Errorf("aptDuration(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	if _, ok := aptDuration("soon"); ok {
		t.Error("aptDuration took soon")
	}
	for in, want := range map[string]time.Duration{
		"00:02": 2 * time.Second, "01:02:03": time.Hour + 2*time.Minute + 3*time.Second,
		"00m02s": 2 * time.Second, "01h02m": time.Hour + 2*time.Minute, "03m35s": 215 * time.Second,
	} {
		if got, ok := dnfDuration(in); !ok || got != want {
			t.Errorf("dnfDuration(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "x", "--:--"} {
		if _, ok := dnfDuration(in); ok {
			t.Errorf("dnfDuration(%q) took it", in)
		}
	}
}

func TestRateText(t *testing.T) {
	for in, want := range map[float64]string{0: "0 B/s", 512: "512 B/s", 80_000: "80 KB/s", 199_600: "200 KB/s", 2_734_000: "2.7 MB/s"} {
		if got := ui.Rate(in); got != want {
			t.Errorf("Rate(%v) = %q, want %q", in, got, want)
		}
	}
}

// apt-get install with APT::Status-Fd (the bases): "Need to get" and the
// dlstatus percent give the bytes twice a second.
func TestDLAptStatusSlow(t *testing.T) {
	m, step := fakeMeter("the build")
	ws := feed(m,
		"Reading package lists...",
		"Need to get 90.0 MB of archives.",
		"After this operation, 336 MB of additional disk space will be used.",
		"Get:1 http://deb.debian.org/debian trixie/main amd64 libcom-err2 amd64 1.47.2-3+b12 [25.0 kB]",
	)
	// 80 KB/s: 80_000/90_000_000 of the whole a second.
	var at float64
	for i := 0; i < 60; i++ {
		step(500 * time.Millisecond)
		at += 40_000.0 / 90_000_000 * 100
		ws = append(ws, feed(m, fmt.Sprintf("dlstatus:1:%.4f:Retrieving file 1 of 79 (18min 44s remaining)", at))...)
		if i == 50 && m.slow() != "80 KB/s" {
			t.Errorf("slow() at %d = %q", i, m.slow())
		}
	}
	want := []string{"deb.debian.org gives 80 KB/s; the build may take long"}
	if strings.Join(ws, "|") != strings.Join(want, "|") {
		t.Errorf("warnings %q, want %q", ws, want)
	}
	// The summary does not warn again, and the download is over.
	if ws := feed(m, "Fetched 90.0 MB in 18min 45s (80.0 kB/s)"); ws != nil {
		t.Errorf("Fetched warned again: %q", ws)
	}
	if m.slow() != "" {
		t.Errorf("slow() after the download: %q", m.slow())
	}
	// Installing ends a download too.
	feed(m, "Need to get 90.0 MB of archives.", "dlstatus:1:1.0000:Retrieving file 1 of 79")
	feed(m, "pmstatus:libc6:amd64:12.5:Unpacking libc6:amd64")
	if m.pm != "" {
		t.Error("pmstatus did not end the download")
	}
}

func TestDLAptStatusFast(t *testing.T) {
	m, step := fakeMeter("the build")
	feed(m, "Need to get 90.0 MB of archives.")
	var at float64
	for i := 0; i < 100; i++ {
		step(500 * time.Millisecond)
		at = min(100, at+1)
		if ws := feed(m, fmt.Sprintf("dlstatus:%d:%.4f:Retrieving file %d of 79", i, at, i)); ws != nil {
			t.Fatalf("warned at %d: %q", i, ws)
		}
	}
	if m.slow() != "" {
		t.Errorf("slow() = %q", m.slow())
	}
	if ws := feed(m, "Fetched 90.0 MB in 50s (1800 kB/s)"); ws != nil {
		t.Errorf("Fetched warned: %q", ws)
	}
}

// The first seconds alone (a slow start) do not warn: only a whole
// window does.
func TestDLAptShortSlow(t *testing.T) {
	m, step := fakeMeter("the build")
	feed(m, "Need to get 1000 kB of archives.")
	for i := 1; i <= 30; i++ {
		step(500 * time.Millisecond)
		if ws := feed(m, fmt.Sprintf("dlstatus:1:%d:Retrieving file 1 of 3", i)); ws != nil {
			t.Fatalf("warned after %s: %q", time.Duration(i)*500*time.Millisecond, ws)
		}
	}
}

// Packages apt has in its cache: nothing to get, no dlstatus that means
// bytes.
func TestDLAptCached(t *testing.T) {
	m, step := fakeMeter("the build")
	feed(m, "Need to get 0 B/45.2 MB of archives.")
	for i := 0; i < 60; i++ {
		step(time.Second)
		if ws := feed(m, "dlstatus:1:0.0000:Retrieving file 1 of 79"); ws != nil {
			t.Fatalf("warned: %q", ws)
		}
	}
	if ws := feed(m, "Fetched 0 B in 0s (0 B/s)"); ws != nil {
		t.Errorf("Fetched 0 B warned: %q", ws)
	}
	// "x/y": what is left to get counts.
	feed(m, "Need to get 1234 kB/45.2 MB of archives.")
	if m.need != 1_234_000 {
		t.Errorf("need = %d", m.need)
	}
}

// Without the status protocol (apt-get update, the bootstrap's apt-get
// -q) the Get lines count: a host's file is done when its next one
// starts.
func TestDLAptGetLines(t *testing.T) {
	m, step := fakeMeter("the builder's bootstrap")
	var ws []string
	for i := 1; i <= 12; i++ {
		ws = append(ws, feed(m, fmt.Sprintf("Get:%d http://deb.debian.org/debian trixie/main amd64 pkg%d amd64 1.0 [500 kB]", i, i))...)
		step(5 * time.Second) // 100 KB/s
	}
	want := []string{"deb.debian.org gives 100 KB/s; the builder's bootstrap may take long"}
	if strings.Join(ws, "|") != strings.Join(want, "|") {
		t.Errorf("warnings %q, want %q", ws, want)
	}

	// Fast: 500 kB a second.
	m, step = fakeMeter("the build")
	for i := 1; i <= 60; i++ {
		if ws := feed(m, fmt.Sprintf("Get:%d http://deb.debian.org/debian trixie/main amd64 pkg%d amd64 1.0 [500 kB]", i, i)); ws != nil {
			t.Fatalf("fast Get lines warned: %q", ws)
		}
		step(time.Second)
	}
	// A large file alone takes long: no file done in the window yet
	// says nothing of the rate.
	m, step = fakeMeter("the build")
	feed(m, "Get:1 http://deb.debian.org/debian trixie InRelease [140 kB]", "Get:2 http://deb.debian.org/debian trixie/main amd64 Packages [9679 kB]")
	step(30 * time.Second)
	if ws := feed(m, "Get:3 http://deb.debian.org/debian-security trixie-security/main amd64 Packages [316 kB]"); ws != nil {
		t.Errorf("warned while the large file came: %q", ws)
	}
}

// Fetched sums a download up: slow and long enough, it warns; else not.
func TestDLAptFetched(t *testing.T) {
	for _, c := range []struct {
		lines []string
		want  string
	}{
		{[]string{"Fetched 10.2 MB in 3min 35s (47.4 kB/s)"}, "the package mirror gives 47 KB/s; the build may take long"},
		{[]string{"Get:1 http://deb.debian.org/debian trixie InRelease [140 kB]", "Fetched 10.2 MB in 1min 9s (148 kB/s)"}, "deb.debian.org gives 148 KB/s; the build may take long"},
		{[]string{"Fetched 90.0 MB in 3min 35s (420 kB/s)"}, ""},
		{[]string{"Fetched 0 B in 0s (0 B/s)"}, ""},
		// Slow but short: not worth a warning.
		{[]string{"Fetched 1108 B in 5s (221 B/s)"}, ""},
		{[]string{"Fetched 2,734 kB in 1h 2min 3s (734 B/s)"}, "the package mirror gives 734 B/s; the build may take long"},
	} {
		m, _ := fakeMeter("the build")
		if got := strings.Join(feed(m, c.lines...), "|"); got != c.want {
			t.Errorf("%q: %q, want %q", c.lines, got, c.want)
		}
		if m.pm != "" {
			t.Errorf("%q: the download goes on after Fetched", c.lines)
		}
	}
}

// Hosts: named by their bytes, warned about once each.
func TestDLHosts(t *testing.T) {
	m, step := fakeMeter("the build")
	slow := func(hosts ...string) []string {
		var ws []string
		for i := 1; i <= 20; i++ {
			h := hosts[i%len(hosts)]
			n := "100 kB"
			if h == hosts[0] {
				n = "300 kB"
			}
			ws = append(ws, feed(m, fmt.Sprintf("Get:%d http://%s/debian trixie/main amd64 pkg%d amd64 1.0 [%s]", i, h, i, n))...)
			step(4 * time.Second)
		}
		return append(ws, feed(m, "Fetched 4000 kB in 80s (50.0 kB/s)")...)
	}
	ws := slow("security.debian.org", "deb.debian.org")
	if len(ws) != 1 || !strings.HasPrefix(ws[0], "security.debian.org and deb.debian.org give ") {
		t.Errorf("two hosts: %q", ws)
	}
	if ws := slow("deb.debian.org"); ws != nil {
		t.Errorf("deb.debian.org again: %q", ws)
	}
	if ws := slow("deb.debian.org", "mirror.example.org"); len(ws) != 1 || !strings.Contains(ws[0], "mirror.example.org") {
		t.Errorf("a new host: %q", ws)
	}
	// Without hosts (dnf, pacman): not after a host's warning.
	m.line("Fetched 10.2 MB in 3min 35s (47.4 kB/s)")
	if w := m.line("Fetched 10.2 MB in 3min 35s (47.4 kB/s)"); w != "" {
		t.Errorf("the package mirror again: %q", w)
	}
	// A new step keeps what was warned about.
	m.reset()
	if w := m.line("Fetched 10.2 MB in 3min 35s (47.4 kB/s)"); w != "" {
		t.Errorf("after reset: %q", w)
	}
}

func TestDLDnf(t *testing.T) {
	// dnf 4, slow: 20 files of 400 KiB, one every 4 s (100 KiB/s).
	m, step := fakeMeter("the build")
	ws := feed(m, "Downloading Packages:")
	for i := 1; i <= 20; i++ {
		step(4 * time.Second)
		ws = append(ws, feed(m, fmt.Sprintf("(%d/20): pkg%d-1.0-1.el9.x86_64.rpm      100 kB/s | 400 kB     00:04", i, i))...)
	}
	ws = append(ws, feed(m,
		"--------------------------------------------------------------------------------",
		"Total                                           100 kB/s | 7.8 MB     01:20")...)
	if len(ws) != 1 || ws[0] != "the package mirror gives 102 KB/s; the build may take long" {
		t.Errorf("dnf 4 slow: %q", ws)
	}

	// dnf 4, fast, in parallel: each file slower than the whole.
	m, step = fakeMeter("the build")
	for i := 1; i <= 60; i++ {
		step(time.Second)
		if ws := feed(m, fmt.Sprintf("(%d/60): pkg%d.rpm   150 kB/s | 1.5 MB     00:10", i, i)); ws != nil {
			t.Fatalf("dnf 4 fast warned at %d: %q", i, ws)
		}
	}
	if ws := feed(m, "Total   8.1 MB/s |  90 MB     01:00"); ws != nil {
		t.Errorf("dnf 4 Total warned: %q", ws)
	}

	// dnf 5: one repository's metadata, large and slow.
	m, _ = fakeMeter("the build")
	ws = feed(m,
		"Updating and loading repositories:",
		" Fedora 45 - x86_64                     100% |  80.0 KiB/s |  35.4 MiB |  07m33s",
		"Repositories loaded.")
	if len(ws) != 1 || ws[0] != "the package mirror gives 82 KB/s; the build may take long" {
		t.Errorf("dnf 5 metadata: %q", ws)
	}
	// dnf 5 packages, fast, and a Total.
	m, step = fakeMeter("the build")
	for i := 1; i <= 40; i++ {
		step(time.Second)
		l := fmt.Sprintf("[%2d/40] pkg%d-0:1.0-1.fc45.x86_64      100%% |  13.4 MiB/s |   1.8 MiB |  00m00s", i, i)
		if ws := feed(m, l); ws != nil {
			t.Fatalf("dnf 5 fast warned: %q", ws)
		}
		if m.pm != "dnf" {
			t.Fatalf("not taken as dnf's: %q", l)
		}
	}
	if ws := feed(m, "[40/40] Total                          100% |   1.8 MiB/s |  72.0 MiB |  00m40s"); ws != nil {
		t.Errorf("dnf 5 Total warned: %q", ws)
	}
	// Notes on a file do not end the download; other lines do.
	m, _ = fakeMeter("the build")
	feed(m, "(1/3): a.rpm   1.0 MB/s | 1.0 MB     00:01", "[MIRROR] b.rpm: Curl error (28): Timeout was reached")
	if m.pm != "dnf" {
		t.Error("a [MIRROR] note ended the download")
	}
	feed(m, "Running transaction check")
	if m.pm != "" {
		t.Error("another line did not end the download")
	}
	// dnf 5's Total for a slow download.
	m, _ = fakeMeter("the build")
	if ws := feed(m, "[12/12] Total   100% | 120.0 KiB/s |  30.0 MiB |  04m16s"); len(ws) != 1 {
		t.Errorf("dnf 5 slow Total: %q", ws)
	}
}

func TestDLPacman(t *testing.T) {
	run := func(d time.Duration) []string {
		m, step := fakeMeter("the build")
		ws := feed(m,
			":: Synchronizing package databases...",
			" core downloading...",
			" extra downloading...",
			"Packages (3) bash-5.3-1  glibc-2.42-1  vim-9.1-1",
			"",
			"Total Download Size:    50.00 MiB",
			"Total Installed Size:  250.00 MiB",
			":: Proceed with installation? [Y/n] ",
			":: Retrieving packages...",
			" bash-5.3-1-x86_64 downloading...",
			" glibc-2.42-1-x86_64 downloading...",
			" vim-9.1-1-x86_64 downloading...")
		step(d)
		return append(ws, feed(m, "checking keyring...", "checking package integrity...")...)
	}
	if ws := run(300 * time.Second); len(ws) != 1 || ws[0] != "the package mirror gives 175 KB/s; the build may take long" {
		t.Errorf("pacman slow: %q", ws)
	}
	if ws := run(30 * time.Second); ws != nil {
		t.Errorf("pacman fast: %q", ws)
	}
	// Nothing to download: no Total Download Size, no warning.
	m, step := fakeMeter("the build")
	feed(m, ":: Retrieving packages...")
	step(time.Minute)
	if ws := feed(m, "checking keyring..."); ws != nil {
		t.Errorf("pacman without a size: %q", ws)
	}
}

// A build's progress shows the warning once, git-style, and logs it.
func TestProgressSlowWarning(t *testing.T) {
	var out, log bytes.Buffer
	p := newProgress(nil, false, &log, "")
	p.out = &out
	now := time.Now()
	p.dl.now = func() time.Time { return now }
	p.start("RUN apt-get install")
	for i := 1; i <= 15; i++ {
		p.line(fmt.Sprintf("Get:%d http://deb.debian.org/debian trixie/main amd64 p%d amd64 1 [100 kB]", i, i), false)
		now = now.Add(2 * time.Second) // 50 KB/s
	}
	if got := strings.Count(out.String(), "warning: deb.debian.org gives 50 KB/s; the build may take long"); got != 1 {
		t.Errorf("warnings shown %d times:\n%s", got, out.String())
	}
	if !strings.Contains(log.String(), "--> warning: deb.debian.org gives 50 KB/s") {
		t.Errorf("not in the log:\n%s", log.String())
	}
}

// The bootstrap's console: apt's lines among kernel messages.
func TestConsoleTailSlow(t *testing.T) {
	console := filepath.Join(t.TempDir(), "console.log")
	body := strings.Join([]string{
		"[    3.141592] random: crng init done",
		"[bootstrap 0s] root /dev/vda, out /dev/vdb, kernel 6.12",
		"Get:1 http://deb.debian.org/debian trixie InRelease [140 kB]",
		"Fetched 10.2 MB in 3min 35s (47.4 kB/s)\r",
		"",
	}, "\n")
	if err := os.WriteFile(console, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	(&consoleTail{path: console}).progress(&log)
	want := "warning: deb.debian.org gives 47 KB/s; the builder's bootstrap may take long"
	if !strings.Contains(log.String(), want) || !strings.Contains(log.String(), "bootstrap VM: root /dev/vda") {
		t.Errorf("log:\n%s\nwant %q", log.String(), want)
	}
}
